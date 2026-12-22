package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Prompts (model.md §6 "Prompts"): an agent's instructions kept apart from
// its code, versioned, and pinned into a session at creation like vars, so a
// running conversation never changes its prompt. Two sources:
//
//	file     the bundle's own prompts/<id>.md, embedded by the build
//	         (Manifest.PromptFiles): version 0. fromPrompt('id') declares
//	         one: the shipped default.
//	store    the catalog's prompt rows, edited by operators;
//	         versions 1, 2, … with tags; latest moves on every put
//
// The bundle ships the default and the configuration may give another by
// the declared id (prompt.{id}, PromptValue): a pointer
// ("store:style@stable", "file:prompts/style.md") or an inline text
// ({"text": ...}). The value lives in the configuration only, so a bundle
// never depends on anything outside itself. There is no implicit
// precedence: without a value the shipped text is pinned, with a pointer
// its source must resolve it or the session is refused (not_found.prompt).
//
// CreateSession resolves every prompt the bundle declares once and pins the
// text in SessionParams.Prompts under the declaration's "<source>:<id>"
// (PromptDecl.Key), recording the pointer as written that chose it
// (PinnedPrompt.From) and the store version it resolved to.

// PromptTagLatest is the tag the store maintains: the newest version.
const PromptTagLatest = "latest"

// MaxPromptBytes bounds a prompt's text.
const MaxPromptBytes = 64 << 10

// CodePromptNotFound is a prompt reference nothing resolves.
const CodePromptNotFound = "not_found.prompt"

// Prompt sources (PromptDecl.Source), and PromptFromText, the From of a
// pin whose text the configuration or an overlay gave inline.
const (
	PromptFromFile  = "file"
	PromptFromStore = "store"
	PromptFromText  = "text"
)

var (
	promptIDRE      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	promptTagRE     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	promptVersionRE = regexp.MustCompile(`^v[1-9][0-9]{0,8}$`)
	versionLikeRE   = regexp.MustCompile(`^v[0-9]+$`)
)

// ValidPromptID reports whether id is a prompt id: a lower-case letter, then
// up to 63 lower-case letters, digits, '_' or '-'.
func ValidPromptID(id string) bool { return promptIDRE.MatchString(id) }

// ValidPromptTag reports whether tag can name a version: the id alphabet, at
// most 32 characters, and not of the form v<N> (that spelling is a version
// reference, PromptRefVersion). Latest is valid here; the store refuses to
// write it.
func ValidPromptTag(tag string) bool {
	return promptTagRE.MatchString(tag) && !versionLikeRE.MatchString(tag)
}

// PromptRefVersion parses a "v<N>" reference: the version and true, or 0 and
// false when ref is not one.
func PromptRefVersion(ref string) (int, bool) {
	if !promptVersionRE.MatchString(ref) {
		return 0, false
	}
	n, err := strconv.Atoi(ref[1:])
	if err != nil {
		return 0, false
	}
	return n, true
}

// ValidPromptRef reports whether ref is a reference ResolvePrompt takes: ""
// or "latest" (the newest version), a tag, or "v<N>".
func ValidPromptRef(ref string) bool {
	if ref == "" {
		return true
	}
	if _, ok := PromptRefVersion(ref); ok {
		return true
	}
	return ValidPromptTag(ref)
}

// PromptDecl is one prompt a bundle uses (Manifest.Prompts, or an
// instructions "prompt:<source>:<id>[@ref]"). A file declaration is the
// shipped default (fromPrompt); a store declaration names the store
// explicitly (a store ref in a bundle is the lint error
// prompts/ref-in-bundle). Ref ("" = latest) is meaningful for store; a
// file prompt has one text and ignores it. The configuration may give any
// declaration another value by id (AppSettings.Prompts, ChoosePrompt).
type PromptDecl struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
}

// Key is the declaration's key in SessionParams.Prompts: "<source>:<id>", so
// one id may be used from two sources without ambiguity.
func (d PromptDecl) Key() string { return PromptKey(d.Source, d.ID) }

// PinnedPrompt is one prompt as a session pinned it at creation, under its
// declaration's key: the text itself, so a session never reads a prompt
// again; From, the pointer as written that chose it ("file:prompts/style.md"
// for the shipped file, "store:style@stable", or PromptFromText for an
// inline text); and Version, the store version it resolved to (0 for a
// file or a text).
type PinnedPrompt struct {
	Text    string `json:"text"`
	From    string `json:"from"`
	Version int    `json:"version,omitempty"`
}

// PromptResolutions is prompt pointers resolved ahead of a session's
// creation, each by the pointer as written ("store:style@stable",
// "file:prompts/style.md"), to the pin it resolved to ({text, from,
// version}, From the pointer): an evals run's resolution at its start
// (docs/2026-10-23-design-overlay.md §3.3), or a fork's origin's pins. A session
// whose document names one of these pointers pins the resolution and
// never reads the store for it; any other pointer resolves at creation.
type PromptResolutions map[string]PinnedPrompt

// ResolutionsOf is the pins that resolved a pointer ("" From and inline texts
// left out), keyed by their From.
func ResolutionsOf(pins map[string]PinnedPrompt) PromptResolutions {
	var out PromptResolutions
	for _, k := range sortedKeys(pins) {
		pin := pins[k]
		if pin.From == "" || pin.From == PromptFromText {
			continue
		}
		if out == nil {
			out = PromptResolutions{}
		}
		if _, taken := out[pin.From]; !taken {
			out[pin.From] = pin
		}
	}
	return out
}

// Over is r with the resolutions of s put over it (s wins for a pointer
// both hold).
func (r PromptResolutions) Over(s PromptResolutions) PromptResolutions {
	if len(s) == 0 {
		return r
	}
	out := make(PromptResolutions, len(r)+len(s))
	for k, v := range r {
		out[k] = v
	}
	for k, v := range s {
		out[k] = v
	}
	return out
}

// PromptKey is "<source>:<id>".
func PromptKey(source, id string) string { return source + ":" + id }

// ValidPromptSource reports whether s is file or store.
func ValidPromptSource(s string) bool {
	return s == PromptFromFile || s == PromptFromStore
}

// ParsePromptReference parses the target of a "prompt:" instructions
// reference, "<source>:<id>[@ref]" ("store:dm_intro@stable",
// "file:dm_intro"). It reports false when the source, id or ref is
// malformed; such a target (the legacy "prompt:care/x") is not a prompt
// reference and passes through. A file reference's ref is dropped.
func ParsePromptReference(target string) (PromptDecl, bool) {
	source, rest, ok := strings.Cut(target, ":")
	if !ok || !ValidPromptSource(source) {
		return PromptDecl{}, false
	}
	id, ref, _ := strings.Cut(rest, "@")
	if !ValidPromptID(id) || !ValidPromptRef(ref) {
		return PromptDecl{}, false
	}
	if source == PromptFromFile {
		ref = ""
	}
	return PromptDecl{ID: id, Source: source, Ref: ref}, true
}

// PromptDecls is every prompt a session of the bundle pins, once per
// source and id, sorted by Key: the manifest's declarations, every
// instructions reference that parses (ParsePromptReference) and every
// skill's prompt (SkillDecl.Prompt). A file
// declaration's ref is dropped. ParseManifest has already refused two
// different refs for one key.
func (m Manifest) PromptDecls() []PromptDecl {
	byKey := map[string]PromptDecl{}
	for _, d := range m.Prompts {
		if d.Source == PromptFromFile {
			d.Ref = ""
		}
		byKey[d.Key()] = d
	}
	add := func(d PromptDecl) {
		if prev, declared := byKey[d.Key()]; !declared || (prev.Ref == "" && d.Ref != "") {
			byKey[d.Key()] = d
		}
	}
	for _, def := range m.Agents {
		kind, target := InstructionRef(def.Instructions)
		if kind != InstructionPrompt {
			continue
		}
		d, ok := ParsePromptReference(target)
		if !ok {
			continue
		}
		add(d)
	}
	// a skill's prompt is a declared prompt (model.md §6 "Skills")
	for _, d := range m.skillPromptDecls() {
		add(d)
	}
	out := make([]PromptDecl, 0, len(byKey))
	for _, d := range byKey {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// promptDeclDetails validates a manifest's prompt declarations, files and
// instruction references: a known source, valid ids and refs, one
// declaration per source and id, one ref per source and id across
// declarations and instructions, files within MaxPromptBytes. A file
// declaration whose text the bundle does not ship fails session creation
// (not_found.prompt), not the parse.
func promptDeclDetails(m Manifest) []Detail {
	var details []Detail
	refs := map[string]string{}
	for i, d := range m.Prompts {
		f := fmt.Sprintf("prompts[%d]", i)
		switch {
		case d.Source == "":
			details = append(details, FieldDetail(f+".source", "required", "a prompt names its source: file or store"))
			continue
		case !ValidPromptSource(d.Source):
			details = append(details, FieldDetail(f+".source", "enum", fmt.Sprintf("prompt source %q: one of file, store", d.Source)))
			continue
		case !ValidPromptID(d.ID):
			details = append(details, FieldDetail(f+".id", "format", fmt.Sprintf("prompt id %q: a lower-case letter then up to 63 of a-z, 0-9, '_' or '-'", d.ID)))
			continue
		case !ValidPromptRef(d.Ref):
			details = append(details, FieldDetail(f+".ref", "format", fmt.Sprintf("prompt ref %q: latest, a tag, or v<N>", d.Ref)))
			continue
		}
		if _, dup := refs[d.Key()]; dup {
			details = append(details, FieldDetail(f+".id", "duplicate", fmt.Sprintf("prompt %s is declared twice", d.Key())))
			continue
		}
		refs[d.Key()] = declRef(d)
	}
	names := make([]string, 0, len(m.Agents))
	for n := range m.Agents {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		kind, target := InstructionRef(m.Agents[n].Instructions)
		if kind != InstructionPrompt {
			continue
		}
		d, ok := ParsePromptReference(target)
		if !ok {
			continue // not a prompt reference: passes through (model.md §6)
		}
		prev, set := refs[d.Key()]
		switch {
		case set && d.Ref != "" && prev != declRef(d):
			details = append(details, FieldDetail("agents."+n+".instructions", "prompt_ref_conflict",
				fmt.Sprintf("prompt %s is pinned once per session; it is referenced at %q and %q", d.Key(), prev, declRef(d))))
		case !set || d.Ref != "":
			refs[d.Key()] = declRef(d)
		}
	}
	files := make([]string, 0, len(m.PromptFiles))
	for id := range m.PromptFiles {
		files = append(files, id)
	}
	sort.Strings(files)
	for _, id := range files {
		if !ValidPromptID(id) {
			details = append(details, FieldDetail("prompt_files."+id, "format", fmt.Sprintf("prompt id %q: a lower-case letter then up to 63 of a-z, 0-9, '_' or '-'", id)))
		}
		if len(m.PromptFiles[id]) > MaxPromptBytes {
			details = append(details, FieldDetail("prompt_files."+id, "range.size", fmt.Sprintf("at most %d bytes", MaxPromptBytes)))
		}
	}
	return details
}

// declRef is a declaration's ref spelled one way: latest for an empty one,
// nothing for a file.
func declRef(d PromptDecl) string {
	switch {
	case d.Source == PromptFromFile:
		return ""
	case d.Ref == "":
		return PromptTagLatest
	}
	return d.Ref
}

// PromptValue is one prompt.{id} value of the configuration: a pointer
// (Pointer: "store:<id>[@ref]", "file:prompts/<id>.md"; a JSON string) or
// an inline text (Text; the JSON object {"text": ...}). Exactly one is
// set in a value that checks (promptSettingsDetails).
type PromptValue struct {
	Pointer string
	Text    string
}

// PromptPointer is the value pointing at p.
func PromptPointer(p string) PromptValue { return PromptValue{Pointer: p} }

// InlinePrompt is the value giving text inline.
func InlinePrompt(text string) PromptValue { return PromptValue{Text: text} }

// Inline says the value is a text, not a pointer.
func (v PromptValue) Inline() bool { return v.Pointer == "" }

// From is the value as a pin records it: the pointer, or PromptFromText.
func (v PromptValue) From() string {
	if v.Inline() {
		return PromptFromText
	}
	return v.Pointer
}

func (v PromptValue) MarshalJSON() ([]byte, error) {
	if v.Inline() {
		return json.Marshal(struct {
			Text string `json:"text"`
		}{v.Text})
	}
	return json.Marshal(v.Pointer)
}

func (v *PromptValue) UnmarshalJSON(b []byte) error {
	var ptr string
	if err := json.Unmarshal(b, &ptr); err == nil {
		*v = PromptValue{Pointer: ptr}
		if ptr == "" {
			return fmt.Errorf(`a prompt value is a pointer ("store:<id>@<ref>", "file:prompts/<id>.md") or {"text": "..."}, not ""`)
		}
		return nil
	}
	var inline struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(b, &inline); err != nil || inline.Text == nil {
		return fmt.Errorf(`a prompt value is a pointer ("store:<id>@<ref>", "file:prompts/<id>.md") or {"text": "..."}`)
	}
	*v = PromptValue{Text: *inline.Text}
	return nil
}

// Raw is the value as JSON, what an overlay's prompt.<id> key holds.
func (v PromptValue) Raw() json.RawMessage {
	raw, _ := v.MarshalJSON() // a string or {"text": string}: cannot fail
	return raw
}

// promptFilePrefix and promptFileSuffix frame a file pointer's id:
// "file:prompts/<id>.md", the bundle's own prompt file.
const (
	promptFilePrefix = "file:prompts/"
	promptFileSuffix = ".md"
)

// ParsePromptPointer parses a prompt pointer as the configuration writes
// it: "store:<id>[@ref]" (the store, by version, tag or latest) or
// "file:prompts/<id>.md" (the bundle's own file). ok is false for anything
// else, a bare ref included.
func ParsePromptPointer(v string) (PromptDecl, bool) {
	if rest, ok := strings.CutPrefix(v, promptFilePrefix); ok {
		id, ok := strings.CutSuffix(rest, promptFileSuffix)
		if !ok || !ValidPromptID(id) {
			return PromptDecl{}, false
		}
		return PromptDecl{ID: id, Source: PromptFromFile}, true
	}
	d, ok := ParsePromptReference(v)
	if !ok || d.Source != PromptFromStore {
		return PromptDecl{}, false
	}
	return d, true
}

// PromptPointerOf is a declaration as a pointer: "file:prompts/<id>.md" for
// a file, "store:<id>[@ref]" for the store.
func PromptPointerOf(d PromptDecl) string {
	if d.Source == PromptFromFile {
		return promptFilePrefix + d.ID + promptFileSuffix
	}
	if d.Ref == "" {
		return PromptKey(d.Source, d.ID)
	}
	return PromptKey(d.Source, d.ID) + "@" + d.Ref
}

// PromptChoice is what a session pins for one declaration under the
// configuration's prompt values: the declaration to resolve (Target), or
// an inline text (Inline, Text); From is the pointer as written (the
// configuration's value, else the declaration's own, PromptPointerOf; or
// PromptFromText); Configured says the configuration chose it.
type PromptChoice struct {
	Target     PromptDecl
	Text       string
	Inline     bool
	From       string
	Configured bool
}

// ChoosePrompt is what a session pins for declaration d under the
// configuration's prompt values (AppSettings.Prompts, by declared id): a
// value replaces the declaration whatever its source; a value that does
// not parse leaves the declaration (promptSettingsDetails refuses it).
func ChoosePrompt(d PromptDecl, prompts map[string]PromptValue) PromptChoice {
	own := PromptChoice{Target: d, From: PromptPointerOf(d)}
	v, ok := prompts[d.ID]
	if !ok {
		return own
	}
	if v.Inline() {
		return PromptChoice{Target: d, Text: v.Text, Inline: true, From: PromptFromText, Configured: true}
	}
	target, ok := ParsePromptPointer(v.Pointer)
	if !ok {
		return own
	}
	return PromptChoice{Target: target, From: v.Pointer, Configured: true}
}

// promptSettingsDetails validates the configuration's prompt values:
// valid ids, pointers that parse (ParsePromptPointer), inline texts that
// are not blank and within MaxPromptBytes. Whether the source has the
// prompt is not known without it; one it lacks blocks a revision publish.
func promptSettingsDetails(prompts map[string]PromptValue) []Detail {
	var details []Detail
	for _, id := range sortedKeys(prompts) {
		field, v := "prompt."+id, prompts[id]
		switch {
		case !ValidPromptID(id):
			details = append(details, FieldDetail(field, "format", fmt.Sprintf("prompt id %q: a lower-case letter then up to 63 of a-z, 0-9, '_' or '-'", id)))
		case v.Inline() && strings.TrimSpace(v.Text) == "":
			details = append(details, FieldDetail(field, "required", "an inline prompt has a text"))
		case v.Inline() && len(v.Text) > MaxPromptBytes:
			details = append(details, FieldDetail(field, "too_large", fmt.Sprintf("a prompt is at most %d bytes", MaxPromptBytes)))
		case !v.Inline():
			if _, ok := ParsePromptPointer(v.Pointer); !ok {
				details = append(details, FieldDetail(field, "format", fmt.Sprintf("prompt pointer %q: \"store:%s@stable\", \"file:prompts/%s.md\" or {\"text\": ...}", v.Pointer, id, id)))
			}
		}
	}
	return details
}

// PromptText is the pinned text of a prompt reference "<source>:<id>[@ref]"
// (the ref is not consulted: a session pins one version per source and
// id): the pin under that key; not_found.prompt when the session pinned
// none.
func (p SessionParams) PromptText(target string) (string, error) {
	d, ok := ParsePromptReference(target)
	if !ok {
		return "", New(CodePromptNotFound, fmt.Sprintf("%q is not a prompt reference (<source>:<id>[@ref])", target))
	}
	if pin, ok := p.PinnedFor(d); ok {
		return pin.Text, nil
	}
	return "", New(CodePromptNotFound, fmt.Sprintf("prompt %s was not pinned by this session", d.Key()))
}

// PinnedFor is the pin a declaration reads: the pin under its key, whatever
// the configuration chose for it.
func (p SessionParams) PinnedFor(d PromptDecl) (PinnedPrompt, bool) {
	pin, ok := p.Prompts[d.Key()]
	return pin, ok
}

// PromptByID is the pin of a declared id whatever its source (loadPrompt
// without a source): the only pin of that id, or the one every pin of it
// holds (a configuration value pins one text under each declaration of
// the id); ambiguous is true when the id is pinned from two sources with
// different pins.
func (p SessionParams) PromptByID(id string) (pin PinnedPrompt, found, ambiguous bool) {
	var hits []PinnedPrompt
	for _, k := range sortedKeys(p.Prompts) {
		if _, declared, _ := strings.Cut(k, ":"); declared != id {
			continue
		}
		if pp := p.Prompts[k]; !slices.Contains(hits, pp) {
			hits = append(hits, pp)
		}
	}
	switch len(hits) {
	case 0:
		return PinnedPrompt{}, false, false
	case 1:
		return hits[0], true, false
	}
	return PinnedPrompt{}, false, true
}

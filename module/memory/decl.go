package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Decl is the module's declaration, `uses: { memory: {...} }`:
//
//	groups   named sets of definitions a note may be shared among
//	         ({ narrator: ['table', 'whisper'] })
//	notes    the declared keys, each at its scope: a declared note is
//	         pushed, its full text in every tail that may see it
//	scopes   the scopes beyond working memory (session/actor) an actor may
//	         remember an undeclared key at ("session/definition",
//	         "app/all"); an undeclared key is indexed, never pushed
//
// Every field is optional; `memory: {}` (or null) gives every actor its
// working memory and nothing else.
type Decl struct {
	Groups map[string][]string `json:"groups,omitempty"`
	Notes  map[string]NoteDecl `json:"notes,omitempty"`
	Scopes []string            `json:"scopes,omitempty"`
}

// NoteDecl declares one key: across (default session), among (default
// all), and a one-line description for an index.
type NoteDecl struct {
	Across      Across `json:"across,omitempty"`
	Among       Among  `json:"among,omitempty"`
	Description string `json:"description,omitempty"`
}

// Scope is the key's scope, defaulted.
func (d NoteDecl) Scope() Scope { return Scope{d.Across, d.Among}.OrDefault() }

// keyRE is a key: no whitespace, control characters or slash, at most 128
// bytes.
var keyRE = regexp.MustCompile(`^[^\s\x00-\x1f\x7f/]{1,128}$`)

// ValidKey reports a well-formed key.
func ValidKey(k string) bool { return keyRE.MatchString(k) }

// definitionRE is a definition's name (domain.ValidAgentName's shape).
var definitionRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// Parse reads a declaration without checking it.
func Parse(raw json.RawMessage) (Decl, error) {
	var d Decl
	if len(raw) == 0 || string(raw) == "null" {
		return d, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Decl{}, domain.Invalid("the memory declaration is { groups?, notes?, scopes? }", domain.FieldDetail("", "format", err.Error()))
	}
	return d, nil
}

// Check validates a declaration and returns it canonical (every note's
// scope filled in, scopes as "<across>/<among>", sorted).
func Check(raw json.RawMessage) (Decl, error) {
	d, err := Parse(raw)
	if err != nil {
		return Decl{}, err
	}
	var details []domain.Detail
	for _, g := range sortedKeys(d.Groups) {
		f := "groups." + g
		if !ValidGroupName(g) {
			details = append(details, domain.FieldDetail(f, "format.group", "a group is lower-case letters, digits and _, starting with a letter, at most 32 bytes, and not actor, definition, subtree or all"))
		}
		if len(d.Groups[g]) == 0 {
			details = append(details, domain.FieldDetail(f, "required", "a group lists at least one definition"))
		}
		for i, m := range d.Groups[g] {
			if !definitionRE.MatchString(m) {
				details = append(details, domain.FieldDetail(fmt.Sprintf("%s[%d]", f, i), "format", fmt.Sprintf("%q is not a definition's name", m)))
			}
		}
	}
	for _, k := range sortedKeys(d.Notes) {
		f := "notes." + k
		if !ValidKey(k) {
			details = append(details, domain.FieldDetail(f, "format", fmt.Sprintf("note key %q: 1 to 128 bytes, no whitespace", k)))
		}
		n := d.Notes[k]
		sc := n.Scope()
		if err := sc.Check(); err != nil {
			details = append(details, domain.FieldDetail(f, "enum", err.Error()))
			continue
		}
		if g := sc.Among.Group(); g != "" {
			if _, ok := d.Groups[g]; !ok {
				details = append(details, domain.FieldDetail(f+".among", "unknown_group", fmt.Sprintf("note %q is shared among %q, which groups does not declare", k, g)))
			}
		}
		if strings.ContainsAny(n.Description, "\n\r") || len(n.Description) > 200 {
			details = append(details, domain.FieldDetail(f+".description", "format", "a description is one line of at most 200 bytes"))
		}
		n.Across, n.Among = sc.Across, sc.Among
		d.Notes[k] = n
	}
	scopes := []string{}
	for i, s := range d.Scopes {
		sc, err := ParseScope(s)
		if err == nil && (sc.Among == "" || sc.Across == "") {
			err = fmt.Errorf("%q: a scope here is <across>/<among>", s)
		}
		if err != nil {
			details = append(details, domain.FieldDetail(fmt.Sprintf("scopes[%d]", i), "enum", err.Error()))
			continue
		}
		if g := sc.Among.Group(); g != "" {
			if _, ok := d.Groups[g]; !ok {
				details = append(details, domain.FieldDetail(fmt.Sprintf("scopes[%d]", i), "unknown_group", fmt.Sprintf("%q names group %q, which groups does not declare", s, g)))
			}
		}
		if sc != WorkingMemory && !slices.Contains(scopes, sc.String()) {
			scopes = append(scopes, sc.String())
		}
	}
	if len(details) > 0 {
		return Decl{}, domain.Invalid("the memory declaration is malformed", details...)
	}
	sort.Strings(scopes)
	d.Scopes = scopes
	if len(d.Scopes) == 0 {
		d.Scopes = nil
	}
	return d, nil
}

// decode is a pinned declaration (already checked).
func decode(raw json.RawMessage) Decl {
	d, _ := Parse(raw)
	for k, n := range d.Notes {
		sc := n.Scope()
		n.Across, n.Among = sc.Across, sc.Among
		d.Notes[k] = n
	}
	return d
}

// InGroup reports whether definition def is in group g.
func (d Decl) InGroup(g, def string) bool {
	return g != "" && def != "" && slices.Contains(d.Groups[g], def)
}

// Declared is the declaration of key, and whether there is one.
func (d Decl) Declared(key string) (NoteDecl, bool) {
	n, ok := d.Notes[key]
	return n, ok
}

// Pushed reports whether n is a declared note: its key is declared at its
// scope.
func (d Decl) Pushed(n Note) bool {
	decl, ok := d.Notes[n.Key]
	return ok && decl.Scope() == n.Scope()
}

// Allows reports whether an actor may remember an undeclared key at s:
// working memory, or a scope the declaration lists.
func (d Decl) Allows(s Scope) bool {
	return s == WorkingMemory || slices.Contains(d.Scopes, s.String())
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

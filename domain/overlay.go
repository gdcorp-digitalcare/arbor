package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// An overlay (docs/2026-10-23-design-overlay.md §3.2, model.md §2.12 "An overlay") is
// a sparse patch of the configuration, keyed by flat key (Flatten): the
// keys a variant or a probe changes, each with its value, RFC 7386's
// semantics when it is merged into a document (Over: null removes). A
// variant is a base revision plus an overlay, so a hundred variants write
// nothing to the catalog. An overlay patches what an agent does, never who
// may enter or what it costs: its keys are under actor., prompt., tool.
// and var. only (Check). The manifest's bytes stay the build's: a replay's
// overlay goes over its revision's document (Effective), and the session
// pins what that one document resolves to (§3.7), where the engine reads
// prompts, models, tool definitions, vars, caps, lifetimes and guardrails.
type Overlay map[string]json.RawMessage

// CodeInvalidOverlay refuses an overlay that names what the definition
// does not declare, gives what it may not, or patches a key outside its
// prefixes: one detail per key, the detail's field the key.
const CodeInvalidOverlay = "req.invalid.overlay"

// OverlayPrefixes is the containers an overlay may patch.
func OverlayPrefixes() []string { return []string{"actor", "prompt", "tool", "var"} }

// Empty says the overlay changes nothing.
func (o Overlay) Empty() bool { return len(o) == 0 }

// Under is the overlay's keys in the container named (a key's first
// segment: "prompt", "tool", ...), sorted.
func (o Overlay) Under(container string) []string {
	var out []string
	for _, k := range sortedKeys(o) {
		if path, err := SplitKey(k); err == nil && path[0] == container {
			out = append(out, k)
		}
	}
	return out
}

// PromptTexts is the overlay's inline prompt texts by declared id
// (prompt.<id>: {"text": ...}); a prompt key that gives no inline text is
// left out.
func (o Overlay) PromptTexts() map[string]string {
	out := map[string]string{}
	for _, k := range o.Under(KeyPrefixPrompt) {
		path, _ := SplitKey(k)
		var v PromptValue
		if len(path) == 2 && json.Unmarshal(o[k], &v) == nil && v.Inline() {
			out[path[1]] = v.Text
		}
	}
	return out
}

// ShapeDetails is what Check refuses without a definition, one detail per
// key (its field the key): a malformed key (format), a key outside
// OverlayPrefixes (prefix), a null (required), a prompt key that is not
// prompt.<id> with an inline text within MaxPromptBytes or a pointer that
// parses (format, required, too_large).
func (o Overlay) ShapeDetails() []Detail {
	var details []Detail
	for _, key := range sortedKeys(o) {
		raw := bytes.TrimSpace(o[key])
		path, err := SplitKey(key)
		switch {
		case err != nil:
			details = append(details, FieldDetail(key, "format", err.Error()))
			continue
		case !containsString(OverlayPrefixes(), path[0]):
			details = append(details, FieldDetail(key, "prefix", "an overlay patches actor., prompt., tool. and var. keys only: a replay changes what an agent does, never who may enter or what it costs"))
			continue
		case len(raw) == 0 || string(raw) == "null":
			details = append(details, FieldDetail(key, "required", "an overlaid key has a value"))
			continue
		case path[0] != KeyPrefixPrompt:
			continue
		}
		details = append(details, promptOverlayDetails(key, path, raw)...)
	}
	return details
}

// promptOverlayDetails checks one prompt.<id> key of an overlay as a shape.
func promptOverlayDetails(key string, path []string, raw json.RawMessage) []Detail {
	if len(path) != 2 {
		return []Detail{FieldDetail(key, "format", "a prompt's key is prompt.<id>")}
	}
	var v PromptValue
	switch err := json.Unmarshal(raw, &v); {
	case err != nil:
		return []Detail{FieldDetail(key, "format.json", err.Error())}
	case !v.Inline():
		if _, ok := ParsePromptPointer(v.Pointer); !ok {
			return []Detail{FieldDetail(key, "format", fmt.Sprintf("prompt pointer %q: \"store:%s@stable\", \"file:prompts/%s.md\" or {\"text\": ...}", v.Pointer, path[1], path[1]))}
		}
		return nil
	case strings.TrimSpace(v.Text) == "":
		return []Detail{FieldDetail(key, "required", "an overlaid prompt has a text")}
	case len(v.Text) > MaxPromptBytes:
		return []Detail{FieldDetail(key, "too_large", fmt.Sprintf("a prompt is at most %d bytes", MaxPromptBytes))}
	}
	return nil
}

// Over is doc (a configuration document, a JSON object) with the overlay
// merged over it (RFC 7386, at the overlay's keys: an object merges member
// by member, null removes, anything else replaces).
func (o Overlay) Over(doc json.RawMessage) (json.RawMessage, error) {
	patch, err := Unflatten(o)
	if err != nil {
		return nil, Invalid("the overlay's keys do not make a document", FieldDetail("overlay", "format", err.Error()))
	}
	var target, p any
	if t := bytes.TrimSpace(doc); len(t) > 0 {
		if err := json.Unmarshal(t, &target); err != nil {
			return nil, Invalid("a configuration document is a JSON object", FieldDetail("settings", "format.json", err.Error()))
		}
	}
	if err := json.Unmarshal(patch, &p); err != nil {
		return nil, Internal("decode the overlay's document", err)
	}
	out, err := json.Marshal(mergePatch(target, p))
	if err != nil {
		return nil, Internal("encode the configuration document", err)
	}
	return out, nil
}

// Effective is s, the configuration a revision carries, with the overlay
// put over its document (Over): the one document a session's definition
// is resolved and pinned from (docs/2026-10-23-design-overlay.md §3.7), whether a key
// came from the revision or from a replay's overlay. The record's fields
// (the name, the version) are s's. An empty overlay is s.
func (o Overlay) Effective(s AppSettings) (AppSettings, error) {
	if o.Empty() {
		return s, nil
	}
	doc, err := json.Marshal(s)
	if err != nil {
		return AppSettings{}, Internal("encode the configuration", err)
	}
	merged, err := o.Over(doc)
	if err != nil {
		return AppSettings{}, err
	}
	var out AppSettings
	if err := json.Unmarshal(merged, &out); err != nil {
		return AppSettings{}, New(CodeInvalidOverlay, "the overlay does not make a configuration").
			WithDetails(FieldDetail("overlay", "format", err.Error())).WithRetryable(false)
	}
	return out, nil
}

// ToolTuning is what the configuration (tool.{name}) or an overlay gives
// one of the bundle's own tools, and what a session pins of it
// (SessionParams.ToolDefs): the name the model is shown and calls, its
// description, and its parameters' descriptions by parameter name. Each
// is kept as the bundle declares it when absent. Never the handler: the
// code is the build's.
type ToolTuning struct {
	Name        string                 `json:"name,omitempty" arbor:""`
	Description string                 `json:"description,omitempty" arbor:""`
	Params      map[string]ParamTuning `json:"params,omitempty" arbor:""`
}

// ParamTuning is one parameter's text as tool.{name}.params.{p} gives it.
type ParamTuning struct {
	Description string `json:"description,omitempty" arbor:""`
}

// Over is the tool's description and parameters' JSON Schema with the
// tuning put over them: its description, and each tuned parameter's
// description in the schema's properties (a parameter the schema lacks is
// left alone).
func (t ToolTuning) Over(description string, params json.RawMessage) (string, json.RawMessage) {
	if t.Description != "" {
		description = t.Description
	}
	if len(t.Params) == 0 || len(params) == 0 {
		return description, params
	}
	var schema map[string]any
	if err := json.Unmarshal(params, &schema); err != nil {
		return description, params
	}
	props, _ := schema["properties"].(map[string]any)
	for _, name := range sortedKeys(t.Params) {
		prop, ok := props[name].(map[string]any)
		if !ok || t.Params[name].Description == "" {
			continue
		}
		prop["description"] = t.Params[name].Description
	}
	out, err := json.Marshal(schema)
	if err != nil {
		return description, params
	}
	return description, out
}

// merge is u put over t, field by field.
func (t ToolTuning) merge(u ToolTuning) ToolTuning {
	if u.Name != "" {
		t.Name = u.Name
	}
	if u.Description != "" {
		t.Description = u.Description
	}
	for p, pt := range u.Params {
		if t.Params == nil {
			t.Params = map[string]ParamTuning{}
		}
		t.Params[p] = pt
	}
	return t
}

// Check validates the overlay against the definition m: every key is
// under one of OverlayPrefixes (else prefix); prompt.{id} names a declared
// prompt (unknown_prompt) and gives its text inline ({"text": ...}, within
// MaxPromptBytes) or a pointer that parses (format; whether it resolves is
// the session's creation's, not_found.prompt); actor.{name}.* names an
// actor (unknown_agent), its model and tools keys an agent (not_an_agent
// for a plain actor), the model saying only what a bundle's defaults may,
// and the actor's keys together make an ActorTuning (format, and the
// configuration's own checks of its guardrails, caps and tool names); a
// key is an actor's when the walk w says its scopes allow the actor level
// (a kernel member's, or a component's, actor.{name}.{section}.*, checked
// by its section's struct; nil: the kernel's alone);
// tool.{name}.name, .description and .params.{p}.description name one of
// the bundle's own tools (Manifest.BundleTools: unknown_tool; a platform
// tool, reserved) and one of its parameters (unknown_param), and no two
// of the bundle's tools are shown to the model by one name (duplicate_name,
// counting the names the overlay leaves as declared); var.{name} names a
// declared var (unknown_var) and fits its spec. A name the release does
// not declare is refused here, where the configuration only warns
// (unused): an overlay names the release of its base, which nothing can
// precede. Every value is set (a null is refused, required). nil when the
// overlay is empty or valid; CodeInvalidOverlay otherwise.
func (o Overlay) Check(m Manifest, w *SettingsWalk) error {
	var details []Detail
	declared := map[string]bool{}
	for _, d := range m.PromptDecls() {
		declared[d.ID] = true
	}
	bundleTools := m.BundleTools()
	tuned := map[string]ToolTuning{}
	actorKeys := map[string]map[string]json.RawMessage{}
	for _, key := range sortedKeys(o) {
		raw := bytes.TrimSpace(o[key])
		path, err := SplitKey(key)
		if err != nil {
			details = append(details, FieldDetail(key, "format", err.Error()))
			continue
		}
		if len(raw) == 0 || string(raw) == "null" {
			details = append(details, FieldDetail(key, "required", "an overlaid key has a value"))
			continue
		}
		switch path[0] {
		case "prompt":
			if ds := promptOverlayDetails(key, path, raw); len(ds) > 0 {
				details = append(details, ds...)
				continue
			}
			if !declared[path[1]] {
				details = append(details, FieldDetail(key, "unknown_prompt", fmt.Sprintf("the definition declares no prompt %q", path[1])))
			}
		case "actor":
			if len(path) < 3 {
				details = append(details, FieldDetail(key, "format", "an actor's key is actor.<name>.<field>"))
				continue
			}
			name := path[1]
			def, ok := m.Agents[name]
			switch {
			case !ok:
				details = append(details, FieldDetail(key, "unknown_agent", fmt.Sprintf("the definition has no actor %q", name)))
			case (path[2] == "model" || path[2] == "tools") && def.IsActor():
				details = append(details, FieldDetail(key, "not_an_agent", fmt.Sprintf("%q is an actor that is not an agent: it calls no model and loads no tool", name)))
			case actorOverlayKey(w, key):
				if actorKeys[name] == nil {
					actorKeys[name] = map[string]json.RawMessage{}
				}
				actorKeys[name][JoinKey(path[2:]...)] = json.RawMessage(raw)
			default:
				details = append(details, FieldDetail(key, "format", fmt.Sprintf("an actor has no key %s", JoinKey(path[2:]...))))
			}
		case "tool":
			details = append(details, toolKeyDetails(key, path, raw, bundleTools, tuned)...)
		case "var":
			if len(path) != 2 {
				details = append(details, FieldDetail(key, "format", "a var's key is var.<name>"))
				continue
			}
			spec, ok := m.Vars[path[1]]
			var v string
			switch err := json.Unmarshal(raw, &v); {
			case !ok:
				details = append(details, FieldDetail(key, "unknown_var", fmt.Sprintf("the definition declares no var %q", path[1])))
			case err != nil:
				details = append(details, FieldDetail(key, "format", "a var's value is a string"))
			default:
				if ok, code, msg := spec.Check(v); !ok {
					details = append(details, FieldDetail(key, code, msg))
				}
			}
		default:
			details = append(details, FieldDetail(key, "prefix", "an overlay patches actor., prompt., tool. and var. keys only: a replay changes what an agent does, never who may enter or what it costs"))
		}
	}
	for _, name := range sortedKeys(actorKeys) {
		details = append(details, actorOverlayDetails(w, name, actorKeys[name])...)
	}
	details = append(details, DuplicateToolNames(bundleTools, tuned)...)
	if len(details) == 0 {
		return nil
	}
	return New(CodeInvalidOverlay, "the overlay does not fit the definition").WithDetails(details...).WithRetryable(false)
}

// actorOverlayKey says key (actor.<name>.<field>...) is a member of the actor
// section an overlay may patch: one KeyPolicy knows whose scopes allow the
// actor level (the tags, not a list kept here).
func actorOverlayKey(w *SettingsWalk, key string) bool {
	pol, ok := w.KeyPolicy(key)
	return ok && pol.Scopes.Allows(LevelActor)
}

// actorOverlayDetails checks one actor's overlaid keys together: they make
// an ActorTuning (format), its model says only what a bundle's defaults
// may and validates, its guardrails, caps and tool names are as the
// configuration's must be.
func actorOverlayDetails(w *SettingsWalk, name string, keys map[string]json.RawMessage) []Detail {
	field := "actor." + name
	doc, err := Unflatten(keys)
	if err != nil {
		return []Detail{FieldDetail(field, "format", err.Error())}
	}
	var wrapped struct {
		Model json.RawMessage `json:"model"`
	}
	if err := json.Unmarshal(doc, &wrapped); err != nil {
		return []Detail{FieldDetail(field, "format", err.Error())}
	}
	var details []Detail
	if len(wrapped.Model) > 0 {
		var cfg ModelConfig
		dec := json.NewDecoder(bytes.NewReader(wrapped.Model))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return []Detail{FieldDetail(field+".model", "format", "not a model config: "+err.Error())}
		}
		if err := cfg.Validate(field + ".model"); err != nil {
			details = append(details, As(err).Details...)
		}
		details = append(details, cfg.settingsOnlyDetails(field+".model")...)
	}
	var tuning ActorTuning
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tuning); err != nil {
		return append(details, FieldDetail(field, "format", "not an actor's keys: "+err.Error()))
	}
	tuning.Model = nil // checked above, as a bundle's defaults
	one := AppSettings{Actors: map[string]ActorTuning{name: tuning}}
	for _, d := range append(settingsShapeDetails(one, nil), w.SectionDetails(one)...) {
		if strings.HasPrefix(d.Field, field+".") {
			details = append(details, d)
		}
	}
	return details
}

// DuplicateToolNames is a detail per bundle tool (Manifest.BundleTools)
// renamed by tuned (tuned[name].Name; a tool left out is shown by its
// declared name) to a name another of the bundle's tools is shown by too
// (duplicate_name, on tool.<name>.name): a model's call to that name could
// not be routed back to one handler.
func DuplicateToolNames(bundle map[string][]string, tuned map[string]ToolTuning) []Detail {
	shown := map[string][]string{}
	for _, name := range sortedKeys(bundle) {
		as := name
		if t, ok := tuned[name]; ok && t.Name != "" {
			as = t.Name
		}
		shown[as] = append(shown[as], name)
	}
	var details []Detail
	for _, as := range sortedKeys(shown) {
		names := shown[as]
		if len(names) < 2 {
			continue
		}
		for _, name := range names {
			if t, ok := tuned[name]; ok && t.Name != "" {
				details = append(details, FieldDetail("tool."+name+".name", "duplicate_name",
					fmt.Sprintf("the model would be shown the tools %s by one name, %q: a tool's model-facing name is its own", strings.Join(names, " and "), as)))
			}
		}
	}
	return details
}

// toolKeyDetails checks one tool.{name}.… key and, when it fits, puts its
// value into tuned.
func toolKeyDetails(key string, path []string, raw json.RawMessage, bundle map[string][]string, tuned map[string]ToolTuning) []Detail {
	if len(path) < 3 {
		return []Detail{FieldDetail(key, "format", "a tool's key is tool.<name>.name, .description or .params.<p>.description")}
	}
	name := path[1]
	if ReservedToolName(name) {
		return []Detail{FieldDetail(key, "reserved", fmt.Sprintf("%s is a platform tool: a tool key names the bundle's own tools", name))}
	}
	params, ok := bundle[name]
	if !ok {
		return []Detail{FieldDetail(key, "unknown_tool", fmt.Sprintf("the bundle declares no tool %q", name))}
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return []Detail{FieldDetail(key, "format", "a tool's text is a string")}
	}
	t := tuned[name]
	switch {
	case len(path) == 3 && path[2] == "name":
		switch {
		case !toolNameRE.MatchString(text):
			return []Detail{FieldDetail(key, "format.tool_name", fmt.Sprintf("%q is not a tool name (1-64 of letters, digits, '_', '-')", text))}
		case ReservedToolName(text):
			return []Detail{FieldDetail(key, "reserved", fmt.Sprintf("%s is a platform tool's name", text))}
		}
		t.Name = text
	case len(path) == 3 && path[2] == "description":
		if strings.TrimSpace(text) == "" {
			return []Detail{FieldDetail(key, "required", "a tool's description is not blank")}
		}
		t.Description = text
	case len(path) == 5 && path[2] == "params" && path[4] == "description":
		if !containsString(params, path[3]) {
			return []Detail{FieldDetail(key, "unknown_param", fmt.Sprintf("tool %s has no parameter %q", name, path[3]))}
		}
		if t.Params == nil {
			t.Params = map[string]ParamTuning{}
		}
		t.Params[path[3]] = ParamTuning{Description: text}
	default:
		return []Detail{FieldDetail(key, "format", "a tool's key is tool.<name>.name, .description or .params.<p>.description")}
	}
	tuned[name] = t
	return nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// jsonObject says raw is a JSON object.
func jsonObject(raw json.RawMessage) bool {
	var v map[string]json.RawMessage
	return json.Unmarshal(raw, &v) == nil && v != nil
}

// Until is how far past its point a replay may go (docs/2026-10-21-design-eval.md
// §5.4, model.md §2.12 "An until"): the kernel's primitive is a count of
// committed steps, enforced as a cap. Steps 0 is none.
type Until struct {
	Steps int64 `json:"steps"`
}

// Set says the until bounds the session.
func (u Until) Set() bool { return u.Steps > 0 }

// Details checks the shape: Steps is not negative.
func (u Until) Details() []Detail {
	if u.Steps < 0 {
		return []Detail{FieldDetail("until.steps", "range", "a number of steps past the point, 1 or more (0: none)")}
	}
	return nil
}

// Cap is the until as a session cap: one stop on CounterSteps at from (the
// session's steps at its point) plus Steps, and no tell line, so the actor
// whose step reaches it is parked after that step (cap_reached) and no
// one is woken for another model call. StepsOf, which reads the steps
// cap by its tell line, never takes it for the steps cap.
func (u Until) Cap(from int64) Cap {
	return Cap{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{{At: from + u.Steps, Action: CapStop}}}
}

// With is o with p's keys put over it, key by key: p wins for a key both
// hold, and a key of p stands whole at its path, so o's keys at or under
// it are dropped (a later overlay's actor.x.model object is the model, not
// a base for o's actor.x.model.temperature to win under; Unflatten would
// otherwise merge o's deeper key over it).
func (o Overlay) With(p Overlay) Overlay {
	if p.Empty() {
		return o
	}
	if o.Empty() {
		return p
	}
	out := make(Overlay, len(o)+len(p))
	for k, v := range o {
		if !p.covers(k) {
			out[k] = v
		}
	}
	for k, v := range p {
		out[k] = v
	}
	return out
}

// covers says o holds key k or a key k is under (by segments, so
// actor.one.model covers actor.one.model.temperature and not
// actor.one.models).
func (o Overlay) covers(k string) bool {
	if _, ok := o[k]; ok {
		return true
	}
	path, err := SplitKey(k)
	if err != nil {
		return false
	}
	for i := len(path) - 1; i > 0; i-- {
		if _, ok := o[JoinKey(path[:i]...)]; ok {
			return true
		}
	}
	return false
}

package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
)

// A component's section of the configuration (docs/configuration-model.md §6):
// a resource module declares its configuration as a tagged struct under a
// name of its own (coding), through its Settings face
// (module.Module.Settings). The kernel never names the struct: an app's
// configuration holds the section as JSON (AppSettings.Sections), the walk
// composes its tags beside the kernel's (ComposeSettings), so KeyPolicy,
// the documents' checks, the schema and the reference answer for its keys
// as for the kernel's, and the module decodes its own section, resolved for
// an actor and a session (SettingsWalk.ResolveSection, module.SettingsOf).

// SettingsDoc is one key's words in the schema: what the settings form and
// the reference show of it.
type SettingsDoc struct {
	Description string   `json:"description,omitempty"`
	Example     string   `json:"example,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Default     string   `json:"default,omitempty"`
}

// SettingsSection is a component's section of the configuration. Section is
// its name, the first segment of its keys and its member in the document's
// JSON form (coding: coding.repo.<alias>.url); Tag is the section's own
// facts, written as a field's arbor tag would be (scope=env,live), which its
// fields inherit unless they say otherwise; Zero is a pointer to the
// section's struct, every field tagged (the walk refuses an untagged one);
// Docs is each key's words by schema path, the section's name first
// (coding.repo.*.url), one for every path the walk finds (the catalog
// refuses a section that leaves one out). A decoded section that is a
// SettingsChecker is checked beyond its shape.
type SettingsSection struct {
	Section string
	Tag     string
	Zero    any
	Docs    map[string]SettingsDoc
}

// SettingsChecker is a section's struct that checks its own values beyond
// what decoding does (an alias's name, a URL, an enum): the details' fields
// are paths below the section (repo.app.url), which the walk roots under the
// section's key or the actor's override of it.
type SettingsChecker interface {
	SettingsDetails() []Detail
}

// SettingsWalk is the configuration's fields as the walk of the arbor tags
// found them: the kernel's own (KernelSettings, AppSettings) and the
// components' sections composed beside them (ComposeSettings). A nil walk is
// the kernel's.
type SettingsWalk struct {
	fields    []SettingsField
	sections  []SettingsSection
	envRefs   EnvRefPolicy    // the process variables a "${NAME}" in a value may name (WithEnvRefs)
	credRules CredentialRules // the node's credential sources (WithCredentialRules), nil: none
}

// WithCredentialRules is the walk for a node with credential sources
// (docs/2026-12-20-design-credential-sources.md): a model header that names a
// source the rules do not know, or one whose apps leave out the app, is
// refused where written (CredentialRefDetails). The rules are the node's own
// and may change under the walk (a reload of its file); a walk without them
// knows none.
func (w *SettingsWalk) WithCredentialRules(r CredentialRules) *SettingsWalk {
	c := *w.or()
	c.credRules = r
	return &c
}

// CredentialRefDetails refuses, in s, a model header that names a credential
// source the node does not define or that does not list s.App.
func (w *SettingsWalk) CredentialRefDetails(s AppSettings) []Detail {
	return credentialRefDetails(s, w.or().credRules)
}

// WithEnvRefs is the walk with the node's list of process variables a
// "${NAME}" in a configuration value may read (EnvRefPolicy): the writers
// that hold the walk refuse a value naming another (EnvRefDetails). A walk
// without one lists none.
func (w *SettingsWalk) WithEnvRefs(p EnvRefPolicy) *SettingsWalk {
	c := *w.or()
	c.envRefs = p
	return &c
}

// ManifestEnvRefDetails is EnvRefDetails of what a bundle's manifest carries
// that reaches a provider or an endpoint: each agent's model defaults
// (api_key, base_url, headers, and the fallbacks') and each declared
// endpoint's URL, under the key the bundle names them by.
func (w *SettingsWalk) ManifestEnvRefDetails(m Manifest) []Detail {
	p := w.or().envRefs
	var out []Detail
	for _, name := range sortedKeys(m.Agents) {
		raw := m.Agents[name].Defaults
		var tree any
		if len(raw) == 0 || json.Unmarshal(raw, &tree) != nil {
			continue
		}
		walkJSONStrings("agent."+name+".defaults", tree, func(path, value string) {
			out = append(out, EnvRefDetails(p, path, value)...)
		})
	}
	for _, name := range sortedKeys(m.HTTP) {
		out = append(out, EnvRefDetails(p, "http."+name+".url", m.HTTP[name].URL)...)
	}
	return out
}

// OutboundEnvRefDetails is EnvRefDetails of an ingress's outbound target
// (its URL, credential and headers), at the keys under prefix.
func (w *SettingsWalk) OutboundEnvRefDetails(prefix string, t *OutboundTarget) []Detail {
	if t == nil {
		return nil
	}
	p := w.or().envRefs
	out := EnvRefDetails(p, prefix+"url", t.URL)
	out = append(out, EnvRefDetails(p, prefix+"credential", t.Credential)...)
	for _, k := range sortedKeys(t.Headers) {
		out = append(out, EnvRefDetails(p, prefix+"headers."+k, t.Headers[k])...)
	}
	return out
}

// EnvRefDetails walks every string of a configuration, the components'
// sections and the actors' overrides included, and refuses at the key it
// was written each "${NAME}" naming a variable the node does not list or
// reserves (the details name the variable and the flag, never a value).
func (w *SettingsWalk) EnvRefDetails(s AppSettings) []Detail {
	p := w.or().envRefs
	var out []Detail
	walkSettingsStrings(s, func(path, value string) {
		out = append(out, EnvRefDetails(p, path, value)...)
	})
	return out
}

func (w *SettingsWalk) or() *SettingsWalk {
	if w == nil {
		return KernelSettings()
	}
	return w
}

// Fields is the walk's fields, the kernel's in AppSettings' order and then
// each section's (a copy: the caller may change it).
func (w *SettingsWalk) Fields() []SettingsField {
	return cloneSettingsFields(w.or().fields)
}

// Sections is the components' sections the walk composed, in the order
// given.
func (w *SettingsWalk) Sections() []SettingsSection {
	return append([]SettingsSection(nil), w.or().sections...)
}

// Section is the composed section of that name.
func (w *SettingsWalk) Section(name string) (SettingsSection, bool) {
	for _, s := range w.or().sections {
		if s.Section == name {
			return s, true
		}
	}
	return SettingsSection{}, false
}

// ComposeSettings is the kernel's walk with each section's composed beside
// it: the section's struct walked under its name, its tag's facts holding for
// its fields, and the keys its tags let an actor override
// (actor.<name>.<section>.<path>) added to the actor section. A section whose
// name is malformed, taken by the kernel or by another section, whose Zero is
// not a pointer to a struct, or whose struct has a field with no arbor tag (or
// one the grammar refuses) is an error. No sections is the kernel's walk.
func ComposeSettings(sections ...SettingsSection) (*SettingsWalk, error) {
	kernel := KernelSettings()
	if len(sections) == 0 {
		return kernel, nil
	}
	fields := cloneSettingsFields(kernel.fields)
	taken := map[string]bool{}
	for _, f := range fields {
		taken[f.Name] = true
	}
	var errs []string
	for _, sec := range sections {
		name := sec.Section
		switch {
		case !ValidModuleName(name):
			errs = append(errs, fmt.Sprintf("section %q: a section's name is lower-case letters, digits and _, starting with a letter, at most 32 bytes", name))
			continue
		case taken[name]:
			errs = append(errs, fmt.Sprintf("section %q: the name is taken (the kernel's, or another section's)", name))
			continue
		}
		taken[name] = true
		typ := reflect.TypeOf(sec.Zero)
		if typ == nil || typ.Kind() != reflect.Ptr || typ.Elem().Kind() != reflect.Struct {
			errs = append(errs, fmt.Sprintf("section %q: Zero is a pointer to the section's struct", name))
			continue
		}
		tag, err := parseArborTag(sec.Tag)
		if err != nil {
			errs = append(errs, fmt.Sprintf("section %q: %v", name, err))
			continue
		}
		top := Scopes{LevelApp}
		pol := Policy{Scopes: top, Live: tag.live, Secret: tag.secret}
		if tag.hasScope {
			pol.Scopes = tag.scopes
		}
		w := settingsWalker{stack: map[reflect.Type]bool{}}
		sf := SettingsField{Path: name, Name: name, Kind: KindObject, Policy: pol, Declared: tag.hasScope && !tag.scopes.Equal(top), Doc: tag.doc,
			Fields: w.structFields(name, typ.Elem(), pol)}
		if len(w.errs) > 0 {
			errs = append(errs, fmt.Sprintf("section %q: %s", name, strings.Join(w.errs, "; ")))
			continue
		}
		errs = append(errs, sectionDocErrs(sec, sf)...)
		fields = append(fields, sf)
		if over, ok := actorCopy(sf, "actor.*"); ok {
			for i := range fields {
				if fields[i].Name == "actor" {
					over.Declared = !over.Policy.Scopes.Equal(fields[i].Policy.Scopes)
					fields[i].Fields = append(fields[i].Fields, over)
				}
			}
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("the configuration's sections: %s", strings.Join(errs, "; "))
	}
	return &SettingsWalk{fields: fields, sections: append([]SettingsSection(nil), sections...)}, nil
}

// sectionDocErrs is what sec's Docs leave undescribed among the paths its walk
// sf found (a field with no description, its tag's doc= aside), and the paths
// they describe that the walk did not find.
func sectionDocErrs(sec SettingsSection, sf SettingsField) []string {
	var errs []string
	paths := map[string]bool{}
	var visit func(SettingsField)
	visit = func(f SettingsField) {
		paths[f.Path] = true
		if sec.Docs[f.Path].Description == "" && f.Doc == "" {
			errs = append(errs, fmt.Sprintf("section %q: %s has no description", sec.Section, f.Path))
		}
		for _, c := range f.Fields {
			visit(c)
		}
	}
	visit(sf)
	for _, p := range sortedKeys(sec.Docs) {
		if !paths[p] {
			errs = append(errs, fmt.Sprintf("section %q: its docs describe %s, which it has no field for", sec.Section, p))
		}
	}
	return errs
}

// actorCopy is f, a section's field, as the actor section holds it
// (actor.*.<path>): only what an actor may override (a field whose scopes
// allow the actor level, or a container of one), each scope less the session
// level (one actor's override is not a session's). ok is false when nothing
// under f allows the actor level.
func actorCopy(f SettingsField, prefix string) (SettingsField, bool) {
	out := f
	out.Path = prefix + "." + f.Path
	out.Policy.Scopes = f.Policy.Scopes.Without(LevelSession)
	out.Fields = nil
	for _, c := range f.Fields {
		if cc, ok := actorCopy(c, prefix); ok {
			cc.Declared = !cc.Policy.Scopes.Equal(out.Policy.Scopes)
			out.Fields = append(out.Fields, cc)
		}
	}
	if len(out.Fields) > 0 {
		// a container of an actor's keys is the actor's to set too
		out.Policy.Scopes = withLevel(out.Policy.Scopes, LevelActor)
		for i := range out.Fields {
			out.Fields[i].Declared = !out.Fields[i].Policy.Scopes.Equal(out.Policy.Scopes)
		}
		return out, true
	}
	if len(f.Fields) == 0 && f.Policy.Scopes.Allows(LevelActor) {
		return out, true
	}
	return SettingsField{}, false
}

// withLevel is s with level l, in Levels' order.
func withLevel(s Scopes, l Level) Scopes {
	if s.Allows(l) {
		return s
	}
	out := Scopes{}
	for _, x := range Levels() {
		if x == l || s.Allows(x) {
			out = append(out, x)
		}
	}
	return out
}

// SectionDetails is what is wrong with the components' sections cfg
// carries, against the walk: a section no component of the walk declares
// (unknown_section, on its name; at an actor's, actor.<name>.<section>); a
// section that does not decode into its struct, unknown members included
// (format); a key an actor's override may not set, its scopes leaving out the
// actor level (scope); a credential written as a literal (format.secret_ref:
// a component's credential is a reference, "secret:<ref>" or "${NAME}",
// never stored as itself, so its section needs no redaction); and what the
// section's own check says (SettingsChecker), each field under the
// section's key.
func (w *SettingsWalk) SectionDetails(cfg AppSettings) []Detail {
	w = w.or()
	var out []Detail
	for _, name := range sortedKeys(cfg.Sections) {
		out = append(out, w.sectionDetails(name, name, cfg.Sections[name], false)...)
	}
	for _, actor := range sortedKeys(cfg.Actors) {
		t := cfg.Actors[actor]
		for _, name := range sortedKeys(t.Sections) {
			out = append(out, w.sectionDetails(JoinKey("actor", actor)+"."+name, name, t.Sections[name], true)...)
		}
	}
	return out
}

func (w *SettingsWalk) sectionDetails(field, name string, raw json.RawMessage, actor bool) []Detail {
	sec, ok := w.Section(name)
	if !ok {
		return []Detail{FieldDetail(field, "unknown_section", fmt.Sprintf("the configuration has no section %q (a component's section is its module's: %s)", name, sectionNames(w.sections)))}
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return nil
	}
	v := reflect.New(reflect.TypeOf(sec.Zero).Elem())
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v.Interface()); err != nil {
		return []Detail{FieldDetail(field, "format", fmt.Sprintf("%s does not make the %s section: %v", field, name, err))}
	}
	var out []Detail
	keys, err := Flatten(raw)
	if err != nil {
		return []Detail{FieldDetail(field, "format", err.Error())}
	}
	for _, k := range sortedKeys(keys) {
		key := name + "." + k
		pol, ok := w.KeyPolicy(key)
		if !ok {
			continue // a path below a value with a form of its own
		}
		if actor && !pol.Scopes.Allows(LevelActor) {
			out = append(out, Detail{Field: field + "." + k, Code: "scope", Value: pol.Scopes.String(),
				Message: fmt.Sprintf("%s may be set at %s, not for one actor", key, pol.Scopes)})
			continue
		}
		if pol.Secret {
			var s string
			if json.Unmarshal(keys[k], &s) != nil || (s != "" && !IsSecretRef(s)) {
				out = append(out, FieldDetail(field+"."+k, "format.secret_ref", fmt.Sprintf(`%s is a credential: a reference, "secret:<ref>" or "${NAME}", never the credential itself`, key)))
			}
		}
	}
	if c, ok := v.Interface().(SettingsChecker); ok {
		for _, d := range c.SettingsDetails() {
			if d.Field == "" {
				d.Field = field
			} else {
				d.Field = field + "." + d.Field
			}
			out = append(out, d)
		}
	}
	return out
}

func sectionNames(secs []SettingsSection) string {
	if len(secs) == 0 {
		return "none"
	}
	names := make([]string, len(secs))
	for i, s := range secs {
		names[i] = s.Section
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// ResolveSection is the section name for the actor named (actor "": none) in
// a session given session's settings, over cfg, each of its keys resolved as
// Resolve resolves one (docs/configuration-model.md §1, the most specific
// level wins): the session's value of a key tagged session, else the actor's
// override (actor.<actor>.<section>.<path>) of a key tagged actor, else the
// section's value in cfg. What a module decodes its configuration from
// (module.SettingsOf); {} when no level sets anything.
func (w *SettingsWalk) ResolveSection(cfg *AppSettings, actor string, session SessionSettings, name string) (json.RawMessage, error) {
	w = w.or()
	var tree any = map[string]any{}
	var actorRaw json.RawMessage
	if cfg != nil {
		if raw := bytes.TrimSpace(cfg.Sections[name]); len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &tree); err != nil {
				return nil, Invalid(fmt.Sprintf("the %s section does not decode", name), FieldDetail(name, "format.json", err.Error()))
			}
		}
		if actor != "" {
			actorRaw = cfg.Actors[actor].Sections[name]
		}
	}
	over, err := Flatten(actorRaw)
	if err != nil {
		return nil, Invalid(fmt.Sprintf("the actor's %s section does not decode", name), FieldDetail(ActorKey(actor, name), "format.json", err.Error()))
	}
	set := func(path string, raw json.RawMessage) error {
		segs, err := SplitKey(path)
		if err != nil {
			return err
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		patch := v
		for i := len(segs) - 1; i >= 0; i-- {
			patch = map[string]any{segs[i]: patch}
		}
		tree = mergeObjectsAny(tree, patch)
		return nil
	}
	for _, k := range sortedKeys(over) {
		if pol, ok := w.KeyPolicy(name + "." + k); ok && pol.Scopes.Allows(LevelActor) {
			if err := set(k, over[k]); err != nil {
				return nil, Invalid("an actor's override does not decode", FieldDetail(ActorKey(actor, name+"."+k), "format.json", err.Error()))
			}
		}
	}
	for _, key := range sortedKeys(session) {
		rest, ok := strings.CutPrefix(key, name+".")
		if !ok {
			continue
		}
		if pol, ok := w.KeyPolicy(key); ok && pol.Scopes.Allows(LevelSession) {
			if err := set(rest, session[key]); err != nil {
				return nil, Invalid("a session's setting does not decode", FieldDetail("settings."+key, "format.json", err.Error()))
			}
		}
	}
	out, err := json.Marshal(tree)
	if err != nil {
		return nil, Internal("encode a section", err)
	}
	return out, nil
}

// mergeObjectsAny is b merged over a when both are objects (mergeObjects),
// else b.
func mergeObjectsAny(a, b any) any {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		return mergeObjects(am, bm)
	}
	return b
}

// WithSection is s with section name's JSON set to raw (nil removes it), its
// own map: s's is never changed.
func (s AppSettings) WithSection(name string, raw json.RawMessage) AppSettings {
	out := make(map[string]json.RawMessage, len(s.Sections)+1)
	for k, v := range s.Sections {
		out[k] = v
	}
	if raw == nil {
		delete(out, name)
	} else {
		out[name] = compactJSON(raw)
	}
	if len(out) == 0 {
		out = nil
	}
	s.Sections = out
	return s
}

// ---- the JSON form: a section is a member beside the kernel's ----

// appSettingsWire is AppSettings without its JSON methods.
type appSettingsWire AppSettings

// actorTuningWire is ActorTuning without its JSON methods.
type actorTuningWire ActorTuning

var wireNames struct {
	once       sync.Once
	app, actor map[string]bool
}

// kernelMembers is the JSON members AppSettings and ActorTuning name
// themselves: any other member of their JSON form is a component's section.
func kernelMembers() (app, actor map[string]bool) {
	wireNames.once.Do(func() {
		names := func(t reflect.Type) map[string]bool {
			out := map[string]bool{}
			for _, f := range jsonFields(t) {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				out[name] = true
			}
			return out
		}
		wireNames.app = names(reflect.TypeOf(AppSettings{}))
		wireNames.actor = names(reflect.TypeOf(ActorTuning{}))
	})
	return wireNames.app, wireNames.actor
}

// MarshalJSON writes the kernel's members and then each section, by name.
func (s AppSettings) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(appSettingsWire(s))
	if err != nil {
		return nil, err
	}
	return spliceSections(raw, s.Sections)
}

// UnmarshalJSON reads the kernel's members, and every other member as a
// section (Sections), which only a walk that knows it accepts
// (SettingsWalk.SectionDetails).
func (s *AppSettings) UnmarshalJSON(b []byte) error {
	if t := bytes.TrimSpace(b); string(t) == "null" {
		return nil
	}
	var w appSettingsWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	app, _ := kernelMembers()
	sections, err := sectionsOf(b, app)
	if err != nil {
		return err
	}
	w.Sections = sections
	*s = AppSettings(w)
	return nil
}

// MarshalJSON writes the actor's kernel members and then its sections'
// overrides, by name.
func (t ActorTuning) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(actorTuningWire(t))
	if err != nil {
		return nil, err
	}
	return spliceSections(raw, t.Sections)
}

// UnmarshalJSON reads the actor's kernel members, and every other member as
// a section's override (Sections).
func (t *ActorTuning) UnmarshalJSON(b []byte) error {
	if s := bytes.TrimSpace(b); string(s) == "null" {
		return nil
	}
	var w actorTuningWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	_, actor := kernelMembers()
	sections, err := sectionsOf(b, actor)
	if err != nil {
		return err
	}
	w.Sections = sections
	*t = ActorTuning(w)
	return nil
}

// sectionsOf is b's members that kernel does not name, compact; nil when
// none (a null member is none).
func sectionsOf(b []byte, kernel map[string]bool) (map[string]json.RawMessage, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	for k, v := range top {
		if kernel[k] {
			continue
		}
		if t := bytes.TrimSpace(v); len(t) == 0 || string(t) == "null" {
			continue
		}
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		out[k] = compactJSON(v)
	}
	return out, nil
}

// spliceSections is raw, a JSON object, with each section added as a member
// after the others, by name; a null or empty one is left out.
func spliceSections(raw []byte, sections map[string]json.RawMessage) ([]byte, error) {
	if len(sections) == 0 {
		return raw, nil
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[len(raw)-1] != '}' {
		return nil, fmt.Errorf("domain: a configuration's JSON form is an object")
	}
	var b bytes.Buffer
	b.Write(raw[:len(raw)-1])
	first := len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0
	for _, name := range sortedKeys(sections) {
		v := bytes.TrimSpace(sections[name])
		if len(v) == 0 || string(v) == "null" {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		k, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		if err := json.Compact(&b, v); err != nil {
			return nil, fmt.Errorf("domain: section %s is not JSON: %w", name, err)
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// ---- capability.<component>: the one enablement ----

// componentOf is the configuration's name for a capability's component: the
// module's name, without its arbor: specifier (arbor:coding: coding,
// arbor:http: http).
func componentOf(capability string) string {
	return strings.TrimPrefix(capability, HostModulePrefix)
}

// Narrowable says a capability's {"hosts": [...]} may narrow its component:
// the component's configuration (a section, or the kernel's field of its
// name, http) has a field tagged host, a URL whose host the list allows.
func (w *SettingsWalk) Narrowable(capability string) bool {
	name := componentOf(capability)
	var has func([]SettingsField) bool
	has = func(fs []SettingsField) bool {
		for _, f := range fs {
			if f.Host || has(f.Fields) {
				return true
			}
		}
		return false
	}
	for _, f := range w.or().fields {
		if f.Name == name {
			return has([]SettingsField{f})
		}
	}
	return false
}

// HostValues is the URLs cfg gives the fields tagged host of a capability's
// component, by flat key: under its section (or the kernel's field of its
// name), and under every actor's override of it.
func (w *SettingsWalk) HostValues(cfg AppSettings, capability string) map[string]string {
	name := componentOf(capability)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil
	}
	keys, err := Flatten(raw)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, k := range sortedKeys(keys) {
		segs, err := SplitKey(k)
		if err != nil {
			continue
		}
		under := segs[0] == name || (len(segs) > 2 && segs[0] == "actor" && segs[2] == name)
		if !under {
			continue
		}
		f, ok := w.FieldAt(k)
		if !ok || !f.Host {
			continue
		}
		var v string
		if json.Unmarshal(keys[k], &v) == nil && v != "" {
			out[k] = v
		}
	}
	return out
}

// CapabilityDetails is what is wrong with cfg's capabilities that only the
// walk can say: a {"hosts": [...]} on a capability whose component has no
// URL to narrow (hosts_unsupported, on capability.<name>.hosts).
func (w *SettingsWalk) CapabilityDetails(cfg AppSettings) []Detail {
	var out []Detail
	for _, name := range sortedKeys(cfg.Capabilities) {
		if cfg.Capabilities[name].Hosts == nil || !validHostModuleName(name) || w.or().Narrowable(name) {
			continue
		}
		out = append(out, FieldDetail("capability."+name+".hosts", "hosts_unsupported",
			fmt.Sprintf("hosts narrows a component with a URL to narrow (arbor:http's endpoints, arbor:coding's repositories); %s is allowed (true) or refused (false)", name)))
	}
	return out
}

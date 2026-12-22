package catalog

import (
	"encoding/json"
	"reflect"

	"github.com/loaapp/arbor/domain"
)

// The configuration tree (the console's configuration view): the settings
// schema (SettingsSchema) instantiated over one configuration, every key
// with what the bundle or the schema would give it, what the configuration
// sets, what a session runs, and where the key may live. A projection: it
// reads a manifest and a settings document, never a store.

// ConfigNode is one node of the configuration tree. Key is the concrete
// flat key (actor.front.model.model, var.GREETING; domain.JoinKey), Path
// the schema path it instantiates (actor.*.model.model), Home where the
// key may live (inherited from the field above it, as SchemaField.Home
// holds for everything under a field).
//
// A leaf (Fields nil) carries its values, each JSON or null: Default is
// the bundle's (a var's default, a declared prompt's pointer, a declared
// endpoint's URL and timeout) or else the schema's (SchemaField.Default,
// read as JSON when it is, else as a string); Override is what the
// configuration sets; Effective is Override when set, else Default. For a
// draft's tree, Pending is the draft's value (null: the draft removes the
// key) and Changed is true, on the keys the draft changes only.
//
// An object (or a map's entry whose values are objects) carries Fields
// and no values. A map's entries are the names the bundle declares (its
// actors, model roles, prompts, vars, schedules, endpoints, roles and the
// modules it imports or uses) and the names any of the documents hold.
type ConfigNode struct {
	Key       string          `json:"key"`
	Path      string          `json:"path"`
	Type      SchemaType      `json:"type,omitempty"`
	Home      SettingsHome    `json:"home"`
	Default   json.RawMessage `json:"default,omitempty"`
	Override  json.RawMessage `json:"override,omitempty"`
	Effective json.RawMessage `json:"effective,omitempty"`
	Pending   json.RawMessage `json:"pending,omitempty"`
	Changed   bool            `json:"changed,omitempty"`
	// Origin is the settings document the effective value comes from
	// (SettingsDefaults, SettingsEnvironment, SettingsOverrides; "" the
	// bundle's default or none), where the view read the documents.
	Origin SettingsKind `json:"origin,omitempty"`
	Fields []ConfigNode `json:"fields,omitempty"`
}

// ConfigTreeInput is what a configuration tree is computed from: the
// manifest of the release the configuration runs (its zero value: no
// bundle defaults, no declared names), the configuration as a settings
// document (SettingsDocOf, redacted by the caller), and for a draft the
// proposed configuration (nil: not a draft).
type ConfigTreeInput struct {
	Manifest domain.Manifest
	Settings json.RawMessage
	Pending  json.RawMessage
	// Walk is the configuration's fields, the components' sections
	// composed in (nil: the kernel's alone).
	Walk *domain.SettingsWalk
}

// ConfigurationTree is the schema tree instantiated over in.
func ConfigurationTree(in ConfigTreeInput) []ConfigNode {
	t := treeDocs{
		defaults: BundleDefaults(in.Manifest),
		settings: decodedDoc(in.Settings),
		draft:    in.Pending != nil,
		declared: declaredNames(in.Manifest),
	}
	if t.draft {
		t.pending = decodedDoc(in.Pending)
	}
	var out []ConfigNode
	for _, f := range SettingsSchema(in.Walk) {
		if isRecordKey(f.Path) {
			continue
		}
		out = append(out, t.node(f, []string{f.Path}, f.HomeOf()))
	}
	return out
}

// ConfigChange is one key two configurations differ on: Change is added
// (only To sets it), removed (only From) or changed (both, differently),
// From and To the values, redacted (null when unset).
type ConfigChange struct {
	Key    string `json:"key"`
	Change string `json:"change"`
	From   any    `json:"from"`
	To     any    `json:"to"`
}

// The kinds of a ConfigChange and of a FileChange.
const (
	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"
)

// ConfigurationChanges is every flat key from and to differ on, by key
// (DiffConfiguration's changes, each with its kind).
func ConfigurationChanges(from, to domain.AppSettings) []ConfigChange {
	out := []ConfigChange{}
	for _, c := range DiffConfiguration(nil, from, to) {
		kind := ChangeChanged
		switch {
		case c.From == nil:
			kind = ChangeAdded
		case c.To == nil:
			kind = ChangeRemoved
		}
		out = append(out, ConfigChange{Key: c.Path, Change: kind, From: c.From, To: c.To})
	}
	return out
}

// BundleDefaults is what a manifest gives the configuration's keys when
// the settings leave them unset, as a settings document: var.<name> its
// declared default, prompt.<id> its declared pointer (store:<id>@<ref>,
// file:prompts/<id>.md), http.<endpoint>.url and .timeout the declared
// endpoint's.
func BundleDefaults(m domain.Manifest) map[string]any {
	out := map[string]any{}
	put := func(v any, path ...string) {
		node := out
		for _, seg := range path[:len(path)-1] {
			next, ok := node[seg].(map[string]any)
			if !ok {
				next = map[string]any{}
				node[seg] = next
			}
			node = next
		}
		node[path[len(path)-1]] = v
	}
	for name, spec := range m.Vars {
		if spec.Default != nil {
			put(*spec.Default, "var", name)
		}
	}
	for _, p := range m.Prompts {
		switch p.Source {
		case "store":
			ref := p.Ref
			if ref == "" {
				ref = "latest"
			}
			put("store:"+p.ID+"@"+ref, "prompt", p.ID)
		case "file":
			put("file:prompts/"+p.ID+".md", "prompt", p.ID)
		}
	}
	for name, e := range m.HTTP {
		if e.URL != "" {
			put(e.URL, "http", name, "url")
		}
		if e.Timeout != nil {
			put(e.Timeout.D().String(), "http", name, "timeout")
		}
	}
	return out
}

// declaredNames is, per top-level map of the schema, the entry names the
// manifest declares.
func declaredNames(m domain.Manifest) map[string][]string {
	out := map[string][]string{
		"actor":    sortedKeys(m.Agents),
		"model":    sortedKeys(m.Models),
		"var":      sortedKeys(m.Vars),
		"schedule": sortedKeys(m.Schedules),
		"http":     sortedKeys(m.HTTP),
		"role":     sortedKeys(m.ParticipantRoles()),
	}
	var prompts []string
	for _, p := range m.Prompts {
		prompts = append(prompts, p.ID)
	}
	out["prompt"] = prompts
	var caps []string
	caps = append(caps, m.Imports...)
	for _, u := range m.UsedModules() {
		caps = append(caps, domain.CapabilityName(u))
	}
	out["capability"] = caps
	return out
}

// treeDocs is the decoded documents a tree is read from.
type treeDocs struct {
	defaults, settings, pending map[string]any
	draft                       bool
	declared                    map[string][]string
}

// node is field f at the concrete path (its segments), home inherited.
func (t treeDocs) node(f SchemaField, path []string, home SettingsHome) ConfigNode {
	if f.Home != "" {
		home = f.Home
	}
	n := ConfigNode{Key: domain.JoinKey(path...), Path: f.Path, Type: f.Type, Home: home}
	switch {
	case f.Type == SchemaObject:
		for _, c := range f.Fields {
			n.Fields = append(n.Fields, t.node(c, append(clonePath(path), lastSegment(c.Path)), home))
		}
	case f.Type == SchemaMap:
		for _, name := range t.entryNames(path) {
			entry := append(clonePath(path), name)
			if len(f.Fields) == 0 {
				e := ConfigNode{Key: domain.JoinKey(entry...), Path: f.Path + ".*", Home: home}
				t.values(&e, entry, "")
				n.Fields = append(n.Fields, e)
				continue
			}
			e := ConfigNode{Key: domain.JoinKey(entry...), Path: f.Path + ".*", Type: SchemaObject, Home: home}
			for _, c := range f.Fields {
				e.Fields = append(e.Fields, t.node(c, append(clonePath(entry), lastSegment(c.Path)), home))
			}
			n.Fields = append(n.Fields, e)
		}
		if n.Fields == nil {
			n.Fields = []ConfigNode{}
		}
	default:
		t.values(&n, path, f.Default)
	}
	return n
}

// entryNames is a map's entries at path: the declared names (a top-level
// map's) and every name a document holds there, sorted.
func (t treeDocs) entryNames(path []string) []string {
	names := map[string]bool{}
	if len(path) == 1 {
		for _, n := range t.declared[path[0]] {
			names[n] = true
		}
	}
	for _, doc := range []map[string]any{t.defaults, t.settings, t.pending} {
		if m, ok := lookupDoc(doc, path).(map[string]any); ok {
			for k := range m {
				names[k] = true
			}
		}
	}
	return sortedKeys(names)
}

// values fills a leaf's values at path; schemaDefault is the field's
// SchemaField.Default.
func (t treeDocs) values(n *ConfigNode, path []string, schemaDefault string) {
	def := lookupDoc(t.defaults, path)
	if def == nil && schemaDefault != "" {
		def = schemaDefaultValue(schemaDefault)
	}
	set := lookupDoc(t.settings, path)
	eff := set
	if eff == nil {
		eff = def
	}
	n.Default, n.Override, n.Effective = encodeValue(def), encodeValue(set), encodeValue(eff)
	if t.draft {
		p := lookupDoc(t.pending, path)
		if !reflect.DeepEqual(p, set) {
			n.Pending, n.Changed = encodeValue(p), true
		}
	}
}

// schemaDefaultValue is a SchemaField.Default as a value: its JSON when it
// is JSON (80, true), else the string ("reply", "0.25" stays a number).
func schemaDefaultValue(s string) any {
	if v, err := decodeAny(json.RawMessage(s)); err == nil && v != nil {
		return v
	}
	return s
}

// lookupDoc is the value at path in doc; nil when absent or null.
func lookupDoc(doc map[string]any, path []string) any {
	var v any = doc
	for _, seg := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[seg]
	}
	return prune(v)
}

// decodedDoc is a settings document decoded and pruned; {} when it is
// empty or not an object.
func decodedDoc(raw json.RawMessage) map[string]any {
	v, err := decodeAny(raw)
	if err != nil {
		return map[string]any{}
	}
	m, ok := prune(v).(map[string]any)
	if !ok {
		return map[string]any{}
	}
	for _, k := range domain.RecordKeys() {
		delete(m, k)
	}
	return m
}

func encodeValue(v any) json.RawMessage {
	if v == nil {
		return jsonNull()
	}
	return mustMarshal(v)
}

func jsonNull() json.RawMessage { return json.RawMessage("null") }

func isRecordKey(path string) bool {
	for _, k := range domain.RecordKeys() {
		if k == path {
			return true
		}
	}
	return false
}

func clonePath(p []string) []string { return append([]string(nil), p...) }

// ConfigLeaves is every leaf of the tree, in order (a depth-first walk):
// what a flat listing of the tree prints.
func ConfigLeaves(nodes []ConfigNode) []ConfigNode {
	var out []ConfigNode
	var walk func([]ConfigNode)
	walk = func(ns []ConfigNode) {
		for _, n := range ns {
			if n.Fields == nil {
				out = append(out, n)
				continue
			}
			walk(n.Fields)
		}
	}
	walk(nodes)
	return out
}

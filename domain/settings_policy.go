package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"
)

// The configuration's policy (docs/configuration-model.md §5): every field of
// AppSettings, and of every struct under it, carries an arbor struct tag that
// says where its key may be set, whether a session pins it and whether it is a
// credential. One walk of the tags (SettingsFields) answers for every key
// (KeyPolicy); the catalog's settings schema, the defaults check, the draft's
// review, arbor pull, the overlay's admission, the redaction and a session's
// open all ask it, so a key cannot exist without its policy.
//
// The grammar: arbor:"<fact>,<fact>,...", each fact one of
//
//	scope=<level>|<level>...  the levels the key may be set at, from env, app,
//	                          actor and session (absent: the field above's;
//	                          at the top, app)
//	live                      a session does not pin it: it is read live
//	secret                    a credential: redacted on read, a reference only
//	                          in a document
//	required                  the field must be present where its parent is
//	host                      a URL whose host a capability's {"hosts": [...]}
//	                          narrows (capability.arbor:<component>)
//	doc=<text>                a one-line description (the rest of the tag)
//
// A sub-struct's facts hold for everything under it unless a field says
// otherwise: a scope written on a field replaces the one above it, live and
// secret are inherited. An empty tag (arbor:"") is a field with no facts of its
// own; a field with no arbor tag at all is a mistake the walk's test refuses.

// Level is a level a configuration key may be set at
// (docs/configuration-model.md §5).
type Level string

const (
	// LevelEnv is the environment document only: the admin's binding of the
	// app to the environment's records (a model role's configuration, an
	// endpoint's URL and credential, the capabilities, the schedules, the
	// coding policy). The defaults may not carry it.
	LevelEnv Level = "env"
	// LevelApp is an ordinary key: the defaults, the environment document
	// and the overrides may each set it.
	LevelApp Level = "app"
	// LevelActor is an actor.<name>.<path> override of the app-wide key
	// (Resolve reads it before the app-wide value).
	LevelActor Level = "actor"
	// LevelSession is a value given at a session's open (arbor session open
	// --set, sessions.open's settings) or by a session verb, pinned for that
	// session alone.
	LevelSession Level = "session"
)

// Levels is every level, from the broadest to the most specific.
func Levels() []Level { return []Level{LevelEnv, LevelApp, LevelActor, LevelSession} }

// Scopes is the levels a key may be set at, in Levels' order.
type Scopes []Level

// Allows says the key may be set at level l.
func (s Scopes) Allows(l Level) bool {
	for _, x := range s {
		if x == l {
			return true
		}
	}
	return false
}

// String is the scopes as the tag writes them: env|actor.
func (s Scopes) String() string {
	parts := make([]string, len(s))
	for i, l := range s {
		parts[i] = string(l)
	}
	return strings.Join(parts, "|")
}

// Strings is the scopes as a list of names.
func (s Scopes) Strings() []string {
	out := make([]string, len(s))
	for i, l := range s {
		out[i] = string(l)
	}
	return out
}

// Without is s less level l.
func (s Scopes) Without(l Level) Scopes {
	out := Scopes{}
	for _, x := range s {
		if x != l {
			out = append(out, x)
		}
	}
	return out
}

// Equal says s and t name the same levels.
func (s Scopes) Equal(t Scopes) bool { return s.String() == t.String() }

// Policy is what the tags say of one key: the levels it may be set at,
// whether it is read live (a session does not pin it) and whether it is a
// credential.
type Policy struct {
	Scopes Scopes `json:"scopes"`
	Live   bool   `json:"live,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// FieldKind is the shape of one configuration field as its Go type gives it.
type FieldKind string

const (
	KindString   FieldKind = "string"   // a string, a retention ("336h" or "never"), a time
	KindInt      FieldKind = "int"      // an integer
	KindNumber   FieldKind = "number"   // a float
	KindBool     FieldKind = "bool"     // a boolean
	KindDuration FieldKind = "duration" // a Duration: a Go duration string or milliseconds
	KindObject   FieldKind = "object"   // a struct: Fields are its members
	KindMap      FieldKind = "map"      // a map by name: Fields are an entry's, when it is a struct
	KindList     FieldKind = "list"     // a list: Fields are an item's, when it is a struct
	KindOpaque   FieldKind = "opaque"   // a value with a JSON form of its own (a prompt value, an admit, raw JSON)
)

// SettingsField is one field of the configuration as the walk of the tags
// found it. Path is its schema path: the flat key with "*" for a map's entry
// name and "[]" after a list's key for its item (app.budget.session_micros,
// actor.*.model.model, app.caps[].counter). Policy is the field's effective
// policy, its parent's facts applied; Declared says the field's own tag wrote a
// scope (where the policy changes from its parent's). Elem is a map's value or
// a list's item kind. Fields are an object's members, a map entry's or a list
// item's when that is a struct; nil for a struct met again inside itself (a
// model config's fallbacks).
type SettingsField struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	Kind     FieldKind `json:"kind"`
	Elem     FieldKind `json:"elem,omitempty"`
	Policy   Policy    `json:"policy"`
	Declared bool      `json:"declared,omitempty"`
	Required bool      `json:"required,omitempty"`
	// Host says the field is a URL whose host a capability's hosts narrow
	// (the tag's host fact).
	Host   bool            `json:"host,omitempty"`
	Doc    string          `json:"doc,omitempty"`
	Fields []SettingsField `json:"fields,omitempty"`
}

// arborTag is one field's facts as its tag writes them.
type arborTag struct {
	scopes   Scopes
	hasScope bool
	live     bool
	secret   bool
	required bool
	host     bool
	doc      string
}

// parseArborTag reads one arbor tag (the grammar above). An unknown fact, an
// unknown level, an empty scope, a level or a fact written twice is an error.
func parseArborTag(tag string) (arborTag, error) {
	var out arborTag
	rest := strings.TrimSpace(tag)
	seen := map[string]bool{}
	for rest != "" {
		var fact string
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "doc=") {
			fact, rest = rest, ""
		} else {
			fact, rest, _ = strings.Cut(rest, ",")
		}
		fact = strings.TrimSpace(fact)
		name, value, hasValue := strings.Cut(fact, "=")
		if seen[name] {
			return arborTag{}, fmt.Errorf("arbor tag %q: %s is written twice", tag, name)
		}
		seen[name] = true
		switch name {
		case "scope":
			if !hasValue || strings.TrimSpace(value) == "" {
				return arborTag{}, fmt.Errorf("arbor tag %q: a scope names one level or more (env, app, actor, session)", tag)
			}
			levels := map[Level]bool{}
			for _, part := range strings.Split(value, "|") {
				l := Level(strings.TrimSpace(part))
				if l == "" {
					return arborTag{}, fmt.Errorf("arbor tag %q: a scope has an empty level", tag)
				}
				known := false
				for _, k := range Levels() {
					known = known || k == l
				}
				if !known {
					return arborTag{}, fmt.Errorf("arbor tag %q: %q is no level (env, app, actor, session)", tag, l)
				}
				if levels[l] {
					return arborTag{}, fmt.Errorf("arbor tag %q: level %s is written twice", tag, l)
				}
				levels[l] = true
			}
			for _, l := range Levels() {
				if levels[l] {
					out.scopes = append(out.scopes, l)
				}
			}
			out.hasScope = true
		case "live", "secret", "required", "host":
			if hasValue {
				return arborTag{}, fmt.Errorf("arbor tag %q: %s takes no value", tag, name)
			}
			switch name {
			case "live":
				out.live = true
			case "secret":
				out.secret = true
			case "host":
				out.host = true
			default:
				out.required = true
			}
		case "doc":
			if strings.TrimSpace(value) == "" {
				return arborTag{}, fmt.Errorf("arbor tag %q: doc= has a text", tag)
			}
			out.doc = strings.TrimSpace(value)
		case "":
			return arborTag{}, fmt.Errorf("arbor tag %q: an empty fact", tag)
		default:
			return arborTag{}, fmt.Errorf("arbor tag %q: %q is no fact (scope, live, secret, required, host, doc)", tag, name)
		}
	}
	return out, nil
}

// kernelWalk is the walk of AppSettings' tags, done once (KernelSettings).
var kernelWalk struct {
	once sync.Once
	walk *SettingsWalk
}

// KernelSettings is the walk of the kernel's own configuration, AppSettings'
// tags with no component's section (ComposeSettings composes those in). The
// walk runs once; a tag the grammar refuses, or a field with no arbor tag,
// panics it, which the walk's test turns into a failure.
func KernelSettings() *SettingsWalk {
	kernelWalk.once.Do(func() {
		fields, err := walkSettingsType(reflect.TypeOf(AppSettings{}))
		if err != nil {
			panic(fmt.Sprintf("domain: the configuration's tags: %v", err))
		}
		kernelWalk.walk = &SettingsWalk{fields: fields}
	})
	return kernelWalk.walk
}

// walkSettingsType is the fields of typ, a struct, at the top of the
// configuration; an untagged field or a tag the grammar refuses is an error.
func walkSettingsType(typ reflect.Type) ([]SettingsField, error) {
	w := settingsWalker{stack: map[reflect.Type]bool{}}
	fields := w.structFields("", typ, Policy{Scopes: Scopes{LevelApp}})
	if len(w.errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(w.errs, "; "))
	}
	return fields, nil
}

type settingsWalker struct {
	stack map[reflect.Type]bool
	errs  []string
}

// specialKind is the kind of a type with a JSON form of its own that its Go
// kind does not say: raw JSON, a duration, a retention, a time.
func specialKind(t reflect.Type) (FieldKind, bool) {
	switch t {
	case reflect.TypeFor[json.RawMessage]():
		return KindOpaque, true
	case reflect.TypeFor[Duration]():
		return KindDuration, true
	case reflect.TypeFor[Retain](), reflect.TypeFor[time.Time]():
		return KindString, true
	}
	return "", false
}

// jsonFields is typ's members as JSON sees them: the exported fields with a
// json name, embedded or not (an embedded struct with a name is a member).
func jsonFields(typ reflect.Type) []reflect.StructField {
	var out []reflect.StructField
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (w *settingsWalker) structFields(prefix string, typ reflect.Type, parent Policy) []SettingsField {
	if w.stack[typ] {
		return nil
	}
	w.stack[typ] = true
	defer delete(w.stack, typ)
	var out []SettingsField
	for _, f := range jsonFields(typ) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		raw, ok := f.Tag.Lookup("arbor")
		if !ok {
			w.errs = append(w.errs, fmt.Sprintf("%s (%s.%s) has no arbor tag", path, typ.Name(), f.Name))
			continue
		}
		tag, err := parseArborTag(raw)
		if err != nil {
			w.errs = append(w.errs, fmt.Sprintf("%s (%s.%s): %v", path, typ.Name(), f.Name, err))
			continue
		}
		pol := Policy{Scopes: parent.Scopes, Live: parent.Live || tag.live, Secret: parent.Secret || tag.secret}
		if tag.hasScope {
			pol.Scopes = tag.scopes
		}
		sf := SettingsField{Path: path, Name: name, Policy: pol, Declared: tag.hasScope && !tag.scopes.Equal(parent.Scopes),
			Required: tag.required, Host: tag.host, Doc: tag.doc}
		w.shape(&sf, f.Type, pol)
		out = append(out, sf)
	}
	return out
}

// shape fills sf's kind and members from its Go type.
func (w *settingsWalker) shape(sf *SettingsField, t reflect.Type, pol Policy) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if k, ok := specialKind(t); ok {
		sf.Kind = k
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		if len(jsonFields(t)) == 0 {
			sf.Kind = KindOpaque
			return
		}
		sf.Kind = KindObject
		sf.Fields = w.structFields(sf.Path, t, pol)
	case reflect.Map:
		sf.Kind = KindMap
		sf.Elem, sf.Fields = w.elem(sf.Path+".*", t.Elem(), pol)
	case reflect.Slice, reflect.Array:
		sf.Kind = KindList
		sf.Elem, sf.Fields = w.elem(sf.Path+"[]", t.Elem(), pol)
	default:
		sf.Kind = scalarKind(t)
	}
}

// elem is a map's value or a list's item: its kind and, for a struct, its
// fields at prefix.
func (w *settingsWalker) elem(prefix string, t reflect.Type, pol Policy) (FieldKind, []SettingsField) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if k, ok := specialKind(t); ok {
		return k, nil
	}
	switch t.Kind() {
	case reflect.Struct:
		if len(jsonFields(t)) == 0 {
			return KindOpaque, nil
		}
		return KindObject, w.structFields(prefix, t, pol)
	case reflect.Map:
		return KindMap, nil
	case reflect.Slice, reflect.Array:
		return KindList, nil
	}
	return scalarKind(t), nil
}

func scalarKind(t reflect.Type) FieldKind {
	switch t.Kind() {
	case reflect.String:
		return KindString
	case reflect.Bool:
		return KindBool
	case reflect.Float32, reflect.Float64:
		return KindNumber
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return KindInt
	}
	return KindOpaque
}

func cloneSettingsFields(in []SettingsField) []SettingsField {
	if in == nil {
		return nil
	}
	out := make([]SettingsField, len(in))
	for i, f := range in {
		f.Policy.Scopes = append(Scopes(nil), f.Policy.Scopes...)
		f.Fields = cloneSettingsFields(f.Fields)
		out[i] = f
	}
	return out
}

// KeyPolicy is the policy of a flat key (docs/configuration-model.md §5): the
// key's segments walked down the tagged fields, a map's entry name any name
// ("*" included), "<list>[]" a list's item, any path below a value with a JSON
// form of its own (a model's options, a prompt's value, a capability's policy)
// that value's policy. ok is false for a key the configuration has no field
// for. actor.<name>.<path> is an actor's key, with the actor section's policy;
// a component's key is its section's (ComposeSettings). A nil walk is the
// kernel's.
func (w *SettingsWalk) KeyPolicy(key string) (Policy, bool) {
	f, ok := w.FieldAt(key)
	if !ok {
		return Policy{}, false
	}
	return f.Policy, true
}

// FieldAt is the field a flat key or a schema path lands on (KeyPolicy's
// walk): for a map's entry with no fields of its own, or a path below an opaque
// value, the field that holds it.
func (w *SettingsWalk) FieldAt(key string) (SettingsField, bool) {
	segs, err := SplitKey(key)
	if err != nil {
		return SettingsField{}, false
	}
	f, ok := settingsFieldAt(w.or().fields, segs)
	if !ok {
		return SettingsField{}, false
	}
	return cloneSettingsFields([]SettingsField{f})[0], true
}

func settingsFieldAt(fields []SettingsField, segs []string) (SettingsField, bool) {
	seg := segs[0]
	item := strings.HasSuffix(seg, "[]") && len(seg) > 2
	if item {
		seg = strings.TrimSuffix(seg, "[]")
	}
	for _, f := range fields {
		if f.Name != seg {
			continue
		}
		rest := segs[1:]
		switch {
		case item && f.Kind != KindList:
			return SettingsField{}, false
		case item:
			return below(f, f.Elem, rest)
		case len(rest) == 0:
			return f, true
		case f.Kind == KindObject:
			return settingsFieldAt(f.Fields, rest)
		case f.Kind == KindMap:
			// rest[0] is the entry's name
			return below(f, f.Elem, rest[1:])
		case f.Kind == KindOpaque:
			return f, true
		}
		return SettingsField{}, false
	}
	return SettingsField{}, false
}

// below is the field at rest under a map's entry or a list's item of f, whose
// kind is elem.
func below(f SettingsField, elem FieldKind, rest []string) (SettingsField, bool) {
	switch {
	case len(rest) == 0:
		return f, true
	case elem == KindObject && len(f.Fields) > 0:
		return settingsFieldAt(f.Fields, rest)
	case elem == KindOpaque, elem == KindObject, elem == KindMap:
		// a value with a JSON form of its own, a map in a map (a model's
		// options: API, then field), or a struct met again inside itself (a
		// fallback is a model config): its policy holds below it
		return f, true
	}
	return SettingsField{}, false
}

// KeyAppCaps is the app's caps, the first key a session may be given
// (scope app|actor|session): its session level is the open's settings and
// the caps verb (PUT /v1/apps/{app}/sessions/{id}/caps).
const KeyAppCaps = "app.caps"

// SessionSettings is the configuration a session was given at its open, by
// flat key (docs/configuration-model.md §5, the session level): only keys whose
// scopes allow LevelSession (CheckSessionSettings). Pinned on the session
// (SessionParams.Settings) and read through Resolve.
type SessionSettings map[string]json.RawMessage

// CheckSession refuses a session's settings that name a key the
// configuration has no field for (unknown_key) or whose scopes do not allow
// the session level (scope): req.invalid.params, one detail per key, its field
// settings.<key>, its value the key's scopes.
func (w *SettingsWalk) CheckSession(s SessionSettings) error {
	var details []Detail
	for _, key := range sortedKeys(s) {
		pol, ok := w.KeyPolicy(key)
		raw := bytes.TrimSpace(s[key])
		switch {
		case !ok:
			details = append(details, FieldDetail("settings."+key, "unknown_key", fmt.Sprintf("the configuration has no key %s", key)))
		case !pol.Scopes.Allows(LevelSession):
			details = append(details, Detail{Field: "settings." + key, Code: "scope", Value: pol.Scopes.String(),
				Message: fmt.Sprintf("%s may be set at %s, not at a session's open", key, pol.Scopes)})
		case len(raw) == 0 || string(raw) == "null" || !json.Valid(raw):
			details = append(details, FieldDetail("settings."+key, "format.json", "a session's setting is a JSON value"))
		}
	}
	if len(details) > 0 {
		return Invalid("the session's settings name keys a session may not set", details...)
	}
	return nil
}

// Resolve is the precedence of docs/configuration-model.md §1 as code: the
// value of key for the actor named (actor "": none) in a session given
// session's settings, over cfg, the effective configuration. The session's
// value when the key allows LevelSession and one was given; else
// ActorKey(actor, key) when the key allows LevelActor and cfg sets it; else cfg's value; else nil, the zero
// value (from ""). from names the level the value came from: LevelSession,
// LevelActor, or LevelApp (the effective configuration: its three documents
// merged, the environment's included). A key the configuration has no field
// for resolves to nil.
func (w *SettingsWalk) Resolve(cfg *AppSettings, actor string, session SessionSettings, key string) (json.RawMessage, Level) {
	pol, ok := w.KeyPolicy(key)
	if !ok {
		return nil, ""
	}
	if pol.Scopes.Allows(LevelSession) {
		if v := flatValue(session, key); v != nil {
			return v, LevelSession
		}
	}
	var doc map[string]json.RawMessage
	if cfg != nil {
		raw, err := json.Marshal(cfg)
		if err == nil {
			doc, _ = Flatten(raw)
		}
	}
	if actor != "" && pol.Scopes.Allows(LevelActor) {
		if v := flatValue(doc, ActorKey(actor, key)); v != nil {
			return v, LevelActor
		}
	}
	if v := flatValue(doc, key); v != nil {
		return v, LevelApp
	}
	return nil, ""
}

// ActorKey is an actor's override of key, the actor level's flat key:
// actor.<actor>.<path>, path the key without its app. prefix for an app-wide
// key (app.lifetime: actor.<actor>.lifetime), the whole key for a component's
// (coding.check.go: actor.<actor>.coding.check.go).
func ActorKey(actor, key string) string {
	if path, ok := strings.CutPrefix(key, "app."); ok {
		return JoinKey("actor", actor) + "." + path
	}
	return JoinKey("actor", actor) + "." + key
}

// ResolveInto is Resolve decoded into dst (left alone at the zero value).
func (w *SettingsWalk) ResolveInto(cfg *AppSettings, actor string, session SessionSettings, key string, dst any) (Level, error) {
	v, from := w.Resolve(cfg, actor, session, key)
	if v == nil {
		return "", nil
	}
	if err := json.Unmarshal(v, dst); err != nil {
		return from, Invalid(fmt.Sprintf("%s does not decode", key), FieldDetail(key, "format.json", err.Error()))
	}
	return from, nil
}

// flatValue is the value at key among flat keys: the key's own, an object of
// the keys under it, or the part of a key above it that the key names; nil
// when none holds it (or it is null).
func flatValue(keys map[string]json.RawMessage, key string) json.RawMessage {
	if len(keys) == 0 {
		return nil
	}
	if v, ok := keys[key]; ok {
		if t := bytes.TrimSpace(v); len(t) == 0 || string(t) == "null" {
			return nil
		}
		return v
	}
	under := map[string]json.RawMessage{}
	for k, v := range keys {
		if rest, ok := strings.CutPrefix(k, key+"."); ok {
			under[rest] = v
		}
	}
	if len(under) > 0 {
		doc, err := Unflatten(under)
		if err != nil {
			return nil
		}
		return doc
	}
	segs, err := SplitKey(key)
	if err != nil {
		return nil
	}
	for i := len(segs) - 1; i > 0; i-- {
		v, ok := keys[JoinKey(segs[:i]...)]
		if !ok {
			continue
		}
		var node any
		if json.Unmarshal(v, &node) != nil {
			return nil
		}
		for _, s := range segs[i:] {
			m, ok := node.(map[string]any)
			if !ok {
				return nil
			}
			node = m[s]
		}
		if node == nil {
			return nil
		}
		out, err := json.Marshal(node)
		if err != nil {
			return nil
		}
		return out
	}
	return nil
}

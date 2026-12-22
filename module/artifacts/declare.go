package artifacts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
)

// Across is how far an instance reaches: its session, every session of
// its partition, every session of the app.
type Across string

const (
	AcrossSession   Across = "session"
	AcrossPartition Across = "partition"
	AcrossApp       Across = "app"
)

// Agents is a kind's agents axis: which agents of the sessions it reaches
// see it. "self" (the writing agent only), "subtree" (a spawn group: a
// root and its children), "all" (the default), or a list of definition
// names (today's narrator group, `agents: ['table', 'whisper']`). It
// travels as one of the three words or a list.
type Agents struct {
	Among       string   // self | subtree | all; "" with Definitions
	Definitions []string // the definitions that see it, when listed
}

// The agents axis words.
const (
	AmongSelf    = "self"
	AmongSubtree = "subtree"
	AmongAll     = "all"
)

// MarshalJSON writes the word or the list.
func (a Agents) MarshalJSON() ([]byte, error) {
	if len(a.Definitions) > 0 {
		return json.Marshal(a.Definitions)
	}
	if a.Among == "" {
		return []byte(`"all"`), nil
	}
	return json.Marshal(a.Among)
}

// UnmarshalJSON reads a word or a list of definition names.
func (a *Agents) UnmarshalJSON(raw []byte) error {
	*a = Agents{}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		a.Among = s
		return nil
	}
	if err := json.Unmarshal(raw, &a.Definitions); err != nil {
		return fmt.Errorf("agents is self, subtree, all or a list of definition names")
	}
	return nil
}

// Kind is one kind the bundle declares. Structured (with a Schema) it
// holds one JSON value, validated on every write and updated by merge
// patch; otherwise it holds text or bytes of Mime (default text/markdown),
// replaced whole. Across and Agents say which sessions and which of their
// agents see it (defaults: session, all). Every kind's instances may have
// an owner (its creator; access.go), so a kind says nothing of owners; what
// a participant may do is the actions its role is granted and what it owns.
type Kind struct {
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Mime        string          `json:"mime,omitempty"`
	Across      Across          `json:"across,omitempty"`
	Agents      Agents          `json:"agents"`
	Search      string          `json:"search,omitempty"` // none | lexical | hybrid (runs lexical)
}

// Structured reports a kind with a schema.
func (k Kind) Structured() bool {
	s := bytes.TrimSpace(k.Schema)
	return len(s) > 0 && !bytes.Equal(s, []byte("null"))
}

// ContentMime is the mime of the kind's versions.
func (k Kind) ContentMime() string {
	switch {
	case k.Structured():
		return "application/json"
	case k.Mime != "":
		return k.Mime
	}
	return "text/markdown"
}

// Reach is the kind's across, defaulted.
func (k Kind) Reach() Across {
	if k.Across == "" {
		return AcrossSession
	}
	return k.Across
}

// Among is the kind's agents word, defaulted ("" when it lists
// definitions).
func (k Kind) Among() string {
	if len(k.Agents.Definitions) > 0 {
		return ""
	}
	if k.Agents.Among == "" {
		return AmongAll
	}
	return k.Agents.Among
}

// Searchable reports a kind search reaches (lexical or hybrid).
func (k Kind) Searchable() bool { return k.Search == "lexical" || k.Search == "hybrid" }

// Decl is the module's declaration (uses.artifacts): the kinds.
type Decl struct {
	Kinds map[string]Kind `json:"kinds"`
}

// KindNames is the declared kinds, sorted.
func (d Decl) KindNames() []string {
	out := make([]string, 0, len(d.Kinds))
	for k := range d.Kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DeclOf decodes a declaration the module accepted.
func DeclOf(raw json.RawMessage) Decl {
	var d Decl
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &d)
	}
	if d.Kinds == nil {
		d.Kinds = map[string]Kind{}
	}
	return d
}

// ParseDecl checks a declaration: null (the module with no kinds: search
// and read over the reference files only) or {kinds: {<kind>: {...}}}.
// Every problem is a field detail (kinds.<kind>.<field>).
func ParseDecl(raw json.RawMessage) (Decl, error) {
	d := Decl{Kinds: map[string]Kind{}}
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return d, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return Decl{}, domain.Invalid("uses.artifacts is { kinds: { <kind>: { ... } } }", domain.FieldDetail("", "format", err.Error()))
	}
	var details []domain.Detail
	for k := range top {
		if k != "kinds" {
			details = append(details, domain.FieldDetail(k, "unknown_option", fmt.Sprintf("%q: the declaration takes kinds", k)))
		}
	}
	var kinds map[string]json.RawMessage
	if raw, ok := top["kinds"]; ok {
		if err := json.Unmarshal(raw, &kinds); err != nil {
			details = append(details, domain.FieldDetail("kinds", "format", "kinds is { <kind>: { ... } }"))
		}
	}
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		f := "kinds." + name
		k, ds := parseKind(f, kinds[name])
		details = append(details, ds...)
		if !ValidKind(name) {
			details = append(details, domain.FieldDetail(f, "format.kind", "a kind is a lower-case letter then up to 31 of a-z, 0-9, _ and -, and not docs"))
		}
		d.Kinds[name] = k
	}
	if len(details) > 0 {
		return Decl{}, domain.Invalid("the artifacts declaration is not valid", details...)
	}
	return d, nil
}

var kindKeys = []string{"description", "schema", "mime", "across", "agents", "search"}

func parseKind(f string, raw json.RawMessage) (Kind, []domain.Detail) {
	var details []domain.Detail
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Kind{}, []domain.Detail{domain.FieldDetail(f, "format", "a kind is declared with an object ({} for a text kind)")}
	}
	for key := range fields {
		if !slices.Contains(kindKeys, key) {
			msg := fmt.Sprintf("%q is not a kind option (%s)", key, strings.Join(kindKeys, ", "))
			switch key {
			case "participants":
				msg = "participants is gone: grant artifacts.read / artifacts.write / artifacts.create (optionally :<kind>) to roles with may"
			case "owner":
				msg = "owner is gone: on every kind, whoever creates an instance owns it; grant artifacts.create (optionally :<kind>) to the roles that make their own"
			}
			details = append(details, domain.FieldDetail(f+"."+key, "unknown_option", msg))
		}
	}
	var k Kind
	if err := json.Unmarshal(raw, &k); err != nil {
		return Kind{}, append(details, domain.FieldDetail(f, "format", err.Error()))
	}
	switch k.Across {
	case "", AcrossSession, AcrossPartition, AcrossApp:
	default:
		details = append(details, domain.FieldDetail(f+".across", "enum", fmt.Sprintf("across %q: want session, partition or app", k.Across)))
	}
	switch {
	case len(k.Agents.Definitions) > 0:
		for _, def := range k.Agents.Definitions {
			if !kindRE.MatchString(def) && !validDefinition(def) {
				details = append(details, domain.FieldDetail(f+".agents", "format", fmt.Sprintf("%q is not a definition name", def)))
			}
		}
	default:
		switch k.Agents.Among {
		case "", AmongAll:
		case AmongSelf, AmongSubtree:
			if k.Reach() != AcrossSession {
				details = append(details, domain.FieldDetail(f+".agents", "enum", fmt.Sprintf("agents %s names agents of one session; it cannot cross a %s", k.Agents.Among, k.Reach())))
			}
		default:
			details = append(details, domain.FieldDetail(f+".agents", "enum", fmt.Sprintf("agents %q: want self, subtree, all or a list of definition names (a bundle group is now that list)", k.Agents.Among)))
		}
	}
	if k.Structured() {
		if err := jsonschema.Check(k.Schema); err != nil {
			details = append(details, domain.FieldDetail(f+".schema", "format.schema", err.Error()))
		}
		if k.Mime != "" && k.Mime != "application/json" {
			details = append(details, domain.FieldDetail(f+".mime", "not_applicable", "a structured kind holds application/json"))
		}
	}
	switch k.Search {
	case "", "none", "lexical", "hybrid":
	default:
		details = append(details, domain.FieldDetail(f+".search", "enum", fmt.Sprintf("search %q: want none, lexical or hybrid", k.Search)))
	}
	return k, details
}

// validDefinition is a definition name as the manifest names agents.
func validDefinition(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// ---- an actor's configuration -----------------------------------------------------------------

// Config is an actor's own configuration of the module: the kinds it
// reads (and pins and searches), the ones it may write, and its pin bound
// (`.artifacts(['sheet', 'handout'], { write: ['sheet'], maxPins })`), on
// the agent row's modules under "artifacts". The reference files' search
// is the docs host module's configuration (`.docs({ search, paths })`).
type Config struct {
	Kinds   []string `json:"kinds"`
	Write   []string `json:"write,omitempty"`
	MaxPins int      `json:"max_pins,omitempty"`
}

// ConfigOf is an actor's configuration of the module, and whether it has
// one.
func ConfigOf(modules map[string]json.RawMessage) (Config, bool) {
	raw, ok := modules[Name]
	if !ok {
		return Config{}, false
	}
	var c Config
	if json.Unmarshal(raw, &c) != nil {
		return Config{}, false
	}
	return c, true
}

// Reads reports a kind the actor lists.
func (c Config) Reads(kind string) bool { return slices.Contains(c.Kinds, kind) }

// Writes reports a kind the actor may write.
func (c Config) Writes(kind string) bool { return slices.Contains(c.Write, kind) && c.Reads(kind) }

// Pins is the pin bound, defaulted.
func (c Config) Pins() int {
	if c.MaxPins > 0 {
		return c.MaxPins
	}
	return DefaultMaxPins
}

// docsConfig is the docs host module's configuration
// (`.docs({ search: true, paths })`).
type docsConfig struct {
	Search bool     `json:"search"`
	Paths  []string `json:"paths,omitempty"`
}

func docsOf(modules map[string]json.RawMessage) (docsConfig, bool) {
	raw, ok := modules[domain.ModuleDocs]
	if !ok {
		return docsConfig{}, false
	}
	var c docsConfig
	if json.Unmarshal(raw, &c) != nil || !c.Search {
		return docsConfig{}, false
	}
	return c, true
}

// ---- caps -------------------------------------------------------------------------------------

// Caps: a version's bytes and a scope's live names of one kind. Settings
// may change both per kind (domain.AppSettings.Artifacts).
const (
	DefaultMaxBytesStructured = 256 << 10
	DefaultMaxBytesText       = 2 << 20
	DefaultMaxCount           = 1000
)

// LimitsFor is the kind's caps under settings (nil: the defaults).
func (k Kind) LimitsFor(name string, settings map[string]domain.ArtifactLimits) domain.ArtifactLimits {
	out := domain.ArtifactLimits{MaxBytes: DefaultMaxBytesText, MaxCount: DefaultMaxCount}
	if k.Structured() {
		out.MaxBytes = DefaultMaxBytesStructured
	}
	if s, ok := settings[name]; ok {
		if s.MaxBytes > 0 {
			out.MaxBytes = s.MaxBytes
		}
		if s.MaxCount > 0 {
			out.MaxCount = s.MaxCount
		}
	}
	return out
}

// checkContent checks content for kind: a structured kind's must be one
// JSON value its schema admits (details name the fields); a text kind's
// anything. The size cap is the caller's.
func checkContent(kind string, k Kind, content []byte) error {
	if len(content) == 0 {
		return &domain.Error{Code: CodeContent, Reason: kind + ": the content is empty", Details: []domain.Detail{domain.FieldDetail("content", "required", "content is required")}}
	}
	if !k.Structured() {
		return nil
	}
	if !json.Valid(content) {
		return &domain.Error{Code: CodeContent, Reason: kind + " is structured: its content is one JSON value", Details: []domain.Detail{domain.FieldDetail("content", "format.json", "not JSON")}}
	}
	if ps := jsonschema.Validate(k.Schema, content); len(ps) > 0 {
		msgs := make([]string, 0, len(ps))
		ds := make([]domain.Detail, 0, len(ps))
		for _, p := range ps {
			msgs = append(msgs, p.Message)
			ds = append(ds, domain.FieldDetail(p.Field, p.Code, p.Message))
		}
		return &domain.Error{Code: CodeContent, Reason: kind + " does not fit its schema: " + strings.Join(msgs, "; "), Details: ds}
	}
	return nil
}

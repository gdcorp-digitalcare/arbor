package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Manifest is the declarative part of a bundle: the app's forest and agent
// definitions. The compiled JS artifact is the other part.
//
// Labels is the app's label schema (docs/model.md §5): every label a session
// of this app may carry, keyed by label name. It is closed: CreateSession
// rejects any label that is not declared here, so an app with no labels
// section (or an empty one) accepts no labels at all. Only declared labels
// become session.label.<k> telemetry facets.
// Manifest v2: agent definitions, the wiring between them (carried as host
// modules on each agent), the roots, the session declaration (its roles,
// its partition and the roots it exposes), and three typed declarations —
// labels the bundle sets or indexes, vars that settings must supply,
// inputs the caller supplies at session creation. Who holds which role
// (the role map) is NOT in the bundle; it is AppSettings.
type Manifest struct {
	App string `json:"app"`
	// Summary is the app in one line of plain text (bundle({ summary })):
	// what the console's lists and the app's overview say of it; at most
	// MaxAppSummary characters, no line break. Optional: a reader falls
	// back to the About's first sentence.
	Summary string   `json:"summary,omitempty"`
	Roots   []string `json:"roots"` // agent names booted at session start
	// Session is how the app's sessions are made (docs/2026-11-06-design-exposure.md
	// D2): the roles and their seats, the partition, and the roots the
	// outside may reach.
	Session SessionDecl          `json:"session"`
	Agents  map[string]AgentDef  `json:"agents"`
	Labels  map[string]LabelSpec `json:"labels,omitempty"`
	// Vars is what the bundle reads from settings: the label spec
	// vocabulary plus, for a var only, a default (LabelSpec.Default). A var
	// with a default is optional (settings override it); a var without one
	// is required (VarRequired) and blocks a revision publish and a session
	// creation until settings set it (model.md §6 "Builds, releases,
	// revisions", "Defaults in the bundle").
	Vars   map[string]LabelSpec `json:"vars,omitempty"`
	Inputs map[string]LabelSpec `json:"inputs,omitempty"` // caller-supplied at session creation
	// Models is the model roles the bundle declares (`fast`, `smart`):
	// an agent names a role (AgentDef.Model), never an endpoint, and
	// settings map roles to concrete configs (AppSettings.Models). A role
	// settings leave unmapped falls back to its declared Default role,
	// then to the app's model, then to the node's base: a bundle with roles
	// runs on a node that maps none.
	Models map[string]ModelRole `json:"models,omitempty"`
	// Imports is the host modules (arbor:*) the bundle imports, sorted,
	// recorded by the build at the bundle level: imports are module-level in
	// the bundle, so which agent uses one is not derivable. A module that
	// needs a grant (HostModuleNeedsGrant) must be granted by settings.
	Imports []string `json:"imports,omitempty"`
	// Prompts is every prompt the bundle uses, each naming its source
	// (file, store, service) and, for store and service, the ref (a tag or
	// v<N>) CreateSession resolves and pins into the session
	// (SessionParams.Prompts, by "<source>:<id>"): the SDK collects
	// fromPrompt() instructions and .prompts() declarations here. One ref
	// per source and id. PromptDecls is the union with the instructions'
	// references that a session pins (domain/prompt.go).
	Prompts []PromptDecl `json:"prompts,omitempty"`
	// PromptFiles is the prompts shipped with the bundle, id -> text: the
	// build reads prompts/<id>.md from the source dir. A file reference
	// ("prompt:file:<id>") resolves against these and nothing else.
	PromptFiles map[string]string `json:"prompt_files,omitempty"`
	// Skills is the bundle's skills (model.md §6 "Skills"), by name: a
	// description, a declared prompt, the tools the skill brings. An agent
	// lists the ones it may load (AgentDef.Skills).
	Skills map[string]SkillDecl `json:"skills,omitempty"`
	// DocFiles is the reference files shipped with the bundle, path ->
	// text: the build reads docs/**/*.md and docs/**/*.txt from the app
	// directory (paths relative to it, "docs/rules/combat.md"), versioned
	// with the release like prompt files, at most MaxDocFilesBytes in all.
	// search and read reach them (the docs module).
	DocFiles map[string]string `json:"doc_files,omitempty"`
	// Uses is the resource modules the app uses (docs/2026-10-04-design-resource.md
	// §2), by module name, each with its declaration: what the module's
	// Declare checks when the bundle is published (a node without the
	// module refuses the publish) and what a session pins. A role grants
	// the actions the modules add with ParticipantRole.May.
	Uses map[string]json.RawMessage `json:"uses,omitempty"`
	// Peers is the declared edges between roots (PeerEdge): each is an
	// address grant on the sender's row, made when the session opens.
	Peers []PeerEdge `json:"peers,omitempty"`
	// HTTP is the outbound endpoints the bundle calls through arbor:http
	// (docs/2026-10-10-design-http.md §2), by name: where, how its credential rides,
	// which hosts and methods; never a secret. Settings give each its
	// environment's values (AppSettings.HTTP).
	HTTP map[string]HTTPEndpointDecl `json:"http,omitempty"`
	// Schedules is the app's schedules (docs/2026-10-04-design-resource.md §6), by
	// name: what each posts and where; never when (the environment's
	// setting, AppSettings.Schedules). Not pinned on a session: a schedule
	// is the app's and its environment's.
	Schedules map[string]ScheduleDecl `json:"schedules,omitempty"`
}

// MaxAppSummary is the characters an app's declared summary may hold
// (Manifest.Summary).
const MaxAppSummary = 160

// Label value types. Labels travel as strings on every interface; the type
// constrains the string's shape: "true"/"false" for boolean, a base-10
// integer for integer.
const (
	LabelString  = "string"
	LabelBoolean = "boolean"
	LabelInteger = "integer"
)

// LabelSpec declares one label. Enum and Pattern (RE2) apply to string labels
// only; MaxLength bounds the wire string of any type. Mutable keys may change
// after creation through the labels module; Required keys must be present at
// creation.
type LabelSpec struct {
	Type      string   `json:"type"`
	Enum      []string `json:"enum,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
	Mutable   bool     `json:"mutable,omitempty"`
	Required  bool     `json:"required,omitempty"`
	// Default is a var's value when settings set none, as its wire string
	// ("true", "42"); vars only. A var with a default is optional; one
	// without is required (VarRequired). A manifest may spell it as a JSON
	// boolean or number of the var's type; it is read as the wire string.
	Default *string `json:"default,omitempty"`
	// Description is what the declaration is for, shown to the operator.
	Description string `json:"description,omitempty"`

	re *regexp.Regexp // Pattern compiled by ParseManifest; Check compiles lazily otherwise
}

// UnmarshalJSON accepts the shorthand of a bare type ("string") for
// {"type": "string"} and a default spelled as a JSON boolean or number.
func (s *LabelSpec) UnmarshalJSON(raw []byte) error {
	var short string
	if json.Unmarshal(raw, &short) == nil {
		*s = LabelSpec{Type: short}
		return nil
	}
	type plain LabelSpec
	var wire struct {
		plain
		Default json.RawMessage `json:"default,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	*s = LabelSpec(wire.plain)
	s.Default = nil
	if len(wire.Default) > 0 && string(wire.Default) != "null" {
		var str string
		if json.Unmarshal(wire.Default, &str) == nil {
			s.Default = &str
		} else {
			var b bool
			var n json.Number
			switch {
			case json.Unmarshal(wire.Default, &b) == nil:
				v := strconv.FormatBool(b)
				s.Default = &v
			case json.Unmarshal(wire.Default, &n) == nil:
				v := n.String()
				s.Default = &v
			default:
				return fmt.Errorf("default must be a string, boolean or number")
			}
		}
	}
	return nil
}

// VarRequired reports whether a var must be set by settings: it has no
// default. (A var's own required flag adds nothing: without a default it
// is required anyway, and with one it is satisfied.)
func (s LabelSpec) VarRequired() bool { return s.Default == nil }

// Var sources (VarRequirement.Source): where a session's value comes from.
const (
	VarFromSettings = "settings"
	VarFromDefault  = "default"
)

// ResolveVars is the value of every declared var a session pins: the
// settings' value, else the bundle's default; a required var settings do
// not set is absent (CheckCrashRisk refuses that before a session pins it).
func ResolveVars(m Manifest, s AppSettings) map[string]string {
	vars := make(map[string]string, len(m.Vars))
	for k, spec := range m.Vars {
		if v, ok := s.Vars[k]; ok {
			vars[k] = v
		} else if spec.Default != nil {
			vars[k] = *spec.Default
		}
	}
	return vars
}

// Check tests a wire value against the spec. It reports the first violation
// as a detail code (format.<type>, enum, pattern, max_length) with a plain
// language message. Presence and emptiness are the caller's concern.
func (s LabelSpec) Check(value string) (ok bool, code, message string) {
	switch s.Type {
	case LabelBoolean:
		if value != "true" && value != "false" {
			return false, "format.boolean", `must be "true" or "false"`
		}
	case LabelInteger:
		if _, err := strconv.ParseInt(value, 10, 64); err != nil {
			return false, "format.integer", "must be a base-10 integer"
		}
	}
	if len(s.Enum) > 0 && !contains(s.Enum, value) {
		return false, "enum", "must be one of: " + strings.Join(s.Enum, ", ")
	}
	if s.Pattern != "" {
		re := s.re
		if re == nil {
			compiled, err := regexp.Compile(s.Pattern)
			if err != nil {
				return false, "pattern", "pattern does not compile: " + err.Error()
			}
			re = compiled
		}
		if !re.MatchString(value) {
			return false, "pattern", "must match " + s.Pattern
		}
	}
	if s.MaxLength > 0 && len(value) > s.MaxLength {
		return false, "max_length", fmt.Sprintf("at most %d bytes; got %d", s.MaxLength, len(value))
	}
	return true, "", ""
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// validateSpecs checks a spec schema (labels, vars, or inputs; section names
// it in details) itself: a known type, enum and pattern on strings only, a
// compilable pattern, a positive max length. Compiled patterns are cached on
// the spec. Details are ordered by key.
func validateSpecs(section string, specs map[string]LabelSpec) []Detail {
	var details []Detail
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "" {
			details = append(details, FieldDetail(section, "empty_key", section+" names must not be empty"))
			continue
		}
		s := specs[k]
		field := section + "." + k
		switch s.Type {
		case "":
			details = append(details, FieldDetail(field+".type", "required", "type is required"))
		case LabelString:
			for _, v := range s.Enum {
				if v == "" {
					details = append(details, FieldDetail(field+".enum", "empty_value", "enum values must not be empty"))
					break
				}
			}
			if s.Pattern != "" {
				re, err := regexp.Compile(s.Pattern)
				if err != nil {
					details = append(details, FieldDetail(field+".pattern", "format.regexp", err.Error()))
				} else {
					s.re = re
					specs[k] = s
				}
			}
		case LabelBoolean, LabelInteger:
			if len(s.Enum) > 0 {
				details = append(details, FieldDetail(field+".enum", "not_applicable", "enum applies to string specs only"))
			}
			if s.Pattern != "" {
				details = append(details, FieldDetail(field+".pattern", "not_applicable", "pattern applies to string specs only"))
			}
		default:
			details = append(details, FieldDetail(field+".type", "unknown_type", fmt.Sprintf("unknown type %q; want string, boolean, or integer", s.Type)))
		}
		if s.MaxLength < 0 {
			details = append(details, FieldDetail(field+".max_length", "range", "max_length must be greater than 0"))
		}
		if s.Default != nil {
			if section != "vars" {
				details = append(details, FieldDetail(field+".default", "not_applicable", "a default applies to vars only"))
			} else if ok, code, msg := specs[k].Check(*s.Default); !ok {
				details = append(details, FieldDetail(field+".default", "default."+code, fmt.Sprintf("default %q does not fit the var's own spec: %s", *s.Default, msg)))
			}
		}
	}
	return details
}

// AgentDef is one agent definition. Modules is Record<ModuleName, config>;
// the runtime reads only the host modules (see modules.go). Instructions may
// be a literal or a reference resolved at session creation: "var:NAME" reads
// the pinned var, "prompt:ID" resolves through the prompt service.
type AgentDef struct {
	// Kind is what the definition is (docs/2026-10-04-design-kernel.md §9):
	// DefinitionActor, whose receive is the bundle's own function over its
	// state and a batch of messages, or DefinitionAgent (or absent), whose
	// receive is the model loop. An actor carries none of the loop's
	// configuration (agentOnly).
	Kind string `json:"kind,omitempty"`
	// Relay says the definition is a relay (the SDK's relay(), docs/model.md
	// §3 "The relay"): an actor whose receive, shipped with the SDK,
	// re-emits each message it receives to the audience the message calls
	// for. The surfaces name it (a session's agents, a parent's view of a
	// child), a spawn exposes it unless the parent says otherwise, the role
	// map's roles it admits reach a spawned one, and the outbox read shows a
	// post to it to its poster alone; the kernel reads nothing from it.
	// RelayKinds is its declared kinds and their audiences, for the build's
	// lint (relay/undeclared-role).
	Relay      bool                 `json:"relay,omitempty"`
	RelayKinds map[string]RelayKind `json:"relay_kinds,omitempty"`
	// Workspace says the definition is the SDK's workspace
	// (docs/2026-11-09-design-coding-tools.md §1): an actor whose receive, shipped
	// with the SDK, performs the coding module's operations on a clone of a
	// repository. The surfaces name it; the kernel reads nothing from it. A
	// bundle with one declares uses.coding.
	Workspace    bool   `json:"workspace,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	// Model is the model role the agent runs on (Manifest.Models); empty:
	// the app's model, else the node's base.
	Model        string                     `json:"model,omitempty"`
	Defaults     json.RawMessage            `json:"defaults,omitempty"` // a ModelConfig on the wire; see ModelDefaults
	Modules      map[string]json.RawMessage `json:"modules"`
	InitialState json.RawMessage            `json:"initial_state,omitempty"`
	// Participants is the roles a root admits (talk to it, hooks see them
	// in ctx.participants); absent: [the principal role] (AdmittedRoles).
	Participants []string `json:"participants,omitempty"`
	// Instance is a root's route mode (model.md §4 "Route modes"):
	// "singleton" (or absent: one row, made with the session),
	// "participant", "role", "label:<key>" (one row per key, made on
	// demand) or "key" (one row per key chosen at its open; InstanceMode).
	Instance string `json:"instance,omitempty"`
	// Principal is who a root's rows act for (docs/2026-11-10-design-connections.md
	// §1): "app" (or absent) or "opener", the participant whose arrival
	// created the row (RootPrincipal). A child's is its spawn's.
	Principal string `json:"principal,omitempty"`
	// Skills is the skills the agent may load (Manifest.Skills), each
	// optionally loaded at start; MaxSkills bounds how many are loaded at
	// once (0 = DefaultMaxSkills).
	Skills    []AgentSkill `json:"skills,omitempty"`
	MaxSkills int          `json:"max_skills,omitempty"`
	// EndsSession says the root may end its own session from inside a turn
	// (model.md §7.5: ctx.endSession, the agent's end_session tool): every
	// live actor of the session is terminated and the session closes with
	// the outcome the root states. Off by default; a root's only. The
	// session's open grants the row AddressEndSession (RootGrants).
	EndsSession bool `json:"ends_session,omitempty"`
	// ClientTools is the client tools the definition offers (the SDK's
	// clientTool(), model.md §7.3c), as the build records them for the
	// contract (ContractOf): what a client must answer. The loop reads the
	// tools from the bundle, not from here.
	ClientTools []ClientToolDecl `json:"client_tools,omitempty"`
	// ToolRetry is the retry each of the agent's tools declares beside
	// itself (the SDK's ToolDef.retry, toolretry.go), by tool name: a base
	// tool's or that of a skill's tool the agent may load. A tool not named
	// is called once. Checked here at build; the loop reads the retry with
	// the bundle's tools.
	ToolRetry map[string]ToolRetry `json:"tool_retry,omitempty"`
	// ToolOutput is the output schema each of the agent's tools declares
	// beside its params (the SDK's ToolDef.output, docs/2026-10-21-design-eval.md
	// §5.6), by tool name, as ToolRetry is: checked at build against the
	// node's JSON Schema subset; the loop reads it with the bundle's tools
	// (LoopTool.Output) and holds every result to it.
	ToolOutput map[string]json.RawMessage `json:"tool_output,omitempty"`
	// ToolAnnotations is what each of the agent's tools declares a call of
	// it does (the SDK's ToolDef.annotations: readOnly, idempotent,
	// destructive, and interrupted, what a resume does with a call of it
	// in flight), by tool name, as ToolRetry is: checked here at build
	// (ToolAnnotationDetails); the loop reads them with the bundle's tools
	// (LoopTool.Annotations), so the resume rule, the cycle guard and a
	// fork treat a script tool as they treat any other.
	ToolAnnotations map[string]ToolAnnotations `json:"tool_annotations,omitempty"`
	// MockTools names the agent's mock tools: an output schema and no
	// handler (LoopTool.Mock), answered by the model where the
	// environment's tools.mock is generate and refused where it is refuse
	// (MockToolDetails).
	MockTools []string `json:"mock_tools,omitempty"`
	// ToolParams is the agent's own tools (a tool of its modules, a client
	// tool among them, or of a skill it may load), by name, each with its
	// parameters' names (its params schema's properties), as the build
	// records them: what the configuration's tool.{name} keys and an
	// overlay's may name (Manifest.BundleTools).
	ToolParams map[string][]string `json:"tool_params,omitempty"`
	// Reply is the agent's typed final reply (reply.go, the SDK's
	// agent(...).reply(schema)): the schema the loop holds its final reply
	// to and the retries a reply that breaks it may cost. Nil: the reply
	// is text. A root's or a child's alike; part of the contract
	// (Contract.Replies).
	Reply *ReplyDecl `json:"reply,omitempty"`
	// Describe is what the definition says of itself to the edges (the
	// SDK's .describe(), describe.go): a card's skill, the generated
	// package's documentation, the console's actor view. Nil: an edge
	// falls back to its name. The kernel never reads it.
	Describe *Describe `json:"describe,omitempty"`
}

// BundleTools is the bundle's own tools across its definitions
// (AgentDef.ToolParams), by name, each with the names of its parameters;
// never a registry, module or platform tool.
func (m Manifest) BundleTools() map[string][]string {
	out := map[string][]string{}
	for _, def := range m.Agents {
		for name, params := range def.ToolParams {
			have := out[name]
			if have == nil {
				have = []string{}
			}
			for _, p := range params {
				if !slices.Contains(have, p) {
					have = append(have, p)
				}
			}
			sort.Strings(have)
			out[name] = have
		}
	}
	return out
}

// ClientToolDecl is a client tool as the manifest declares it: its name,
// its description, its parameters' JSON Schema and, when it declares one,
// its result's (what the client's answer is held to).
type ClientToolDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Params      json.RawMessage `json:"params,omitempty"`
	Output      json.RawMessage `json:"output,omitempty"`
}

// Definition kinds (AgentDef.Kind).
const (
	DefinitionAgent = "agent" // the receive is the model loop; the default
	DefinitionActor = "actor" // the receive is the bundle's own function
)

// CodeNoReceive refuses an actor whose activation has no receive function:
// the manifest says actor, but the bundle's activate() handed back an
// object with nothing to run. The manifest cannot say whether a receive
// exists (an actor's receive is the bundle's code), so the node finds it at
// the activation, where it also checks the kind (script/vm.go).
const CodeNoReceive = "req.invalid.no_receive"

// NoReceive is the refusal of the actor name's activation for having no
// receive.
func NoReceive(name string) *Error {
	return &Error{Code: CodeNoReceive, Reason: fmt.Sprintf("actor %q has no receive(): its activation has nothing to run (build it with actor().receive from @arbor/sdk)", name),
		Details: []Detail{FieldDetail("agents."+name+".receive", "required", "an actor's activation must carry a receive function")}}
}

// DefinitionKind is the definition's kind, DefinitionAgent when unset.
func (d AgentDef) DefinitionKind() string {
	if d.Kind == "" {
		return DefinitionAgent
	}
	return d.Kind
}

// IsActor says the definition is a plain actor: no loop, its own receive.
func (d AgentDef) IsActor() bool { return d.Kind == DefinitionActor }

// agentOnlyModules are the modules that configure the loop: an actor has no
// loop, so a definition of kind actor carrying one is refused.
var agentOnlyModules = []string{ModuleTools, ModuleContext, ModuleDocs, ModuleSupervisor, ModuleRun}

// RelayKind is one kind a relay declares (AgentDef.RelayKinds): its
// audience, a list of members (the relay re-emits a message once per
// member), absent for everyone; an empty list is nobody.
type RelayKind struct {
	For []RelayFor `json:"for,omitempty"`
}

// RelayFor is one member of a relay kind's declared audience: every
// participant holding Role, or the one participant whose id the message
// body's field Participant holds. One of the two.
type RelayFor struct {
	Role        string `json:"role,omitempty"`
	Participant string `json:"participant,omitempty"`
}

// relayDetails validates a definition's relay flag and kinds: a relay is
// an actor and declares at least one kind, each audience one of its forms;
// kinds without the flag are refused.
func relayDetails(name string, def AgentDef) []Detail {
	field := "agents." + name
	if !def.Relay {
		if len(def.RelayKinds) > 0 {
			return []Detail{FieldDetail(field+".relay_kinds", "not_applicable", "relay kinds go with relay: true")}
		}
		return nil
	}
	var out []Detail
	if !def.IsActor() {
		out = append(out, FieldDetail(field+".relay", "not_applicable", "a relay is an actor (kind actor): its receive is the SDK's relay"))
	}
	if len(def.RelayKinds) == 0 {
		out = append(out, FieldDetail(field+".relay_kinds", "required", "a relay declares at least one kind"))
	}
	kinds := make([]string, 0, len(def.RelayKinds))
	for k := range def.RelayKinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		for i, f := range def.RelayKinds[k].For {
			at := fmt.Sprintf("%s.relay_kinds.%s.for.%d", field, k, i)
			switch {
			case (f.Role == "") == (f.Participant == ""):
				out = append(out, FieldDetail(at, "one_of", "a kind's audience member is { role } or { participant }"))
			case f.Role != "" && !ValidRoleName(f.Role):
				out = append(out, FieldDetail(at+".role", "format", fmt.Sprintf("%q is not a role name", f.Role)))
			}
		}
	}
	return out
}

// CodingModule is the coding module's name (docs/2026-11-09-design-coding-tools.md).
const CodingModule = "coding"

// workspaceDetails validates a definition's workspace flag: a workspace is
// an actor, in a bundle that declares uses.coding (its operations are the
// module's methods).
func workspaceDetails(name string, def AgentDef, uses map[string]json.RawMessage) []Detail {
	if !def.Workspace {
		return nil
	}
	field := "agents." + name + ".workspace"
	var out []Detail
	if !def.IsActor() {
		out = append(out, FieldDetail(field, "not_applicable", "a workspace is an actor (kind actor): its receive is the SDK's workspace"))
	}
	if _, ok := uses[CodingModule]; !ok {
		out = append(out, FieldDetail(field, "requires_module", "a workspace needs the coding module: declare uses: { coding: {} }"))
	}
	return out
}

// Reports says the definition's instances report to the parent that
// spawned them (a child_report the parent can join on, model.md §7.3a).
// The SDK's workspace does not: it answers its parent's calls and never
// sends a report, so a join on one would wait for nothing. Every other
// definition may: an agent child reports its final reply, an actor child
// its replies, a relay its summary when it is closed.
func (d AgentDef) Reports() bool { return !d.Workspace }

// RelayDefinitions is the manifest's relays by name (AgentDef.Relay).
func (m Manifest) RelayDefinitions() map[string]bool {
	out := map[string]bool{}
	for n, d := range m.Agents {
		if d.Relay {
			out[n] = true
		}
	}
	return out
}

// kindDetails validates a definition's kind and, for an actor, that it
// carries nothing only the loop reads.
func kindDetails(name string, def AgentDef) []Detail {
	field := "agents." + name
	switch def.Kind {
	case "", DefinitionAgent:
		return nil
	case DefinitionActor:
	default:
		return []Detail{FieldDetail(field+".kind", "unknown_kind", fmt.Sprintf("kind %q is neither %q nor %q", def.Kind, DefinitionActor, DefinitionAgent))}
	}
	var out []Detail
	na := func(f, what string) {
		out = append(out, FieldDetail(field+"."+f, "not_applicable", fmt.Sprintf("an actor has no model loop, so %s does not apply; make it an agent()", what)))
	}
	if def.Instructions != "" {
		na("instructions", "instructions")
	}
	if def.Model != "" {
		na("model", "a model role")
	}
	if len(def.Defaults) > 0 && string(def.Defaults) != "null" {
		na("defaults", "model defaults")
	}
	if len(def.Skills) > 0 || def.MaxSkills > 0 {
		na("skills", "skills")
	}
	if len(def.ToolRetry) > 0 {
		na("tool_retry", "a tool's retry")
	}
	if len(def.ToolOutput) > 0 {
		na("tool_output", "a tool's output schema")
	}
	if len(def.ToolAnnotations) > 0 {
		na("tool_annotations", "a tool's annotations")
	}
	if len(def.MockTools) > 0 {
		na("mock_tools", "a mock tool")
	}
	if def.Reply != nil {
		na("reply", "a typed reply")
	}
	for _, m := range agentOnlyModules {
		if _, ok := def.Modules[m]; ok {
			na("modules."+m, "the "+m+" module")
		}
	}
	return out
}

// ModelDefaults decodes the definition's model defaults: the bundle's layer
// of the model config (docs/model.md §6). No defaults is the zero config.
// Credentials and endpoints (api_key, base_url) are settings, never bundle
// content; ParseManifest rejects them.
func (d AgentDef) ModelDefaults() (ModelConfig, error) {
	var cfg ModelConfig
	if len(d.Defaults) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(d.Defaults, &cfg); err != nil {
		return ModelConfig{}, Invalid("malformed model defaults", FieldDetail("defaults", "format.json", err.Error()))
	}
	return cfg, nil
}

// modelDefaultsDetails validates one agent's defaults for ParseManifest.
func modelDefaultsDetails(agent string, def AgentDef) []Detail {
	field := "agents." + agent + ".defaults"
	cfg, err := def.ModelDefaults()
	if err != nil {
		return []Detail{FieldDetail(field, "format.json", As(err).Details[0].Message)}
	}
	var details []Detail
	if err := cfg.Validate(field); err != nil {
		details = append(details, As(err).Details...)
	}
	return append(details, cfg.settingsOnlyDetails(field)...)
}

// settingsOnlyDetails refuses what only settings may say of a model (the
// endpoint, its credentials and its policy): what a bundle's defaults and
// an overlay (an actor.<name>.model key) may not set.
func (cfg ModelConfig) settingsOnlyDetails(field string) []Detail {
	var details []Detail
	if cfg.Provider != "" {
		details = append(details, FieldDetail(field+".provider", "not_allowed", "a provider is a setting, not bundle content"))
	}
	if cfg.APIKey != "" {
		details = append(details, FieldDetail(field+".api_key", "not_allowed", "api_key is a setting, not bundle content"))
	}
	if cfg.BaseURL != "" {
		details = append(details, FieldDetail(field+".base_url", "not_allowed", "base_url is a setting, not bundle content"))
	}
	if len(cfg.Headers) > 0 {
		details = append(details, FieldDetail(field+".headers", "not_allowed", "headers are a setting, not bundle content"))
	}
	if len(cfg.Fallbacks) > 0 {
		details = append(details, FieldDetail(field+".fallbacks", "not_allowed", "fallbacks are a setting, not bundle content"))
	}
	if cfg.Strategy != nil {
		details = append(details, FieldDetail(field+".strategy", "not_allowed", "the strategy is a setting, not bundle content"))
	}
	if cfg.Limits != nil {
		details = append(details, FieldDetail(field+".limits", "not_allowed", "limits are a setting, not bundle content"))
	}
	if cfg.Price != nil {
		details = append(details, FieldDetail(field+".price", "not_allowed", "a model's price is a setting, not bundle content"))
	}
	return details
}

// GrantPolicy is a declarative grant seeded at session creation. Principal is
// "creator" (the caller, or the minted session token for anonymous callers),
// "audience:<name>", or "role:<role>" (every present participant holding
// the role, model.md §4 "Participants"). Agent is an agent name, resolved
// to an id.
type GrantPolicy struct {
	Principal string   `json:"principal"`
	Actions   []Action `json:"actions"`
	Agent     string   `json:"agent,omitempty"`
}

// Principal names the "creator" policy principal.
const PolicyCreator = "creator"

// ParseManifest decodes and validates a manifest: the app's name follows
// AppNameRule (AppNameDetail), roots and grant targets
// must name defined agents, every exposed name a root (exposedDetails), wiretap
// sources must exist, at least one root, every label, var, and input spec
// must be well formed (see validateSpecs), and an instructions var
// reference must name a declared var.
func ParseManifest(raw json.RawMessage) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, Invalid("manifest is not valid JSON", FieldDetail("manifest", "format.json", err.Error()))
	}
	var details []Detail
	if d := AppNameDetail(m.App); d != nil {
		details = append(details, *d)
	}
	if len(m.Roots) == 0 {
		details = append(details, FieldDetail("roots", "required", "at least one root agent is required"))
	}
	if n := utf8.RuneCountInString(m.Summary); n > MaxAppSummary {
		details = append(details, FieldDetail("summary", "max_length", fmt.Sprintf("the app's summary is one line of at most %d characters; it has %d", MaxAppSummary, n)))
	} else if strings.ContainsAny(m.Summary, "\r\n") {
		details = append(details, FieldDetail("summary", "format", "the app's summary is one line of plain text"))
	}
	for _, r := range m.Roots {
		if _, ok := m.Agents[r]; !ok {
			details = append(details, FieldDetail("roots", "unknown_agent", fmt.Sprintf("root %q is not a defined agent", r)))
		}
	}
	details = append(details, exposedDetails(m)...)
	names := make([]string, 0, len(m.Agents))
	for n := range m.Agents {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		def := m.Agents[n]
		details = append(details, kindDetails(n, def)...)
		details = append(details, relayDetails(n, def)...)
		details = append(details, workspaceDetails(n, def, m.Uses)...)
		details = append(details, describeDetails("agents."+n+".describe", def.Describe)...)
		if def.EndsSession && !contains(m.Roots, n) {
			details = append(details, FieldDetail("agents."+n+".ends_session", "not_root", fmt.Sprintf("%q declares that it ends its session, but only a root may: a child ends itself, its parent closes it", n)))
		}
		if kind, ref := InstructionRef(def.Instructions); kind == InstructionVar {
			if _, ok := m.Vars[ref]; !ok {
				details = append(details, FieldDetail("agents."+n+".instructions", "unknown_var", fmt.Sprintf("instructions reference var %q, which the bundle does not declare", ref)))
			}
		}
		if raw, ok := def.Modules[ModuleWiretap]; ok {
			var w WiretapConfig
			if err := json.Unmarshal(raw, &w); err != nil {
				details = append(details, FieldDetail("agents."+n+".modules.wiretap", "format.json", err.Error()))
			} else if _, ok := m.Agents[w.Source]; !ok && w.Source != WiretapSourceForest {
				details = append(details, FieldDetail("agents."+n+".modules.wiretap.source", "unknown_agent", fmt.Sprintf("wiretap source %q is not a defined agent", w.Source)))
			}
		}
		if raw, ok := def.Modules[ModuleWake]; ok {
			// a count that is never reached would hold its messages for good
			// (a wake config that does not parse is the runtime's, as before:
			// WakeOf falls back to the default)
			var w WakeConfig
			if json.Unmarshal(raw, &w) == nil && w.Batch != nil && w.Batch.Count > 0 && w.Batch.Within <= 0 {
				b := w.Batch
				details = append(details, FieldDetail("agents."+n+".modules.wake.batch.within", "required",
					fmt.Sprintf("%q batches %d messages with no window: give batch.within, so a batch that never fills still wakes it", n, b.Count)))
			}
		}
		if raw, ok := def.Modules[ModuleLifetime]; ok {
			details = append(details, lifetimeModuleDetails("agents."+n+".modules."+ModuleLifetime, raw)...)
		}
		if raw, ok := def.Modules[ModuleRun]; ok && !def.IsActor() {
			details = append(details, runConfigDetails("agents."+n+".modules."+ModuleRun, raw)...)
		}
		if raw, ok := def.Modules[ModuleTools]; ok {
			var c ToolsConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				details = append(details, FieldDetail("agents."+n+".modules.tools", "format.json", err.Error()))
			} else {
				details = append(details, toolsConfigDetails("agents."+n+".modules.tools", c)...)
			}
		}
		details = append(details, modelDefaultsDetails(n, def)...)
		if !def.IsActor() {
			details = append(details, toolRetryDetails("agents."+n+".tool_retry", def.ToolRetry)...)
			details = append(details, toolOutputDetails("agents."+n, def)...)
			details = append(details, ToolAnnotationDetails("agents."+n+".tool_annotations", def.ToolAnnotations)...)
			details = append(details, replyDetails("agents."+n+".reply", def.Reply)...)
		}
		if def.Model != "" {
			if _, ok := m.Models[def.Model]; !ok {
				details = append(details, FieldDetail("agents."+n+".model", "unknown_model_role", fmt.Sprintf("agent %q runs on model role %q, which the bundle's models do not declare", n, def.Model)))
			}
		}
	}
	details = append(details, modelRoleDetails(m.Models)...)
	details = append(details, validateSpecs("labels", m.Labels)...)
	details = append(details, validateSpecs("vars", m.Vars)...)
	details = append(details, validateSpecs("inputs", m.Inputs)...)
	details = append(details, importNameDetails(m.Imports)...)
	details = append(details, promptDeclDetails(m)...)
	details = append(details, participantDetails(m)...)
	details = append(details, instanceDetails(m, names)...)
	details = append(details, principalDetails(m, names)...)
	details = append(details, partitionDetails(m)...)
	details = append(details, skillDetails(m)...)
	details = append(details, docDetails(m)...)
	details = append(details, usesDetails(m)...)
	details = append(details, peerDetails(m)...)
	details = append(details, httpDeclDetails(m.HTTP)...)
	details = append(details, scheduleDeclDetails(m)...)
	details = append(details, connectionDeclDetails(m)...)
	if len(details) > 0 {
		return Manifest{}, Invalid("invalid manifest", details...)
	}
	return m, nil
}

// IsRolePrincipal reports a "role:<role>" policy principal.
func IsRolePrincipal(p string) bool {
	return strings.HasPrefix(p, "role:") && ValidRoleName(p[len("role:"):])
}

// RoleOfPrincipal returns the role named by a "role:<role>" principal.
func RoleOfPrincipal(p string) string { return strings.TrimPrefix(p, "role:") }

// AudienceOf returns the audience named by an "audience:<name>" principal.
func AudienceOf(p string) Audience { return Audience(p[len("audience:"):]) }

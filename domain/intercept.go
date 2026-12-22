package domain

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
)

// Intercepts (docs/2026-10-21-design-eval.md §5.3, model.md §2.12 "Intercepts"). Every
// recorded call is a cutpoint: a behavior reaches the model, its tools, the
// resource modules and the outside world only through recorded calls, so
// the places a replay can override without a change to the app's scripts
// are exactly those calls, and an override is a policy on who answers one.
// A session carries its table as params.intercepts (a fork's and a fresh
// session's alike), with params.seed and params.scenario beside it; the
// loop and the script host read it from the pinned params, never from a
// catalog.
//
//	{"cutpoint": "tool:lookup", "mode": "stub", "values": [{"ok": true}]}
//
// A row names a cutpoint and the mode that answers it. A cutpoint with no
// row takes the session's default: the model live; the tools recorded in a
// fork, live in a fresh session.

// Intercept is one row of a session's table.
type Intercept struct {
	// Cutpoint names the calls (ParseCutpoint): model, model:<role>, tool,
	// tool:<name>, module:<name>.<method>, http:<host>, kernel:<fault>.
	Cutpoint string `json:"cutpoint"`
	// Mode is who answers them (InterceptLive, ...).
	Mode string `json:"mode"`
	// Values is a stub's: one value, or a list served per call in order,
	// the last repeated. A model's value is its reply: a string (the text)
	// or {text?, calls?: [{name, arguments}]}; an http call's is the
	// response, {status? (200), headers?, json? | text?}.
	Values []json.RawMessage `json:"values,omitempty"`
	// Tolerate is a recorded model's: the request parts (ReplayPart*:
	// instructions, tools, model, options) left out of the match against
	// the origin's exchanges up to and including Through (default: the
	// fork's position), so a variant is answered from the record before
	// that point and goes live at its first call past it.
	Tolerate []string `json:"tolerate,omitempty"`
	Through  int64    `json:"through,omitempty"`
	// Strict is a recorded model's: the replay ends at its branch point.
	Strict bool `json:"strict,omitempty"`
	// Invalid is a fuzz's: the drawn value breaks the output schema.
	Invalid bool `json:"invalid,omitempty"`
	// Fault is a fault's failure (FaultOf gives the cutpoint's default);
	// After applies it from the After-th call, Every to every Every-th
	// (both: from the After-th on, the calls numbered a multiple of
	// Every); neither: every call. Calls are counted per actor.
	Fault *Fault `json:"fault,omitempty"`
	After int    `json:"after,omitempty"`
	Every int    `json:"every,omitempty"`
}

// Fault is the failure a fault row answers with. Kind is the cutpoint's:
// a tool's error, timeout or malformed (a result that breaks the tool's
// output schema, or garbage where it has none); a model's error (the
// model gateway's); an http call's refused or timeout; a module's unavailable.
// Message replaces the failure's reason.
type Fault struct {
	Kind      string `json:"kind"`
	Retryable bool   `json:"retryable,omitempty"`
	Message   string `json:"message,omitempty"`
}

// The modes.
const (
	InterceptLive     = "live"     // the real thing
	InterceptRecorded = "recorded" // the origin's record (a fork's)
	InterceptStub     = "stub"     // a value, or values per call
	InterceptGenerate = "generate" // the model in JSON mode against the output schema
	InterceptFuzz     = "fuzz"     // drawn from the output schema under the seed
	InterceptFault    = "fault"    // a failure
)

// The cutpoint kinds.
const (
	CutModel  = "model"
	CutTool   = "tool"
	CutModule = "module"
	CutHTTP   = "http"
	CutKernel = "kernel"
)

// The faults' kinds.
const (
	FaultError       = "error"
	FaultTimeout     = "timeout"
	FaultMalformed   = "malformed"
	FaultRefused     = "refused"
	FaultUnavailable = "unavailable"
)

// kernelFaults are the kernel's edges a kernel:<fault> cutpoint names, as
// the in-memory stores model them: chaos (docs/2026-10-21-design-eval.md §10),
// injected by the root's decorator over the node's stores on a --dev node
// (KernelFaults).
var kernelFaults = []string{KernelCommit, KernelLease, KernelEphemeral, KernelArtifact}

// The kernel faults (kernel:<fault>): the actor's step commit refused (the
// kernel retries it in the next epoch); the actor's lease lost as its
// step commits (the epoch fence refuses the commit; the next claim takes
// over); the ephemeral store's calls of the session failing, unavailable;
// the session's artifact writes failing, unavailable.
const (
	KernelCommit    = "commit"
	KernelLease     = "lease"
	KernelEphemeral = "ephemeral"
	KernelArtifact  = "artifact"
)

// KernelFaults is where a replay's kernel rows are armed (docs/2026-10-21-design-eval.md
// §10 "Chaos"): the root's chaos decorator over the node's stores, composed
// on a --dev node only, so a use case holds nil anywhere else and the rows
// are refused (CheckIntercepts). Arm registers a session's kernel rows
// before the session's first write, Disarm drops them (a write that
// failed; the decorator drops them itself once the session closes or is
// purged). The decorator applies a row to that session's calls alone,
// counted per actor as Intercept.Faults counts: the actor's k-th step
// commit (commit, lease), its k-th ephemeral call, its k-th artifact write.
type KernelFaults interface {
	Arm(sessionID string, rows Intercepts)
	Disarm(sessionID string)
}

// CodeInvalidIntercepts refuses a table a row of which does not fit its
// cutpoint or the definition: one detail per problem, intercepts[i].<field>.
const CodeInvalidIntercepts = "req.invalid.intercepts"

// CodeInterceptUnavailable refuses a row this node cannot answer: a
// kernel:<fault> cutpoint on a node that arms no kernel faults (not --dev).
const CodeInterceptUnavailable = "unavailable.intercept"

// Cutpoint is a parsed cutpoint: its kind, the name (a model role, a
// tool, a module, a host pattern, a kernel fault; "" for every model call
// or every tool) and a module's method.
type Cutpoint struct {
	Kind   string
	Name   string
	Method string
}

// String is the cutpoint as written.
func (c Cutpoint) String() string {
	switch {
	case c.Kind == CutModule:
		return c.Kind + ":" + c.Name + "." + c.Method
	case c.Name == "":
		return c.Kind
	}
	return c.Kind + ":" + c.Name
}

var (
	cutToolRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]{0,127}$`)
	cutModuleRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	cutMethodRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	cutHostRE   = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)
)

// ParseCutpoint reads a cutpoint, its shape only: model, model:<role>,
// tool, tool:<name>, module:<name>.<method>, http:<host> (a host or a
// *.<domain> pattern, MatchHTTPHost), kernel:<fault>.
func ParseCutpoint(s string) (Cutpoint, error) {
	kind, rest, named := strings.Cut(strings.TrimSpace(s), ":")
	bad := func(why string) (Cutpoint, error) {
		return Cutpoint{}, Invalid(fmt.Sprintf("cutpoint %q: %s", s, why))
	}
	switch kind {
	case CutModel:
		if !named {
			return Cutpoint{Kind: CutModel}, nil
		}
		if !ValidModelRoleName(rest) {
			return bad("a model role is a lower-case name")
		}
		return Cutpoint{Kind: CutModel, Name: rest}, nil
	case CutTool:
		if !named {
			return Cutpoint{Kind: CutTool}, nil
		}
		if !cutToolRE.MatchString(rest) {
			return bad("not a tool name")
		}
		return Cutpoint{Kind: CutTool, Name: rest}, nil
	case CutModule:
		name, method, ok := strings.Cut(rest, ".")
		if !named || !ok || !cutModuleRE.MatchString(name) || !cutMethodRE.MatchString(method) {
			return bad("want module:<name>.<method>")
		}
		return Cutpoint{Kind: CutModule, Name: name, Method: method}, nil
	case CutHTTP:
		if !named || !cutHostRE.MatchString(rest) {
			return bad("want http:<host> or http:*.<domain>")
		}
		return Cutpoint{Kind: CutHTTP, Name: strings.ToLower(rest)}, nil
	case CutKernel:
		for _, f := range kernelFaults {
			if named && rest == f {
				return Cutpoint{Kind: CutKernel, Name: rest}, nil
			}
		}
		return bad("a kernel fault is one of " + strings.Join(kernelFaults, ", "))
	}
	return bad("a cutpoint is model, tool, module, http or kernel")
}

// interceptModes is what each cutpoint kind admits. recorded on a module
// method or an http host would answer from the origin's recorded host
// calls; not built yet, so refused. generate and fuzz need an output
// schema, which only a tool declares.
var interceptModes = map[string][]string{
	CutModel:  {InterceptLive, InterceptRecorded, InterceptStub, InterceptFault},
	CutTool:   {InterceptLive, InterceptRecorded, InterceptStub, InterceptGenerate, InterceptFuzz, InterceptFault},
	CutModule: {InterceptLive, InterceptStub, InterceptFault},
	CutHTTP:   {InterceptLive, InterceptStub, InterceptFault},
	CutKernel: {InterceptFault},
}

// faultKinds is the faults each cutpoint kind admits, the first its default.
var faultKinds = map[string][]string{
	CutTool:   {FaultError, FaultTimeout, FaultMalformed},
	CutModel:  {FaultError},
	CutHTTP:   {FaultRefused, FaultTimeout},
	CutModule: {FaultUnavailable},
	CutKernel: {FaultError},
}

// toleratedParts is what a recorded model may leave out of its match.
var toleratedParts = []string{ReplayPartInstructions, ReplayPartTools, ReplayPartModel, ReplayPartOptions}

// CheckIntercepts validates a table against the definition m: each row's
// cutpoint parses and names what the definition has (a model role it
// declares; never a platform tool, ReservedToolName; a module or a host by
// shape only, and a tool name the bundle may have: its script tools are its
// code's, so a name it lacks answers nothing), at most one row per
// cutpoint, its mode one the cutpoint admits with what the mode needs
// (recorded: a fork; generate and fuzz: an output schema the definition
// declares for the tool, AgentDef.ToolOutput; stub: a value), and each
// field only on the mode that reads it. nil for an empty or valid table;
// CodeInvalidIntercepts with one detail per problem; CodeInterceptUnavailable
// for a valid table with a kernel row when the node arms no kernel faults
// (kernel false: a node not --dev, KernelFaults).
func CheckIntercepts(is []Intercept, m Manifest, fork, kernel bool) error {
	var details []Detail
	kernelRow := false
	seen := map[string]bool{}
	for i, in := range is {
		at := func(field string) string { return fmt.Sprintf("intercepts[%d].%s", i, field) }
		add := func(field, code, msg string) { details = append(details, FieldDetail(at(field), code, msg)) }
		cut, err := ParseCutpoint(in.Cutpoint)
		if err != nil {
			add("cutpoint", "format", As(err).Reason)
			continue
		}
		switch {
		case seen[cut.String()]:
			add("cutpoint", "duplicate", fmt.Sprintf("%s has a row already", cut))
			continue
		case cut.Kind == CutTool && cut.Name != "" && ReservedToolName(cut.Name):
			add("cutpoint", "reserved", fmt.Sprintf("%s is a platform tool, the actor's own voice: never intercepted", cut.Name))
			continue
		case cut.Kind == CutModel && cut.Name != "":
			if _, ok := m.Models[cut.Name]; !ok {
				add("cutpoint", "unknown_role", fmt.Sprintf("the definition declares no model role %q", cut.Name))
				continue
			}
		}
		seen[cut.String()] = true
		modes := interceptModes[cut.Kind]
		if !contains(modes, in.Mode) {
			add("mode", "enum", fmt.Sprintf("%s takes one of %s", cut.Kind, strings.Join(modes, ", ")))
			continue
		}
		if cut.Kind == CutKernel {
			kernelRow = true
		}
		switch in.Mode {
		case InterceptRecorded:
			if !fork {
				add("mode", "requires_fork", "recorded answers from the origin's record: a fork's")
			}
		case InterceptGenerate, InterceptFuzz:
			if cut.Name == "" || !m.declaresOutput(cut.Name) {
				add("mode", "requires_output", fmt.Sprintf("%s answers against the tool's output schema, and the definition declares none for %q", in.Mode, cut.Name))
			}
		case InterceptStub:
			if len(in.Values) == 0 {
				add("values", "required", "a stub gives a value, or a list of them")
			}
			for _, v := range in.Values {
				if d := stubValueDetail(cut.Kind, v); d != "" {
					add("values", "format", d)
					break
				}
			}
		case InterceptFault:
			if in.Fault != nil && !contains(faultKinds[cut.Kind], in.Fault.Kind) {
				add("fault", "enum", fmt.Sprintf("a %s's fault is one of %s", cut.Kind, strings.Join(faultKinds[cut.Kind], ", ")))
			}
			if in.After < 0 || in.Every < 0 {
				add("after", "range", "after and every count calls: 1 or more (0: none)")
			}
		}
		recordedModel := in.Mode == InterceptRecorded && cut.Kind == CutModel
		requires := func(set bool, field, what string) {
			if set {
				add(field, "requires", fmt.Sprintf("%s is %s's", field, what))
			}
		}
		requires(len(in.Values) > 0 && in.Mode != InterceptStub, "values", "a stub")
		requires(len(in.Tolerate) > 0 && !recordedModel, "tolerate", "a recorded model")
		requires(in.Through != 0 && len(in.Tolerate) == 0, "through", "a tolerant recorded model")
		requires(in.Strict && !recordedModel, "strict", "a recorded model")
		requires(in.Invalid && in.Mode != InterceptFuzz, "invalid", "a fuzz")
		requires(in.Fault != nil && in.Mode != InterceptFault, "fault", "a fault")
		requires((in.After != 0 || in.Every != 0) && in.Mode != InterceptFault, "after", "a fault")
		for _, p := range in.Tolerate {
			if !contains(toleratedParts, p) {
				add("tolerate", "enum", "a tolerated part is one of "+strings.Join(toleratedParts, ", "))
				break
			}
		}
		if in.Through < 0 {
			add("through", "range", "a ledger position")
		}
	}
	if len(details) > 0 {
		return New(CodeInvalidIntercepts, "the intercepts do not fit the definition").WithDetails(details...).WithRetryable(false)
	}
	if kernelRow && !kernel {
		return New(CodeInterceptUnavailable, "a kernel cutpoint injects its fault into the node's own stores: a development node's chaos (--dev) only, and this node is not one").WithRetryable(false)
	}
	return nil
}

// stubValueDetail says what is wrong with a stub's value for a cutpoint
// kind; "" when it fits.
func stubValueDetail(kind string, v json.RawMessage) string {
	if !json.Valid(v) {
		return "each value is JSON"
	}
	switch kind {
	case CutModel:
		if _, err := ModelStubOf(v); err != nil {
			return As(err).Reason
		}
	case CutHTTP:
		if _, err := HTTPStubOf(v); err != nil {
			return As(err).Reason
		}
	}
	return ""
}

// ModelStub is a model's stubbed reply: its text and the tool calls it
// asks for.
type ModelStub struct {
	Text  string          `json:"text,omitempty"`
	Calls []ModelStubCall `json:"calls,omitempty"`
}

// ModelStubCall is one tool call of a stubbed reply.
type ModelStubCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// ModelStubOf reads a model stub's value: a JSON string is the reply's
// text; an object gives text and calls.
func ModelStubOf(v json.RawMessage) (ModelStub, error) {
	var text string
	if json.Unmarshal(v, &text) == nil {
		return ModelStub{Text: text}, nil
	}
	var s ModelStub
	dec := json.NewDecoder(strings.NewReader(string(v)))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || (s.Text == "" && len(s.Calls) == 0) {
		return ModelStub{}, Invalid("a model's stub is its reply: a string, or {text, calls: [{name, arguments}]}")
	}
	for _, c := range s.Calls {
		if c.Name == "" || len(c.Arguments) > 0 && !jsonObject(c.Arguments) {
			return ModelStub{}, Invalid("a stubbed tool call names its tool and gives its arguments as an object")
		}
	}
	return s, nil
}

// HTTPStub is an http call's stubbed response.
type HTTPStub struct {
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	JSON    json.RawMessage   `json:"json,omitempty"`
	Text    *string           `json:"text,omitempty"`
}

// HTTPStubOf reads an http stub's value: an object, its status 200 when
// it names none.
func HTTPStubOf(v json.RawMessage) (HTTPStub, error) {
	var s HTTPStub
	dec := json.NewDecoder(strings.NewReader(string(v)))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || s.Status < 0 || s.Status > 599 || len(s.JSON) > 0 && s.Text != nil {
		return HTTPStub{}, Invalid("an http stub is a response: {status, headers, json | text}")
	}
	if s.Status == 0 {
		s.Status = 200
	}
	return s, nil
}

// declaresOutput says some agent of the definition declares an output
// schema for the tool.
func (m Manifest) declaresOutput(tool string) bool {
	for _, a := range m.Agents {
		if _, ok := a.ToolOutput[tool]; ok {
			return true
		}
	}
	return false
}

// Value is a stub's value for its k-th call (from 1): the values in
// order, the last repeated.
func (in Intercept) Value(k int) json.RawMessage {
	if len(in.Values) == 0 {
		return nil
	}
	return in.Values[min(max(k, 1), len(in.Values))-1]
}

// Faults says a fault row applies to its k-th call (from 1).
func (in Intercept) Faults(k int) bool {
	return (in.After == 0 || k >= in.After) && (in.Every == 0 || k%in.Every == 0)
}

// FaultOf is the row's failure, its cutpoint's default when it names none:
// a tool's or a model's error, not retryable; an http call refused; a
// module unavailable, retryable.
func (in Intercept) FaultOf() Fault {
	if in.Fault != nil {
		return *in.Fault
	}
	cut, _ := ParseCutpoint(in.Cutpoint)
	switch cut.Kind {
	case CutHTTP:
		return Fault{Kind: FaultRefused}
	case CutModule:
		return Fault{Kind: FaultUnavailable, Retryable: true}
	}
	return Fault{Kind: FaultError}
}

// Intercepts is a session's table.
type Intercepts []Intercept

// find is the row of the first cutpoint of names that has one.
func (is Intercepts) find(names ...string) (Intercept, bool) {
	for _, n := range names {
		for _, in := range is {
			if strings.TrimSpace(in.Cutpoint) == n {
				return in, true
			}
		}
	}
	return Intercept{}, false
}

// Model is the row for a model call of role ("" when the agent names no
// role): model:<role>, else model.
func (is Intercepts) Model(role string) (Intercept, bool) {
	if role != "" {
		return is.find(CutModel+":"+role, CutModel)
	}
	return is.find(CutModel)
}

// Tool is the row for a call of the tool: tool:<name>, else tool.
func (is Intercepts) Tool(name string) (Intercept, bool) { return is.find(CutTool+":"+name, CutTool) }

// ToolNamed is the row that names the tool itself (tool:<name>), never
// the every-tool row.
func (is Intercepts) ToolNamed(name string) (Intercept, bool) { return is.find(CutTool + ":" + name) }

// Module is the row for a call of the module's method.
func (is Intercepts) Module(name, method string) (Intercept, bool) {
	return is.find(CutModule + ":" + name + "." + method)
}

// HTTP is the row for an arbor:http call to host: the first http row
// whose pattern matches it (MatchHTTPHost).
func (is Intercepts) HTTP(host string) (Intercept, bool) {
	for _, in := range is {
		if c, err := ParseCutpoint(in.Cutpoint); err == nil && c.Kind == CutHTTP && MatchHTTPHost(c.Name, host) {
			return in, true
		}
	}
	return Intercept{}, false
}

// Replays says a model row of the table answers from the record: the
// session is a replay, which may branch (a replay_branched fact).
func (is Intercepts) Replays() bool {
	for _, in := range is {
		if c, err := ParseCutpoint(in.Cutpoint); err == nil && c.Kind == CutModel && in.Mode == InterceptRecorded {
			return true
		}
	}
	return false
}

// Kernel is the table's kernel rows (kernel:<fault>): what a --dev node's
// chaos decorator arms for the session (KernelFaults).
func (is Intercepts) Kernel() Intercepts {
	var out Intercepts
	for _, in := range is {
		if c, err := ParseCutpoint(in.Cutpoint); err == nil && c.Kind == CutKernel {
			out = append(out, in)
		}
	}
	return out
}

// Has says the table has a row of the cutpoint kind.
func (is Intercepts) Has(kind string) bool {
	for _, in := range is {
		if c, err := ParseCutpoint(in.Cutpoint); err == nil && c.Kind == kind {
			return true
		}
	}
	return false
}

// interceptParams is what a session's params say of its intercepts.
type interceptParams struct {
	Intercepts Intercepts `json:"intercepts"`
	Seed       *int64     `json:"seed"`
	Scenario   string     `json:"scenario"`
}

func interceptParamsOf(params json.RawMessage) interceptParams {
	var p interceptParams
	if len(params) > 0 {
		_ = json.Unmarshal(params, &p)
	}
	return p
}

// InterceptsOf is the session's table (params.intercepts); none when the
// params carry none or it does not parse.
func InterceptsOf(params json.RawMessage) Intercepts { return interceptParamsOf(params).Intercepts }

// SeedOf is the session's seed (params.seed): ok when it carries one.
func SeedOf(params json.RawMessage) (int64, bool) {
	p := interceptParamsOf(params)
	if p.Seed == nil {
		return 0, false
	}
	return *p.Seed, true
}

// ScenarioOf is the session's scenario note (params.scenario): what a
// generated answer is steered by.
func ScenarioOf(params json.RawMessage) string { return interceptParamsOf(params).Scenario }

// The params keys a replay's table writes: a fork writes its own, never
// its origin's.
const (
	ParamIntercepts = "intercepts"
	ParamSeed       = "seed"
	ParamScenario   = "scenario"
)

// LedgerEventIntercepted is the note the script host records with the
// step for each call of a module method or an http host a row of the table
// names (InterceptedPayload): the mark of an answered call (stub, fault)
// and, for a fault that lets a call through, of the live one, so the next
// activation counts the row's calls from the actor's own ledger. A tool's
// or a model's answered call is marked on its own record instead
// (ItemMeta.Intercepted, Exchange.Intercepted).
const LedgerEventIntercepted = "intercepted"

// InterceptedPayload is an intercepted note's payload: the row's cutpoint,
// the mode that answered (live for a call a fault let through), the call's
// number under the row (from 1) and the module method or host it was.
type InterceptedPayload struct {
	Cutpoint string `json:"cutpoint"`
	Mode     string `json:"mode"`
	N        int    `json:"n"`
	Target   string `json:"target,omitempty"`
}

// SeededFor is a deterministic Random keyed by a session's seed and the
// parts that place a draw (a definition, an epoch, a cutpoint, a call's
// number): the same seed and parts draw the same sequence on any node and
// in any session, so two replays of one case under one seed repeat their
// draws. The key is FNV-1a over the seed and each part, separated.
func SeededFor(seed int64, parts ...string) Random {
	h := fnv.New64a()
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(seed))
	_, _ = h.Write(b[:])
	for _, p := range parts {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(p))
	}
	return SeededRandom(h.Sum64())
}

package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Host module names: the fixed set whose config the runtime reads from
// Agent.Modules. Every other module name is opaque to the runtime.
const (
	ModuleHTTP         = "http"
	ModuleWake         = "wake"
	ModuleWiretap      = "wiretap"
	ModuleLifetime     = "lifetime"
	ModuleClientEvents = "clientEvents"
	// ModuleHeard is an agent's heard declaration (the SDK's
	// agent().heard(kinds), HeardConfig): the inbound kinds it emits as
	// heard entries (TypeHeard) when it consumes them.
	ModuleHeard = "heard"
)

// Duration is a time.Duration that unmarshals from Go duration strings
// ("30m", "1h30m"; "" is 0) or from a JSON number of milliseconds.
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			*d = 0
			return nil
		}
		v, err := time.ParseDuration(s)
		if err != nil {
			return err
		}
		// a delay is at the microsecond, the kernel's resolution: now plus it
		// is an instant every store reads back as written. A positive one
		// under a microsecond is one microsecond, never "at once"; a
		// negative one stays as it is, so the check that refuses it still can.
		if v > 0 {
			v = max(v.Truncate(time.Microsecond), time.Microsecond)
		}
		*d = Duration(v)
		return nil
	}
	var ms int64
	if err := json.Unmarshal(b, &ms); err != nil {
		return err
	}
	*d = Duration(time.Duration(ms) * time.Millisecond)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

func (d Duration) D() time.Duration { return time.Duration(d) }

// HTTPConfig is the http module an exposed actor carries (IsExposed): who
// it admits, the union of the role map's admits of the roles its gate
// admits (AppSettings.ExposureAdmits), and the platform signals its
// clients are shown (its entry of the session declaration's exposed list,
// docs/2026-11-06-design-exposure.md D3).
type HTTPConfig struct {
	Admits []Admit `json:"admits"`
	// Events is which of the model's platform signals leave the service
	// on this actor's stream (model.md §17.5): the model gateway records
	// every fallback and retraction in the ledger; the exposed root's
	// entry decides what a client sees.
	Events *EventExposure `json:"events,omitempty"`
}

// EventExposure tunes what a surface passes on. Nil fields take the
// defaults: a retraction is passed (the client must withdraw the text), a
// fallback is withheld (a customer needs the withdrawal, not the reason), a
// tool's progress is passed only on an operators' surface (one admitting
// only the employee or service audience): a customer sees the reply, not
// the tools' chatter.
type EventExposure struct {
	Fallback     *bool `json:"fallback,omitempty"`
	Retract      *bool `json:"retract,omitempty"`
	ToolProgress *bool `json:"tool_progress,omitempty"`
}

// ExposesRetract says whether retractions reach this surface's clients.
func (c HTTPConfig) ExposesRetract() bool {
	if c.Events == nil || c.Events.Retract == nil {
		return true
	}
	return *c.Events.Retract
}

// ExposesFallback says whether fallbacks reach this surface's clients.
func (c HTTPConfig) ExposesFallback() bool {
	if c.Events == nil || c.Events.Fallback == nil {
		return false
	}
	return *c.Events.Fallback
}

// ExposesToolProgress says whether a tool's progress frames reach this
// surface's clients: as set, else only when every admit of the surface is
// an operator's audience alone (employee, service). An agent with no
// surface (a root reached by its session's creator) passes them on.
func (c HTTPConfig) ExposesToolProgress() bool {
	if c.Events != nil && c.Events.ToolProgress != nil {
		return *c.Events.ToolProgress
	}
	for _, a := range c.Admits {
		if a.Audience != AudienceEmployee && a.Audience != AudienceService || len(a.Attrs) > 0 {
			return false
		}
	}
	return true
}

// WakeConfig is the wake policy. Debounce applies after DebounceAfterTurns
// turns; before that the initial debounce applies (fast first replies).
type WakeConfig struct {
	Debounce           Duration `json:"debounce"`
	DebounceInitial    Duration `json:"debounceInitial"`
	DebounceAfterTurns int      `json:"debounceAfterTurns"`
	IdleCheck          Duration `json:"idleCheck"`
	MergeMidTurn       bool     `json:"mergeMidTurn"`
	MaxSteps           int      `json:"maxSteps"`
	// On lists the kinds that wake the agent; the rest queue until one of
	// them arrives and are delivered with it. Empty = anything wakes. Boot,
	// terminate, the agent's own timer wakes, a held call's answer and a
	// report or event from a child a pending join waits on (WakesJoin)
	// always wake.
	On []MessageKind `json:"on,omitempty"`
	// Batch holds the agent until Count messages are due or the oldest has
	// waited Within: "10 messages or 10 seconds". Nil = no batching beyond
	// the debounce.
	Batch *WakeBatch `json:"batch,omitempty"`
	// OnNewMessage is what a message that becomes due mid-turn does:
	// steer (default), redirect or interrupt (NewMessagePolicy). Redirect
	// needs MergeMidTurn: without it nothing can be merged, and it is steer.
	OnNewMessage NewMessagePolicy `json:"onNewMessage,omitempty"`
	// MaxRedirects bounds a turn's redirects; 0 = DefaultMaxRedirects.
	MaxRedirects int `json:"maxRedirects,omitempty"`
	// Immediate lists client_event subtypes that wake the agent on their
	// own, past On and Batch (the debounce still applies): the bundle's
	// "this one cannot wait for the batch". An answer to a held call needs
	// no listing: it always wakes at once (model.md §7.3c).
	Immediate []string `json:"immediate,omitempty"`
}

// WakesImmediately reports whether m is a client_event of a subtype c lists
// as Immediate.
func (c WakeConfig) WakesImmediately(m Message) bool {
	if len(c.Immediate) == 0 || m.Kind != KindClientEvent {
		return false
	}
	var p struct {
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(m.Payload, &p) != nil || p.Subtype == "" {
		return false
	}
	for _, s := range c.Immediate {
		if s == p.Subtype {
			return true
		}
	}
	return false
}

// WakeBatch is a fan-in predicate: activate at Count due messages, or when
// the oldest due one has waited Within, whichever comes first.
type WakeBatch struct {
	Count  int      `json:"count,omitempty"`
	Within Duration `json:"within,omitempty"`
}

// AlwaysWakes says whether a message activates its agent whatever the wake
// policy's On list says: a boot, a terminate, a timer wake the agent
// scheduled itself, an operator's write of its inbox control, or the
// door's record of a message that control refused.
func AlwaysWakes(m Message) bool {
	return m.Kind == KindBoot || m.Kind == KindTerminate || m.Kind == KindWake || m.Kind == KindInbox || m.Kind == KindInboxRefused
}

// WakeKindMatches says message m is of kind k as a wake config's On lists
// kinds: its own kind, or the kind a behavior reads a delivery as (the
// loop's and the SDK's agent() presentation, kept for the configs written
// against it): a delivery of a binding the definition declared (a
// .wiretap()) is a `wiretap`, a session fact (participant_joined, ...) a
// `client_event`. Read off the message alone.
func WakeKindMatches(m Message, k MessageKind) bool {
	if m.Kind == k {
		return true
	}
	if m.Via == nil {
		return false
	}
	switch k {
	case KindWiretap:
		return m.FromAgent != "" && m.Via.Made == MadeByDefinition
	case KindClientEvent:
		return m.FromAgent == ""
	}
	return false
}

// DefaultWake is used when an agent has no wake module.
func DefaultWake() WakeConfig {
	return WakeConfig{Debounce: Duration(300 * time.Millisecond), DebounceAfterTurns: 1, MergeMidTurn: true, MaxSteps: 25}
}

// CrashPolicy decides what a reclaim does with an unfinished turn.
type CrashPolicy string

const (
	CrashRetry CrashPolicy = "retry"
	CrashPark  CrashPolicy = "park"
)

// LifetimeConfig bounds an agent's life and crash handling.
type LifetimeConfig struct {
	Max        Duration    `json:"max" arbor:""`
	Idle       Duration    `json:"idle,omitempty" arbor:""` // terminate after this long without a turn; 0 = never
	OnCrash    CrashPolicy `json:"onCrash,omitempty" arbor:""`
	MaxRetries int         `json:"maxRetries,omitempty" arbor:""`
	// RetryWakes bounds how many times a park caused by the model being out
	// of reach (not a bundle bug) stages a self-addressed retry wake instead
	// of parking the agent for good (§7.2 retry_wake). The count rides on
	// the wakes (RetryPayload.Attempt; the next is one more than the one a
	// retry turn consumed) and starts over after a turn that did not park.
	RetryWakes int `json:"retry_wakes,omitempty" arbor:""`
}

// Over is c's keys over base's, key by key (docs/configuration-model.md
// §5: a key resolves on its own, never a block as a whole): each field c
// sets replaces base's, and each it leaves unset (its zero) keeps base's.
// So a zero cannot reset a base's key to the default.
func (c LifetimeConfig) Over(base LifetimeConfig) LifetimeConfig {
	if c.Max != 0 {
		base.Max = c.Max
	}
	if c.Idle != 0 {
		base.Idle = c.Idle
	}
	if c.OnCrash != "" {
		base.OnCrash = c.OnCrash
	}
	if c.MaxRetries != 0 {
		base.MaxRetries = c.MaxRetries
	}
	if c.RetryWakes != 0 {
		base.RetryWakes = c.RetryWakes
	}
	return base
}

// StampLifetimeModule puts cfg into modules as the lifetime host module,
// key by key over the lifetime module the bundle declared there (Over).
func StampLifetimeModule(modules map[string]json.RawMessage, cfg LifetimeConfig) error {
	base, _, err := ModuleConfig[LifetimeConfig](modules, ModuleLifetime)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cfg.Over(base))
	if err != nil {
		return Internal("encode lifetime module", err)
	}
	modules[ModuleLifetime] = raw
	return nil
}

// Why an agent was told to close: the reason on its terminate message and,
// later, the session's end_reason (§3, §7.5a).
const (
	EndReasonTerminated     = "terminated"       // a parent, an operator, or the agent itself
	EndReasonClosedByClient = "closed_by_client" // DELETE /v1/apps/{app}/sessions/{id}
	EndReasonMaxLifetime    = "max_lifetime"     // the sweeper, on lifetime.max
	EndReasonIdle           = "idle"             // the sweeper, on lifetime.idle
)

// MaxRetriesCeiling is the most lifetime.maxRetries may ask for, in a
// bundle's lifetime module and in the settings' lifetime alike. A turn that
// crashes is run again at once (no backoff), each run a model call for an
// agent, so the count is a bound on what one failing message may cost; ten
// is generous for a provider's passing fault and small for a deterministic
// one (the coordinator's ruling, 2026-11-14).
const MaxRetriesCeiling = 10

// details checks a lifetime's shape; each detail's field is under field.
// A negative maxRetries is refused: the runtime parks a turn that has
// crashed maxRetries times only when the count is positive, so a negative
// one would retry a turn that crashes every time for ever. 0 is the default
// (DefaultLifetime, LifetimeOf). A count above MaxRetriesCeiling is refused
// too.
func (c LifetimeConfig) details(field string) []Detail {
	if c.MaxRetries < 0 || c.MaxRetries > MaxRetriesCeiling {
		return []Detail{FieldDetail(field+".maxRetries", "range",
			fmt.Sprintf("maxRetries is how many times a crashed turn is run again before the actor parks: 0 (the default, %d) to %d", DefaultLifetime().MaxRetries, MaxRetriesCeiling))}
	}
	return nil
}

// lifetimeModuleDetails checks a bundle's lifetime module (field is its
// key). A module that does not decode is the runtime's, as before
// (LifetimeOf's error), as the wake module's is.
func lifetimeModuleDetails(field string, raw json.RawMessage) []Detail {
	var c LifetimeConfig
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	return c.details(field)
}

// DefaultLifetime is used when an agent has no lifetime module.
func DefaultLifetime() LifetimeConfig {
	return LifetimeConfig{Max: Duration(6 * time.Hour), OnCrash: CrashRetry, MaxRetries: 3, RetryWakes: 5}
}

// DefaultChildIdle is a spawned child's lifetime.idle when its template
// declares none (model.md §7.3a, a backstop: the parent closes children it
// is done with; a forgotten one is swept this long after its last turn).
const DefaultChildIdle = 15 * time.Minute

// ChildLifetime is a spawned child's lifetime: its template's (pinned from
// the settings, else its bundle module, else DefaultLifetime), with
// lifetime.idle defaulting to DefaultChildIdle when the template declares
// none. A child never inherits the roots' idle: the settings' app-wide idle
// is not pinned for a template (AppSettings.LifetimeFor).
func ChildLifetime(life LifetimeConfig) LifetimeConfig {
	if life.Idle == 0 {
		life.Idle = Duration(DefaultChildIdle)
	}
	return life
}

// WiretapConfig subscribes an agent to another agent's ledger: the inbound
// kinds the source processes and the outbound kinds it emits (outbox events
// and sends), optionally including everything spawned under the source.
// Source is an agent name in the manifest and an agent id on the row, or
// "*" (WiretapSourceForest) on both: every other root of the session.
// Events lists ledger event kinds to tap (park, cap_reached,
// turn_crashed, child_event, ...); a tap with events takes no inbound or
// outbound defaults: empty lists mean none.
type WiretapConfig struct {
	Source      string        `json:"source"`
	Descendants bool          `json:"descendants"`
	Inbound     []MessageKind `json:"inbound"`
	Outbound    []string      `json:"outbound"`
	Events      []string      `json:"events,omitempty"`
}

// InboundKinds are the inbound kinds a wiretap listens for, its defaults
// applied: the source's conversation (user messages and child reports;
// over a subtree, the chatter between its children too), unless it names
// kinds of its own or is an events tap (which asks for exactly what it
// lists).
func (c WiretapConfig) InboundKinds() []MessageKind {
	if len(c.Inbound) > 0 || len(c.Events) > 0 {
		return c.Inbound
	}
	kinds := []MessageKind{KindUserMsg, KindChildReport}
	if c.Descendants {
		kinds = append(kinds, KindPeerMsg)
	}
	return kinds
}

// HeardConfig is an agent's heard declaration (ModuleHeard): the kinds of
// the inbound messages it emits as heard entries.
type HeardConfig struct {
	Kinds []string `json:"kinds"`
}

// HeardKinds is what definition name emits as heard entries (TypeHeard)
// when it consumes a message of the kind (docs/2026-10-04-design-agent.md 3d: a
// binding watches what its source emits, so an agent others listen to
// emits what it heard): the kinds its own heard module declares, plus the
// inbound kinds of every wiretap whose source covers it (the wiretap names
// it; "*" and it is another root; or the wiretap takes descendants and it
// is no root, which may be spawned under the source). Sorted, unique; nil
// for none.
func (m Manifest) HeardKinds(name string) []string {
	set := map[string]bool{}
	if def, ok := m.Agents[name]; ok {
		if c, ok, err := ModuleConfig[HeardConfig](def.Modules, ModuleHeard); err == nil && ok {
			for _, k := range c.Kinds {
				set[k] = true
			}
		}
	}
	root := false
	for _, r := range m.Roots {
		root = root || r == name
	}
	for listener, def := range m.Agents {
		w, ok, err := ModuleConfig[WiretapConfig](def.Modules, ModuleWiretap)
		if err != nil || !ok {
			continue
		}
		covers := w.Source == name || (w.Source == WiretapSourceForest && root && listener != name) || (w.Descendants && !root)
		if !covers {
			continue
		}
		for _, k := range w.InboundKinds() {
			set[string(k)] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ClientEventsConfig promotes client_event subtypes to inbox delivery.
type ClientEventsConfig struct {
	Subtypes []string `json:"subtypes"`
}

// ModuleConfig decodes a module's config from an agent's modules map. ok is
// false when the module is absent; err reports malformed config.
func ModuleConfig[T any](modules map[string]json.RawMessage, name string) (cfg T, ok bool, err error) {
	raw, present := modules[name]
	if !present {
		return cfg, false, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, true, Invalid("malformed module config", FieldDetail("modules."+name, "format.json", err.Error()))
	}
	return cfg, true, nil
}

// WakeOf returns the agent's wake config or the default.
func WakeOf(a Agent) (WakeConfig, error) {
	cfg, ok, err := ModuleConfig[WakeConfig](a.Modules, ModuleWake)
	if err != nil || !ok {
		return DefaultWake(), err
	}
	return cfg, nil
}

// LifetimeOf returns the agent's lifetime config or the default.
func LifetimeOf(a Agent) (LifetimeConfig, error) {
	cfg, ok, err := ModuleConfig[LifetimeConfig](a.Modules, ModuleLifetime)
	if err != nil || !ok {
		return DefaultLifetime(), err
	}
	if cfg.Max == 0 {
		// a module without a max (a bundle's that omits it, or settings' keys
		// stamped where the bundle declared none) lives the default, never
		// zero, which would put the agent past its lifetime at its birth
		// (K-41); Idle stays as set: zero is never
		cfg.Max = DefaultLifetime().Max
	}
	if cfg.OnCrash == "" {
		cfg.OnCrash = DefaultLifetime().OnCrash
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = DefaultLifetime().MaxRetries
	}
	if cfg.RetryWakes == 0 {
		cfg.RetryWakes = DefaultLifetime().RetryWakes
	}
	return cfg, nil
}

// IsExposed reports whether the agent has an http module.
func IsExposed(a Agent) bool {
	_, ok := a.Modules[ModuleHTTP]
	return ok
}

// ExposedSurface is the http module an exposed child of parent carries:
// its parent's (the surface the parent is reached on), or an empty one.
func ExposedSurface(parent Agent) json.RawMessage {
	if own, ok := parent.Modules[ModuleHTTP]; ok && len(own) > 0 {
		return append(json.RawMessage(nil), own...)
	}
	return json.RawMessage(`{}`)
}

// ModuleSubagents is the host module that lets an agent spawn children from
// templates (model.md §6: the subagents module contributes spawn and join).
const ModuleSubagents = "subagents"

// SubagentTemplate names one agent definition (same app and version as the
// parent) the parent may spawn. Default names the template spawn uses when
// the model names none; When is guidance rendered into spawn's description.
type SubagentTemplate struct {
	Template string `json:"template"`
	Default  bool   `json:"default,omitempty"`
	When     string `json:"when,omitempty"`
	// Checkup schedules a rolling self-wake on the parent while a child of
	// this template runs (§7.3a); 0 = none unless spawn asks for one.
	Checkup Duration `json:"checkup,omitempty"`
	// Peers is the peer group children of this template join at spawn
	// (§7.3b): siblings in one group may message each other.
	Peers string `json:"peers,omitempty"`
	// CapMicros is the allowance a child of this template gets (§10.1): a
	// subtree cap on cost_micros (AllowanceCap); 0 = none of its own (its
	// spend still counts against every ancestor's allowance).
	CapMicros int64 `json:"cap_micros,omitempty"`
	// CloseOnReport stamps the child's own report module (ModuleReport) so
	// its first report is also its terminate (§7.3a): a one-shot template
	// (a researcher that answers once) does not linger `running` forever.
	// Default false: the child stays up for further checkups or sends.
	CloseOnReport bool `json:"close_on_report,omitempty"`
}

// ModuleReport is the host module a spawned child carries when its
// template asked for CloseOnReport: it is read by whatever executes the
// child's own turn (the script host's emit, today) to self-terminate right
// after the child's first report commits, the same path as a parent's
// terminate(child) (model.md §7.3a).
const ModuleReport = "report"

// ReportConfig is the report module's config on an agent row.
type ReportConfig struct {
	CloseOnReport bool `json:"close_on_report,omitempty"`
}

// ReportOf returns the agent's report config, zero without the module.
func ReportOf(a Agent) (ReportConfig, error) {
	cfg, _, err := ModuleConfig[ReportConfig](a.Modules, ModuleReport)
	return cfg, err
}

// PeersOf is the peer group a template grants, or "".
func (c SubagentsConfig) PeersOf(template string) string {
	for _, t := range c.Templates {
		if t.Template == template {
			return t.Peers
		}
	}
	return ""
}

// ModuleContext is the context module (model.md §9): the window, its folds
// and the transcript index. The loop offers recall wherever there is
// something to recall. (Notes and an agent's working memory are the memory
// module's: module/memory.)
const ModuleContext = "context"

// ContextConfig is the context module's config on an agent row.
type ContextConfig struct {
	// MaxMemory bounds the transcript index; 0 = the engine's default.
	MaxMemory int `json:"max_memory,omitempty"`
	// Maintenance names the model summaries run on (§9: a cheap model);
	// "" = the agent's own policy.
	Maintenance string `json:"maintenance,omitempty"`
	// CompactAfter is how many items beyond the window accumulate before
	// they are folded into a summary; 0 = half the window.
	CompactAfter int `json:"compact_after,omitempty"`
	// NoCompaction drops what leaves the window instead of summarizing it.
	NoCompaction bool `json:"no_compaction,omitempty"`
	// Strategy names the context strategy (§9 "Context strategy"): what
	// decides when to fold, how much, and how a child's report is
	// admitted; "" = "default". Others are registered with the loop.
	Strategy string `json:"strategy,omitempty"`
	// MaxInputTokens is the token budget of one request: past it (as
	// estimated from the provider's last reported usage) the window
	// folds; 0 = item counts only.
	MaxInputTokens int64 `json:"max_input_tokens,omitempty"`
	// FoldTo is the share of MaxInputTokens a token-triggered fold aims
	// to leave; 0 = DefaultFoldTo.
	FoldTo float64 `json:"fold_to,omitempty"`
	// ChildReportMaxChars is the largest child report admitted whole;
	// a longer one becomes a placeholder and a report: entry. 0 =
	// DefaultChildReportMaxChars; negative = no cap.
	ChildReportMaxChars int `json:"child_report_max_chars,omitempty"`
}

// ContextOf returns the agent's context config, zero without the module.
func ContextOf(a Agent) (ContextConfig, error) {
	cfg, _, err := ModuleConfig[ContextConfig](a.Modules, ModuleContext)
	return cfg, err
}

// WakeCheckup is the payload kind of a checkup wake: the parent looking in
// on a running child the way a person would (§7.3a). The payload names the
// child and the interval; the loop renders the child's state at delivery
// and re-stages the next one while the child runs.
const WakeCheckup = "checkup"

// CheckupPayload is a checkup wake's payload.
type CheckupPayload struct {
	Kind         string `json:"kind"` // WakeCheckup
	Child        string `json:"child"`
	Template     string `json:"template,omitempty"`
	EverySeconds int    `json:"every_seconds"`
}

// IsCheckup says whether m is a checkup wake, and for which child.
func IsCheckup(m Message) (CheckupPayload, bool) {
	if m.Kind != KindWake {
		return CheckupPayload{}, false
	}
	var p CheckupPayload
	if json.Unmarshal(m.Payload, &p) != nil || p.Kind != WakeCheckup || p.Child == "" {
		return CheckupPayload{}, false
	}
	return p, true
}

// A child's abnormal or terminal transitions, as child_event payloads name
// them (§7.3a). A normal completion is a child_report, never one of these.
const (
	ChildEventParked   = "parked"    // a resume whose call in flight says park, or onCrash: park
	ChildEventCrashed  = "crashed"   // the park for max_retries: the failures since the turn's last progress at the limit
	ChildEventStalled  = "stalled"   // the watchdog ended the turn
	ChildEventMaxSteps = "max_steps" // the wake policy's step ceiling
	ChildEventClosed   = "closed"    // the child closed
	ChildEventHeld     = "held"      // the child holds a call addressed to its parent (CallAddressee.Parent); not a transition, the child goes on waiting
)

// ChildEvent is a child_event message's payload.
type ChildEvent struct {
	Child       string `json:"child"`
	Template    string `json:"template"` // the child's definition urn
	Event       string `json:"event"`
	Status      string `json:"status"`
	ExitReason  string `json:"exit_reason,omitempty"`
	SpentMicros int64  `json:"spent_micros,omitempty"`
	Error       string `json:"error,omitempty"`
	// Hold is the call a "held" event tells of.
	Hold *ChildHold `json:"hold,omitempty"`
}

// ChildHold is what the event tells of a child's held call: which call, and
// when it expires. The event travels the parent's stream (outbound targets
// and A2A read it), so it carries neither the call's arguments nor its
// prompt: the parent reads those through the relay (usecase.AnswerChildHold's
// Hold, arbor:relay's relay.hold), a recorded read that is never on a stream.
type ChildHold struct {
	CallID    string    `json:"call_id"`
	Tool      string    `json:"tool"`
	ExpiresAt time.Time `json:"expires_at"`
}

// IsChildHeld reports whether m is a child's "held" event (ChildEventHeld):
// the child holds a call addressed to its parent. It is no report and no
// transition: it neither satisfies a pending join nor fails it, marks no
// child reported, and wakes no join.
func IsChildHeld(m Message) bool {
	if m.Kind != KindChildEvent {
		return false
	}
	var ev struct {
		Event string `json:"event"`
	}
	return json.Unmarshal(m.Payload, &ev) == nil && ev.Event == ChildEventHeld
}

// ChildEventPayload is the payload of a child's child_event: the event,
// filled from the child's row where ev leaves it blank.
func ChildEventPayload(child Agent, ev ChildEvent) json.RawMessage {
	ev.Child, ev.Template = child.ID, child.DefinitionURN
	if ev.Status == "" {
		ev.Status = string(child.Status)
	}
	if ev.SpentMicros == 0 {
		ev.SpentMicros = Spent(child) // its subtree's cost_micros
	}
	payload, _ := json.Marshal(ev)
	return payload
}

// ChildEventSend is the child_event a child's transition publishes: a fact
// of its own (ToNoOne), which its spawn binding delivers to its parent.
func ChildEventSend(child Agent, ev ChildEvent) Send {
	return Send{To: ToNoOne, Type: string(KindChildEvent), Body: ChildEventPayload(child, ev)}
}

// SubagentsConfig lists the templates an agent may spawn.
type SubagentsConfig struct {
	Templates []SubagentTemplate `json:"templates"`
	// MaxSpawnsPerTurn bounds the children one turn may spawn (found by the
	// soak: ~42 identical researchers in one turn); past it spawn returns an
	// error the model sees. Default DefaultMaxSpawnsPerTurn.
	MaxSpawnsPerTurn int `json:"max_spawns_per_turn,omitempty"`
}

// DefaultMaxSpawnsPerTurn is SubagentsConfig.MaxSpawnsPerTurn's default.
const DefaultMaxSpawnsPerTurn = 8

// SpawnsPerTurn is the per-turn spawn cap.
func (c SubagentsConfig) SpawnsPerTurn() int {
	if c.MaxSpawnsPerTurn > 0 {
		return c.MaxSpawnsPerTurn
	}
	return DefaultMaxSpawnsPerTurn
}

// DefaultTemplate is the template spawn uses when the model names none: the
// one marked Default, else the only one; "" when neither holds.
func (c SubagentsConfig) DefaultTemplate() string {
	for _, t := range c.Templates {
		if t.Default {
			return t.Template
		}
	}
	if len(c.Templates) == 1 {
		return c.Templates[0].Template
	}
	return ""
}

// Allows reports whether the template is listed.
func (c SubagentsConfig) Allows(template string) bool {
	for _, t := range c.Templates {
		if t.Template == template {
			return true
		}
	}
	return false
}

// SubagentsOf returns the agent's subagents config; ok is false without one.
func SubagentsOf(a Agent) (SubagentsConfig, bool, error) {
	return ModuleConfig[SubagentsConfig](a.Modules, ModuleSubagents)
}

// A join is the wake-policy predicate of model.md §7.4 ("joins are wakes
// plus a policy predicate over the inbox"), kept in the agent's own state
// (AgentState.Join): while a join is pending the agent is not claimed for
// child reports alone until every child listed has reported, or the
// deadline wake (a wake whose payload kind is WakeJoinTimeout) is due. Any
// other message kind still wakes the agent. The behavior records the join
// and clears it once it is met or timed out. The deadline wake names the
// children (JoinWakePayload), so the wake policy, which reads the inbox and
// never the state, lets their reports past wake.on (JoinedChildren,
// WakesJoin).

// WakeJoinTimeout is the "kind" a join's deadline wake carries in its payload.
const WakeJoinTimeout = "join-timeout"

// JoinState is the pending join (AgentState.Join).
type JoinState struct {
	ID       string    `json:"id,omitempty"` // matches the deadline wake's "join" field
	Children []string  `json:"children"`
	Deadline time.Time `json:"deadline"`
	// Wake is the deadline wake's message id: the step that meets the
	// join, or moves it to a new wake, withdraws it (Step.Withdraw).
	Wake string `json:"wake,omitempty"`
}

// JoinOf reads the pending join from an agent's state; ok is false when the
// state carries none.
func JoinOf(state json.RawMessage) (JoinState, bool) {
	j := AgentStateOf(state).Join
	if j == nil || len(j.Children) == 0 {
		return JoinState{}, false
	}
	return *j, true
}

// WithJoin returns state with the pending join set to j, or removed when j
// is nil. Empty or null state is treated as {}; a non-object state is
// returned as is.
func WithJoin(state json.RawMessage, j *JoinState) json.RawMessage {
	return UpdateAgentState(state, func(s *AgentState) {
		if j == nil {
			s.Join = nil
			return
		}
		c := *j
		s.Join = &c
	})
}

// IsJoinTimeout reports whether a message is a join's deadline wake.
func IsJoinTimeout(m Message) bool {
	if m.Kind != KindWake {
		return false
	}
	var p struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal(m.Payload, &p) == nil && p.Kind == WakeJoinTimeout
}

// JoinWakePayload is a join's deadline wake's payload: Kind
// WakeJoinTimeout, the join's id, the children it waits on and the text
// the model reads when it comes due.
type JoinWakePayload struct {
	Kind     string   `json:"kind"`
	Join     string   `json:"join"`
	Children []string `json:"children,omitempty"`
	Text     string   `json:"text,omitempty"`
}

// JoinedChildren is the children a pending join waits on, read off the
// kernel's inbox (every unprocessed message, due or not): the Children of
// each unprocessed join deadline wake. The wake row is the join's marker
// the wake policy can read (it never reads the actor's state); a join met
// before its deadline leaves its wake until then, so its children count
// as joined until it comes due and the loop drops it as stale. Nil when
// none is pending.
func JoinedChildren(inbox []Message) map[string]bool {
	var out map[string]bool
	for _, m := range inbox {
		if m.ProcessedAt != nil || !IsJoinTimeout(m) {
			continue
		}
		var p JoinWakePayload
		if json.Unmarshal(m.Payload, &p) != nil {
			continue
		}
		for _, c := range p.Children {
			if out == nil {
				out = map[string]bool{}
			}
			out[c] = true
		}
	}
	return out
}

// WakesJoin reports whether m answers a pending join: a child_report or a
// child_event from a child in joined (JoinedChildren). Such a message wakes
// its agent whatever the wake config's On and Batch say, as a held call's
// answer does (field report 2026-10-28, finding 11): the turn ended to wait
// for it.
func WakesJoin(m Message, joined map[string]bool) bool {
	if m.Kind != KindChildReport && m.Kind != KindChildEvent {
		return false
	}
	if IsChildHeld(m) {
		return false // the child waits on its parent's answer; it has not reported
	}
	return m.FromAgent != "" && joined[m.FromAgent]
}

// The agent's own state carries which of its children have reported,
// durably (AgentState.Children, model.md §7.3a): a child's report (or
// terminal child_event) stays recorded there across turns, so a later
// activation does not mistake an already-reported child for one still
// "awaiting report", and a join on it returns at once instead of waiting
// out its deadline. Bounded: a closed child's entry is dropped (its row's
// own status already says "closed"), and a `send` to a child clears its
// entry (a new task is owed a new report).

// ChildrenState is the durable reported set (AgentState.Children): each
// reported child's id mapped to the parent's epoch when the report (or
// terminal event) was consumed.
type ChildrenState struct {
	Reported map[string]int64 `json:"reported,omitempty"`
}

// ChildrenOf reads the durable children state from an agent's state; ok is
// false when the state carries none.
func ChildrenOf(state json.RawMessage) (ChildrenState, bool) {
	cs := AgentStateOf(state).Children
	if cs == nil || len(cs.Reported) == 0 {
		return ChildrenState{}, false
	}
	return *cs, true
}

// WithChildren returns state with the children state set to cs, or removed
// when cs is nil or empty. Empty or null state is treated as {}; a
// non-object state is returned as is.
func WithChildren(state json.RawMessage, cs *ChildrenState) json.RawMessage {
	return UpdateAgentState(state, func(s *AgentState) {
		if cs == nil || len(cs.Reported) == 0 {
			s.Children = nil
			return
		}
		c := *cs
		s.Children = &c
	})
}

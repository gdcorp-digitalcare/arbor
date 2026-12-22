package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// What a tool call produces (model.md §6 "What a tool call produces"): a
// result (its return value, journaled for the model), events (durable facts
// on the ledger, committed with the step that journals the result), and
// progress (ephemeral, on the live stream only). A Go tool gets each
// capability through the handle it is called with, never through its
// context: context.Context carries identity and trace, nothing else. The
// outbox is the agent's voice; a tool does not write to it.

// ToolCall is the handle a Go tool receives with each call
// (LoopTool.Call). The loop builds one per call and, once the call has
// returned, commits what it collected (events, cost) with the step that
// journals the result. A tool called outside the loop must be given one
// explicitly: a test passes a ToolCallRecorder.
type ToolCall interface {
	// ID is the call id the model gave the call: a tool that records more
	// than one fact for one call can tag them with it. It is the call's
	// idempotency key (model.md §3.3): the same when the resume rule runs
	// the call again after a crash, another for another call, and another
	// in a fork (a fork rekeys ids: another run). A tool whose effect lands
	// elsewhere hands it on, so a repeat is harmless; an MCP call carries
	// it as _meta.idempotency_key, a script handler reads it as
	// ctx.idempotencyKey.
	ID() string
	// Agent is the agent the call runs for.
	Agent() AgentRef
	// RecordEvent records a state transition as a ledger event committed
	// with the step that journals this call. Events are durable facts, not
	// logs: an extension must be able to rebuild its state from them, and
	// they are never auto-broadcast to clients. kind is namespaced
	// (`tldr.toolset_loaded`, ValidEventKind); payload is a JSON value of at
	// most MaxEventPayloadBytes (empty means {}). A refused event is an
	// error, and the loop logs it.
	RecordEvent(kind string, payload json.RawMessage) error
	// ReportCost says what the call cost (model.md §10.5), ahead of any
	// price sheet. Several reports add up; an unpriced one says nothing.
	ReportCost(cost Cost)
	// Random is the node's injected source of randomness.
	Random() Random
	// Progress tells whoever is watching the agent now what the call is
	// doing ("searching…"): an ephemeral frame on the agent's live stream,
	// never journaled, never on the ledger or in the outbox. Best-effort:
	// the loop coalesces frames (at most one per ToolProgressInterval per
	// call) and caps the text at MaxToolProgressChars; a surface that does
	// not expose progress drops it.
	Progress(text string)

	// Held calls (model.md §7.3c). A tool that cannot finish now returns a
	// Hold as its error, built by one of the two methods below; the loop
	// holds the call instead of journaling an error, and the call's answer
	// arrives in a later turn.
	//
	// Approved reports whether a person approved this call: true only on
	// the invocation that follows an approval (one the tool asked for with
	// NeedsApproval, or the tool's declaration did). by is who approved,
	// note what they said.
	Approved() (ok bool, by, note string)
	// NeedsApproval is the error that holds the call for a person's
	// approval, with the reason they are shown ("refund over $100"):
	// `return nil, call.NeedsApproval(reason)`. On approve the tool is
	// invoked again with the same arguments and Approved() true; on deny
	// the call's result is an error carrying the note. Asking again once
	// approved is an error result.
	NeedsApproval(reason string) error
	// Pending is the error that holds the call for long-running work the
	// tool started (§7.5): correlation names the job (shown to operators),
	// timeout bounds the wait (0: DefaultHeldTimeout). The completion
	// arrives as the call's result, answered by a service or operator, or
	// by whoever holds CompletionToken.
	Pending(correlation string, timeout time.Duration) error
	// CompletionToken is a secret for this call that lets its holder
	// answer it: hand it to the job the tool starts, then return Pending.
	// It is drawn on first use and kept hashed with the held call.
	CompletionToken() string
}

// CallApproval is the approval a re-invoked call carries
// (ToolCall.Approved).
type CallApproval struct {
	By   string
	Note string
}

// AgentRef names the agent a tool call runs for.
type AgentRef struct {
	SessionID     string
	AgentID       string
	ParentID      string // "" for a root
	DefinitionURN string // app:name:version
	Name          string // the agent's handle among its siblings
	Epoch         int64  // the turn
}

// RefOf is the AgentRef of a.
func RefOf(a Agent) AgentRef {
	return AgentRef{SessionID: a.SessionID, AgentID: a.ID, ParentID: a.ParentID, DefinitionURN: a.DefinitionURN, Name: a.Name, Epoch: a.Epoch}
}

// ToolProgressInterval is the least time between two progress frames of
// one call; frames in between are dropped.
const ToolProgressInterval = 250 * time.Millisecond

// MaxToolProgressChars caps one progress text; a longer one is cut.
const MaxToolProgressChars = 200

// StreamKindToolProgress is the kind of a progress frame on an agent's
// delta stream, and the name of the SSE event a tail delivers it as.
const StreamKindToolProgress = "tool_progress"

// ToolProgress is one progress frame's payload.
type ToolProgress struct {
	CallID string `json:"call_id"`
	Tool   string `json:"tool"`
	Text   string `json:"text"`
}

// ValidateEvent checks an extension event as ToolCall.RecordEvent (and a
// script's ctx.event) records it, and returns its payload ({} for an empty
// one).
func ValidateEvent(kind string, payload json.RawMessage) (json.RawMessage, error) {
	if len(strings.TrimSpace(string(payload))) == 0 {
		payload = json.RawMessage(`{}`)
	}
	switch {
	case !ValidEventKind(kind):
		return nil, Invalid(fmt.Sprintf("event kind %q must be namespaced lower snake case, e.g. ext.thing_happened", kind),
			FieldDetail("kind", "format.event_kind", `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`))
	case len(payload) > MaxEventPayloadBytes:
		return nil, Invalid(fmt.Sprintf("event %s payload is %d bytes; at most %d", kind, len(payload), MaxEventPayloadBytes),
			FieldDetail("payload", "range.size", fmt.Sprintf("at most %d bytes", MaxEventPayloadBytes)))
	case !json.Valid(payload):
		return nil, Invalid(fmt.Sprintf("event %s payload is not JSON", kind), FieldDetail("payload", "format.json", "must be a JSON value"))
	}
	return append(json.RawMessage(nil), payload...), nil
}

// CapProgress cuts a progress text to MaxToolProgressChars runes.
func CapProgress(text string) string {
	if utf8.RuneCountInString(text) <= MaxToolProgressChars {
		return text
	}
	return string([]rune(text)[:MaxToolProgressChars])
}

// ToolCallRecorder is a ToolCall that keeps what the tool did: the events it
// recorded and the ones refused, what it reported it cost, and its
// progress. A tool test passes one and asserts on it; the loop builds its
// own handle on one. Set the exported fields before the call; the methods
// are safe for concurrent use.
type ToolCallRecorder struct {
	CallID string
	Ref    AgentRef
	// Rand is what Random answers; NewToolCallRecorder seeds one so a test
	// is reproducible.
	Rand Random
	// OnProgress, when set, receives each (capped) progress text after the
	// recorder keeps it: the loop writes the live frame through it.
	OnProgress func(text string)
	// Approval is what Approved reports: nil until a person approved the
	// call.
	Approval *CallApproval
	// NewToken draws the completion token (CompletionToken) on first use;
	// nil draws NewCallToken.
	NewToken func() string

	mu       sync.Mutex
	counted  Meter
	events   []LedgerEventInput
	rejected []error
	cost     Cost
	priced   bool
	progress []string
	token    string
}

// NewToolCallRecorder is a recorder for the call id, drawing from a seeded
// Random.
func NewToolCallRecorder(callID string) *ToolCallRecorder {
	return &ToolCallRecorder{CallID: callID, Rand: SeededRandom(1)}
}

// ID implements ToolCall.
func (r *ToolCallRecorder) ID() string { return r.CallID }

// Agent implements ToolCall.
func (r *ToolCallRecorder) Agent() AgentRef { return r.Ref }

// Random implements ToolCall.
func (r *ToolCallRecorder) Random() Random { return r.Rand }

// RecordEvent implements ToolCall.
func (r *ToolCallRecorder) RecordEvent(kind string, payload json.RawMessage) error {
	p, err := ValidateEvent(kind, payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.rejected = append(r.rejected, err)
		return err
	}
	r.events = append(r.events, LedgerEventInput{Kind: kind, Payload: p})
	return nil
}

// ReportCost implements ToolCall.
func (r *ToolCallRecorder) ReportCost(cost Cost) {
	if !cost.Priced {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.priced {
		r.cost, r.priced = cost, true
		return
	}
	r.cost.Total += cost.Total
	r.cost.Input += cost.Input
	r.cost.Output += cost.Output
	r.cost.CacheRead += cost.CacheRead
	r.cost.CacheWrite += cost.CacheWrite
	r.cost.Reasoning += cost.Reasoning
	r.cost.Tools += cost.Tools
}

// Progress implements ToolCall.
func (r *ToolCallRecorder) Progress(text string) {
	text = CapProgress(text)
	r.mu.Lock()
	r.progress = append(r.progress, text)
	on := r.OnProgress
	r.mu.Unlock()
	if on != nil {
		on(text)
	}
}

// Approved implements ToolCall.
func (r *ToolCallRecorder) Approved() (bool, string, string) {
	if r.Approval == nil {
		return false, "", ""
	}
	return true, r.Approval.By, r.Approval.Note
}

// NeedsApproval implements ToolCall.
func (r *ToolCallRecorder) NeedsApproval(reason string) error {
	return &Hold{Reason: HoldApproval, Prompt: strings.TrimSpace(reason)}
}

// Pending implements ToolCall.
func (r *ToolCallRecorder) Pending(correlation string, timeout time.Duration) error {
	return &Hold{Reason: HoldExternal, Correlation: strings.TrimSpace(correlation), Timeout: timeout}
}

// CompletionToken implements ToolCall.
func (r *ToolCallRecorder) CompletionToken() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.token == "" {
		if r.NewToken != nil {
			r.token = r.NewToken()
		} else {
			r.token = NewCallToken()
		}
	}
	return r.token
}

// Token is the completion token the call drew, or "" when it drew none.
func (r *ToolCallRecorder) Token() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.token
}

// Events is what the call recorded, in order.
func (r *ToolCallRecorder) Events() []LedgerEventInput {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]LedgerEventInput(nil), r.events...)
}

// Rejected is what the call tried to record and was refused.
func (r *ToolCallRecorder) Rejected() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.rejected...)
}

// Cost is what the call reported it cost, if it reported anything priced.
func (r *ToolCallRecorder) Cost() (Cost, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cost, r.priced
}

// Count adds to the counters the call commits with its result
// (StepCall.Count): a host module's own, such as arbor:http's.
func (r *ToolCallRecorder) Count(m Meter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counted = r.counted.Plus(m)
}

// Counted is what the call counted (Count); nil when nothing.
func (r *ToolCallRecorder) Counted() Meter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counted.Clone()
}

// Progressed is every progress text the call gave, capped, in order.
func (r *ToolCallRecorder) Progressed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.progress...)
}

// reservedOutboxKinds are the outbox kinds only the platform emits: a
// budget or guardrail error, the join/children status note (model.md
// §7.3a), a held call's signal (call_waiting, §7.3c; approval_required, its
// name before 2026-10-03, stays reserved so no bundle forges it for an
// older client), a retracted reply (§11), a model fallback notice, and a
// tool's progress frame's name. A hook speaks for
// the agent (its reply, its outcome, kinds of its own) but may not forge
// one of these: a client must be able to trust what each means.
var reservedOutboxKinds = []string{"error", "status", OutboxCallWaiting, OutboxCallSettled, "approval_required", "retract", "fallback", StreamKindToolProgress}

// ReservedOutboxKind reports whether kind is one only the platform emits.
func ReservedOutboxKind(kind string) bool {
	for _, k := range reservedOutboxKinds {
		if kind == k {
			return true
		}
	}
	return false
}

// ReservedOutboxKinds lists them, for an error that names them.
func ReservedOutboxKinds() []string { return append([]string(nil), reservedOutboxKinds...) }

// StepCall is what a tool call's handle offers beyond ToolCall when the
// call is made from a step that can carry its effects (the loop's handle):
// a resource module's tool reaches the step through it
// (docs/2026-10-04-design-resource.md §1 "Methods and tools").
//
//   - Emit stages an entry on the actor's outbox, For none (ToNoOne),
//     committed with the call's result: a published fact such as
//     artifact_written. Its type is the module's (no namespacing rule).
//   - EmitFor stages an entry the actor sends outside (ToOutside) for an
//     audience (EntryFor: every participant, one, a role), committed with
//     the call's result: what a participant reads of the call on the
//     outbox (docs/2026-10-04-design-access.md §4 "Decided" 1), a roll's dice for
//     the table, its secret numbers for the GM. A stream admits each
//     listener by the audience; a reserved kind (ReservedOutboxKind) is
//     refused at the commit.
//   - State is the actor's state under key as the call sees it (what
//     earlier calls of the turn set included); UpdateState changes it
//     atomically (fn gets the current value and returns the new one, or an
//     error that changes nothing and is returned), and the change commits
//     with the call's result (a crashed turn resumes with it), then rides
//     the actor's state like any other key.
//   - JournalAs makes the journal keep placeholder in place of the call's
//     result: the model reads the result this turn only.
//   - Count adds to the meter's counters, committed with the call's result
//     beside what the call cost: a host module's own counters, such as
//     arbor:http's (docs/2026-10-10-design-http.md §5). ToolCallRecorder keeps them
//     (Counted).
type StepCall interface {
	ToolCall
	Count(m Meter)
	Emit(typ string, body json.RawMessage)
	EmitFor(typ string, body json.RawMessage, audience EntryFor)
	State(key string) json.RawMessage
	UpdateState(key string, fn func(cur json.RawMessage) (json.RawMessage, error)) error
	JournalAs(placeholder json.RawMessage)
}

// DroppableCall is the face of the loop's handle for one attempt of a call
// whose tool declares a retry (ToolRetry): when an attempt fails and the
// call is tried again, everything the attempt did through its handle is
// dropped (what it recorded, staged, changed in the agent's state, set for
// the journal), and OnDropped tells the code the handle was given that it
// was, so that code drops what it staged anywhere else (a script tool's
// sends and spawns, staged in the script host). f runs once, before the
// next attempt starts, and never for the attempt that is the call's.
type DroppableCall interface {
	ToolCall
	OnDropped(f func())
}

// SendingCall is the face of the loop's handle that takes a send staged
// by the code the handle was given (a script tool's ctx.send, ctx.spawn,
// ctx.emit, ctx.close): the send commits with the call's result, in the
// checkpoint that journals the call, as a platform tool's do (model.md
// §7.2), never waiting for the turn's final step. It goes with the
// attempt when the attempt is dropped (DroppableCall), and with the call
// when an approval or a client hold is answered by running it again.
type SendingCall interface {
	ToolCall
	StageSend(s Send)
}

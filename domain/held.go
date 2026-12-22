package domain

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Held calls (model.md §7.3c "Held calls: approval, client tools, external
// work"). A tool call ends in a status: completed (a result), failed (an
// error result), or held, waiting on one of three things:
//
//   - approval: a person's permission. Asked before the first run when the
//     tool is declared NeedsApproval or a guardrail says approve, or asked by
//     the tool itself at run time (ToolCall.NeedsApproval): on approve the
//     tool is invoked again with the approval on its handle.
//   - client: a client tool (LoopTool.RunsOnClient). The platform never runs
//     it; the client's answer is the result.
//   - external: long-running work (§7.5). The tool started something and
//     returned ToolCall.Pending; the completion arrives later as the result.
//
// One mechanism serves all three. The held calls are journaled unanswered
// and staged in the agent's own state (AgentState.Held, a HoldState); the
// loop records each request; the platform emits one `call_waiting` outbox
// signal per call; a self-addressed timeout wake is staged per call; and
// the turn ends (the step that held them is its final one). Waiting is the
// behavior's, not the kernel's (docs/2026-10-04-design-agent.md decision 1): the
// kernel wakes the agent for whatever arrives (an answer at once,
// IsHeldCallMessage), and while the record is set the loop passes every
// batch that does not complete it: a step that consumes the batch, records
// the answers that arrived (HoldState.Answers) and the messages (Items),
// and makes no model call. The turn that completes it (every held call
// answered or timed out, counting the answers recorded) applies every
// answer, clears the record in its final commit, and replays the waiting
// calls before the model runs.

// HoldReason is what a held call waits on.
type HoldReason string

const (
	HoldApproval HoldReason = "approval"
	HoldClient   HoldReason = "client"
	HoldExternal HoldReason = "external"
)

// Valid reports whether r is one of the three reasons.
func (r HoldReason) Valid() bool {
	return r == HoldApproval || r == HoldClient || r == HoldExternal
}

// ClientEventCallAnswer is the client_event subtype that answers a held
// call (any reason). ClientEventApproval is the older approval-only form
// ({call_id, approved, note}), still accepted.
const (
	ClientEventCallAnswer = "call_answer"
	ClientEventApproval   = "approval"
)

// The timeout wakes: an approval's keeps its name; a client or external
// call's is call_timeout. Both carry {kind, call_id}.
const (
	WakeApprovalTimeout = "approval_timeout"
	WakeCallTimeout     = "call_timeout"
)

// DefaultApprovalTimeout is how long a call waits for its approval before it
// is treated as denied; DefaultHeldTimeout is the same for a client or
// external call that names no timeout of its own.
const (
	DefaultApprovalTimeout = time.Hour
	DefaultHeldTimeout     = time.Hour
)

// Refusal codes: an answer to a call that is not waiting (never held,
// already answered and resumed, or timed out). An approval's keeps its
// older code.
const (
	CodeNoPendingApproval = "conflict.no_pending_approval"
	CodeNoPendingCall     = "conflict.no_pending_call"
)

// MaxCallAnswerBytes bounds the result a client or an external system
// answers with.
const MaxCallAnswerBytes = 64 * 1024

// Ledger events. An approval keeps its four names (they are in ledgers and
// the console); a client or external call records the generic three.
const (
	LedgerEventApprovalRequested = "approval_requested" // {call_id, tool, prompt?}
	LedgerEventApprovalGranted   = "approval_granted"   // {call_id, by, note?}
	LedgerEventApprovalDenied    = "approval_denied"    // {call_id, by, note?}
	LedgerEventApprovalTimedOut  = "approval_timed_out" // {call_id, by}

	LedgerEventCallRequested = "call_requested" // {call_id, tool, reason, to?, correlation?, expires_at}
	LedgerEventCallAnswered  = "call_answered"  // {call_id, tool, reason, to?, kind, by, posted_by?, note?}
	LedgerEventCallTimedOut  = "call_timed_out" // {call_id, tool, reason, to?}
)

// OutboxCallWaiting is the one signal a client gets for a held call:
// {call_id, tool, reason, agent_id, arguments (approval and client),
// prompt?, to?, params? (client), correlation? (external), expires_at}. Only the platform
// emits it (ReservedOutboxKind).
const OutboxCallWaiting = "call_waiting"

// OutboxCallSettled is call_waiting's counterpart (docs/2026-10-04-design-access.md §5
// 4b): the call is settled, {call_id, tool, reason, agent_id, settled, to?},
// settled one of CallSettlements. A client learns from it that a call it
// was shown waiting is answered, from a fact, whoever answered it. Only the
// platform emits it (ReservedOutboxKind).
const OutboxCallSettled = "call_settled"

// How a held call was settled (OutboxCallSettled's settled).
const (
	CallSettledApproved = "approved"
	CallSettledDenied   = "denied"
	CallSettledAnswered = "answered"
	CallSettledTimedOut = "timed_out"
)

// CallSettlement is how the loop's decision event settled a held call
// (LedgerEventApprovalGranted, ...), "" for another event.
func CallSettlement(event string) string {
	switch event {
	case LedgerEventApprovalGranted:
		return CallSettledApproved
	case LedgerEventApprovalDenied:
		return CallSettledDenied
	case LedgerEventCallAnswered:
		return CallSettledAnswered
	case LedgerEventApprovalTimedOut, LedgerEventCallTimedOut:
		return CallSettledTimedOut
	}
	return ""
}

// DecidedCalls is the held calls steps decided, by call id: each loop note
// of a decision (approval granted, denied or timed out; call answered or
// timed out) the steps record, read off its call_id. The answering turn's
// first commit carries every decision of the record with the results that
// are answers, while the state it commits is still the claimed one, the
// calls in it, until the turn's final step (docs/held-calls.md, K). So the
// steps since the hold (StepsSinceHeld) say which calls of the committed
// record are decided already: the next turn never decides them again, and
// the door refuses a further answer.
func DecidedCalls(steps []TurnStep) map[string]bool {
	var out map[string]bool
	for _, s := range steps {
		for _, n := range s.Notes {
			kind, ok := LoopNoteKind(n.Type)
			if !ok || CallSettlement(kind) == "" {
				continue
			}
			var p struct {
				CallID string `json:"call_id"`
			}
			if json.Unmarshal(n.Body, &p) != nil || p.CallID == "" {
				continue
			}
			if out == nil {
				out = map[string]bool{}
			}
			out[p.CallID] = true
		}
	}
	return out
}

// StepsSinceHeld is the steps agentID committed after the step that held
// the calls of hs, oldest first: read back from the head of its own ledger
// to the step whose notes request one of them (the loop's approval_requested
// or call_requested note, committed with the record itself), which is not
// included. DecidedCalls over them says which calls of the record are
// decided, wherever the deciding step lies: before a final step that left
// the record as claimed (a park never touches the state) as much as in an
// unfinished turn. The read is bounded by the hold: the steps since it,
// passes and parks among them, and nothing of the session before it. With
// no call held, or no reader, it reads nothing. A record whose holding step
// carries no request note (written by hand, not by the loop) is read back
// to the start of the actor's ledger.
func StepsSinceHeld(ctx context.Context, r LedgerReader, agentID string, hs HoldState) ([]TurnStep, error) {
	if r == nil || len(hs.Calls) == 0 {
		return nil, nil
	}
	ids := make(map[string]bool, len(hs.Calls))
	for _, c := range hs.Calls {
		ids[c.CallID] = true
	}
	requested := func(s TurnStep) bool {
		for _, n := range s.Notes {
			kind, ok := LoopNoteKind(n.Type)
			if !ok || (kind != LedgerEventApprovalRequested && kind != LedgerEventCallRequested) {
				continue
			}
			var p struct {
				CallID string `json:"call_id"`
			}
			if json.Unmarshal(n.Body, &p) == nil && ids[p.CallID] {
				return true
			}
		}
		return false
	}
	var steps []TurnStep
	it := r.Back(ctx, 0)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if e.Kind != ActorRecorded {
			continue
		}
		s := recordedStep(agentID, e)
		if requested(s) {
			break
		}
		steps = append(steps, s)
	}
	for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
		steps[i], steps[j] = steps[j], steps[i]
	}
	return steps, nil
}

// CallAddressee is who a held call waits on: a participant (by id), anyone
// holding a role, or the operators (an employee or the service; for an
// approval). Nil on a HeldCall: anyone who may post to the agent. An
// approval is addressed like a client call (tasks 26): declared on the tool
// (ToolAnnotations.ApprovalTo), on a guardrail's approve rule
// (GuardrailRule.To), or by the tool at run time (ApprovalFrom); an
// approval that names none takes the loop's default
// (LoopRequest.ApprovalTo: the operators in an app that declares
// participants, else anyone who may post).
type CallAddressee struct {
	Role        string `json:"role,omitempty" arbor:""`
	Participant string `json:"participant,omitempty" arbor:""`
	Operators   bool   `json:"operators,omitempty" arbor:""`
	// Parent is the actor that spawned the holder: the hold waits on it, and
	// it answers through the node's relay (usecase.AnswerChildHold), which
	// checks the answerer is that parent. No participant answers it at the
	// door; an operator or the service still may. The holder is told in its
	// step (child_event "held", ChildEventHeld).
	Parent bool `json:"parent,omitempty" arbor:""`
}

// Describe is the addressee in a sentence: "participant p1", "role gm",
// "the operators".
func (to *CallAddressee) Describe() string {
	switch {
	case to == nil:
		return "anyone who may post"
	case to.Operators:
		return "the operators"
	case to.Parent:
		return "its parent"
	case to.Participant != "":
		return "participant " + to.Participant
	}
	return "role " + to.Role
}

// addresseeDetails checks a declared addressee: exactly one of
// participant, role, operators or parent, and a well-formed role name.
func addresseeDetails(field string, to *CallAddressee) []Detail {
	if to == nil {
		return nil
	}
	n := 0
	for _, set := range []bool{to.Participant != "", to.Role != "", to.Operators, to.Parent} {
		if set {
			n++
		}
	}
	if n != 1 {
		return []Detail{FieldDetail(field, "one_of", "to names exactly one of participant, role, operators or parent")}
	}
	if to.Role != "" && !ValidRoleName(to.Role) {
		return []Detail{FieldDetail(field+".role", "format", fmt.Sprintf("%q is not a role name", to.Role))}
	}
	return nil
}

// HeldCall is one call waiting, as recorded in state.held.
type HeldCall struct {
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Reason    HoldReason      `json:"reason"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// Prompt is what the asker says: the reason a tool gave when it asked
	// for approval at run time.
	Prompt string         `json:"prompt,omitempty"`
	To     *CallAddressee `json:"to,omitempty"`
	// Params is a client tool's parameter schema: what a client (or the
	// console) builds its answer form from.
	Params json.RawMessage `json:"params,omitempty"`
	// Correlation is an external call's job reference (ToolCall.Pending);
	// TokenHash the sha256 of its completion token (ToolCall.CompletionToken):
	// whoever holds the token may answer.
	Correlation string `json:"correlation,omitempty"`
	TokenHash   string `json:"token_hash,omitempty"`
	// Dynamic says the tool itself asked for approval at run time: on
	// approve it is invoked again with the approval on its handle.
	Dynamic bool `json:"dynamic,omitempty"`
	// Interrupted says the call was in flight when its node restarted and
	// its tool's interrupted setting is ask (ToolAnnotations.Interrupted):
	// an approval to run it again, its Prompt InterruptedPrompt. Approved
	// runs it again under the same call id; denied, or timed out, hands the
	// model the call's outcome as unknown; a result (CheckCallAnswer) says
	// it had already completed.
	Interrupted bool `json:"interrupted,omitempty"`
	// Connection is the connection a client call waits for its holder to
	// authorize (docs/2026-11-10-design-connections.md §6), and URL where the holder
	// authorizes it (the flow's start, minted with the hold): the callback
	// answers the call and the tool runs again with the token. A reader
	// who may not answer the call never reads the URL (OutboxPayload).
	Connection  string    `json:"connection,omitempty"`
	URL         string    `json:"url,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	// Wake is the id of the call's timeout wake, the message the hold
	// sent itself due at ExpiresAt: the step that takes the call's answer
	// withdraws it (Step.Withdraw), so it never arrives stale.
	Wake string `json:"wake,omitempty"`
}

// HoldState is the record at state.held: the calls waiting, and the
// conversation items of messages consumed while they waited (a turn that
// answered an earlier call and stopped at a later one): the model sees them
// once every call is answered, since no model API accepts a message between
// a call and its result.
type HoldState struct {
	Calls []HeldCall `json:"calls"`
	Items []Item     `json:"items,omitempty"`
	// Answers are the answers (and timeout wakes) a passed batch brought
	// before every call was answered: the turn that completes the record
	// reads them with its own batch.
	Answers []HeldAnswer `json:"answers,omitempty"`
}

// HeldAnswer is a held call's answer or timeout wake as recorded until the
// record completes: the message's kind and payload.
type HeldAnswer struct {
	Kind    MessageKind     `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// AnswerOf is the recorded form of m.
func AnswerOf(m Message) HeldAnswer { return HeldAnswer{Kind: m.Kind, Payload: m.Payload} }

// Message is the recorded answer as the message it was.
func (a HeldAnswer) Message() Message { return Message{Kind: a.Kind, Payload: a.Payload} }

// Find is the held call with the id.
func (h HoldState) Find(callID string) (HeldCall, bool) {
	for _, c := range h.Calls {
		if c.CallID == callID {
			return c, true
		}
	}
	return HeldCall{}, false
}

// HeldOf reads the held calls from an agent's state (AgentState.Held); ok
// is false when it carries none.
func HeldOf(state json.RawMessage) (HoldState, bool) {
	h := AgentStateOf(state).Held
	if h == nil || len(h.Calls) == 0 {
		return HoldState{}, false
	}
	return *h, true
}

// WithHeld returns state with the held calls set to h, or removed when h is
// nil or holds no call. Empty or null state is treated as {}.
func WithHeld(state json.RawMessage, h *HoldState) json.RawMessage {
	return UpdateAgentState(state, func(s *AgentState) {
		if h == nil || len(h.Calls) == 0 {
			s.Held = nil
			return
		}
		c := *h
		s.Held = &c
	})
}

// NewCallToken draws a completion token: 32 bytes from the system's secure
// source, hex. A secret, so never the injected (seedable) Random.
func NewCallToken() string {
	var b [32]byte
	if _, err := crand.Read(b[:]); err != nil {
		panic("arbor: no secure randomness: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// HashCallToken is how a completion token is kept: never in clear.
func HashCallToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ---- answers -------------------------------------------------------------------

// CallAnswerKind is how a held call was answered.
type CallAnswerKind string

const (
	AnswerApprove  CallAnswerKind = "approve"  // approval: run it
	AnswerDeny     CallAnswerKind = "deny"     // approval: refuse it (Note says why)
	AnswerResult   CallAnswerKind = "result"   // client: Result is the call's result
	AnswerComplete CallAnswerKind = "complete" // external: Result is the call's result
	AnswerFail     CallAnswerKind = "fail"     // client or external: the call failed (Note says why)
)

// CallAnswer is the payload of a call_answer client event, as it lands
// (normalized by CheckCallAnswer). By is the identity that answered and
// PostedBy the operator who answered for the addressee, both stamped by the
// client door, never the client's claim.
type CallAnswer struct {
	Subtype string          `json:"subtype"`
	CallID  string          `json:"call_id"`
	Kind    CallAnswerKind  `json:"kind"`
	Result  json.RawMessage `json:"result,omitempty"`
	Note    string          `json:"note,omitempty"`
	By      string          `json:"by,omitempty"`
	// PostedBy is who posted the answer for By: a trusted caller acting as
	// the participant (a delegated identity's Actor), or an employee or service identity
	// answering a client call addressed to someone else (then By is itself).
	PostedBy string `json:"posted_by,omitempty"`
	// ByPrivileged is stamped by the door (CheckCallAnswer), never the
	// client's: the answerer was an operator or a service (Caller.Privileged),
	// the class that may answer any hold. The interrupted call's rerun
	// carries its approval to the handler only for such an answerer.
	ByPrivileged bool `json:"by_privileged,omitempty"`
}

// Approved reports whether the answer approves the call.
func (a CallAnswer) Approved() bool { return a.Kind == AnswerApprove }

// IsCallAnswer reports whether m answers a held call: a client_event of
// subtype call_answer, or of the older subtype approval ({approved} read as
// approve or deny).
func IsCallAnswer(m Message) (CallAnswer, bool) {
	if m.Kind != KindClientEvent {
		return CallAnswer{}, false
	}
	var p struct {
		CallAnswer
		Approved *bool `json:"approved"`
	}
	if json.Unmarshal(m.Payload, &p) != nil || p.CallID == "" {
		return CallAnswer{}, false
	}
	a := p.CallAnswer
	switch a.Subtype {
	case ClientEventCallAnswer:
		return a, a.Kind != ""
	case ClientEventApproval:
		a.Kind = AnswerDeny
		if p.Approved != nil && *p.Approved {
			a.Kind = AnswerApprove
		}
		return a, true
	}
	return CallAnswer{}, false
}

// IsCallTimeout reports whether m is a held call's timeout wake (either
// name), and for which call.
func IsCallTimeout(m Message) (callID string, ok bool) {
	if m.Kind != KindWake {
		return "", false
	}
	var p struct {
		Kind   string `json:"kind"`
		CallID string `json:"call_id"`
	}
	if json.Unmarshal(m.Payload, &p) != nil || (p.Kind != WakeApprovalTimeout && p.Kind != WakeCallTimeout) || p.CallID == "" {
		return "", false
	}
	return p.CallID, true
}

// IsHeldCallMessage reports whether m answers a held call or is one's
// timeout wake: the turn reads them, the model never does.
func IsHeldCallMessage(m Message) bool {
	if _, ok := IsCallAnswer(m); ok {
		return true
	}
	_, ok := IsCallTimeout(m)
	return ok
}

// ResolvesCall reports whether m settles held call callID: its answer or
// its timeout wake.
func ResolvesCall(callID string, m Message) bool {
	if a, ok := IsCallAnswer(m); ok {
		return a.CallID == callID
	}
	id, ok := IsCallTimeout(m)
	return ok && id == callID
}

// Completes reports whether batch, with the answers recorded already
// (Answers), resolves every held call: an answer or a timeout wake each.
// This is what the loop's turn needs to resume: until then it passes.
func (h HoldState) Completes(batch []Message) bool {
	for _, c := range h.Calls {
		resolved := false
		for _, m := range batch {
			if ResolvesCall(c.CallID, m) {
				resolved = true
				break
			}
		}
		for _, a := range h.Answers {
			if resolved {
				break
			}
			resolved = ResolvesCall(c.CallID, a.Message())
		}
		if !resolved {
			return false
		}
	}
	return true
}

// AnswerInput is an answer as a client gives it (the answer route's body,
// or a call_answer client event's payload before it is normalized).
type AnswerInput struct {
	CallID   string          `json:"call_id"`
	Approved *bool           `json:"approved,omitempty"`
	Note     string          `json:"note,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *string         `json:"error,omitempty"`
	// Token is an external call's completion token: whoever holds it may
	// answer. It is checked and dropped, never stored.
	Token string `json:"token,omitempty"`
	// ByParent is the actor answering as the holder's parent, for a hold
	// addressed to the parent (CallAddressee.Parent). Never on the wire:
	// only usecase.AnswerChildHold sets it, from the activation of the
	// actor whose code made the call.
	ByParent string `json:"-"`
}

// CheckCallAnswer validates an answer against the agent it is addressed to
// and the session it lives in, and returns it normalized (the CallAnswer
// that lands as the client event). The call must be held
// (CodeNoPendingApproval / CodeNoPendingCall otherwise); the answer must fit
// its reason (approved for an approval, or for an interrupted call's a
// result alone: it had already completed; result or error for a client or
// external call); and the answerer must be one who may answer it:
//
//   - approval or client: the addressee (the participant, or a holder of the role), or
//     anyone who may post when the call is unaddressed (the caller checked
//     that); an addressee of the operators takes only an operator or a
//     service answering as itself; a trusted caller acting as the
//     addressee (a delegated identity: By is the participant, PostedBy the
//     caller); an operator or a service answering as itself may answer for
//     the addressee (By and PostedBy both itself). One acting as someone
//     who is not the addressee is refused.
//   - external: an operator or a service, or the holder of the call's
//     completion token.
func CheckCallAnswer(a Agent, who Caller, in AnswerInput) (CallAnswer, error) {
	if strings.TrimSpace(in.CallID) == "" {
		return CallAnswer{}, Invalid("an answer names the call", FieldDetail("call_id", "required", "the id of the tool call being answered"))
	}
	held, _ := HeldOf(a.State)
	c, ok := held.Find(in.CallID)
	if !ok {
		code, what := noPending(in)
		return CallAnswer{}, Conflict(code, fmt.Sprintf("tool call %q is not waiting for %s", in.CallID, what)).WithRetryable(false).
			WithDetails(FieldDetail("call_id", "not_pending", "no such call is waiting"))
	}
	p := who.Poster()
	out := CallAnswer{Subtype: ClientEventCallAnswer, CallID: c.CallID, Note: strings.TrimSpace(in.Note), By: p.By, PostedBy: p.PostedBy, ByPrivileged: who.Privileged()}
	if c.Reason == HoldApproval && c.Interrupted && in.Approved == nil && in.Error == nil && in.Result != nil {
		// an interrupted call's third answer: it had already completed (a
		// result in its handler's place; null when not known); asked of
		// the approval's addressee, as approved and denied are
		if err := checkAnswerResult(in.Result); err != nil {
			return CallAnswer{}, err
		}
		out.Kind, out.Result = AnswerResult, append(json.RawMessage(nil), in.Result...)
		if err := mayAnswer(a, c, who, in, &out); err != nil {
			return CallAnswer{}, err
		}
		return out, nil
	}
	if c.Reason == HoldApproval {
		if in.Approved == nil {
			return CallAnswer{}, Invalid("an approval needs approved", FieldDetail("approved", "required", "true to run the call, false to refuse it"))
		}
		if in.Result != nil || in.Error != nil {
			return CallAnswer{}, Invalid("an approval is answered with approved, not a result",
				FieldDetail("result", "not_allowed", "this call waits for approval: answer {approved, note?}"))
		}
		out.Kind = AnswerDeny
		if *in.Approved {
			out.Kind = AnswerApprove
		}
		if err := mayAnswer(a, c, who, in, &out); err != nil {
			return CallAnswer{}, err
		}
		return out, nil
	}
	if in.Approved != nil {
		return CallAnswer{}, Invalid(fmt.Sprintf("this call waits on the %s, not for approval", c.Reason),
			FieldDetail("approved", "not_allowed", "answer {result} or {error}"))
	}
	switch {
	case in.Result != nil && in.Error != nil:
		return CallAnswer{}, Invalid("an answer is a result or an error, not both", FieldDetail("error", "not_allowed", "give result or error"))
	case in.Error != nil:
		out.Kind = AnswerFail
		if e := strings.TrimSpace(*in.Error); e != "" {
			out.Note = e
		}
		if out.Note == "" {
			out.Note = "failed"
		}
	case in.Result != nil:
		if err := checkAnswerResult(in.Result); err != nil {
			return CallAnswer{}, err
		}
		out.Result = append(json.RawMessage(nil), in.Result...)
		out.Kind = AnswerResult
		if c.Reason == HoldExternal {
			out.Kind = AnswerComplete
		}
	default:
		return CallAnswer{}, Invalid("an answer needs result or error", FieldDetail("result", "required", "the call's result, or error with why it failed"))
	}
	if err := mayAnswer(a, c, who, in, &out); err != nil {
		return CallAnswer{}, err
	}
	return out, nil
}

// checkAnswerResult bounds an answer's result and checks it is JSON.
func checkAnswerResult(r json.RawMessage) error {
	if len(r) > MaxCallAnswerBytes {
		return Invalid(fmt.Sprintf("the result is %d bytes; at most %d", len(r), MaxCallAnswerBytes),
			FieldDetail("result", "range.size", fmt.Sprintf("at most %d bytes", MaxCallAnswerBytes)))
	}
	if !json.Valid(r) {
		return Invalid("the result is not JSON", FieldDetail("result", "format.json", "must be a JSON value"))
	}
	return nil
}

// InterruptedPrompt is the reason an interrupted call held for approval
// gives (the resume rule's ask, HeldCall.Interrupted).
func InterruptedPrompt(tool string) string {
	return tool + " was in flight when the node restarted, and whether it took effect is unknown. Run it again? " +
		"Answer approved to run it again, denied to leave it, or give its result if it already completed."
}

// noPending is the refusal code of an answer to a call that is not waiting,
// and what the answer was for: an approval's keeps its older code.
func noPending(in AnswerInput) (code, what string) {
	if in.Approved != nil && in.Result == nil && in.Error == nil {
		return CodeNoPendingApproval, "approval"
	}
	return CodeNoPendingCall, "an answer"
}

// CallDecidedRefusal is the refusal of an answer CheckCallAnswer accepted
// for a call whose decision is committed already (DecidedCalls: the
// answering turn's first commit) while the turn's final step, which takes
// the call out of the state, is not: the call is no longer waiting, as for
// one the state no longer holds, and the detail says it was answered.
func CallDecidedRefusal(in AnswerInput) *Error {
	code, what := noPending(in)
	return Conflict(code, fmt.Sprintf("tool call %q is already answered; it is not waiting for %s", in.CallID, what)).WithRetryable(false).
		WithDetails(FieldDetail("call_id", "already_answered", "the call is answered; the turn that took the answer is still running"))
}

// mayAnswer applies who may answer a held call: an approval or a client
// call its addressee (anyone who may post when it names none), an operator
// or a service answering for them; an external call an operator, a service
// or its token's holder. A delegated caller is judged as the person it
// acts for (Identity.Actor).
func mayAnswer(a Agent, c HeldCall, who Caller, in AnswerInput, out *CallAnswer) error {
	switch c.Reason {
	case HoldApproval, HoldClient:
		if c.To == nil || who.addressed(*c.To) {
			return nil
		}
		if c.To.Parent && in.ByParent != "" && in.ByParent == a.ParentID {
			return nil // the holder's parent, through the relay
		}
		if who.Privileged() {
			if !c.To.Operators {
				out.PostedBy = who.Identity.Subject // answering for the addressee
			}
			return nil
		}
		return Forbidden(fmt.Sprintf("tool call %q waits on %s", c.CallID, c.To.Describe()))
	case HoldExternal:
		if who.Privileged() {
			return nil
		}
		if in.Token != "" && c.TokenHash != "" && HashCallToken(in.Token) == c.TokenHash {
			return nil
		}
		return Forbidden(fmt.Sprintf("tool call %q is completed by a service, an operator, or the holder of its token", c.CallID))
	}
	return nil
}

// ---- the tool's side -----------------------------------------------------------

// Hold is how a Go tool says its call is held rather than finished: it
// returns one as its error (ToolCall.NeedsApproval, ToolCall.Pending build
// them), and the loop recognizes it (AsHold) instead of journaling an error
// result. Any other error is a failed call, as ever.
type Hold struct {
	Reason HoldReason
	// Prompt is why the tool asks (approval).
	Prompt string
	// Correlation names the external job (external); Timeout bounds the
	// wait (0: DefaultHeldTimeout).
	Correlation string
	Timeout     time.Duration
	// To is who answers an approval (nil: the loop's default,
	// LoopRequest.ApprovalTo), or a connection's hold.
	To *CallAddressee
	// Connection is a client hold for an authorization (the credential
	// seam's ConnectionHold, docs/2026-11-10-design-connections.md §6): addressed to
	// its holder, answered by the callback, the tool run again after.
	Connection *ConnectionHold
}

// ConnectionNeeded is the hold of a call that needs a connection its
// holder has not authorized: a client hold addressed to the holder, the
// connection and its authorize URL its message.
func ConnectionNeeded(h ConnectionHold) *Hold {
	to := h.To
	c := h
	return &Hold{Reason: HoldClient, To: &to, Connection: &c}
}

// ConnectionTimedOut is what a connection's held call reads when nobody
// connected it before the hold's timeout.
func ConnectionTimedOut(name string) string {
	return "timed out: the person did not connect " + name + " in time"
}

// ApprovalFrom is ToolCall.NeedsApproval addressed: the call waits for
// to's approval (a role, a participant, or the operators) rather than the
// default addressee. `return nil, domain.ApprovalFrom(to, reason)`.
func ApprovalFrom(to CallAddressee, reason string) error {
	return &Hold{Reason: HoldApproval, Prompt: strings.TrimSpace(reason), To: &to}
}

// Error implements error: a Hold that escapes the loop reads plainly.
func (h *Hold) Error() string {
	switch h.Reason {
	case HoldApproval:
		return "the call needs approval: " + h.Prompt
	case HoldExternal:
		return "the call is pending: " + h.Correlation
	}
	if h.Connection != nil {
		return h.Connection.Error()
	}
	return "the call is held: " + string(h.Reason)
}

// AsHold reports whether err is (or wraps) a Hold.
func AsHold(err error) (*Hold, bool) {
	var h *Hold
	if errors.As(err, &h) && h != nil {
		return h, true
	}
	return nil, false
}

// ---- the approval view ------------------------------------------------------------

// ApprovalState is one call waiting for approval, in the shape callers that
// ask only about approvals use (ApprovalOf, WithApproval): a view of a held
// call of reason approval.
type ApprovalState struct {
	CallID      string          `json:"call_id"`
	Tool        string          `json:"tool"`
	Arguments   json.RawMessage `json:"arguments,omitempty"`
	RequestedAt time.Time       `json:"requested_at"`
	Deadline    time.Time       `json:"deadline"`
	Held        []Item          `json:"held,omitempty"`
}

// ApprovalOf is the first held call waiting for approval (Deadline =
// ExpiresAt; Held = the record's items); ok is false when none waits for
// approval.
func ApprovalOf(state json.RawMessage) (ApprovalState, bool) {
	h, ok := HeldOf(state)
	if !ok {
		return ApprovalState{}, false
	}
	for _, c := range h.Calls {
		if c.Reason == HoldApproval {
			return ApprovalState{CallID: c.CallID, Tool: c.Tool, Arguments: c.Arguments, RequestedAt: c.RequestedAt, Deadline: c.ExpiresAt, Held: h.Items}, true
		}
	}
	return ApprovalState{}, false
}

// WithApproval records a as the one held call (reason approval), or removes
// every held call when a is nil.
func WithApproval(state json.RawMessage, a *ApprovalState) json.RawMessage {
	if a == nil {
		return WithHeld(state, nil)
	}
	return WithHeld(state, &HoldState{
		Calls: []HeldCall{{CallID: a.CallID, Tool: a.Tool, Reason: HoldApproval, Arguments: a.Arguments, RequestedAt: a.RequestedAt, ExpiresAt: a.Deadline}},
		Items: a.Held,
	})
}

package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The inbox control (docs/model.md §2.2 "The inbox control"): an actor
// refuses the user messages of some of the app's roles while it stays open.
// Nothing runs on a node between steps, so the refusal is a committed fact
// the door reads: a key of the actor's own state (AgentState.Inbox),
// projected as its status is (AgentProjection.Inbox), set by the actor's
// own step (ctx.refuse, ctx.accept) or by an operator's platform message
// the host handles in the actor's next step (KindInbox). Every change is
// also an emitted `inbox` entry for no participant (InboxSend). An absent
// or empty inbox accepts everyone; a service and an operator are not roles
// and are never refused, and a client event, a child's report and a peer's
// send always land.

// KindInbox is the operator's write of an actor's inbox control
// (usecase.SetInbox): a platform message the host applies in the actor's
// next step, with no model call (InboxSet is its payload).
const KindInbox MessageKind = "inbox"

// LedgerEventInbox is the outbox entry an actor emits when its inbox
// control changes (InboxPayload, InboxSend).
const LedgerEventInbox = "inbox"

// CodeInboxRefused refuses a user message from a role the addressed actor
// refuses (InboxState.Refuses): not retryable, its reason the actor's
// message when it set one.
const CodeInboxRefused = "conflict.inbox_refused"

// Who set an inbox control.
const (
	InboxBySelf     = "self"     // the actor's own step
	InboxByOperator = "operator" // an operator's write, applied by the host in the actor's step
)

// Limits on an inbox control's words: a reason is one line for the record,
// a message a few sentences a client may show.
const (
	MaxInboxReason  = MaxTaskLine
	MaxInboxMessage = 500
)

// InboxState is an actor's inbox control (AgentState.Inbox): the roles
// whose user messages it does not take, why (for the record), the words a
// client may show, when and by whom it was set. Refuse is never empty: an
// actor that accepts everyone keeps no InboxState.
type InboxState struct {
	Refuse  []string  `json:"refuse"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
	By      string    `json:"by"`
	// Refused is what the control has turned away while it stands: how
	// many user messages the door refused (CodeInboxRefused) and the
	// last one's role and time; nil for none. The door records each
	// refusal as a KindInboxRefused message the host counts in the
	// actor's next step (RecordRefusals), so the count is a committed
	// fact of the actor's state, as the control is.
	Refused *InboxRefusals `json:"refused,omitempty"`
}

// InboxRefusals is a control's tally of refused user messages.
type InboxRefusals struct {
	Count int64     `json:"count"`
	Role  string    `json:"role"` // the last refused message's role
	At    time.Time `json:"at"`   // when the door refused it
}

// KindInboxRefused is the door's record of a user message an inbox
// control refused (InboxRefusedPayload): a platform message to the actor
// that the host counts at the start of the actor's next step
// (RecordRefusals), never handed to the receive.
const KindInboxRefused MessageKind = "inbox_refused"

// LedgerEventRefusedAtDoor records, outside any step, a user message the
// door refused (CodeInboxRefused): who posted it, the role refused, the
// control's reason and the words its client was shown; never the refused
// message. The door appends one for every refusal (usecase.PostMessage,
// Steps.AppendEvents), the actor's id its agent, where the record it
// inserts (KindInboxRefused) waits at most one per actor.
const LedgerEventRefusedAtDoor = "refused_at_door"

// RefusedAtDoorPayload is a refused_at_door event's payload.
type RefusedAtDoorPayload struct {
	Participant string    `json:"participant,omitempty"`
	Role        string    `json:"role"`
	Reason      string    `json:"reason,omitempty"`
	Message     string    `json:"message,omitempty"`
	At          time.Time `json:"at"`
}

// InboxRefusedPayload is a KindInboxRefused message's payload: the role
// refused and when.
type InboxRefusedPayload struct {
	Role string    `json:"role"`
	At   time.Time `json:"at"`
}

// RecordRefusals is s with the refusals counted: the count raised by
// how many, the last one's role and time kept. A control that no longer
// stands (nil) counts nothing: the tally is the control's.
func RecordRefusals(s *InboxState, refusals []InboxRefusedPayload) *InboxState {
	if s == nil || len(refusals) == 0 {
		return s
	}
	next := *s
	next.Refuse = slices.Clone(s.Refuse)
	r := InboxRefusals{}
	if s.Refused != nil {
		r = *s.Refused
	}
	for _, p := range refusals {
		r.Count++
		if !p.At.Before(r.At) {
			r.Role, r.At = p.Role, p.At
		}
	}
	next.Refused = &r
	return &next
}

// TakenAtStepStart says the host takes m at the start of the step that
// claims it, never the receive: an operator's write of the inbox control
// (KindInbox) or the door's record of a refusal (KindInboxRefused). A
// turn already running never drains one into its batch.
func TakenAtStepStart(m Message) bool { return m.Kind == KindInbox || m.Kind == KindInboxRefused }

// InboxRefusalMessage is the door's record of refusing role's user
// message to agent at now: the message the host counts
// (KindInboxRefused). Its id is the agent's control and its tally as
// committed (InboxRefusalID), so the door keeps at most one record
// unconsumed per actor: a refusal while one is pending inserts the same
// id again, which the inbox answers with the stored message (a post made
// again under its id), and nothing more is recorded until the actor's
// step counts it. A refused caller cannot make the actor step at will.
func InboxRefusalMessage(agent Agent, role string, now time.Time) Message {
	payload, _ := json.Marshal(InboxRefusedPayload{Role: role, At: now})
	return Message{ID: InboxRefusalID(agent), SessionID: agent.SessionID, ToAgent: agent.ID, Kind: KindInboxRefused, Payload: payload, DeliverAt: now, CreatedAt: now}
}

// InboxRefusalID is the id of the next refusal record of agent: its id,
// its control's time and the tally its state has committed. It changes
// once a step counts the pending record (the tally rises) or the control
// is set anew (its time moves), and not before.
func InboxRefusalID(agent Agent) string {
	s := InboxOf(agent)
	var at, n int64
	if s != nil {
		at = s.At.UnixNano()
		if s.Refused != nil {
			n = s.Refused.Count
		}
	}
	return fmt.Sprintf("%s:inbox_refused:%d:%d", agent.ID, at, n)
}

// Refuses says the control turns role's user messages away; a nil control
// refuses nobody, and neither does an empty role (a caller who holds none).
func (s *InboxState) Refuses(role string) bool {
	return s != nil && role != "" && slices.Contains(s.Refuse, role)
}

// InboxOf is an actor's inbox control, read from its state; nil when it
// accepts everyone.
func InboxOf(a Agent) *InboxState { return AgentStateOf(a.State).Inbox }

// InboxRoles is the roles an inbox control may name: the roles the app's
// manifest declares (Manifest.ParticipantRoles), sorted.
func InboxRoles(m Manifest) []string {
	roles := m.ParticipantRoles()
	out := make([]string, 0, len(roles))
	for r := range roles {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// InboxChange is one change of an inbox control: refuse adds roles (every
// declared role when All), accept removes them (every one when All), set
// replaces the whole list (an operator's write). Reason and Message are
// set when given; a refuse or an accept keeps the ones it is not given,
// a set clears them.
type InboxChange struct {
	Op      string // InboxRefuse | InboxAccept | InboxReplace
	Roles   []string
	All     bool
	Reason  *string
	Message *string
}

// The operations of an InboxChange.
const (
	InboxRefuse  = "refuse"
	InboxAccept  = "accept"
	InboxReplace = "set"
)

// CheckInboxRoles checks the roles an inbox control names against the
// declared ones: each must be a role the app declares (`*` is not one),
// named in field's detail when it is not. The result is sorted, with no
// role twice.
func CheckInboxRoles(field string, roles, declared []string) ([]string, error) {
	out := make([]string, 0, len(roles))
	for i, r := range roles {
		if !slices.Contains(declared, r) {
			msg := fmt.Sprintf("%q is not a role the app declares (roles: %s)", r, strings.Join(declared, ", "))
			if r == "*" {
				msg = fmt.Sprintf("* is not a role: name the roles (declared: %s), or name none for every one", strings.Join(declared, ", "))
			}
			return nil, Invalid(msg, FieldDetail(fmt.Sprintf("%s[%d]", field, i), "not_declared", msg))
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ApplyInbox is cur after ch, stamped by and at: nil when the result
// refuses nobody. The roles are checked against declared (CheckInboxRoles)
// and the words against their limits; cur is not changed.
func ApplyInbox(cur *InboxState, ch InboxChange, declared []string, by string, at time.Time) (*InboxState, error) {
	roles, err := CheckInboxRoles("roles", ch.Roles, declared)
	if err != nil {
		return nil, err
	}
	if ch.All {
		roles = slices.Clone(declared)
	}
	next := InboxState{By: by, At: at}
	if cur != nil && ch.Op != InboxReplace {
		next.Refuse, next.Reason, next.Message = slices.Clone(cur.Refuse), cur.Reason, cur.Message
	}
	switch ch.Op {
	case InboxRefuse, InboxReplace:
		if ch.Op == InboxReplace {
			next.Refuse = nil
		}
		for _, r := range roles {
			if !slices.Contains(next.Refuse, r) {
				next.Refuse = append(next.Refuse, r)
			}
		}
	case InboxAccept:
		next.Refuse = slices.DeleteFunc(next.Refuse, func(r string) bool { return slices.Contains(roles, r) })
	default:
		return nil, Invalid(fmt.Sprintf("inbox: %q is no change: refuse, accept or set", ch.Op), FieldDetail("op", "enum", "refuse, accept or set"))
	}
	if ch.Reason != nil {
		r := strings.TrimSpace(*ch.Reason)
		if err := validTaskLine("reason", r); r != "" && err != nil {
			return nil, err
		}
		next.Reason = r
	}
	if ch.Message != nil {
		m := strings.TrimSpace(*ch.Message)
		if n := utf8.RuneCountInString(m); n > MaxInboxMessage {
			msg := fmt.Sprintf("message is %d characters; at most %d", n, MaxInboxMessage)
			return nil, Invalid(msg, FieldDetail("message", "max_length", msg))
		}
		next.Message = m
	}
	if len(next.Refuse) == 0 {
		return nil, nil
	}
	if cur != nil && cur.Refused != nil {
		r := *cur.Refused // the tally stays with a control that still stands
		next.Refused = &r
	}
	sort.Strings(next.Refuse)
	return &next, nil
}

// InboxChanged says a and b differ in what they refuse, say or who set
// them (not when): a change an `inbox` entry records.
func InboxChanged(a, b *InboxState) bool {
	if a == nil || b == nil {
		return (a == nil) != (b == nil)
	}
	return !slices.Equal(a.Refuse, b.Refuse) || a.Reason != b.Reason || a.Message != b.Message || a.By != b.By
}

// InboxPayload is an `inbox` entry's payload: the control as it now
// stands (refuse empty when it accepts everyone), by whom and when.
type InboxPayload struct {
	AgentID string    `json:"agent_id"`
	Refuse  []string  `json:"refuse"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
}

// InboxSend is the `inbox` entry an actor emits when its inbox control
// changes to s (nil: it accepts everyone again, by by at at): on its own
// outbox, for no participant (ToNoOne), as a status change is (StatusSend).
func InboxSend(agentID string, s *InboxState, by string, at time.Time) Send {
	p := InboxPayload{AgentID: agentID, Refuse: []string{}, By: by, At: at}
	if s != nil {
		p.Refuse, p.Reason, p.Message, p.By, p.At = slices.Clone(s.Refuse), s.Reason, s.Message, s.By, s.At
	}
	payload, _ := json.Marshal(p)
	return Send{To: ToNoOne, Type: LedgerEventInbox, Body: payload}
}

// InboxRefusal is the refusal of a user message from role by an actor
// whose control is s (CodeInboxRefused): its reason the control's message
// when there is one, its details the role, the reason and the message.
func InboxRefusal(s *InboxState, role string) *Error {
	reason := s.Message
	if reason == "" {
		reason = fmt.Sprintf("this conversation takes no messages from %s now", role)
	}
	details := []Detail{{Field: "role", Code: "refused", Message: "the role the actor refuses", Value: role}}
	if s.Reason != "" {
		details = append(details, Detail{Field: "reason", Code: "inbox_reason", Message: s.Reason})
	}
	if s.Message != "" {
		details = append(details, Detail{Field: "message", Code: "inbox_message", Message: s.Message})
	}
	return Conflict(CodeInboxRefused, reason).WithRetryable(false).WithDetails(details...)
}

// InboxSet is a KindInbox message's payload: the whole list an operator
// sets (roles expanded and checked by the use case), with its words.
type InboxSet struct {
	Refuse  []string `json:"refuse"`
	Reason  string   `json:"reason,omitempty"`
	Message string   `json:"message,omitempty"`
}

// WithProjectedInbox is an actor's projection with its inbox control
// under the `inbox` key (removed for nil), for an actor whose projection
// is its behavior's own: an object (or nothing, read as {}) takes the key;
// any other value is returned as it is.
func WithProjectedInbox(projection json.RawMessage, s *InboxState) json.RawMessage {
	var raw json.RawMessage
	if s != nil {
		b, err := json.Marshal(s)
		if err != nil {
			return projection
		}
		raw = b
	}
	return withStateField(projection, StateKeyInbox, raw)
}

// StateKeyInbox is the key of a projection that holds the inbox control.
const StateKeyInbox = "inbox"

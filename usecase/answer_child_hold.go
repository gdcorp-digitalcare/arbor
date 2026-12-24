package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// AnswerChildHold is how an actor answers a call its child holds on its
// behalf (docs/2026-12-19-design-child-holds.md): the child's approval is
// addressed to its parent (domain.CallAddressee.Parent), the parent was told
// (child_event "held"), asked whoever decides, and now passes the decision
// on. It is the node's relay, never a tool of any model: the answerer is the
// actor whose code called it, named by the host from its own activation, and
// the answer is checked here before it is posted as the service:
//
//   - the child is in the answerer's session and its parent is the answerer
//     (no sibling, grandparent or stranger answers);
//   - the call is held by the child and addressed to the parent
//     (an approval addressed to anyone else is that someone's to answer);
//   - the answer is the door's own (PostMessage: one winner per hold, the
//     decided and the timed-out refused as for any answer).
//
// Decision names the message that carried the decision: the answer is posted
// as that message's speaker, delegated by the relay (domain.Delegated), so
// the answer row says who decided (by) and who passed it on (posted_by), as
// it does when a service answers for a person. The code never names the
// person: a message that is not in this session, not posted to the parent,
// or from no participant is refused. Without one the relay answers as itself.
type AnswerChildHold struct {
	Agents interface {
		GetAgent(ctx context.Context, id string) (domain.Agent, error)
	}
	// Messages reads the message that carried a decision.
	Messages interface {
		MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error)
	}
	Callers interface {
		Session(ctx context.Context, sessionID string) (domain.Caller, error)
	}
	Post interface {
		Do(ctx context.Context, c domain.Caller, cmd PostMessageCmd) (PostMessageResult, error)
	}
	// Identity is the relay's own: a service identity used for nothing else
	// (RelaySubject), constructed by the root alone. The door honours the
	// parent's answer by AnswerInput.ByParent, which no route sets.
	Identity domain.Identity
}

// ChildHoldAnswer is one decision.
type ChildHoldAnswer struct {
	Session  string // the session both actors are in
	Parent   string // the answering actor, from its own activation
	Child    string
	CallID   string
	Approved bool
	Note     string
	// Decision is the id of the message that carried the decision ("" none:
	// the relay answers as itself). The answer is attributed to that
	// message's speaker, read from the message, never named by the code: the
	// message must be in this session, posted to the parent, by a participant.
	Decision string
	// Batch is the ids of the messages the activation consumes (the ones
	// that woke this turn), set by the module from the activation. The
	// decision must be one of them: a participant's older message, from an
	// earlier turn, is not this turn's decision.
	Batch []string
}

// ChildHoldRef names a child's held call, for the parent that reads it.
type ChildHoldRef struct {
	Session string
	Parent  string
	Child   string
	CallID  string
}

// ChildHoldView is what a parent reads of the call its child holds for it.
type ChildHoldView struct {
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Prompt    string          `json:"prompt,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	ExpiresAt time.Time       `json:"expires_at"`
}

// check is what both the read and the answer ask first: the child is in the
// session and its parent is the asker, and the call is an approval the child
// holds, addressed to its parent.
func (u AnswerChildHold) check(ctx context.Context, ref ChildHoldRef) (domain.HeldCall, error) {
	if strings.TrimSpace(ref.Parent) == "" || strings.TrimSpace(ref.Child) == "" {
		return domain.HeldCall{}, domain.Invalid("a child's hold is named by its parent and the child",
			domain.FieldDetail("child", "required", "the id of the actor that holds the call"))
	}
	child, err := u.Agents.GetAgent(ctx, ref.Child)
	if err != nil {
		return domain.HeldCall{}, err
	}
	if child.SessionID != ref.Session || child.ParentID != ref.Parent {
		return domain.HeldCall{}, domain.Forbidden(fmt.Sprintf("actor %q is not a child of %q", ref.Child, ref.Parent))
	}
	held, _ := domain.HeldOf(child.State)
	call, ok := held.Find(ref.CallID)
	if !ok {
		return domain.HeldCall{}, domain.Conflict(domain.CodeNoPendingApproval, fmt.Sprintf("tool call %q is not waiting for approval", ref.CallID)).WithRetryable(false).
			WithDetails(domain.FieldDetail("call_id", "not_pending", "no such call is waiting"))
	}
	if call.Reason != domain.HoldApproval || call.To == nil || !call.To.Parent {
		return domain.HeldCall{}, domain.Forbidden(fmt.Sprintf("tool call %q waits on %s, not on its parent", ref.CallID, call.To.Describe()))
	}
	return call, nil
}

// Hold is the call the parent is asked about: its tool, prompt and
// arguments. The child's event carries none of it; the parent reads it here,
// a recorded read that is on no stream.
func (u AnswerChildHold) Hold(ctx context.Context, ref ChildHoldRef) (ChildHoldView, error) {
	call, err := u.check(ctx, ref)
	if err != nil {
		return ChildHoldView{}, err
	}
	return ChildHoldView{CallID: call.CallID, Tool: call.Tool, Prompt: call.Prompt, Arguments: call.Arguments, ExpiresAt: call.ExpiresAt}, nil
}

// Do posts the answer, or refuses it.
func (u AnswerChildHold) Do(ctx context.Context, in ChildHoldAnswer) error {
	if _, err := u.check(ctx, ChildHoldRef{Session: in.Session, Parent: in.Parent, Child: in.Child, CallID: in.CallID}); err != nil {
		return err
	}
	rctx := domain.WithIdentity(ctx, u.Identity)
	c, err := u.Callers.Session(rctx, in.Session)
	if err != nil {
		return err
	}
	if in.Decision != "" {
		p, err := u.decider(ctx, c, in)
		if err != nil {
			return err
		}
		// the decision is the participant's, passed on by the relay
		rctx = domain.WithIdentity(ctx, domain.Delegated(domain.Identity{Subject: p.Subject, Audience: p.Audience}, u.Identity))
		if c, err = u.Callers.Session(rctx, in.Session); err != nil {
			return err
		}
	}
	note := strings.TrimSpace(in.Note)
	payload := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": in.CallID, "approved": in.Approved}
	if note != "" {
		payload["note"] = note
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return domain.Internal("encode the answer to a child's hold", err)
	}
	_, err = u.Post.Do(rctx, c, PostMessageCmd{AgentID: in.Child, Kind: domain.KindClientEvent, Payload: raw, AsParent: in.Parent})
	return err
}

// decider is the participant who spoke the decision message: the message is
// in the session, was posted to the parent, and carries a participant's
// speaker (stamped by the door from the authenticated poster, never by the
// poster), who is present.
func (u AnswerChildHold) decider(ctx context.Context, c domain.Caller, in ChildHoldAnswer) (domain.Participant, error) {
	refuse := func() (domain.Participant, error) {
		return domain.Participant{}, domain.Forbidden(fmt.Sprintf("message %q is not a decision posted to %q by a participant of this session", in.Decision, in.Parent))
	}
	m, found, err := u.Messages.MessageByID(ctx, in.Session, in.Decision)
	if err != nil {
		return domain.Participant{}, err
	}
	// a message of this turn, posted from outside (a participant's, not one an actor sent, itself included), to the parent
	if !found || !slices.Contains(in.Batch, in.Decision) || m.SessionID != in.Session || m.ToAgent != in.Parent || m.FromAgent != "" ||
		m.Kind != domain.KindUserMsg || m.Speaker == nil {
		return refuse()
	}
	if p, ok := participantOf(c, m.Speaker.Participant); ok {
		return p, nil
	}
	return refuse()
}

// RelaySubject is the subject of the relay's identity: a service used for
// nothing else.
const RelaySubject = "holds-relay"

// participantOf is the session's participant id, present.
func participantOf(c domain.Caller, id string) (domain.Participant, bool) {
	if id == "" || c.Session == nil {
		return domain.Participant{}, false
	}
	for _, p := range c.Session.Participants {
		if p.ID == id && p.Present() {
			return p, true
		}
	}
	return domain.Participant{}, false
}

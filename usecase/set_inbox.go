package usecase

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// SetInbox is an operator's write of an actor's inbox control (model.md
// §2.2 "The inbox control"; POST /v1/apps/{app}/sessions/{id}/agents/{agent}/inbox):
// the whole list of roles the actor refuses, replacing what it refuses now
// (All: every role the session's app declares; none: accept everyone),
// with a reason for the record and a message a client may show. The write
// is not a step of the operator's: it leaves a platform message for the
// actor (domain.KindInbox), which the host applies in the actor's next
// step with no model call, setting the control by "operator" and emitting
// its `inbox` entry; a turn running when it lands does not take it, so it
// applies once that turn has ended. A role the app does not declare is
// req.invalid with its field; a parked, closing or closed actor (or a
// session no longer running) refuses the write as a post would be refused.
// The edge requires admin:write.
type SetInbox struct {
	Coord interface {
		domain.Actors
		domain.Inbox
		domain.Ledger
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// SetInboxCmd names the actor and the list it refuses: Refuse, or All for
// every declared role (not both).
type SetInboxCmd struct {
	AgentID string
	Refuse  []string
	All     bool
	Reason  string
	Message string
}

// SetInboxResult is the platform message left for the actor and the
// control it carries.
type SetInboxResult struct {
	MessageID string          `json:"message_id"`
	Seq       int64           `json:"seq"`
	Inbox     domain.InboxSet `json:"inbox"`
}

// Do runs the use case for the caller, resolved against the session.
func (u SetInbox) Do(ctx context.Context, c domain.Caller, cmd SetInboxCmd) (SetInboxResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return SetInboxResult{}, err
	}
	if cmd.All && len(cmd.Refuse) > 0 {
		return SetInboxResult{}, domain.Invalid("refuse is a list of roles or \"all\", not both", domain.FieldDetail("refuse", "one_of", `a list of roles, or "all"`))
	}
	agent, err := u.Coord.GetAgent(ctx, cmd.AgentID)
	if err != nil {
		return SetInboxResult{}, err
	}
	if agent.SessionID != session.ID {
		return SetInboxResult{}, domain.NotFound("agent", cmd.AgentID)
	}
	if session.Status == domain.SessionArchived {
		return SetInboxResult{}, domain.ErrSessionArchived(session.ID)
	}
	if session.Status != domain.SessionRunning {
		return SetInboxResult{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is %s", session.ID, session.Status)).WithRetryable(false)
	}
	switch agent.Status {
	case domain.AgentClosing:
		return SetInboxResult{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("agent %q is closing", agent.ID)).WithRetryable(false)
	case domain.AgentClosed:
		return SetInboxResult{}, domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", agent.ID)).WithRetryable(false)
	case domain.AgentParked:
		// a parked actor is not claimable: the message would wait until it
		// is unparked, so it is refused as a post is, with the park's reason
		parks, err := lastParks(ctx, u.Coord, session.ID)
		if err != nil {
			return SetInboxResult{}, err
		}
		p := parks[agent.ID]
		return SetInboxResult{}, domain.New(domain.CodeParked, fmt.Sprintf("agent is parked: %s: %s", p.Reason, p.Error)).
			WithDetails(domain.Detail{Field: "reason", Code: p.Reason, Message: p.Error})
	}
	manifest, err := sessionManifest(session)
	if err != nil {
		return SetInboxResult{}, err
	}
	declared := domain.InboxRoles(manifest)
	roles, err := domain.CheckInboxRoles("refuse", cmd.Refuse, declared)
	if err != nil {
		return SetInboxResult{}, err
	}
	if cmd.All {
		roles = declared
	}
	// the words are checked here as the host will apply them
	if _, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxReplace, Roles: roles, Reason: &cmd.Reason, Message: &cmd.Message}, declared, domain.InboxByOperator, u.Clock.Now()); err != nil {
		return SetInboxResult{}, err
	}
	set := domain.InboxSet{Refuse: append([]string{}, roles...), Reason: cmd.Reason, Message: cmd.Message}
	payload, err := json.Marshal(set)
	if err != nil {
		return SetInboxResult{}, domain.Internal("encode the inbox control", err)
	}
	now := u.Clock.Now()
	msg := domain.Message{ID: u.IDs.NewID(), SessionID: session.ID, ToAgent: agent.ID, Kind: domain.KindInbox,
		Payload: payload, DeliverAt: now, TraceContext: domain.TraceContextFrom(ctx), CreatedAt: now}
	seq, _, err := u.Coord.InsertMessage(ctx, msg, now)
	if err != nil {
		return SetInboxResult{}, err
	}
	return SetInboxResult{MessageID: msg.ID, Seq: seq, Inbox: set}, nil
}

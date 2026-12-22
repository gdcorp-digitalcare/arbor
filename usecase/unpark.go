package usecase

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// CodeNotParked is an unpark of an agent that is not parked.
const CodeNotParked = "conflict.not_parked"

// UnparkAgent returns a parked agent to service (tasks 28c; model.md §7.2):
// an operator's action once whatever parked it is fixed (a provider back, a
// node upgraded past an adapter bug, settings changed). It leaves an unpark
// message for the agent, which claims it the way a terminate does; the
// runtime's unpark turn commits parked -> running and an unpark ledger
// event, and what waited for the agent runs the turn after. What the park
// consumed stays consumed. The edge requires admin:write.
type UnparkAgent struct {
	Coord interface {
		domain.Sessions
		domain.Actors
		domain.Inbox
		domain.Ledger
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// UnparkAgentCmd names the parked agent, of the session the caller was
// resolved against.
type UnparkAgentCmd struct {
	AgentID string
}

// UnparkAgentResult is the unpark message left for the agent.
type UnparkAgentResult struct {
	MessageID string `json:"message_id"`
	Seq       int64  `json:"seq"`
}

// Do runs the use case for c, the caller resolved against the agent's
// session.
func (u UnparkAgent) Do(ctx context.Context, c domain.Caller, cmd UnparkAgentCmd) (UnparkAgentResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return UnparkAgentResult{}, err
	}
	agent, err := u.Coord.GetAgent(ctx, cmd.AgentID)
	if err != nil {
		return UnparkAgentResult{}, err
	}
	if agent.SessionID != session.ID {
		return UnparkAgentResult{}, domain.NotFound("agent", cmd.AgentID)
	}
	if agent.Status != domain.AgentParked {
		return UnparkAgentResult{}, domain.Conflict(CodeNotParked, fmt.Sprintf("agent %q is %s, not parked", agent.ID, agent.Status)).WithRetryable(false)
	}
	parks, err := lastParks(ctx, u.Coord, session.ID)
	if err != nil {
		return UnparkAgentResult{}, err
	}
	return leaveUnpark(ctx, u.Coord, u.Clock, u.IDs, agent, domain.UnparkPayload{By: domain.UnparkByOperator, Reason: parks[agent.ID].Reason}, "")
}

// leaveUnpark inserts the unpark message for a parked agent.
func leaveUnpark(ctx context.Context, coord domain.Inbox, clock domain.Clock, ids domain.IDGen, agent domain.Agent, p domain.UnparkPayload, traceContext string) (UnparkAgentResult, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return UnparkAgentResult{}, domain.Internal("encode the unpark", err)
	}
	if traceContext == "" {
		traceContext = domain.TraceContextFrom(ctx)
	}
	now := clock.Now()
	msg := domain.Message{ID: ids.NewID(), SessionID: agent.SessionID, ToAgent: agent.ID, Kind: domain.KindUnpark,
		Payload: payload, DeliverAt: now, TraceContext: traceContext, CreatedAt: now}
	seq, _, err := coord.InsertMessage(ctx, msg, now)
	if err != nil {
		return UnparkAgentResult{}, err
	}
	return UnparkAgentResult{MessageID: msg.ID, Seq: seq}, nil
}

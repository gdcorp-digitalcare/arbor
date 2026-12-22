package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// TerminateSession is the graceful end of a session (docs/model.md §7.5):
// every root subtree is marked closing and each agent runs its final turn.
// Terminating a session that is already closing or closed is a no-op.
type TerminateSession struct {
	Coord domain.Sessions
	Clock domain.Clock
	// Lifecycle is told after the terminate, in case it closed the session
	// there and then. That happens only when every agent was already
	// closed: a parked agent is live (AgentStatus.Live), is moved to closing
	// like a running one and closes on its final turn, whose commit closes
	// the session, and the runtime tells the lifecycle then (coordtest's
	// TerminateNeverClosesInItsOwnCall). nil tells no one.
	Lifecycle SessionLifecycle
}

// Do runs the use case for the caller, resolved against the session.
func (u TerminateSession) Do(ctx context.Context, c domain.Caller) (TerminateSessionResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return TerminateSessionResult{}, err
	}
	if !c.MayOnSession(domain.ActionTerminate) {
		return TerminateSessionResult{}, c.Refuse("no terminate grant on this session")
	}
	return u.terminate(ctx, session)
}

// ByOperator is the operator's terminate (POST
// /v1/admin/sessions/{id}/terminate, an operators route of admin:write):
// the operator acts as itself, on a session it holds no grant on, so the
// session's grants are not asked (the edge admitted the operator, as it
// does an archive or a purge); the participant's Do still asks them, since
// an operator posts, tails or ends a session as a party only where it is
// granted (docs/2026-10-04-design-access.md). A session not running is nothing to do.
func (u TerminateSession) ByOperator(ctx context.Context, c domain.Caller) (TerminateSessionResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return TerminateSessionResult{}, err
	}
	return u.terminate(ctx, session)
}

func (u TerminateSession) terminate(ctx context.Context, session domain.Session) (TerminateSessionResult, error) {
	if session.Status != domain.SessionRunning {
		return TerminateSessionResult{}, nil
	}
	n, err := u.Coord.TerminateSession(ctx, session.ID, u.Clock.Now())
	if err != nil {
		return TerminateSessionResult{}, err
	}
	if u.Lifecycle != nil {
		u.Lifecycle.Closed(ctx, session.ID)
	}
	return TerminateSessionResult{Terminated: n}, nil
}

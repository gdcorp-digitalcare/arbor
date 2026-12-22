package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// GetSession returns a session and its forest to a caller who may read it
// (domain.Caller.May: a read grant, a participant, an operator or a service); a
// manifest that grants post or tail should grant read alongside it, since a
// client that can talk to an agent will want to look up the session. What
// the caller reads of the forest passes through its read filter.
type GetSession struct {
	Coord    domain.Ledger
	Archives ArchiveReader // nil: an archived session is unavailable
}

// Do runs the query for the caller, resolved against the session.
func (u GetSession) Do(ctx context.Context, c domain.Caller) (GetSessionResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return GetSessionResult{}, err
	}
	if !c.May(domain.ActionRead) {
		return GetSessionResult{}, c.Refuse("no read grant on this session")
	}
	// the forest and what explains its stuck agents, in one snapshot
	q := stuckReads(domain.SnapshotQuery{SessionIDs: []string{session.ID}})
	if _, ok := domain.ForkOf(session.Params); ok && domain.InterceptsOf(session.Params).Replays() {
		// a replay's branch point is its replay_branched fact
		q.EventKinds = append(q.EventKinds, domain.LedgerEventReplayBranched)
	}
	snap, err := snapshotOf(ctx, u.Coord, u.Archives, q, func(s domain.Session) error {
		if !c.Against(s).May(domain.ActionRead) {
			return c.Refuse("no read grant on this session")
		}
		return nil
	})
	if err != nil {
		return GetSessionResult{}, err
	}
	agents := snap.Agents
	f := c.ReadFilter(agents)
	st := stuckOf(snap, f)
	manifest, err := sessionManifest(session)
	if err != nil {
		return GetSessionResult{}, err
	}
	agents = f.Forest(agents)
	session = withBranch(session, snap.Events)
	res := GetSessionResult{Session: f.Session(session), Agents: agents, Stuck: st, Me: c.View(manifest), Roles: domain.SessionRoles(session, manifest),
		Roots: singletonRoots(agents), Instances: instanceListing(manifest, agents), Head: snap.Head}
	res.Outcome = snap.Session.Outcome // kept on the row by the close
	if res.ForkStep, err = forkStep(ctx, u.Coord, snap.Session); err != nil {
		return GetSessionResult{}, err
	}
	return res, nil
}

// ledgerTail reads a session's ledger rows past a position.
type ledgerTail interface {
	LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error)
}

// forkPage is how many of a fork's ledger rows one read takes while
// counting its fork point's step.
const forkPage = 1000

// forkStep is a fork's fork point as a step of its origin
// (domain.ForkStepCount), counted from the copies in the fork's own
// ledger (the origin may be archived or purged); 0 for a session that is
// no fork, or an archived fork (its rows are in its archive).
func forkStep(ctx context.Context, l ledgerTail, s domain.Session) (int, error) {
	if s.ForkedFrom == nil || s.ForkedFrom.At <= 0 || s.Status == domain.SessionArchived {
		return 0, nil
	}
	total := 0
	for after := int64(0); ; {
		rows, err := l.LedgerSince(ctx, s.ID, after, forkPage)
		if err != nil {
			return 0, err
		}
		n, done := domain.ForkStepCount(rows, s.ForkedFrom.At)
		total += n
		if done || len(rows) < forkPage {
			return total, nil
		}
		after = rows[len(rows)-1].Pos
	}
}

// callerSession is the session a caller was resolved against: an internal
// error when it was resolved against none (a use case of a session given
// an app's caller is a wiring mistake, never the client's).
func callerSession(c domain.Caller) (domain.Session, error) {
	if c.Session == nil {
		return domain.Session{}, domain.Internal("a session's use case needs a caller resolved against the session", nil)
	}
	return *c.Session, nil
}

// callerOn is the session c was resolved against, which must be
// sessionID: a session's use case acts on the session its caller was
// resolved against (usecase.Callers.Session, where a token bound to another
// partition is refused), never another.
func callerOn(c domain.Caller, sessionID string) (domain.Session, error) {
	s, err := callerSession(c)
	if err != nil {
		return s, err
	}
	if s.ID != sessionID {
		return domain.Session{}, domain.Internal("a session's use case acts on the session its caller was resolved against, "+s.ID+", not "+sessionID, nil)
	}
	return s, nil
}

// agentIDSet is the ids of agents, for an owner-visibility lookup.
func agentIDSet(agents []domain.Agent) map[string]bool {
	set := make(map[string]bool, len(agents))
	for _, a := range agents {
		set[a.ID] = true
	}
	return set
}

// singletonRoots is the singleton roots' ids by name.
func singletonRoots(agents []domain.Agent) map[string]string {
	out := map[string]string{}
	for _, a := range agents {
		if a.ParentID == "" && a.InstanceKey == "" {
			out[a.Template()] = a.ID
		}
	}
	return out
}

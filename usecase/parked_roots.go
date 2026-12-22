package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ParkedRoot is a session's parked root: which agent, and its park.
type ParkedRoot struct {
	AgentID string
	Park    domain.Park
}

// ParkedRoots says which of a page of sessions (FindSessions' answer) has a
// root agent the runtime parked (status parked): the session's status still
// reads running, so an operator listing needs this to see it is stuck. Only
// running sessions are read, one ListAgents each, and the park facts come
// from the park events of a session that has one (one narrowed ledger
// read); children are not counted (the park reaches their parent as a
// child_event). An operator's view, and a participant's own listing (?mine=):
// each session is read as the caller reads it (a participant sees only the
// roots it reaches, and that one is unavailable, never why).
type ParkedRoots struct {
	Coord interface {
		domain.Actors
		domain.Ledger
	}
}

// Do answers session id → its first parked root (by creation order, then
// id), for sessions as stored, each read as c's identity reads it.
func (u ParkedRoots) Do(ctx context.Context, c domain.Caller, sessions []domain.Session) (map[string]ParkedRoot, error) {
	rows := make([]ListedSession, 0, len(sessions))
	for _, s := range sessions {
		rows = append(rows, ListedSession{Session: s, caller: domain.SessionCaller(c.Identity, s)})
	}
	return u.Listed(ctx, rows)
}

// Listed is Do for a listing's rows (FindSessions.List): each session read
// as its row's caller, judged against the session as stored (a row's
// Session may have lost the grants and params the judgement reads).
func (u ParkedRoots) Listed(ctx context.Context, rows []ListedSession) (map[string]ParkedRoot, error) {
	out := map[string]ParkedRoot{}
	for _, r := range rows {
		s := r.Session
		if s.Status != domain.SessionRunning {
			continue
		}
		agents, err := u.Coord.ListAgents(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		f := r.caller.ReadFilter(agents)
		var found *ParkedRoot
		var foundAgent domain.Agent
		for _, a := range agents {
			if a.ParentID != "" || !f.Reaches(a.ID) {
				continue
			}
			if a.Status != domain.AgentParked {
				continue
			}
			if found == nil || a.CreatedAt.Before(foundAgent.CreatedAt) || (a.CreatedAt.Equal(foundAgent.CreatedAt) && a.ID < foundAgent.ID) {
				found, foundAgent = &ParkedRoot{AgentID: a.ID}, a
			}
		}
		if found != nil {
			parks, err := lastParks(ctx, u.Coord, s.ID)
			if err != nil {
				return nil, err
			}
			found.Park = f.Park(parks[found.AgentID])
			out[s.ID] = *found
		}
	}
	return out, nil
}

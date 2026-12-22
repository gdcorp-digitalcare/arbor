package usecase

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// SetCaps changes a session's caps or one agent's (docs/2026-10-04-design-kernel.md
// §7): an operator raising a budget, tightening an allowance, adding a
// stop. The sums stay as they are. An agent a stop threshold holds (parked,
// reason cap_reached) is released by raising the cap: once no stop it
// counts under is reached any more, an unpark message is left for it (by
// "cap"), which returns it to service as an operator's unpark does. The
// edge requires admin:write.
//
// The session's own caps (AgentID "") are the live write of app.caps'
// session level (docs/configuration-model.md §9 decision 1): the open
// resolves app.caps through domain.Resolve (the open's settings, else the
// configuration's) onto the session's row, and this replaces that row, which
// the meter reads in a step's transaction; the open's pinned settings stay
// the record of what it was given. The verb is refused (auth.forbidden)
// should app.caps stop being tagged session.
type SetCaps struct {
	Coord interface {
		domain.Sessions
		domain.Actors
		domain.Inbox
		domain.Ledger
	}
	Clock domain.Clock
	IDs   domain.IDGen
}

// SetCapsCmd names the row and its new caps: the session's own (AgentID
// "", session caps) or one agent's (actor and subtree caps), of the session
// the caller was resolved against.
type SetCapsCmd struct {
	AgentID string
	Caps    []domain.Cap
}

// SetCapsResult lists the agents the change released.
type SetCapsResult struct {
	Released []string `json:"released"`
}

// UnparkByCap is who released an agent a stop held: its cap was raised.
const UnparkByCap = "cap"

// Do runs the use case for c, the caller resolved against the session.
func (u SetCaps) Do(ctx context.Context, c domain.Caller, cmd SetCapsCmd) (SetCapsResult, error) {
	resolved, err := callerSession(c)
	if err != nil {
		return SetCapsResult{}, err
	}
	// the session's own caps are app.caps' session level, live
	// (docs/configuration-model.md §9 decision 1): the verb holds while the
	// key is tagged session
	if pol, ok := domain.KernelSettings().KeyPolicy(domain.KeyAppCaps); cmd.AgentID == "" && (!ok || !pol.Scopes.Allows(domain.LevelSession)) {
		return SetCapsResult{}, domain.New(domain.CodeForbidden, domain.KeyAppCaps+" is not a session's to set")
	}
	if err := u.Coord.SetCaps(ctx, resolved.ID, cmd.AgentID, cmd.Caps); err != nil {
		return SetCapsResult{}, err
	}
	session, err := u.Coord.GetSession(ctx, resolved.ID)
	if err != nil {
		return SetCapsResult{}, err
	}
	agents, err := u.Coord.ListAgents(ctx, session.ID)
	if err != nil {
		return SetCapsResult{}, err
	}
	parks, err := lastParks(ctx, u.Coord, session.ID)
	if err != nil {
		return SetCapsResult{}, err
	}
	byID := make(map[string]domain.Agent, len(agents))
	for _, a := range agents {
		byID[a.ID] = a
	}
	res := SetCapsResult{Released: []string{}}
	var changed domain.Agent
	if cmd.AgentID != "" {
		changed = byID[cmd.AgentID]
	}
	for _, a := range agents {
		if a.Status != domain.AgentParked || parks[a.ID].Reason != domain.ParkReasonCapReached {
			continue
		}
		// only the agents the changed caps count over: the session's reach
		// every agent, an agent's its own subtree
		if cmd.AgentID != "" && a.ID != changed.ID && !strings.HasPrefix(a.Path, changed.Path+"/") {
			continue
		}
		var anc []domain.Agent
		for _, id := range domain.AncestorIDs(a) {
			if x, ok := byID[id]; ok {
				anc = append(anc, x)
			}
		}
		if stopReached(domain.NewMeterView(a, anc, session)) {
			continue
		}
		if _, err := leaveUnpark(ctx, u.Coord, u.Clock, u.IDs, a, domain.UnparkPayload{By: UnparkByCap, Reason: domain.ParkReasonCapReached}, ""); err != nil {
			return res, err
		}
		res.Released = append(res.Released, a.ID)
	}
	return res, nil
}

// stopReached says a stop threshold the view counts under is reached.
func stopReached(v *domain.MeterView) bool {
	for _, r := range v.Reached() {
		if r.Action == domain.CapStop {
			return true
		}
	}
	return false
}

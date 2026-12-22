package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// parksPage is how many park events lastParks reads per call.
const parksPage = 1000

// lastParks is each agent's latest park event in a session (domain.Park),
// read off the ledger narrowed to park events: the park facts (reason,
// error, step, at) live there, not on the agent row (model.md §7.2). A
// parked agent's latest park is the one that parked it; a running agent's
// may be a retry park (Park.RetryAt set).
func lastParks(ctx context.Context, l domain.SessionLedger, sessionID string) (map[string]domain.Park, error) {
	var all []domain.LedgerEntry
	var after int64
	for {
		page, err := l.LedgerEvents(ctx, sessionID, []string{domain.LedgerEventPark}, after, parksPage)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < parksPage || page[len(page)-1].Pos <= after {
			break
		}
		after = page[len(page)-1].Pos
	}
	return domain.LastParks(all), nil
}

// Stuck is what a forest read carries about agents that are not making
// progress, without exposing their state: a parked agent's park (status
// parked; the facts from its last park event) and a running agent's
// pending retry wake (a provider park within lifetime.retry_wakes).
type Stuck struct {
	Parks   map[string]domain.Park         // by agent id; nil when none is parked
	Retries map[string]domain.PendingRetry // by agent id; nil when none is waiting
}

// stuckReads is what a SessionSnapshot reads for Stuck: the park events
// and the pending wakes, in the same snapshot as the agents they explain.
func stuckReads(q domain.SnapshotQuery) domain.SnapshotQuery {
	q.EventKinds, q.Wakes = []string{domain.LedgerEventPark}, true
	return q
}

// stuckOf is Stuck for a session's agents, from one snapshot read with
// stuckReads, as the read filter f reads them (a participant reads that an
// agent is parked or retrying, never why): a parked agent's last park, and
// a live agent's pending retry wake when its last park staged one.
func stuckOf(snap domain.SessionSnapshot, f domain.ReadFilter) Stuck {
	var st Stuck
	parks := domain.LastParks(snap.Events)
	wakes := map[string][]domain.Message{}
	for _, m := range snap.Wakes {
		wakes[m.ToAgent] = append(wakes[m.ToAgent], m)
	}
	for _, a := range snap.Agents {
		p, ok := parks[a.ID]
		if !ok {
			continue
		}
		switch {
		case a.Status == domain.AgentParked:
			if st.Parks == nil {
				st.Parks = map[string]domain.Park{}
			}
			st.Parks[a.ID] = f.Park(p)
		case !p.Final() && a.Status.Live():
			if r, ok := domain.PendingRetryOf(wakes[a.ID]); ok {
				if st.Retries == nil {
					st.Retries = map[string]domain.PendingRetry{}
				}
				st.Retries[a.ID] = f.Retry(r)
			}
		}
	}
	return st
}

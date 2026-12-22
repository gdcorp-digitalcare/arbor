package runtime

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// advanceToNotBefore moves the harness's clock to the not-before of agent's
// open turn (K-40: a crashed turn's retry waits a backoff), which the
// store's facts give: domain.OpenTurnNotBefore of its newest step's commit
// time and its failed turns. No further: never past a pending timer of the
// session (an unprocessed message due later; it stops there and the test
// takes it), and not at all when the turn is not open or the not-before is
// not after now.
func (h *harness) advanceToNotBefore(sessionID, agent string) {
	h.t.Helper()
	ctx := context.Background()
	a := h.agent(agent)
	var newest *domain.TurnStep
	for e := a.Epoch; e >= 1 && newest == nil; e-- {
		if st := h.steps(agent, e); len(st) > 0 {
			newest = &st[len(st)-1]
		}
	}
	if newest == nil || newest.Final {
		return
	}
	to := domain.OpenTurnNotBefore(newest.CommittedAt, a.FailedTurns)
	now := h.clock.Now()
	if !to.After(now) {
		return
	}
	entries, err := h.store.LedgerSince(ctx, sessionID, 0, 0)
	if err != nil {
		h.t.Fatalf("the ledger of %s: %v", sessionID, err)
	}
	processed := map[int64]bool{}
	for _, e := range entries {
		if e.Entry == "processed" {
			processed[e.Seq] = true
		}
	}
	for _, e := range entries {
		if e.Entry == "message" && e.DeliverAt != nil && !processed[e.Seq] && e.DeliverAt.After(now) && e.DeliverAt.Before(to) {
			to = *e.DeliverAt
		}
	}
	h.clock.Advance(to.Sub(now))
}

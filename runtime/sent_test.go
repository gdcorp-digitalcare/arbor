package runtime

import (
	"context"
	"encoding/json"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// sentBy is what st sent (its messages, outbox entries and published
// facts), in order, as the agent's own ledger reads it back from the
// node's store (on the stores' explorer, not the memory store beside it).
func (h *harness) sentBy(st domain.TurnStep) []domain.ActorEntry {
	h.t.Helper()
	ctx := context.Background()
	a := h.agent(st.AgentID)
	all, err := domain.ReadAll(ctx, domain.NewLedgerReader(h.store, a.SessionID, a.ID).From(ctx, 0))
	require.NoError(h.t, err)
	var out []domain.ActorEntry
	for _, e := range all {
		if e.Kind == domain.ActorSent && e.Epoch == st.Epoch && e.Step == st.Step {
			out = append(out, e)
		}
	}
	return out
}

// sentTypes is the types of what st sent, in order.
func (h *harness) sentTypes(st domain.TurnStep) []string {
	h.t.Helper()
	var out []string
	for _, e := range h.sentBy(st) {
		out = append(out, e.Type)
	}
	return out
}

// eventOf decodes the one published fact of kind that st sent.
func (h *harness) eventOf(st domain.TurnStep, kind string) map[string]any {
	h.t.Helper()
	var found []map[string]any
	for _, e := range h.sentBy(st) {
		if e.Entry != domain.EntryEvent || e.Type != kind {
			continue
		}
		var p map[string]any
		require.NoError(h.t, json.Unmarshal(e.Body, &p))
		found = append(found, p)
	}
	require.Len(h.t, found, 1, "step %d/%d sent one %s event", st.Epoch, st.Step, kind)
	return found[0]
}

// crashOf is the turn_crashed event of st, a marker: the one it recorded
// itself (recorded "crash"), not the record of a resumed epoch its commit
// may carry too (recorded "resume").
func (h *harness) crashOf(st domain.TurnStep) domain.TurnCrashedPayload {
	h.t.Helper()
	var found []domain.TurnCrashedPayload
	for _, e := range h.sentBy(st) {
		if e.Entry != domain.EntryEvent || e.Type != domain.LedgerEventTurnCrashed {
			continue
		}
		var p domain.TurnCrashedPayload
		require.NoError(h.t, json.Unmarshal(e.Body, &p))
		if p.Recorded == domain.TurnCrashedMarked {
			found = append(found, p)
		}
	}
	require.Len(h.t, found, 1, "step %d/%d is a marker", st.Epoch, st.Step)
	return found[0]
}

// crashMarker is what a marker step sends (crashMarker in turn.go): the
// turn_crashed event of a crash under the retry policy, for a test that
// writes one straight to the store.
func crashMarker(epoch int64, step int) []domain.Send {
	return []domain.Send{turnCrashed(domain.TurnCrashedPayload{Epoch: epoch, Step: step, Reason: domain.TurnEndCrash,
		Error: "boom", Policy: string(domain.CrashRetry), Recorded: domain.TurnCrashedMarked})}
}

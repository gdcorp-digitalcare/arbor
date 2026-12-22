package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testCancelledReads: every read refuses a done context as unavailable
// (retryable), as every write does (testCancelledContext). A node whose
// call was cancelled must not act on an answer it gave up on, and a test
// of how a node survives a cancelled read reaches the same refusal from
// every store (runtime/store_fault_test.go). Found 2026-10-05: the memory
// store answered nine reads under a done context.
func testCancelledReads(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	dead, cancel := context.WithCancel(ctx)
	cancel()
	for _, r := range []struct {
		name string
		call func(context.Context) error
	}{
		{"GetSession", func(c context.Context) error { _, err := s.GetSession(c, s1ID); return err }},
		{"FindSessions", func(c context.Context) error {
			_, err := s.FindSessions(c, domain.SessionFilter{App: "care"})
			return err
		}},
		{"TallySessions", func(c context.Context) error {
			_, err := s.TallySessions(c, domain.SessionFilter{App: "care", Now: T0()}, domain.TallyQuery{Counts: true, Facets: true})
			return err
		}},
		{"ListPartitions", func(c context.Context) error { _, err := s.ListPartitions(c, "care"); return err }},
		{"OwedLifecycleCalls", func(c context.Context) error { _, err := s.OwedLifecycleCalls(c, "", 0); return err }},
		{"ListAgents", func(c context.Context) error { _, err := s.ListAgents(c, s1ID); return err }},
		{"GetAgent", func(c context.Context) error { _, err := s.GetAgent(c, one.ID); return err }},
		{"PeekDue", func(c context.Context) error { _, err := s.PeekDue(c, one.ID, T0()); return err }},
		{"MessageByID", func(c context.Context) error { _, _, err := s.MessageByID(c, s1ID, id("msg")); return err }},
		{"ListBindings", func(c context.Context) error { _, err := s.ListBindings(c, s1ID); return err }},
		{"StreamBacklog", func(c context.Context) error {
			_, err := s.StreamBacklog(c, domain.StreamQuery{Session: s1ID})
			return err
		}},
		{"OutsideSince", func(c context.Context) error { _, err := s.OutsideSince(c, s1ID, 0, 0); return err }},
		{"LoadSteps", func(c context.Context) error { _, err := s.LoadSteps(c, one.ID, one.Epoch); return err }},
		{"LedgerSince", func(c context.Context) error { _, err := s.LedgerSince(c, s1ID, 0, 0); return err }},
		{"LedgerEvents", func(c context.Context) error { _, err := s.LedgerEvents(c, s1ID, nil, 0, 0); return err }},
		{"SessionSnapshot", func(c context.Context) error {
			_, err := domain.SessionSnapshotOf(c, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true})
			return err
		}},
		{"ActorLedger", func(c context.Context) error { _, err := s.ActorLedger(c, s1ID, one.ID, 0, 0, false); return err }},
	} {
		require.NoError(t, r.call(ctx), "%s answers a live context", r.name)
		err := r.call(dead)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s under a done context: got %v", r.name, err)
		assert.True(t, domain.IsRetryable(err), "%s: retryable", r.name)
	}
}

package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Steps are read by their ledger position (docs/read-write.md W8). A
// step's commit time is the turn's own clock, read before the store call:
// a commit that waited lands after a later-begun one with an earlier time,
// and two steps may carry one time. A reader that paged steps by time,
// strictly after the last one it was given, lost both kinds for good.

var stepPositionScenarios = map[string]func(*testing.T, LedgerStore){
	"StepsAreReadByPosition": StepsAreReadByPosition,
}

// StepsAreReadByPosition is the contract, exported so a reference that is
// not a store (the stress package's model) runs the same shape: two roots
// of one session whose boot steps carry one time, then the later-committed
// of two steps stamped with the earlier time, read a page of one at a
// time between the commits as a follower reads, by the snapshot's page of
// ledger rows: every step is returned exactly once, in position order, and
// a page's steps are those of its rows.
func StepsAreReadByPosition(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	bootAgent(t, s, f.one, T0()) // two steps of one time
	bootAgent(t, s, f.two, T0())

	var paged []domain.TurnStep
	var pageAfter int64
	readOn := func() {
		t.Helper()
		// the ledger read's page: a row at a time, and the steps of its rows
		for range 40 {
			snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, AfterPos: pageAfter, Limit: 1, Steps: true})
			require.NoError(t, err)
			if len(snap.Entries) == 0 {
				assert.Empty(t, snap.Steps, "no row read, no step")
				return
			}
			last := snap.Entries[len(snap.Entries)-1].Pos
			for _, st := range snap.Steps {
				assert.True(t, st.Pos > pageAfter && st.Pos <= last, "step %d is in (%d, %d], the page's rows", st.Pos, pageAfter, last)
			}
			assert.LessOrEqual(t, len(snap.Steps), len(snap.Entries), "never more steps than rows")
			paged = append(paged, snap.Steps...)
			pageAfter = last
		}
		t.Fatal("the read did not reach the tip")
	}
	readOn()

	commit := func(a domain.Agent, at time.Time) {
		t.Helper()
		_, _, err := s.InsertMessage(ctx, userMsg(f, a, "hi", at), at)
		require.NoError(t, err)
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, at))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	commit(f.one, T0().Add(10*time.Second))
	readOn()
	commit(f.two, T0().Add(9*time.Second)) // committed later, stamped earlier
	readOn()

	// without a ledger read or a window: every step
	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true})
	require.NoError(t, err)
	all := whole.Steps
	require.Len(t, all, 4, "two boots and two turns")
	rows, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var own []int64
	for _, e := range rows {
		if e.Entry == domain.EntryStep {
			require.NotNil(t, e.Step)
			assert.Equal(t, e.Pos, e.Step.Pos, "a step's position is its own row's")
			own = append(own, e.Pos)
		}
	}
	assert.Equal(t, own, positions(all), "without a ledger read or a window: every step, in position order")
	assert.Equal(t, own, positions(paged), "paged by the ledger's rows: every step once, in position order")

	// a window of time, not a cursor: the steps committed after an
	// instant, still in position order
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepsCommittedSince: T0().Add(time.Second)})
	require.NoError(t, err)
	assert.Equal(t, own[2:], positions(snap.Steps), "the two turns, in position order, the later-stamped first")
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepsCommittedSince: T0().Add(time.Second), StepLimit: 1})
	require.NoError(t, err)
	assert.Equal(t, own[3:4], positions(snap.Steps), "at most the limit, the highest positions kept")
	// past the limit: the newest steps are kept, still in position order,
	// with or without a window (the activity figures read a session's
	// latest steps, never its first)
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepLimit: 3})
	require.NoError(t, err)
	assert.Equal(t, own[1:], positions(snap.Steps), "no window: the newest three of four, in position order")
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepsCommittedSince: T0().Add(time.Second), StepLimit: 2})
	require.NoError(t, err)
	assert.Equal(t, own[2:], positions(snap.Steps), "a limit equal to the window's steps: all of them")
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepLimit: 100})
	require.NoError(t, err)
	assert.Equal(t, own, positions(snap.Steps), "a limit past the count: every step")
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, AfterPos: 0, Limit: 1000, Steps: true, StepLimit: 3})
	require.NoError(t, err)
	assert.Equal(t, own[1:], positions(snap.Steps), "a ledger page's steps are cut to the newest too")

	// no steps is nil on every store, by every read of them, never an
	// empty slice: a reader that compares two reads sees them agree
	head := own[len(own)-1]
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, AfterPos: head + 1_000_000, Steps: true})
	require.NoError(t, err)
	assert.Nil(t, snap.Steps, "a ledger page with no row")
	snap, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true, StepsCommittedSince: T0().Add(24 * time.Hour)})
	require.NoError(t, err)
	assert.Nil(t, snap.Steps, "a window of time with no step in it")
}

// positions is the steps' positions, in their order.
func positions(steps []domain.TurnStep) []int64 {
	out := make([]int64, 0, len(steps))
	for _, st := range steps {
		out = append(out, st.Pos)
	}
	return out
}

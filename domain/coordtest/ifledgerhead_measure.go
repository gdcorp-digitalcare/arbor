package coordtest

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// MeasureAnswerInsert times InsertMessage on one actor, reps inserts without
// Message.IfLedgerHead and reps with it (the answer door's call), taken
// alternately so a drifting machine moves both alike, and returns the median
// of each (docs/held-calls.md H5: the precondition is a measured store
// change on every store). Run through a store's measure-tagged test; the
// actor's inbox holds 2*reps rows, so reps stays under half domain.MaxInbox.
func MeasureAnswerInsert(t *testing.T, s InboxStore, reps int) (without, with time.Duration) {
	t.Helper()
	require.Less(t, 2*reps, domain.MaxInbox)
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	head := a.LedgerHead
	var plain, guarded []time.Duration
	for i := 0; i < reps; i++ {
		for _, withHead := range []bool{false, true} {
			m := userMsg(f, one, "x", T0())
			if withHead {
				m.IfLedgerHead = &head
			}
			start := time.Now()
			_, stored, err := s.InsertMessage(ctx, m, T0())
			d := time.Since(start)
			require.NoError(t, err)
			require.True(t, stored)
			if withHead {
				guarded = append(guarded, d)
			} else {
				plain = append(plain, d)
			}
		}
	}
	median := func(ds []time.Duration) time.Duration {
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		return ds[len(ds)/2]
	}
	return median(plain), median(guarded)
}

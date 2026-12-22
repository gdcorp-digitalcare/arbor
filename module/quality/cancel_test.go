package quality_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/quality"
)

// A cancelled run's cells not yet done end failed "cancelled" (field
// report 16): the one running and the ones never started alike, so every
// cell of the run says how it ended; the summary still counts only the
// cells scored before the cancel.
func TestACancelledRunsCellsEndCancelled(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	var cases []string
	for _, name := range []string{"one", "two", "three"} {
		c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked(name, 12))
		require.NoError(t, err)
		cases = append(cases, c.ID)
	}
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: cases, Arms: []quality.Arm{base}, Policy: quality.Policy{Parallel: 1}})
	require.NoError(t, err)
	h.setHold(true)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	_, err = f.m.CancelRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	settle(t, f.m, r.ID)

	results, err := f.m.Replays(ctx, "shop", r.ID)
	require.NoError(t, err)
	require.Len(t, results, 3, "every cell has a result")
	for _, res := range results {
		assert.Equal(t, quality.ReplayDone, res.State, "%+v", res)
		assert.True(t, res.Failed)
		assert.Equal(t, quality.EndCancelled, res.EndReason)
	}
	got, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, summaryOf(t, got).Done, "no cell was scored")

	// a planned run's cells, none started
	p, err := planRun(t, f, quality.Run{Cases: cases[:2], Arms: []quality.Arm{base}})
	require.NoError(t, err)
	_, err = f.m.CancelRun(ctx, "shop", p.ID)
	require.NoError(t, err)
	settle(t, f.m, p.ID)
	results, err = f.m.Replays(ctx, "shop", p.ID)
	require.NoError(t, err)
	require.Len(t, results, 2)
	for _, res := range results {
		assert.True(t, res.Failed)
		assert.Equal(t, quality.EndCancelled, res.EndReason)
	}
}

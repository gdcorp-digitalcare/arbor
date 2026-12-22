package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// A store's calls are counted from the totals its store keeps (sums since
// it opened), read once per sample: each sample adds what grew since the
// last, by store.method, the waits by store.phase too; a method that did
// not grow adds nothing. Counters, not histograms: a sum's growth says
// nothing of how it was spread over the calls.
func TestStoreCallsAreCountedFromTheirTotals(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	totals := []telemetry.StoreCalls{
		{Method: "CommitStep", Calls: 2, MutexWait: 300 * time.Millisecond, ConnWait: 10 * time.Millisecond, Work: 40 * time.Millisecond},
		{Method: "SessionSnapshot", Calls: 1, Work: 300 * time.Millisecond},
	}
	reads := 0
	m.MeasureStoreCalls(func() []telemetry.StoreCalls { reads++; return totals })
	require.NoError(t, m.Sample(ctx, t0))
	assert.Equal(t, 1, reads, "read once per sample")

	ws := m.Window(t0.Add(-1))
	commit := map[string]string{"store.method": "CommitStep", "node.id": "n1"}
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricStoreCalls, commit).Value)
	assert.InDelta(t, 0.04, stat(t, ws, telemetry.MetricStoreCallTime, commit).Value, 1e-9)
	assert.InDelta(t, 0.3, stat(t, ws, telemetry.MetricStoreCallWait, map[string]string{"store.method": "CommitStep", "store.phase": "mutex"}).Value, 1e-9)
	assert.InDelta(t, 0.01, stat(t, ws, telemetry.MetricStoreCallWait, map[string]string{"store.method": "CommitStep", "store.phase": "connection"}).Value, 1e-9)
	assert.InDelta(t, 0.3, stat(t, ws, telemetry.MetricStoreCallTime, map[string]string{"store.method": "SessionSnapshot"}).Value, 1e-9)

	// the next sample adds the growth only
	totals = []telemetry.StoreCalls{
		{Method: "CommitStep", Calls: 5, MutexWait: 500 * time.Millisecond, ConnWait: 10 * time.Millisecond, Work: 100 * time.Millisecond},
		{Method: "SessionSnapshot", Calls: 1, Work: 300 * time.Millisecond},
	}
	t1 := t0.Add(time.Minute)
	require.NoError(t, m.Sample(ctx, t1))
	ws = m.Window(t0.Add(-1))
	assert.Equal(t, 5.0, stat(t, ws, telemetry.MetricStoreCalls, commit).Value, "2, then 3 more")
	assert.InDelta(t, 0.1, stat(t, ws, telemetry.MetricStoreCallTime, commit).Value, 1e-9)
	assert.InDelta(t, 0.5, stat(t, ws, telemetry.MetricStoreCallWait, map[string]string{"store.method": "CommitStep", "store.phase": "mutex"}).Value, 1e-9)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricStoreCalls, map[string]string{"store.method": "SessionSnapshot"}).Value, "no growth, nothing added")
}

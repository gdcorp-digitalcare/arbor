package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// K-14: how long a lease renewal call takes is a histogram on the node's
// clock (telemetry.MetricRuntimeRenewTime), by how the call ended: ok,
// failed, or deadline (ran past LeaseTTL/12). The tests move the injected
// clock, never the wall clock.

// slowCoord moves the harness clock by took inside each RenewLeases, as a
// store that answers that slowly would.
type slowCoord struct {
	Store
	advance func(time.Duration)
	took    time.Duration
}

func (s *slowCoord) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	s.advance(s.took)
	return s.Store.RenewLeases(ctx, node, ids, ttl, now)
}

type renewStat struct {
	count int
	sum   float64
}

// renewSeries reads the renewal histogram by renew.outcome, and fails on a
// series that carries a dimension other than the outcome and the node.
func renewSeries(t *testing.T, l *lapseHarness, tel *telemetry.Telemetry) map[string]renewStat {
	t.Helper()
	m := tel.Instruments()
	now := l.clock.Now()
	require.NoError(t, m.Sample(context.Background(), now))
	out := map[string]renewStat{}
	for _, w := range m.Window(now.Add(-24 * time.Hour)) {
		if w.Name != telemetry.MetricRuntimeRenewTime {
			continue
		}
		assert.Equal(t, "s", w.Unit)
		assert.Equal(t, telemetry.KindHistogram, w.Kind)
		for k := range w.Attributes {
			assert.Contains(t, []string{string(telemetry.KeyRenewOutcome), string(telemetry.KeyNodeID)}, k)
		}
		assert.Equal(t, nodeA, w.Attributes[string(telemetry.KeyNodeID)])
		o := w.Attributes[string(telemetry.KeyRenewOutcome)]
		s := out[o]
		s.count += int(w.Value)
		s.sum += w.Sum
		out[o] = s
	}
	return out
}

func renewMetricsHarness(t *testing.T, took time.Duration) (*lapseHarness, *telemetry.Telemetry, *slowCoord) {
	t.Helper()
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	slow := &slowCoord{took: took}
	var l *lapseHarness
	l = newLapseHarness(t, nil, func(d *Deps) {
		d.Metrics = tel.Instruments()
		slow.Store = d.Coord
		slow.advance = func(x time.Duration) { l.clock.Advance(x) }
		d.Coord = slow
	})
	return l, tel, slow
}

// One sample per renewal: the clock's elapsed time across the call, outcome ok.
func TestARenewalRecordsItsElapsedTimeAsOK(t *testing.T) {
	l, tel, _ := renewMetricsHarness(t, 400*time.Millisecond)
	held := l.residentsHeld(1)
	toTick := ttl / 3 // the clock stands 400 ms past the tick after the first call
	for range 2 {
		held[0].tc.Activity()
		r := l.tick(toTick, true)
		require.NoError(t, r.err)
		toTick = ttl/3 - 400*time.Millisecond
	}
	assert.Equal(t, map[string]renewStat{"ok": {2, 0.8}}, renewSeries(t, l, tel))
	close(held[0].call.Release)
}

// A renewal the store refuses is a sample, outcome failed, with its time.
func TestAFailedRenewalRecordsItsTimeAsFailed(t *testing.T) {
	l, tel, _ := renewMetricsHarness(t, 300*time.Millisecond)
	held := l.residentsHeld(1)
	l.coord.FailNext("RenewLeases", nil)
	r := l.tick(ttl/3, true)
	require.Error(t, r.err)
	assert.Equal(t, map[string]renewStat{"failed": {1, 0.3}}, renewSeries(t, l, tel))
	close(held[0].call.Release)
}

// A renewal that runs past LeaseTTL/12 is a sample of its own outcome, its
// time the deadline; an in-time one beside it stays ok.
func TestARenewalPastItsDeadlineRecordsItsTimeAsDeadline(t *testing.T) {
	l, tel, slow := renewMetricsHarness(t, 0)
	held := l.residentsHeld(1)
	l.hangTick(ttl/3, ttl/12)
	held[0].tc.Activity()
	slow.took = 100 * time.Millisecond
	r := l.tick(ttl/3-ttl/12, true)
	require.NoError(t, r.err)
	assert.Equal(t, map[string]renewStat{
		"deadline": {1, (ttl / 12).Seconds()},
		"ok":       {1, 0.1},
	}, renewSeries(t, l, tel))
	close(held[0].call.Release)
}

// A tick with nothing to renew makes no call and records nothing.
func TestATickWithNoResidentsRecordsNoRenewal(t *testing.T) {
	l, tel, _ := renewMetricsHarness(t, 0)
	l.start()
	l.tick(ttl/3, false)
	assert.Empty(t, renewSeries(t, l, tel))
}

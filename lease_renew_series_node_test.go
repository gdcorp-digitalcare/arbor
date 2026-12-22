package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The lease renewal's time (K-14) is read from the metrics component by
// renew.outcome, from any node.
func TestTheLeaseRenewSeriesIsReadFromTheMetrics(t *testing.T) {
	a, b := twoNodes(t, "")
	// the node's renewal tick runs on the runtime's own timers (a third of the
	// lease, real time), which a test does not wait on; the runtime's tests
	// drive the tick (runtime/lease_renew_metric_test.go), this one records
	// through the instruments the runtime holds and reads what a peer reads
	ctx := context.Background()
	m := a.App.Telemetry.Instruments()
	m.Renewed(ctx, "ok", 4*time.Millisecond)
	m.Renewed(ctx, "deadline", 2500*time.Millisecond)
	a.Clock.Advance(time.Minute)
	a.ReflectNow()

	res, err := b.ReadMetricSeries.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeRenewTime, Window: "10m", Step: "1m",
		Dims: map[string]string{string(telemetry.KeyNodeID): "node-a"}})
	require.NoError(t, err)
	require.NotEmpty(t, res.Series, "the metrics read serves the series")
	seen := map[string]bool{}
	for _, line := range res.Series {
		seen[line.Dimensions[string(telemetry.KeyRenewOutcome)]] = true
	}
	assert.Equal(t, map[string]bool{"ok": true, "deadline": true}, seen)
}

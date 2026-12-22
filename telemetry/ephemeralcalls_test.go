package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// A call to the ephemeral store is one histogram observation by operation
// and the node, nothing finer; the bounds are at most twelve; a nil Metrics
// records nothing.
func TestEphemeralCallIsOneObservationByOperation(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	require.Len(t, telemetry.EphemeralOps(), 11)
	for _, op := range telemetry.EphemeralOps() {
		m.EphemeralCall(ctx, op, 2*time.Millisecond)
	}
	m.EphemeralCall(ctx, "append_stream", 3*time.Millisecond)
	require.NoError(t, m.Sample(ctx, t0))

	series := tel.MetricStore().Series(telemetry.MetricEphemeralCallTime, time.Time{})
	require.Len(t, series, 11, "one series an operation")
	for _, s := range series {
		assert.Equal(t, telemetry.KindHistogram, s.Kind)
		assert.Equal(t, "s", s.Unit)
		assert.LessOrEqual(t, len(s.Bounds), 12)
		assert.Len(t, s.Attributes, 2, "the node and the operation: %v", s.Attributes)
		assert.Equal(t, "n1", s.Attributes["node.id"])
		want := 1.0
		if s.Attributes["ephemeral.op"] == "append_stream" {
			want = 2
		}
		assert.Equal(t, want, s.Points[len(s.Points)-1].Value, s.Attributes["ephemeral.op"])
	}

	var nilMetrics *telemetry.Metrics
	nilMetrics.EphemeralCall(ctx, "get", time.Second)
}

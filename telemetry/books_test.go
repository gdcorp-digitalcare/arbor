package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// The activity books' figures, read once per sample: held and bytes as
// gauges, the evictions and the oversized books counted by their growth.
func TestTheBooksAreMeasuredEverySample(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	now := telemetry.BookCounts{Held: 3, Bytes: 5 << 20, Evictions: 2, Oversized: 1, Restarts: 1,
		Rebuilds:  map[string]int64{telemetry.BooksCauseLate: 2, telemetry.BooksCauseInconsistent: 0},
		Reference: map[string]int64{telemetry.BooksCauseOpenWrite: 1, telemetry.BooksCauseGrades: 4, telemetry.BooksCauseOversized: 6}}
	m.MeasureBooks(func() telemetry.BookCounts { return now })
	require.NoError(t, m.Sample(ctx, t0))
	node := map[string]string{"node.id": "n1"}
	ws := m.Window(t0.Add(-1))
	assert.Equal(t, 3.0, stat(t, ws, telemetry.MetricBooksHeld, node).Value)
	assert.Equal(t, float64(5<<20), stat(t, ws, telemetry.MetricBooksBytes, node).Value)
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricBooksEvictions, node).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricBooksOversized, node).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricBooksRestarts, node).Value)
	cause := func(c string) map[string]string { return map[string]string{"node.id": "n1", "books.cause": c} }
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricBooksRebuilds, cause(telemetry.BooksCauseLate)).Value)
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricBooksReference, cause(telemetry.BooksCauseOpenWrite)).Value)
	assert.Equal(t, 4.0, stat(t, ws, telemetry.MetricBooksReference, cause(telemetry.BooksCauseGrades)).Value)
	assert.Equal(t, 6.0, stat(t, ws, telemetry.MetricBooksReference, cause(telemetry.BooksCauseOversized)).Value, "the books' guard")

	now = telemetry.BookCounts{Held: 1, Bytes: 1 << 20, Evictions: 6, Oversized: 1, Restarts: 3,
		Rebuilds:  map[string]int64{telemetry.BooksCauseLate: 2, telemetry.BooksCauseInconsistent: 3},
		Reference: map[string]int64{telemetry.BooksCauseOpenWrite: 1, telemetry.BooksCauseGrades: 9}}
	require.NoError(t, m.Sample(ctx, t0.Add(time.Minute)))
	ws = m.Window(t0.Add(-1))
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricBooksHeld, node).Value, "a gauge: as read")
	assert.Equal(t, 6.0, stat(t, ws, telemetry.MetricBooksEvictions, node).Value, "2, then 4 more")
	assert.Equal(t, 1.0, stat(t, ws, telemetry.MetricBooksOversized, node).Value, "no growth, nothing added")
	assert.Equal(t, 3.0, stat(t, ws, telemetry.MetricBooksRestarts, node).Value, "1, then 2 more")
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricBooksRebuilds, cause(telemetry.BooksCauseLate)).Value, "no growth, nothing added")
	assert.Equal(t, 3.0, stat(t, ws, telemetry.MetricBooksRebuilds, cause(telemetry.BooksCauseInconsistent)).Value, "0, then 3: a series per cause")
	assert.Equal(t, 9.0, stat(t, ws, telemetry.MetricBooksReference, cause(telemetry.BooksCauseGrades)).Value, "4, then 5 more")
}

// The books' gate: the assemblies queued now as a gauge, the ones that had
// to queue counted by their growth.
func TestTheBooksGateIsMeasuredEverySample(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	now := telemetry.BookCounts{Waiting: 2, Waits: 3}
	m.MeasureBooks(func() telemetry.BookCounts { return now })
	require.NoError(t, m.Sample(ctx, t0))
	node := map[string]string{"node.id": "n1"}
	ws := m.Window(t0.Add(-1))
	assert.Equal(t, 2.0, stat(t, ws, telemetry.MetricBooksWaiting, node).Value)
	assert.Equal(t, 3.0, stat(t, ws, telemetry.MetricBooksWaits, node).Value)
	now = telemetry.BookCounts{Waiting: 0, Waits: 5}
	require.NoError(t, m.Sample(ctx, t0.Add(time.Minute)))
	ws = m.Window(t0.Add(-1))
	assert.Equal(t, 0.0, stat(t, ws, telemetry.MetricBooksWaiting, node).Value, "a gauge: as read")
	assert.Equal(t, 5.0, stat(t, ws, telemetry.MetricBooksWaits, node).Value, "3, then 2 more")
}

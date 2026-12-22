package telemetry_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

type refusingWriter struct{}

func (refusingWriter) WriteSpans(context.Context, []telemetry.Span) error {
	return errors.New("trace store down")
}
func (refusingWriter) WriteLogs(context.Context, []telemetry.Log) error {
	return errors.New("trace store down")
}
func (refusingWriter) EraseSession(context.Context, string, []string) error { return nil }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func failures(t *testing.T, tel *telemetry.Telemetry, signal string) float64 {
	t.Helper()
	ms, err := tel.Metrics(context.Background())
	require.NoError(t, err)
	var n float64
	for _, m := range ms {
		if m.Name == telemetry.MetricTraceWriteFailures && m.Attributes[string(telemetry.KeyTelemetrySignal)] == signal {
			n += m.Value
		}
	}
	return n
}

// A failed write of the shared trace store is counted by signal, the SDK
// never sees the error, and one line a minute is logged with the count since
// the last (by the clock handed in); a span's End never waits on the store.
func TestExportTraces_AFailedWriteIsCountedAndLoggedOncePerInterval(t *testing.T) {
	out := &syncBuf{}
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "t", InMemory: true, Stderr: out})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	now := telemetrytestT0()
	var mu sync.Mutex
	tel.ExportTraces(refusingWriter{}, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })

	ctx := context.Background()
	emit := func(n int) {
		for i := 0; i < n; i++ {
			_, sp := tel.Tracer("t").Start(ctx, "arbor.turn")
			sp.End()
			require.NoError(t, tel.ForceFlush(ctx))
		}
	}
	lines := func() int { return strings.Count(out.String(), "refused a write") }

	emit(3)
	assert.Equal(t, 3.0, failures(t, tel, telemetry.SignalSpans))
	assert.Equal(t, 1, lines(), "the first failure is logged, the next two within the minute are not")
	mu.Lock()
	now = now.Add(telemetry.TraceWriteFailureLogEvery)
	mu.Unlock()
	emit(1)
	assert.Equal(t, 2, lines(), "a minute later, one more line")
	// the count since the last line includes the record writes the first
	// warning's own export failed, so it is at least the two spans'
	assert.Regexp(t, `failures=([2-9]|\d\d)`, out.String(), "with the count since the last line")
}

func telemetrytestT0() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }

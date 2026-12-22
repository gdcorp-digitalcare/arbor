package arbor_test

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/usecase"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

const sharedTraceWarning = "shares the kernel's ephemeral instance"

// bootWith boots a node on the memory stores with cfg adjusted and returns
// what it logged.
func bootWith(t *testing.T, adjust func(*arbor.Config)) (*arbor.App, *lockedBuffer) {
	t.Helper()
	out := &lockedBuffer{}
	cfg := arbor.Config{InMemory: true, LogWriter: out}
	adjust(&cfg)
	a, err := arbor.New(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = a.Telemetry.Shutdown(context.Background())
		_ = a.Stores.Close(context.Background())
	})
	return a, out
}

// sessionSpan ends one span of a session on a's tracer and flushes.
func sessionSpan(t *testing.T, a *arbor.App) {
	t.Helper()
	ctx := context.Background()
	_, sp := a.Telemetry.Tracer("test").Start(ctx, "arbor.turn")
	sp.SetAttributes(attribute.String(string(telemetry.KeySessionID), "s-bound"))
	sp.End()
	require.NoError(t, a.Telemetry.ForceFlush(ctx))
}

// A trace instance of its own (what --trace-redis opens; miniredis cannot
// answer the INFO cluster probe that open makes, so the instance is handed in
// with WithTraceEphemeral) holds the traces and the kernel's ephemeral store
// none, and the node does not warn that traces share the kernel's instance.
func TestTraceRedis_TracesGoToTheirOwnInstance(t *testing.T) {
	own := memory.NewEphemeralStore()
	out := &lockedBuffer{}
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, LogWriter: out}, arbor.WithTraceEphemeral(own))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = a.Telemetry.Shutdown(context.Background())
		_ = a.Stores.Close(context.Background())
	})
	assert.NotContains(t, out.String(), sharedTraceWarning)
	require.NotNil(t, a.Traces)
	sessionSpan(t, a)
	info, err := own.StreamInfo(context.Background(), fleet.SessionTracesKey("s-bound"), time.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, info.Length, "the span's trace is indexed on the trace instance")
	got, err := a.Traces.TraceSpans(context.Background(), telemetry.TraceQuery{SessionID: "s-bound"})
	require.NoError(t, err)
	assert.Len(t, got, 1, "and reads back from it")
}

func TestTraceRedis_SharingTheKernelsInstanceWarnsAtBoot(t *testing.T) {
	_, out := bootWith(t, func(c *arbor.Config) { c.TraceStore = arbor.TraceStoreRedis })
	assert.Contains(t, out.String(), sharedTraceWarning)
	assert.Contains(t, out.String(), "--trace-redis")
	assert.Contains(t, out.String(), "allkeys-lru")

	_, out = bootWith(t, func(c *arbor.Config) { c.TraceStore = arbor.TraceStoreMemory })
	assert.NotContains(t, out.String(), sharedTraceWarning, "memory traces share nothing")
}

// A trace instance the node cannot reach refuses the boot.
func TestTraceRedis_AnUnreachableInstanceRefusesTheBoot(t *testing.T) {
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, TraceRedis: "127.0.0.1:1"})
	require.Error(t, err)
}

// blockingEph holds every append until release is closed.
type blockingEph struct {
	*memory.EphemeralStore
	release chan struct{}
}

func (b *blockingEph) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return b.EphemeralStore.AppendStream(ctx, key, id, fields, opts, now)
}

func traceTurnNode(t *testing.T, trace domain.EphemeralStore) *arbortest.Node {
	t.Helper()
	return arbortest.New(t, arbortest.WithArborOptions(arbor.WithTraceEphemeral(trace)),
		arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("the shop opens at nine") }))
}

// runTurn drives one turn to its final reply: the steps committed whatever
// the trace store did.
func runTurn(t *testing.T, a *arbortest.Node) {
	t.Helper()
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
}

// The kernel is never telemetry's victim: with a trace store that refuses
// every write, a turn runs to its reply, and the failures are counted.
func TestTraceStoreFailure_TheTurnCompletesAndTheFailureIsCounted(t *testing.T) {
	trace := memory.NewEphemeralStore()
	trace.Unavailable(true)
	a := traceTurnNode(t, trace)
	runTurn(t, a)
	require.NoError(t, a.App.Telemetry.ForceFlush(a.Ctx), "the export swallows the failure")
	ms, err := a.App.Telemetry.Metrics(a.Ctx)
	require.NoError(t, err)
	var spans, logs float64
	for _, m := range ms {
		if m.Name == telemetry.MetricTraceWriteFailures {
			switch m.Attributes[string(telemetry.KeyTelemetrySignal)] {
			case telemetry.SignalSpans:
				spans += m.Value
			case telemetry.SignalLogs:
				logs += m.Value
			}
		}
	}
	assert.Positive(t, spans, "span writes counted as failed")
	assert.Positive(t, logs, "record writes counted as failed")
}

// With a trace store that never answers, the turn still completes: the
// export waits, the commit path does not.
func TestTraceStoreFailure_ABlockedTraceStoreNeverHoldsATurn(t *testing.T) {
	trace := &blockingEph{EphemeralStore: memory.NewEphemeralStore(), release: make(chan struct{})}
	a := traceTurnNode(t, trace)
	// registered after the node's own cleanup, so it runs first: the held
	// export is released before the node's telemetry shuts down
	t.Cleanup(func() { close(trace.release) })
	runTurn(t, a)
}

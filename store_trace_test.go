package arbor

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

// recordingTracer is a tracer whose ended spans rec holds.
func recordingTracer() (*sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	rec := tracetest.NewSpanRecorder()
	return sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)), rec
}

// A Postgres statement's span is named by the store's procedure it calls, a
// transaction's control word, or "statement": a closed list, read from the
// store's own SQL.
func TestAStoreStatementIsNamedByTheProcedureItCalls(t *testing.T) {
	tp, _ := recordingTracer()
	p := StoreTracer(tp.Tracer("t")).(*pgTracer)
	require.True(t, p.procs["commit_step"], "the store's procedures are read from its SQL")
	require.True(t, p.procs["session_head"])
	for sql, want := range map[string]string{
		`SELECT * FROM commit_step($1, $2, $3)`:                     "commit_step",
		`SELECT session_head($1)`:                                   "session_head",
		`SELECT coalesce(max(x), 0), ledger_since_rows($1, $2, $3)`: "ledger_since_rows",
		`begin`: "begin",
		`begin isolation level repeatable read read only`: "begin",
		`commit`:                               "commit",
		`rollback`:                             "rollback",
		`SELECT id FROM session WHERE id = $1`: telemetry.StoreStatementOther,
		`SELECT count(*) FROM agent`:           telemetry.StoreStatementOther,
	} {
		assert.Equal(t, want, p.statement(sql), sql)
	}
}

// An ephemeral store's call under a span that records is that span's child,
// arbor.ephemeral.call with its operation and the store's technology, and a
// failed call's status says so; a call under no recording span makes none
// (the node's idle loops), and the call is timed either way.
func TestAnEphemeralCallIsASpanUnderARecordingCaller(t *testing.T) {
	tp, rec := recordingTracer()
	mem := memory.NewEphemeralStore()
	r := &recorder{}
	// the decorator as newTimedEphemeral makes it over Redis (a memory store
	// makes no span: the test below), here over the memory store, which a
	// unit test can fail
	s := &timedEphemeral{inner: mem, rec: r, tr: tp.Tracer("arbor.store"), system: telemetry.DBSystemRedis}
	now := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	key := domain.KVKey("s1", "a1")

	require.NoError(t, s.Set(context.Background(), key, []byte("v"), time.Minute, now))
	assert.Empty(t, rec.Ended(), "no span without a recording caller")

	ctx, parent := tp.Tracer("caller").Start(telemetry.WithFacets(context.Background(), telemetry.Facets{SessionID: "s1", SessionKind: "replay", AgentID: "a1"}), "arbor.turn.step")
	require.NoError(t, s.Set(ctx, key, []byte("v"), time.Minute, now))
	_, _, err := s.Get(ctx, key, now)
	require.NoError(t, err)
	mem.Unavailable(true)
	_, _, err = s.Get(ctx, key, now)
	require.Error(t, err)
	parent.End()

	var calls []sdktrace.ReadOnlySpan
	for _, sp := range rec.Ended() {
		if sp.Name() == telemetry.SpanEphemeralCall {
			calls = append(calls, sp)
		}
	}
	require.Len(t, calls, 3)
	for i, op := range []string{"set", "get", "get"} {
		sp := calls[i]
		assert.Equal(t, parent.SpanContext().SpanID(), sp.Parent().SpanID(), "the caller's child")
		assert.Equal(t, parent.SpanContext().TraceID(), sp.SpanContext().TraceID())
		attrs := map[string]string{}
		for _, a := range sp.Attributes() {
			attrs[string(a.Key)] = a.Value.Emit()
		}
		assert.Equal(t, map[string]string{string(telemetry.KeyEphemeralOp): op, string(telemetry.KeyDBSystem): telemetry.DBSystemRedis,
			string(telemetry.KeySessionID): "s1", string(telemetry.KeySessionKind): "replay", string(telemetry.KeyAgentID): "a1"}, attrs, "its operation, technology and the caller's facets, no key or value")
	}
	assert.Equal(t, codes.Unset, calls[1].Status().Code)
	assert.Equal(t, codes.Error, calls[2].Status().Code, "the failed call")
	assert.Equal(t, map[string]int{"set": 2, "get": 2}, r.ops, "every call timed, the one with no span too")
}

// A memory ephemeral store's calls are timed and make no span, under a
// recording caller too: calls into a map in the node's process, whose spans
// filled the memory trace store's cap and evicted a session's turns (the
// market-day soak of 2026-11-23, 16 of 663 turns kept).
func TestAMemoryEphemeralCallIsTimedAndNoSpan(t *testing.T) {
	tp, rec := recordingTracer()
	r := &recorder{}
	s := newTimedEphemeral(memory.NewEphemeralStore(), r, tp.Tracer("arbor.store"))
	ctx, parent := tp.Tracer("caller").Start(context.Background(), "arbor.turn.step")
	require.NoError(t, s.Set(ctx, domain.KVKey("s1", "a1"), []byte("v"), time.Minute, time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)))
	parent.End()
	for _, sp := range rec.Ended() {
		assert.NotEqual(t, telemetry.SpanEphemeralCall, sp.Name(), "a memory store's call is no span")
	}
	assert.Equal(t, map[string]int{"set": 1}, r.ops, "and is timed")
}

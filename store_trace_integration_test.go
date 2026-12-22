//go:build integration

package arbor_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/telemetry"
)

// A Postgres store's statements under a span that records are its children,
// each arbor.store.query with the store's procedure it calls and no argument
// or value; a failed one says so with its SQLSTATE's class; and the same
// store calls under no recording span (the node's idle loops) make none.
func TestAPostgresStatementIsASpanUnderARecordingCaller(t *testing.T) {
	ctx := context.Background()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	plain := integtest.NewPool(t, pgAdminURL)
	cfg := plain.Config().Copy()
	cfg.ConnConfig.Tracer = arbor.StoreTracer(tp.Tracer("arbor.store"))
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "traced", 1, 2)
	_, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"traced-s0"}})
	require.NoError(t, err)
	before := len(rec.Ended())
	require.Zero(t, before, "no span without a recording caller")

	tctx, parent := tp.Tracer("caller").Start(telemetry.WithFacets(ctx, telemetry.Facets{SessionID: "traced-s0", SessionKind: "live"}), "arbor.turn.step")
	_, err = domain.SessionSnapshotOf(tctx, s, domain.SnapshotQuery{SessionIDs: []string{"traced-s0"}})
	require.NoError(t, err)
	_, err = s.LedgerSince(tctx, "traced-s0", 0, 10)
	require.NoError(t, err)
	require.Error(t, s.CommitStep(tctx, domain.StepCommit{AgentID: "nobody", Epoch: 1, Step: 1, Out: domain.Step{Recorded: []byte(`[]`), Done: true}}, coordtest.T0()))
	parent.End()

	byStatement := map[string]int{}
	var failed []sdktrace.ReadOnlySpan
	for _, sp := range rec.Ended() {
		if sp.Name() != telemetry.SpanStoreQuery {
			continue
		}
		assert.Equal(t, parent.SpanContext().SpanID(), sp.Parent().SpanID(), "the caller's child")
		attrs := map[string]string{}
		for _, a := range sp.Attributes() {
			attrs[string(a.Key)] = a.Value.Emit()
		}
		assert.Equal(t, telemetry.DBSystemPostgres, attrs[string(telemetry.KeyDBSystem)])
		assert.Equal(t, "traced-s0", attrs[string(telemetry.KeySessionID)], "the caller's facets")
		for k := range attrs {
			assert.Contains(t, []string{string(telemetry.KeyDBSystem), string(telemetry.KeyStoreStatement), string(telemetry.KeyErrorType), string(telemetry.KeySessionID), string(telemetry.KeySessionKind)}, k, "no attribute but the facets: no argument, no value")
		}
		byStatement[attrs[string(telemetry.KeyStoreStatement)]]++
		if sp.Status().Code == codes.Error {
			failed = append(failed, sp)
		}
	}
	t.Logf("the statements' spans: %v", byStatement)
	assert.NotZero(t, byStatement["session_head"], "the snapshot's head")
	assert.NotZero(t, byStatement["ledger_since_rows"], "the ledger page's rows")
	assert.NotZero(t, byStatement["ledger_since_steps"], "and its steps")
	assert.NotZero(t, byStatement["commit_step"], "the commit")
	require.NotEmpty(t, failed, "the refused commit")
	for _, sp := range failed {
		var class string
		for _, a := range sp.Attributes() {
			if a.Key == telemetry.KeyErrorType {
				class = a.Value.AsString()
			}
		}
		assert.Len(t, class, 2, "the SQLSTATE's class")
	}
}

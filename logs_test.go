package arbor

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

func TestSessionLogsAdaptsTheTelemetryStore(t *testing.T) {
	assert.Nil(t, SessionLogs(nil), "no store: the use case answers unavailable")

	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	ctx, span := tel.Tracer("test").Start(context.Background(), "arbor.turn.run")
	tel.Logger().InfoContext(ctx, "turned", slog.String(string(telemetry.KeySessionID), "s1"), slog.String(string(telemetry.KeyAgentID), "a1"),
		slog.Int64(string(telemetry.KeyTurnEpoch), 2), slog.Int(string(telemetry.KeyTurnStep), 1),
		slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceScript), slog.String("n", "1"))
	tel.Logger().WarnContext(ctx, "claimed", slog.String(string(telemetry.KeySessionID), "s1"))
	span.End()

	r := SessionLogs(tel.Store())
	lines, err := r.QueryLogs(context.Background(), domain.LogQuery{SessionID: "s1"})
	require.NoError(t, err)
	require.Len(t, lines, 2)
	l := lines[0]
	assert.Equal(t, "turned", l.Msg)
	assert.Equal(t, "info", l.Level)
	assert.Equal(t, "a1", l.AgentID)
	assert.EqualValues(t, 2, l.Epoch)
	assert.EqualValues(t, 1, l.Step)
	assert.Equal(t, "script", l.Source)
	assert.Equal(t, span.SpanContext().TraceID().String(), l.TraceID)
	assert.Equal(t, map[string]string{"n": "1"}, l.Attrs, "facets with fields of their own are not repeated")
	assert.Equal(t, LogSourceNode, lines[1].Source, "a line naming no source")

	next, err := r.QueryLogs(context.Background(), domain.LogQuery{SessionID: "s1", After: l.ID})
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, "claimed", next[0].Msg)

	_, err = r.QueryLogs(context.Background(), domain.LogQuery{SessionID: "s1", After: "nope"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

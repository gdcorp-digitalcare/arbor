package telemetry_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"

	"github.com/loaapp/arbor/telemetry"
)

func TestFacets_StampSpanAttributes(t *testing.T) {
	f := telemetry.Facets{SessionID: "s1", AgentID: "a1", DefinitionURN: "care:system-one:42", Epoch: 7}
	attrs := f.Attributes()
	got := map[string]string{}
	for _, a := range attrs {
		got[string(a.Key)] = a.Value.Emit()
	}
	assert.Equal(t, "s1", got[string(telemetry.KeySessionID)])
	assert.Equal(t, "a1", got[string(telemetry.KeyAgentID)])
	assert.Equal(t, "care:system-one:42", got[string(telemetry.KeyDefinitionURN)])
	assert.Equal(t, "7", got[string(telemetry.KeyTurnEpoch)])
	_, hasParent := got[string(telemetry.KeyAgentParentID)]
	assert.False(t, hasParent, "zero-valued facets are omitted")
}

func TestStore_RecordsSpansAndQueriesByFacet(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	tr := tel.Tracer("test")
	_, span1 := tr.Start(context.Background(), "arbor.turn.run")
	span1.SetAttributes(telemetry.Facets{SessionID: "s1", AgentID: "a1"}.Attributes()...)
	span1.End()
	_, span2 := tr.Start(context.Background(), "arbor.turn.run")
	span2.SetAttributes(telemetry.Facets{SessionID: "s2", AgentID: "a2"}.Attributes()...)
	span2.End()
	require.NoError(t, tel.ForceFlush(context.Background()))

	spans := tel.Store().Spans(telemetry.Query{Facet: telemetry.KeySessionID, Value: "s1"})
	require.Len(t, spans, 1)
	assert.Equal(t, "arbor.turn.run", spans[0].Name)
	assert.Equal(t, "a1", spans[0].Attr(telemetry.KeyAgentID))
	assert.NotEmpty(t, spans[0].TraceID)

	assert.Len(t, tel.Store().Spans(telemetry.Query{NamePrefix: "arbor.turn"}), 2)
	assert.Empty(t, tel.Store().Spans(telemetry.Query{Facet: telemetry.KeySessionID, Value: "nope"}))
}

// A span's status keeps its description: an error's words.
func TestStore_KeepsTheStatusMessage(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	_, span := tel.Tracer("test").Start(context.Background(), "arbor.turn")
	span.SetStatus(codes.Error, "crashed 3 times; no retries left")
	span.End()
	require.NoError(t, tel.ForceFlush(context.Background()))
	spans := tel.Store().Spans(telemetry.Query{NamePrefix: "arbor.turn"})
	require.Len(t, spans, 1)
	assert.Equal(t, "Error", spans[0].Status)
	assert.Equal(t, "crashed 3 times; no retries left", spans[0].StatusMessage)
}

func TestStderrTeeCarriesTraceID(t *testing.T) {
	var buf bytes.Buffer
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true, Stderr: &buf})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	ctx, span := tel.Tracer("test").Start(context.Background(), "arbor.turn.run")
	tel.Logger().InfoContext(ctx, "hello", slog.String("k", "v"))
	span.End()
	require.NoError(t, tel.ForceFlush(context.Background()))
	assert.Contains(t, buf.String(), "msg=hello")
	assert.Contains(t, buf.String(), "trace_id="+span.SpanContext().TraceID().String())
	assert.Len(t, tel.Store().Logs(telemetry.Query{TraceID: span.SpanContext().TraceID().String()}), 1, "store still receives the record")
}

func TestStore_LogsCarryTraceIDAndFacets(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	ctx, span := tel.Tracer("test").Start(context.Background(), "arbor.turn.run")
	logger := tel.Logger()
	logger.InfoContext(ctx, "turn started", slog.String(string(telemetry.KeySessionID), "s1"))
	span.End()
	require.NoError(t, tel.ForceFlush(context.Background()))

	logs := tel.Store().Logs(telemetry.Query{TraceID: span.SpanContext().TraceID().String()})
	require.Len(t, logs, 1)
	assert.Equal(t, "turn started", logs[0].Body)
	assert.Equal(t, "s1", logs[0].Attr(telemetry.KeySessionID))
	assert.Equal(t, span.SpanContext().TraceID().String(), logs[0].TraceID)
}

package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// diagFixture is the journal fixture with the telemetry this node kept of
// it: front's two turns (the second's step span) and the archivist's
// crashed turn, a model call with its exchange on front's first step, two
// log lines and an outbound target.
func diagFixture() (*journalFixture, usecase.SessionViews) {
	f := newJournalFixture()
	model := domain.Item{Type: domain.ItemMessage, Arbor: &domain.ItemMeta{Served: &domain.Served{Provider: "p", Model: "m1"}, Usage: &domain.Usage{Input: 10, Output: 4},
		Cost: &domain.Cost{Priced: true, Total: 300}, Exchange: "x1"}}
	entries, _ := json.Marshal([]domain.Item{model})
	f.rows[4].Step.Entries = entries
	f.rows[9].Payload = json.RawMessage(`{"epoch":1,"step":1,"reason":"crash","error":"the index is not loaded","recorded":"crash"}`)
	t0 := f.session.CreatedAt
	span := func(trace, id, parent, name string, start, end time.Duration, status string, attrs map[attribute.Key]string) telemetry.Span {
		attrs[telemetry.KeySessionID] = f.session.ID
		return telemetry.Span{TraceID: trace, SpanID: id, ParentID: parent, Name: name, Start: t0.Add(start), End: t0.Add(end), Status: status, Attributes: attrs}
	}
	spans := []telemetry.Span{
		span("t1", "a", "", "arbor.turn", 4*time.Minute, 4*time.Minute+200*time.Millisecond, "Unset", map[attribute.Key]string{telemetry.KeyAgentID: "front-1", telemetry.KeyTurnEpoch: "1", telemetry.KeyNodeID: "n1"}),
		span("t1", "b", "a", "arbor.turn.step", 4*time.Minute+10*time.Millisecond, 4*time.Minute+150*time.Millisecond, "Unset", map[attribute.Key]string{telemetry.KeyAgentID: "front-1", telemetry.KeyTurnEpoch: "1", telemetry.KeyTurnStep: "1"}),
		span("t1", "c", "b", "arbor.llm.generate", 4*time.Minute+20*time.Millisecond, 4*time.Minute+120*time.Millisecond, "Unset", map[attribute.Key]string{telemetry.KeyLLMModel: "m1"}),
		span("t2", "d", "", "arbor.turn", 9*time.Minute, 9*time.Minute+800*time.Millisecond, "Error", map[attribute.Key]string{telemetry.KeyAgentID: "archivist-1", telemetry.KeyTurnEpoch: "1", telemetry.KeyNodeID: "n2"}),
		span("t3", "e", "", "arbor.turn", 14*time.Minute, 14*time.Minute+100*time.Millisecond, "Unset", map[attribute.Key]string{telemetry.KeyAgentID: "front-1", telemetry.KeyTurnEpoch: "2", telemetry.KeyNodeID: "n1"}),
	}
	views := f.views()
	views.Spans = func(_ context.Context, q telemetry.TraceQuery) ([]telemetry.Span, error) {
		var out []telemetry.Span
		for _, sp := range spans {
			if q.Matches(sp.TraceID, sp.Attributes) {
				out = append(out, sp)
			}
		}
		return out, nil
	}
	views.Logs = func(_ context.Context, _ domain.Caller, q domain.LogQuery) (usecase.ReadLogsResult, error) {
		return usecase.ReadLogsResult{Logs: []domain.LogLine{
			{ID: "l1", At: t0.Add(4 * time.Minute), Level: domain.LogWarn, Msg: "slow tool", AgentID: "front-1", Epoch: 1, Step: 1, Source: "loop", TraceID: "t1"},
			{ID: "l2", At: t0.Add(9 * time.Minute), Level: domain.LogError, Msg: "crashed", AgentID: "archivist-1", Epoch: 1, Step: 1, Source: "runtime"},
		}, Next: "l2"}, nil
	}
	last := t0.Add(16 * time.Minute)
	views.Outbound = func(context.Context, domain.Caller) (usecase.ReadOutboundResult, error) {
		return usecase.ReadOutboundResult{Session: f.session.ID, Ingresses: []usecase.OutboundIngress{{Ingress: "latest", Agent: "front-1", URL: "https://hook.example/x",
			Position: 15, Delivered: 1, DeadLetters: 1, Attempts: 3, LastError: "503", LastAttemptAt: &last}}}, nil
	}
	return f, views
}

// view/diagnostics is the turns as traces (each with the session steps it
// committed and their cost, its node, whether it ended in error), the
// card's counts, the log lines with their session steps, the model
// exchanges the steps recorded and the outbound deliveries.
func TestSessionDiagnostics_TurnsLogsExchangesDeliveries(t *testing.T) {
	f, views := diagFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Diagnostics(context.Background(), ops, usecase.DiagnosticsQuery{})
	require.NoError(t, err)

	require.Len(t, v.Turns, 3)
	d := int64(200)
	assert.Equal(t, usecase.DiagTurn{TraceID: "t1", Agent: "front-1", Actor: "front", Epoch: 1, StartedAt: f.session.CreatedAt.Add(4 * time.Minute), DurationMS: &d,
		SessionSteps: []int64{1}, CostMicros: 300, Status: "ok", Node: "n1", Spans: 3}, v.Turns[0])
	assert.Equal(t, domain.TurnEndCrash, v.Turns[1].Status, "the reason its turn_crashed row records")
	assert.Equal(t, "the index is not loaded", v.Turns[1].Error, "its error's words")
	assert.Equal(t, []int64{4}, v.Turns[2].SessionSteps)
	assert.Equal(t, usecase.DiagCounts{Turns: 3, FailedTurns: 1, P95MS: 800, Logs: 2, Warnings: 1, Errors: 1, Exchanges: 1}, v.Counts)

	require.Len(t, v.Logs, 2)
	assert.EqualValues(t, 1, v.Logs[0].SessionStep, "front's first step")
	assert.EqualValues(t, 2, v.Logs[1].SessionStep, "the archivist's step")
	assert.Equal(t, &usecase.DiagNext{After: "l2"}, v.Next)

	assert.Equal(t, []usecase.DiagExchange{{Ref: "x1", Kind: "model", At: f.rows[4].At, Agent: "front-1", Actor: "front", Epoch: 1, SessionStep: 1, Model: "m1",
		Tokens: &domain.Usage{Input: 10, Output: 4}, CostMicros: 300, Status: "ok", Provider: "p"}}, v.Exchanges, "S6: its outcome and the provider that served it")
	require.Len(t, v.Deliveries, 1)
	assert.EqualValues(t, 1, v.Deliveries[0].DeadLetters)
	require.Len(t, v.Actors, 3)
}

// A turn's status is how it ended: its turn_crashed row's reason, else its
// span's exit, else error for a span that ended in error; a turn the
// ledger says never ended (the resuming turn wrote its record) with no
// span here is a row of its own, lost, without a trace or a duration.
func TestSessionDiagnostics_ATurnsStatusIsHowItEnded(t *testing.T) {
	f, views := diagFixture()
	spans := views.Spans
	views.Spans = func(ctx context.Context, q telemetry.TraceQuery) ([]telemetry.Span, error) {
		var out []telemetry.Span
		found, _ := spans(ctx, q)
		for _, sp := range found {
			switch sp.TraceID {
			case "t2":
				continue // the node lost the archivist's turn: no span
			case "t3":
				sp.Attributes[telemetry.KeyTurnExit] = domain.TurnEndWatchdog
			case "t1":
				sp.Status, sp.StatusMessage = "Error", "crashed 3 times; no retries left"
			}
			out = append(out, sp)
		}
		return out, nil
	}
	f.rows[9].Payload = json.RawMessage(`{"epoch":1,"step":1,"reason":"lease_lost","recorded":"resume"}`)
	v, err := views.Diagnostics(context.Background(), domain.SessionCaller(employee, f.session), usecase.DiagnosticsQuery{})
	require.NoError(t, err)
	require.Len(t, v.Turns, 3)
	assert.Equal(t, usecase.TurnStatusError, v.Turns[0].Status, "a span in error, no other word")
	assert.Equal(t, "crashed 3 times; no retries left", v.Turns[0].Error, "the span's status message")
	lost := v.Turns[1]
	assert.Equal(t, usecase.DiagTurn{Agent: "archivist-1", Actor: "archivist", Epoch: 1, StartedAt: f.rows[8].At, SessionSteps: []int64{2}, Status: usecase.TurnStatusLost}, lost)
	assert.Equal(t, domain.TurnEndWatchdog, v.Turns[2].Status, "the span's exit")
	assert.Equal(t, 3, v.Counts.FailedTurns)
	assert.Equal(t, 3, v.Counts.Turns)
}

// A turn's spans: each with its start from the trace's first span, its
// subject, and a step span's session step; a trace of another session's
// is not found.
func TestSessionDiagnostics_ATurnsSpans(t *testing.T) {
	f, views := diagFixture()
	ops := domain.SessionCaller(employee, f.session)
	tr, err := views.Trace(context.Background(), ops, "t1")
	require.NoError(t, err)
	require.Len(t, tr.Spans, 3)
	assert.EqualValues(t, 0, tr.Spans[0].StartMS)
	assert.EqualValues(t, 10, tr.Spans[1].StartMS)
	assert.EqualValues(t, 1, tr.Spans[1].SessionStep)
	assert.Equal(t, "m1", tr.Spans[2].Subject)
	assert.Equal(t, "unset", tr.Spans[2].Status)

	_, err = views.Trace(context.Background(), ops, "nope")
	assert.True(t, domain.HasCode(err, "not_found"))
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	_, err = views.Diagnostics(context.Background(), ana, usecase.DiagnosticsQuery{})
	assert.True(t, domain.HasCode(err, "auth"))
}

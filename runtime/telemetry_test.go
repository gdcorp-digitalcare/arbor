package runtime

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// spanRecorder keeps finished spans, links included (the telemetry Store
// drops links on export, and links are what this test is about).
type spanRecorder struct {
	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

func (r *spanRecorder) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.spans = append(r.spans, spans...)
	return nil
}

func (r *spanRecorder) Shutdown(context.Context) error { return nil }

func (r *spanRecorder) named(name string) []sdktrace.ReadOnlySpan {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []sdktrace.ReadOnlySpan
	for _, s := range r.spans {
		if s.Name() == name {
			out = append(out, s)
		}
	}
	return out
}

func attr(s sdktrace.ReadOnlySpan, k string) string {
	for _, kv := range s.Attributes() {
		if string(kv.Key) == k {
			return kv.Value.Emit()
		}
	}
	return ""
}

func TestTurnTraceSpansAndLinks(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	h := newHarnessTraced(t, nil, tp.Tracer("test"))
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("traced"))
	seq := h.post(f, "hi", h.clock.Now()) // carries traceparent 0af7...319c

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turns := rec.named("arbor.turn")
	require.Len(t, turns, 1)
	turn := turns[0]
	assert.Equal(t, f.session.ID, attr(turn, string(telemetry.KeySessionID)))
	assert.Equal(t, f.root.ID, attr(turn, string(telemetry.KeyAgentID)))
	assert.Equal(t, "care:root:1", attr(turn, string(telemetry.KeyDefinitionURN)))
	assert.Equal(t, "2", attr(turn, string(telemetry.KeyTurnEpoch)))
	assert.Equal(t, nodeA, attr(turn, string(telemetry.KeyNodeID)))
	require.Len(t, turn.Links(), 1, "one link per drained message")
	assert.Equal(t, "0af7651916cd43dd8448eb211c80319c", turn.Links()[0].SpanContext.TraceID().String())
	assert.Equal(t, "b7ad6b7169203331", turn.Links()[0].SpanContext.SpanID().String())
	assert.Contains(t, turn.Links()[0].Attributes, telemetry.KeyMessageSeq.Int64(seq))

	steps := rec.named("arbor.turn.step")
	require.Len(t, steps, 1)
	assert.Equal(t, turn.SpanContext().SpanID(), steps[0].Parent().SpanID())
	assert.Equal(t, "1", attr(steps[0], string(telemetry.KeyTurnStep)))

	pumps := rec.named("arbor.kernel.deliver")
	require.Len(t, pumps, 1)
	assert.Equal(t, steps[0].SpanContext().SpanID(), pumps[0].Parent().SpanID())

	// The outbox row carries the committing step's trace context so
	// consumers can link back to it.
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	sc := trace.SpanContextFromContext(extractTraceparent(entries[0].Fields[domain.StreamFieldTraceContext]))
	require.True(t, sc.IsValid(), "outbox trace field %q should parse", entries[0].Fields[domain.StreamFieldTraceContext])
	assert.Equal(t, turn.SpanContext().TraceID(), sc.TraceID())
	assert.Equal(t, steps[0].SpanContext().SpanID(), sc.SpanID())
}

func extractTraceparent(tp string) context.Context {
	return traceparentContext(context.Background(), tp)
}

// A turn a participant's message woke carries the speaker's role as the
// participant.role facet (model.md §4 "Participants"); one woken by a
// message with no speaker carries none.
func TestTurnSpanCarriesTheWakingSpeakersRole(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	h := newHarnessTraced(t, nil, tp.Tracer("test"))
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("hello staff"))
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"hi","speaker":{"participant":"p2","role":"staff"}}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now(),
		Speaker: &domain.Speaker{Participant: "p2", Role: "staff"},
	}, h.clock.Now())
	require.NoError(t, err)
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")

	h.beh.script(f.root.ID, reply("hello operator"))
	h.post(f, "no speaker", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turns := rec.named("arbor.turn")
	require.Len(t, turns, 2)
	assert.Equal(t, "staff", attr(turns[0], string(telemetry.KeyParticipantRole)))
	assert.Equal(t, "", attr(turns[1], string(telemetry.KeyParticipantRole)))
}

// The session's pinned release and revision are facets of its turns
// (bundle.release, bundle.revision): on the turn span and each step span,
// on the turn's log lines, and on the turn's metrics.
func TestTurnTelemetryCarriesTheReleaseAndRevision(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	logs := &lockedBuffer{}
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Tracer, d.Metrics = tp.Tracer("test"), tel.Instruments()
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForestWith(forestOpts{modules: exposed(), revision: 3})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("traced"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turns := rec.named("arbor.turn")
	require.Len(t, turns, 1)
	steps := rec.named("arbor.turn.step")
	require.Len(t, steps, 1)
	for _, s := range []sdktrace.ReadOnlySpan{turns[0], steps[0]} {
		assert.Equal(t, "1.0.0", attr(s, string(telemetry.KeyBundleRelease)), s.Name())
		assert.Equal(t, "3", attr(s, string(telemetry.KeyBundleRevision)), s.Name())
	}
	assert.Contains(t, logs.String(), "msg=\"turn start\"")
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "msg=\"turn start\"") || strings.Contains(line, "msg=\"step committed\"") {
			assert.Contains(t, line, "bundle.revision=3", line)
			assert.Contains(t, line, "bundle.release=1.0.0", line)
		}
	}
	assert.Equal(t, 1.0, sum(t, tel, h.clock.Now(), telemetry.MetricRuntimeTurns,
		map[string]string{"turn.exit": "final", "bundle.release": "1.0.0", "bundle.revision": "3"}), "the turn's metric")
}

// The session's kind is a facet of its turns (session.kind): on the turn
// span and each step span, on the turn's log lines, and on the turn's
// metrics, so the stats can leave a replay's series out (model.md §2.12
// "Replays").
func TestTurnTelemetryCarriesTheSessionKind(t *testing.T) {
	for _, kind := range []domain.SessionKind{domain.SessionReplay, ""} {
		want := string(kind.OrLive())
		rec := &spanRecorder{}
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
		t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
		tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
		logs := &lockedBuffer{}
		h := newHarnessDeps(t, nil, func(d *Deps) {
			d.Tracer, d.Metrics = tp.Tracer("test"), tel.Instruments()
			d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		})
		f := h.createForestWith(forestOpts{modules: exposed(), revision: 3, kind: kind})
		h.bootDirect(f)
		h.start()
		h.beh.script(f.root.ID, reply("traced"))
		h.post(f, "hi", h.clock.Now())
		recv(t, h.beh.started, "Receive")
		recv(t, h.beh.steps, "step")
		recv(t, h.turnEnds, "turn end")
		require.NoError(t, tp.ForceFlush(context.Background()))

		turns := rec.named("arbor.turn")
		require.Len(t, turns, 1)
		steps := rec.named("arbor.turn.step")
		require.Len(t, steps, 1)
		for _, s := range []sdktrace.ReadOnlySpan{turns[0], steps[0]} {
			assert.Equal(t, want, attr(s, string(telemetry.KeySessionKind)), s.Name())
		}
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "msg=\"turn start\"") || strings.Contains(line, "msg=\"step committed\"") {
				assert.Contains(t, line, "session.kind="+want, line)
			}
		}
		assert.Equal(t, 1.0, sum(t, tel, h.clock.Now(), telemetry.MetricRuntimeTurns,
			map[string]string{"turn.exit": "final", "session.kind": want}), "the turn's metric")
	}
}

// The ingress a session was opened through (its label arbor.ingress,
// docs/2026-10-23-design-ingress.md §3.3) is a facet of its turns (session.ingress):
// on the turn span and each step span, on the turn's log lines, and on the
// turn's metrics, so the stats count a group's turns and steps by ingress.
// There is no gateway facet (docs/2026-11-06-design-exposure.md), whatever label a
// session carries.
func TestTurnTelemetryCarriesTheIngressAndNoGateway(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	logs := &lockedBuffer{}
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Tracer, d.Metrics = tp.Tracer("test"), tel.Instruments()
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForestWith(forestOpts{modules: exposed(), revision: 3,
		labels: map[string]string{domain.LabelIngress: "prod", "arbor.gateway": "customer"}})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("traced"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turns := rec.named("arbor.turn")
	require.Len(t, turns, 1)
	steps := rec.named("arbor.turn.step")
	require.Len(t, steps, 1)
	for _, s := range []sdktrace.ReadOnlySpan{turns[0], steps[0]} {
		assert.Equal(t, "prod", attr(s, string(telemetry.KeyIngress)), s.Name())
		assert.Empty(t, attr(s, "session.gateway"), "no gateway facet, whatever a label says")
	}
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "msg=\"turn start\"") || strings.Contains(line, "msg=\"step committed\"") {
			assert.Contains(t, line, "session.ingress=prod", line)
			assert.NotContains(t, line, "session.gateway", line)
		}
	}
	assert.Equal(t, 1.0, sum(t, tel, h.clock.Now(), telemetry.MetricRuntimeTurns,
		map[string]string{"turn.exit": "final", "session.ingress": "prod"}), "the turn's metric")
}

// The claim and the commit have spans of their own (docs/model.md §7). The
// claim of a turn is arbor.kernel.claim, the turn's first span (its times the
// claim's, so a turn's trace shows the claim before the turn's work; the poll
// that took nothing records none), with the agent's facets and turn.via; a
// step's commit is arbor.kernel.commit under the step's span, the stream's
// delivery staying under the step beside it.
func TestTheClaimAndTheCommitHaveSpans(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	h := newHarnessTraced(t, nil, tp.Tracer("test"))
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("traced"))
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turn := rec.named("arbor.turn")
	require.Len(t, turn, 1)
	var claim sdktrace.ReadOnlySpan
	for _, c := range rec.named("arbor.kernel.claim") {
		if attr(c, string(telemetry.KeyAgentID)) == f.root.ID && attr(c, string(telemetry.KeyTurnEpoch)) == attr(turn[0], string(telemetry.KeyTurnEpoch)) {
			claim = c
		}
	}
	require.NotNil(t, claim, "a claim span of the turn's agent at its epoch")
	assert.Equal(t, turn[0].SpanContext().SpanID(), claim.Parent().SpanID(), "the turn's span is its parent")
	assert.Len(t, rec.named("arbor.kernel.claim"), 1, "one claim, one turn")
	assert.Equal(t, f.session.ID, attr(claim, string(telemetry.KeySessionID)))
	assert.Contains(t, []string{"notice", "poll"}, attr(claim, string(telemetry.KeyTurnVia)))
	assert.Equal(t, nodeA, attr(claim, string(telemetry.KeyNodeID)))

	steps := rec.named("arbor.turn.step")
	require.Len(t, steps, 1)
	commits := rec.named("arbor.kernel.commit")
	require.NotEmpty(t, commits)
	assert.Equal(t, steps[0].SpanContext().SpanID(), commits[0].Parent().SpanID(), "the commit under its step")
	assert.Equal(t, "1", attr(commits[0], string(telemetry.KeyTurnStep)))
	assert.Equal(t, f.root.ID, attr(commits[0], string(telemetry.KeyAgentID)))
	pumps := rec.named("arbor.kernel.deliver")
	require.Len(t, pumps, 1)
	assert.Equal(t, steps[0].SpanContext().SpanID(), pumps[0].Parent().SpanID(), "the delivery stays under the step")
}

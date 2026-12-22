package runtime

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// replyTrace is the traceparent stamped on scripted replies so tests can
// follow it from the source's outbox through the tap to the observer's span.
const replyTrace = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"

// tapped is one session with an exposed source root and an observer root
// bound to its outbox (a binding the definition made: today's wiretap).
type tapped struct {
	session  domain.Session
	source   domain.Agent
	observer domain.Agent
	bind     domain.Binding
}

func (tp tapped) src() forest { return forest{session: tp.session, root: tp.source} }
func (tp tapped) obs() forest { return forest{session: tp.session, root: tp.observer} }

// createTapped creates the forest; the binding's id, source and target are
// filled in.
func (h *harness) createTapped(b domain.Binding) tapped {
	h.t.Helper()
	return h.createTappedWake(b, zeroWake)
}

// createTappedWake is createTapped with the observer's wake module given.
func (h *harness) createTappedWake(b domain.Binding, observerWake string) tapped {
	h.t.Helper()
	sid := id("session")
	srcMods := exposed()
	srcMods[domain.ModuleWake] = raw(zeroWake)
	source := domain.Agent{
		ID: id("source"), SessionID: sid, DefinitionURN: "care:front:1", Modules: srcMods,
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0,
	}
	observer := domain.Agent{
		ID: id("observer"), SessionID: sid, DefinitionURN: "care:observer:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(observerWake)},
		Status:  domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0,
	}
	b.ID, b.Made = id("bind"), domain.MadeByDefinition
	b.Source = domain.BindingSource{Kind: domain.BindActor, Actor: source.ID}
	b.Target = domain.BindingTarget{Actor: observer.ID}
	ses := domain.Session{
		ID:         sid,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)},
		Status:     domain.SessionRunning,
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}}},
		CreatedAt: t0,
	}
	boots := []domain.Message{
		{ID: id("boot"), SessionID: sid, ToAgent: source.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0},
		{ID: id("boot"), SessionID: sid, ToAgent: observer.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0},
	}
	require.NoError(h.t, h.coord.CreateSession(context.Background(), ses, []domain.Agent{source, observer}, boots, []domain.Binding{b}))
	return tapped{session: ses, source: source, observer: observer, bind: b}
}

// tracedReply is a final step that replies with an explicit trace context.
func tracedReply(text string) domain.Step {
	out := reply(text)
	out.Send[0].Trace = replyTrace
	return out
}

// sourceReplies runs one source turn directly against the store (no node
// involved): it processes seqs, emits what it heard of them (a heard entry
// each, as an agent others listen to does) and one reply.
func (h *harness) sourceReplies(tp tapped, text string, processed ...int64) {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, tp.source.ID, nodeB, ttl, h.clock.Now())
	require.NoError(h.t, err)
	require.True(h.t, ok)
	var sends []domain.Send
	for range processed {
		sends = append(sends, domain.Send{To: domain.ToNoOne, Type: domain.TypeHeard, Body: raw(`{"type":"user_msg","body":{"text":"heard"}}`)})
	}
	sends = append(sends, domain.OutboxSend(domain.OutboxEvent{AgentID: tp.source.ID, Epoch: c.Agent.Epoch, Kind: "reply",
		Payload: raw(`{"text":"` + text + `"}`), TraceContext: replyTrace}))
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: tp.source.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: processed, Done: true, Send: sends}}, h.clock.Now()))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, tp.source.ID, c.Agent.Epoch))
}

// deliveries is what the bindings delivered to agentID and it has not
// consumed yet: the entries themselves.
func (h *harness) deliveries(agentID string) []domain.Message {
	h.t.Helper()
	due, err := h.coord.PeekDue(context.Background(), agentID, h.clock.Now().Add(time.Hour))
	require.NoError(h.t, err)
	var out []domain.Message
	for _, m := range due {
		if m.Via != nil {
			out = append(out, m)
		}
	}
	return out
}

func (h *harness) binding(tp tapped) domain.Binding {
	h.t.Helper()
	bs, err := h.coord.ListBindings(context.Background(), tp.session.ID)
	require.NoError(h.t, err)
	for _, b := range bs {
		if b.ID == tp.bind.ID {
			return b
		}
	}
	h.t.Fatalf("no binding %s", tp.bind.ID)
	return domain.Binding{}
}

// ---- (a)+(b) a source reply wakes the subscriber with one inbox message per entry

func TestDeliveryWakesSubscriberOnce(t *testing.T) {
	rec := &spanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	h := newHarnessTraced(t, nil, tp.Tracer("test"))
	f := h.createTapped(domain.Binding{Types: []string{"reply"}})
	h.bootDirect(f.src())
	h.bootDirect(f.obs())
	h.start()

	h.beh.script(f.source.ID, tracedReply("hello"))
	h.post(f.src(), "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "source Receive")
	require.Equal(t, f.source.ID, tc.Agent.ID)
	recv(t, h.beh.steps, "source step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.source.ID, "source turn end").Outcome)

	// (a) the source's commit delivered to the observer and woke it; its
	// batch is one message, the entry itself (the kernel presents nothing)
	tc = recv(t, h.beh.started, "observer Receive")
	require.Equal(t, f.observer.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1)
	m := tc.Batch[0]
	assert.Equal(t, domain.MessageKind("reply"), m.Kind)
	assert.Greater(t, m.Seq, int64(0), "a delivery is an inbox row")
	require.NotNil(t, m.Via)
	assert.Equal(t, f.bind.ID, m.Via.Binding, "it names the binding")
	assert.Equal(t, f.source.ID, m.FromAgent)
	assert.Equal(t, f.session.ID, m.SessionID)
	assert.Equal(t, h.clock.Now(), m.DeliverAt)
	assert.Equal(t, replyTrace, m.TraceContext, "the tap carries the producer's trace context")
	assert.Equal(t, "care:front:1", m.Via.SourceURN)
	assert.Equal(t, 0, m.Via.Depth)
	assert.Equal(t, domain.BoundOutbox, m.Via.Entry)
	assert.Equal(t, domain.MadeByDefinition, m.Via.Made)
	assert.Greater(t, m.Via.Pos, int64(0))
	assert.JSONEq(t, `{"text":"hello"}`, string(m.Payload))

	call := recv(t, h.beh.steps, "observer step")
	assert.Empty(t, call.Merged)
	assert.Equal(t, exitFinal, h.turnEndOf(f.observer.ID, "observer turn end").Outcome)

	// (b) the binding delivered through the entry; the observer consumed
	// the message like any other, and nothing is re-delivered
	assert.Equal(t, m.Via.Pos, h.binding(f).Position)
	st := h.steps(f.observer.ID, tc.Agent.Epoch)
	require.Len(t, st, 1)
	assert.Equal(t, []int64{m.Seq}, st[0].Processed, "a delivery is consumed like any message")
	assert.Empty(t, h.deliveries(f.observer.ID))
	h.clock.Advance(ttl + time.Second)
	c, ok, err := h.coord.ClaimAgent(context.Background(), f.observer.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, c.Due, "a second claim yields nothing")

	// the observer's turn span links to the reply's trace, like a message
	require.NoError(t, tp.ForceFlush(context.Background()))
	var observerTurn sdktrace.ReadOnlySpan
	for _, s := range rec.named("arbor.turn") {
		if attr(s, string(telemetry.KeyAgentID)) == f.observer.ID {
			observerTurn = s
		}
	}
	require.NotNil(t, observerTurn)
	require.Len(t, observerTurn.Links(), 1)
	assert.Equal(t, "0af7651916cd43dd8448eb211c80319c", observerTurn.Links()[0].SpanContext.TraceID().String())
	assert.Contains(t, observerTurn.Links()[0].Attributes, telemetry.KeyMessageKind.String("reply"))
}

// ---- (c) a delivery arriving mid-turn merges into the next step -----------

func TestMidTurnDeliveryMerge(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createTapped(domain.Binding{Types: []string{"reply"}})
	h.bootDirect(f.src())
	h.bootDirect(f.obs())
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.observer.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	s1 := h.post(f.obs(), "look", h.clock.Now()) // an ordinary message starts the observer's turn

	tc := recv(t, h.beh.started, "observer Receive")
	require.Equal(t, f.observer.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1)
	c1 := recv(t, h.beh.steps, "step 1")
	assert.Empty(t, c1.Merged)

	h.sourceReplies(f, "hello") // lands while step 1 is running
	got := h.deliveries(f.observer.ID)
	require.Len(t, got, 1)
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, c2.Merged, 1)
	assert.Equal(t, domain.MessageKind("reply"), c2.Merged[0].Kind)
	assert.Equal(t, got[0].Seq, c2.Merged[0].Seq)
	assert.Equal(t, got[0].Via.Pos, c2.Merged[0].Via.Pos)
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	st := h.steps(f.observer.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Equal(t, []int64{got[0].Seq}, st[1].Processed, "the step that took the delivery consumed it")
	assert.Empty(t, h.deliveries(f.observer.ID))
}

// ---- (d) resume re-hands only the deliveries the crashed turn did not consume

func TestResumeRehandsUnconsumedDeliveriesOnly(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createTapped(domain.Binding{Types: []string{domain.TypeHeard, "reply"}})
	h.bootDirect(f.src())
	h.bootDirect(f.obs())
	ctx := context.Background()

	// the source processes a message and replies: two deliveries, what it
	// heard then what it said
	seq := h.post(f.src(), "hi", h.clock.Now())
	h.sourceReplies(f, "hello", seq)
	got := h.deliveries(f.observer.ID)
	require.Len(t, got, 2)
	assert.Equal(t, domain.MessageKind(domain.TypeHeard), got[0].Kind)
	assert.Equal(t, domain.MessageKind("reply"), got[1].Kind)

	// the observer consumed the first in a non-final step, then its node died
	c, ok, err := h.coord.ClaimAgent(ctx, f.observer.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.Due, 2)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.observer.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[{"partial":true}]`), Consumed: []int64{got[0].Seq}}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)

	h.start()
	h.node.Kick()

	tc := recv(t, h.beh.started, "observer Receive")
	require.Equal(t, f.observer.ID, tc.Agent.ID)
	assert.Equal(t, c.Agent.Epoch+1, tc.Agent.Epoch)
	require.Len(t, unfinishedOf(t, tc), 1)
	require.Len(t, tc.Batch, 1, "only the unconsumed delivery is re-handed")
	assert.Equal(t, domain.MessageKind("reply"), tc.Batch[0].Kind)
	assert.Equal(t, got[1].Via.Pos, tc.Batch[0].Via.Pos)

	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, got[1].Via.Pos, h.binding(f).Position)
	st := h.steps(f.observer.ID, tc.Agent.Epoch)
	require.Len(t, st, 1)
	assert.Equal(t, []int64{got[1].Seq}, st[0].Processed)
	assert.Empty(t, h.deliveries(f.observer.ID))
}

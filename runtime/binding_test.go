package runtime

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A parent wakes on its child's report through the spawn binding: the
// child emits child_report on its own outbox, and the parent's next batch
// is that report, from the child, naming the binding.
func TestParentWakesOnChildReportThroughTheBinding(t *testing.T) {
	h := newHarness(t, nil)
	sid := id("session")
	parent := domain.Agent{ID: id("parent"), SessionID: sid, DefinitionURN: "care:parent:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)},
		Status:  domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	ctx := context.Background()
	require.NoError(t, h.coord.CreateSession(ctx, ses, []domain.Agent{parent}, []domain.Message{
		{ID: id("boot"), SessionID: sid, ToAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	h.bootDirect(forest{session: ses, root: parent})

	// the parent spawns the child (directly against the store)
	child := domain.Agent{ID: id("child"), SessionID: sid, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)},
		Status:  domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	c, ok, err := h.coord.ClaimAgent(ctx, parent.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: sid, ToAgent: child.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()})}}}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	child.ParentID = parent.ID
	h.bootDirect(forest{session: ses, root: child})

	h.start()
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.ReportSend(raw(`{"text":"found it"}`))}})
	h.post(forest{session: ses, root: child}, "go", h.clock.Now())
	tc := recv(t, h.beh.started, "child Receive")
	require.Equal(t, child.ID, tc.Agent.ID)
	recv(t, h.beh.steps, "child step")
	assert.Equal(t, exitFinal, h.turnEndOf(child.ID, "child turn end").Outcome)

	tc = recv(t, h.beh.started, "parent Receive")
	require.Equal(t, parent.ID, tc.Agent.ID, "the report woke the parent")
	require.Len(t, tc.Batch, 1)
	m := tc.Batch[0]
	assert.Equal(t, domain.KindChildReport, m.Kind)
	assert.Equal(t, child.ID, m.FromAgent)
	require.NotNil(t, m.Via)
	assert.Equal(t, domain.SpawnBindingID(child.ID), m.Via.Binding)
	assert.Equal(t, domain.MadeBySpawn, m.Via.Made)
	var body map[string]string
	require.NoError(t, json.Unmarshal(m.Payload, &body))
	assert.Equal(t, "found it", body["text"])
	assert.Equal(t, reasonCompleted, body["exit_reason"], "the final step's report carries its exit reason")
	recv(t, h.beh.steps, "parent step")
	assert.Equal(t, exitFinal, h.turnEndOf(parent.ID, "parent turn end").Outcome)
}

// Two entries emitted in one commit arrive as one batch, and the wake
// policy treats deliveries as any message: under batch {count 3}, the
// observer is not claimed for two and is for the third.
func TestDeliveriesBatchUnderTheWakePolicy(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createTappedWake(domain.Binding{Types: []string{"reply"}},
		`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,"on":["wiretap"],"batch":{"count":3,"within":"1h"}}`)
	h.bootDirect(f.src())
	h.bootDirect(f.obs())
	h.start()

	// two replies in one commit: two deliveries, not enough for the batch
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.source.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	two := domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{
		{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"a"}`)}, {To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"b"}`)}}}
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.source.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: two}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, f.source.ID, c.Agent.Epoch))
	require.Len(t, h.deliveries(f.observer.ID), 2)
	h.node.Kick()
	h.node.poll(ctx)
	select {
	case tc := <-h.beh.started:
		t.Fatalf("a turn started for two deliveries under batch {count 3}: %s", tc.Agent.ID)
	default:
	}

	h.sourceReplies(f, "c")
	h.node.Kick()
	tc := recv(t, h.beh.started, "observer Receive")
	require.Equal(t, f.observer.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 3, "one batch")
	var texts []string
	for _, m := range tc.Batch {
		assert.Equal(t, domain.MessageKind("reply"), m.Kind, "the entry itself")
		var p struct {
			Text string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(m.Payload, &p))
		texts = append(texts, p.Text)
	}
	assert.Equal(t, []string{"a", "b", "c"}, texts, "in the source's order")
	recv(t, h.beh.steps, "observer step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.observer.ID, "observer turn end").Outcome)
}

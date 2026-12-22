package coordtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// supervisorForest is a session of two roots and a supervisor root (the supervisor
// module on its row), with one child under one.
func supervisorForest(t *testing.T, s turner, sessionID string) (one, two, supervisor, child domain.Agent) {
	t.Helper()
	f := newForest(sessionID)
	r := domain.Agent{ID: id("supervisor"), SessionID: sessionID, DefinitionURN: "care:supervisor:1",
		Modules: map[string]json.RawMessage{domain.ModuleSupervisor: raw(`{}`)}, Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: T0().Add(6 * time.Hour), CreatedAt: T0()}
	r.Granted = domain.RootGrants(r, domain.AgentDef{}) // the definition grants its supervisor the session (§7.8)
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two, r},
		[]domain.Message{boot(f, f.one), boot(f, f.two), boot(f, r)}, nil))
	one = bootAgent(t, s, f.one, T0())
	two = bootAgent(t, s, f.two, T0())
	supervisor = bootAgent(t, s, r, T0())
	child = spawnChild(t, s, f, one, T0())
	return one, two, supervisor, child
}

// testSupervisorReach: the session's supervisor (a root carrying the supervisor module,
// which its definition grants domain.AddressSession) may address any agent
// of its session, terminate any subtree, and write an outbox event on
// another root's stream; an ordinary root may do none of these. (model.md
// §7.3b, §7.8)
func testSupervisorReach(t *testing.T, s StepsStore) {
	ctx := context.Background()
	one, two, supervisor, child := supervisorForest(t, s, s1ID)
	msg := func(from, to string) domain.Message {
		return domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: to, FromAgent: from, Kind: domain.KindPeerMsg, Payload: raw(`{"text":"hi"}`), DeliverAt: T0(), CreatedAt: T0()}
	}
	_, _, err := s.InsertMessage(ctx, msg(supervisor.ID, child.ID), T0())
	require.NoError(t, err, "the supervisor addresses any agent of its session")
	_, _, err = s.InsertMessage(ctx, msg(two.ID, child.ID), T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an ordinary root may not: %v", err)

	// outbox on another root's stream: the supervisor may, at the root's epoch
	c2, _, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: one.Epoch, Kind: "reply", Payload: raw(`{"text":"x"}`)})}}}, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an ordinary root may not write another's stream: %v", err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.TerminateSend(child.ID)}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an ordinary root may not terminate another's child: %v", err)

	cr, _, err := s.ClaimAgent(ctx, supervisor.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: supervisor.ID, Epoch: cr.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: child.ID, Epoch: child.Epoch, Kind: "reply", Payload: raw(`{"text":"x"}`)})}}}, T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "only a root's stream: %v", err)

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: supervisor.ID, Epoch: cr.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.MessageSend(msg(supervisor.ID, two.ID)), domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: one.Epoch, Kind: "reply", Payload: raw(`{"text":"sorry","by":"supervisor"}`)}), domain.TerminateSend(child.ID)}}}, T0()))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.NotEqual(t, domain.AgentRunning, got.Status, "the supervisor terminated another root's child")
	ob, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: s1ID})
	require.NoError(t, err)
	var found bool
	for _, e := range ob {
		if e.Stream == one.ID && e.Kind == "reply" {
			found = true
			assert.Equal(t, domain.StreamBindingID(one.ID), e.Binding)
			assert.JSONEq(t, `{"text":"sorry","by":"supervisor"}`, string(e.Payload))
		}
	}
	assert.True(t, found, "the reply is on the root's outbox, for its stream")
}

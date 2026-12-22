package memory_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// FailNext on the stream's calls fails one call and changes nothing: the
// backlog is what it was, a refused mark leaves the entry waiting, and the
// next call succeeds.
func TestFailNextStreamCalls(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	s := memory.NewCoordinationStore()
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	a := domain.Agent{ID: "a1", SessionID: ses.ID, DefinitionURN: "care:front:1", Modules: map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)}, Status: domain.AgentInitializing,
		State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{a},
		[]domain.Message{{ID: "boot", SessionID: ses.ID, ToAgent: a.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	c, ok, err := s.ClaimAgent(ctx, a.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n1", Out: domain.Step{Recorded: raw(`[]`),
		Consumed: []int64{c.Due[0].Seq}, Done: true, Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: raw(`{}`)}}}}, t0))

	for _, op := range []string{"ListBindings", "StreamBacklog"} {
		s.FailNext(op, nil)
	}
	_, err = s.ListBindings(ctx, "s1")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.StreamBacklog(ctx, domain.StreamQuery{})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	got, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err, "one shot")
	require.Len(t, got, 1)

	s.FailNext("MarkDelivered", nil)
	err = s.MarkDelivered(ctx, got[0].Binding, got[0].Pos, t0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	again, err := s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	assert.Len(t, again, 1, "the refused mark left the entry waiting")
	require.NoError(t, s.MarkDelivered(ctx, got[0].Binding, got[0].Pos, t0))
	again, err = s.StreamBacklog(ctx, domain.StreamQuery{})
	require.NoError(t, err)
	assert.Empty(t, again)

	// the outbox read: one refused read, then the history as it was
	s.FailNext("OutsideSince", nil)
	_, err = s.OutsideSince(ctx, "s1", 0, 0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	hist, err := s.OutsideSince(ctx, "s1", 0, 0)
	require.NoError(t, err, "one shot")
	assert.Len(t, hist, 1, "the delivered reply is still the history")
}

// A commit that fails (FailNextCommit) delivers nothing: the binder runs
// inside the commit.
func TestFailedCommitDeliversNothing(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	s := memory.NewCoordinationStore()
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	one := domain.Agent{ID: "one", SessionID: ses.ID, DefinitionURN: "care:one:1", Status: domain.AgentRunning, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	two := domain.Agent{ID: "two", SessionID: ses.ID, DefinitionURN: "care:two:1", Status: domain.AgentRunning, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	b := domain.Binding{ID: "b1", Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID}, Target: domain.BindingTarget{Actor: two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{one, two}, nil, []domain.Binding{b}))
	c, ok, err := s.ClaimAgent(ctx, one.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	commit := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n1", Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: raw(`{}`)}}}}
	s.FailNextCommit(domain.Unavailable("injected", nil))
	require.Error(t, s.CommitStep(ctx, commit, t0))
	due, err := s.PeekDue(ctx, two.ID, t0)
	require.NoError(t, err)
	assert.Empty(t, due)
	require.NoError(t, s.CommitStep(ctx, commit, t0))
	due, err = s.PeekDue(ctx, two.ID, t0)
	require.NoError(t, err)
	assert.Len(t, due, 1)
}

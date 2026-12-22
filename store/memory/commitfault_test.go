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

// The in-memory store models a commit the database refused (a deadlock
// victim, a lost connection): armed on demand, it fails one CommitStep and
// applies nothing of it, so the same step can be committed afterwards.
func TestFailCommitWhenFailsOneMatchingCommitAndAppliesNothing(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	s := memory.NewCoordinationStore()
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	a := domain.Agent{ID: "a1", SessionID: ses.ID, DefinitionURN: "care:front:1", Status: domain.AgentInitializing,
		State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{a},
		[]domain.Message{{ID: "boot", SessionID: ses.ID, ToAgent: a.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	c, ok, err := s.ClaimAgent(ctx, a.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)

	boom := domain.Internal("store: deadlock", nil)
	s.FailCommitWhen(func(c domain.StepCommit) bool { return c.Step == 2 }, boom)
	step := func(n int, final bool) domain.StepCommit {
		return domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: n, Node: "n1", Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"step":` + string(rune('0'+n)) + `}`), Done: final}}
	}
	require.NoError(t, s.CommitStep(ctx, step(1, false), t0), "step 1 does not match")
	require.ErrorIs(t, s.CommitStep(ctx, step(2, true), t0), boom)
	steps, err := s.LoadSteps(ctx, a.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Len(t, steps, 1, "the failed commit wrote no row")
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"step":1}`, string(got.State), "nor the state it carried")
	require.NoError(t, s.CommitStep(ctx, step(2, true), t0), "one shot: the same step commits next time")

	s.FailNextCommit(boom)
	c2, ok, err := s.ClaimAgent(ctx, a.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.ErrorIs(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: "n1", Out: domain.Step{Recorded: raw(`[]`), Done: true}}, t0), boom)
}

// A failed commit leaves the projection the last good commit stored, and
// writes none of the notes it carried.
func TestFailedCommitKeepsTheProjection(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	s := memory.NewCoordinationStore()
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	a := domain.Agent{ID: "a1", SessionID: ses.ID, DefinitionURN: "care:front:1", Status: domain.AgentInitializing,
		State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{a},
		[]domain.Message{{ID: "boot", SessionID: ses.ID, ToAgent: a.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	c, ok, err := s.ClaimAgent(ctx, a.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	step := func(n int, projection string) domain.StepCommit {
		return domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: n, Node: "n1", Out: domain.Step{Recorded: raw(`[]`),
			Projection: raw(projection), Notes: []domain.Note{{Type: "loop.mark"}}}}
	}
	require.NoError(t, s.CommitStep(ctx, step(1, `{"v":"good"}`), t0))

	boom := domain.Internal("store: deadlock", nil)
	s.FailNextCommit(boom)
	require.ErrorIs(t, s.CommitStep(ctx, step(2, `{"v":"lost"}`), t0), boom)
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":"good"}`, string(got.Projection), "the failed commit's projection is not stored")
	steps, err := s.LoadSteps(ctx, a.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1, "nor its step row and notes")

	require.NoError(t, s.CommitStep(ctx, step(2, `{"v":"retried"}`), t0), "the same step commits next time")
	got, err = s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":"retried"}`, string(got.Projection))
}

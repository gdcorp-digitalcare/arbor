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

// FailNext("SetCaps") fails one call and changes nothing; the next call
// succeeds. A failed commit (FailNextCommit) adds nothing to any sum and
// reaches no cap: the meter is in the commit.
func TestMeterFaults(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	s := memory.NewCoordinationStore()
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0"},
		Status:     domain.SessionRunning,
		CreatedAt:  t0,
		Caps:       []domain.Cap{{Counter: "cost_micros", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapStop}}}},
	}
	a := domain.Agent{ID: "a1", SessionID: ses.ID, DefinitionURN: "care:front:1", Status: domain.AgentRunning,
		State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{a}, nil, nil))

	s.FailNext("SetCaps", nil)
	err := s.SetCaps(ctx, "s1", "a1", []domain.Cap{domain.AllowanceCap(5)})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	got, err := s.GetAgent(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, got.Caps, "the failed call changed nothing")
	require.NoError(t, s.SetCaps(ctx, "s1", "a1", []domain.Cap{domain.AllowanceCap(5)}), "one shot")

	c, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	commit := domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n1", Out: domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{"cost_micros": 50}}}
	s.FailNextCommit(domain.Unavailable("injected", nil))
	require.Error(t, s.CommitStep(ctx, commit, t0))
	got, err = s.GetAgent(ctx, "a1")
	require.NoError(t, err)
	assert.Empty(t, got.Meter, "nothing added")
	assert.Equal(t, domain.AgentRunning, got.Status, "no cap reached")
	sr, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	assert.Empty(t, sr.Meter)
	require.NoError(t, s.CommitStep(ctx, commit, t0))
	got, err = s.GetAgent(ctx, "a1")
	require.NoError(t, err)
	assert.EqualValues(t, 50, got.Meter.Get("cost_micros"))
	assert.Equal(t, domain.AgentParked, got.Status, "the commit that lands reaches the stop")
}

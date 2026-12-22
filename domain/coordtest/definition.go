package coordtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testSessionPinsDefinition: a session's pinned definition round-trips
// whole (app, release, revision, partition, the build's digest, the
// manifest, the params), through GetSession and FindSessions; a final
// commit stamps the session's release on the agent as the release
// that last wrote its state; a non-final one does not.
func testSessionPinsDefinition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.Release, f.session.Revision, f.session.Build = "1.3.0", 5, "d1g3st"
	f.session.Manifest = raw(`{"app":"care","roots":["one","two"], "session": {"exposed": ["one", "two"]},"agents":{"one":{"modules":{}},"two":{"modules":{}}}}`)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	got, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", got.Release)
	assert.Equal(t, 5, got.Revision)
	assert.Equal(t, "d1g3st", got.Build)
	assert.JSONEq(t, `{"app":"care","roots":["one","two"], "session": {"exposed": ["one", "two"]},"agents":{"one":{"modules":{}},"two":{"modules":{}}}}`, string(got.Manifest))
	m, err := domain.ManifestOf(got)
	require.NoError(t, err, "the pinned tree parses")
	assert.Equal(t, []string{"one", "two"}, m.Roots)
	found, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	require.NotEmpty(t, found)
	assert.Equal(t, 5, found[0].Revision)
	assert.Equal(t, "d1g3st", found[0].Build)

	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Zero(t, a.StateRelease, "nothing has written the state yet")

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: raw(`{"n":1}`), Status: domain.AgentRunning}}, T0()))
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Zero(t, a.StateRelease, "stamped at the final commit only")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), State: raw(`{"n":2}`), Done: true}}, T0()))
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", a.StateRelease, "the session's release wrote the state")
	agents, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	for _, x := range agents {
		if x.ID == f.one.ID {
			assert.Equal(t, "1.3.0", x.StateRelease)
		}
	}
}

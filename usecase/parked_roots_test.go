package usecase_test

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// ParkedRoots says which of a page of sessions has a parked root (status
// parked; the facts from its park event): the listing's red dot. Children
// do not count (their parent hears of the park), nor do closed sessions.
func TestParkedRootsFindsTheParkedRoot(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	agent := func(id, session, parent string) domain.Agent {
		return domain.Agent{ID: id, SessionID: session, ParentID: parent, DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	}
	session := func(id string, status domain.SessionStatus) domain.Session {
		return domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: status, CreatedAt: at}
	}
	require.NoError(t, coord.CreateSession(ctx, session("healthy", domain.SessionRunning),
		[]domain.Agent{agent("h1", "healthy", "")}, nil, nil))
	require.NoError(t, coord.CreateSession(ctx, session("parked", domain.SessionRunning),
		[]domain.Agent{agent("p0", "parked", ""), agent("p1", "parked", "")}, nil, nil))
	require.NoError(t, coord.CreateSession(ctx, session("child", domain.SessionRunning),
		[]domain.Agent{agent("c1", "child", ""), agent("c2", "child", "c1")}, nil, nil))
	park := domain.Park{Reason: "max_retries", Error: "crashed 3 times; no retries left (lifetime.max_retries = 3)", Step: 1}
	parkAgent(t, coord, "p1", domain.Park{Reason: "crash", Error: "an earlier retry", Step: 1, RetryAttempt: 1, RetryAt: at.Add(time.Minute)}, at)
	parkAgent(t, coord, "p1", park, at)
	parkAgent(t, coord, "c2", park, at)
	parkAgent(t, coord, "h1", domain.Park{Reason: "crash", Error: "503", Step: 1, RetryAttempt: 1, RetryAt: at.Add(time.Minute)}, at)

	sessions, err := coord.FindSessions(ctx, domain.SessionFilter{})
	require.NoError(t, err)
	got, err := usecase.ParkedRoots{Coord: coord}.Do(ctx, domain.AppCaller(service, ""), sessions)
	require.NoError(t, err)
	require.Len(t, got, 1, "only the session whose root is parked (a retry park leaves it running): %v", got)
	p, ok := got["parked"]
	require.True(t, ok)
	assert.Equal(t, "p1", p.AgentID)
	park.At = at
	assert.Equal(t, park, p.Park, "the facts of its last park event")
}

// parkAgent commits a park as the runtime does: a final step with the park
// event, the status parked unless the park staged a retry (then the agent
// stays running).
func parkAgent(t *testing.T, coord domain.CoordinationStore, id string, p domain.Park, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := coord.ClaimAgent(ctx, id, "node-a", time.Minute, at)
	require.NoError(t, err)
	require.True(t, ok)
	cm := domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: []byte(`[]`), Done: true, Send: []domain.Send{domain.EventSend(parkEvent(p))}}}
	if p.Final() {
		cm.Out.Status = domain.AgentParked
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, nil, cm, at))
	require.NoError(t, coord.ReleaseLease(ctx, id, c.Agent.Epoch))
}

func TestParkedRootsSkipsSessionsThatAreNotRunning(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	got, err := usecase.ParkedRoots{Coord: memory.NewCoordinationStore()}.Do(ctx, domain.AppCaller(service, ""), []domain.Session{
		{ID: "gone", Status: domain.SessionClosed, CreatedAt: at},
	})
	require.NoError(t, err, "a closed session is not read at all")
	assert.Empty(t, got)
}

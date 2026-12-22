package memory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// usingSession is a running session whose app uses two modules, with one
// root booted and terminated: its next final commit closes the session.
func usingSession(t *testing.T, s *CoordinationStore, id string) domain.StepCommit {
	t.Helper()
	ctx := context.Background()
	t0 := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"uses":{"memory":{},"artifacts":{}}}`)},
		Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	_, err := s.TerminateSubtree(ctx, root.ID, t0)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, root.ID, "node-a", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	return domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Status: domain.AgentClosed, Done: true}}
}

func owedOf(t *testing.T, s *CoordinationStore, session string) []domain.LifecycleCall {
	t.Helper()
	cs, err := s.OwedLifecycleCalls(context.Background(), session, 0)
	require.NoError(t, err)
	return cs
}

// A lifecycle change the store fails (FailNextCommit, FailNext) owes
// nothing: the change and its owed calls are one write.
func TestAFailedEndOwesNothing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 10, 5, 13, 0, 0, 0, time.UTC)
	s := NewCoordinationStore()
	closing := usingSession(t, s, "s1")
	s.FailNextCommit(domain.Unavailable("injected", nil))
	require.Error(t, s.CommitStep(ctx, closing, now))
	assert.Empty(t, owedOf(t, s, ""), "the failed close owes nothing")
	require.NoError(t, s.CommitStep(ctx, closing, now))
	closed := owedOf(t, s, "s1")
	require.Len(t, closed, 2)

	s.FailNext("ArchiveSession", nil)
	require.Error(t, s.ArchiveSession(ctx, "s1", domain.SessionArchive{Ref: "a", Head: s.head("s1"), At: now}))
	assert.Equal(t, closed, owedOf(t, s, "s1"), "the failed archive owes nothing and supersedes nothing")

	s.FailNext("DeleteSession", nil)
	_, err := s.DeleteSession(ctx, "s1")
	require.Error(t, err)
	assert.Equal(t, closed, owedOf(t, s, "s1"), "the failed purge owes nothing")
	deleted, err := s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.True(t, deleted)
	gone := owedOf(t, s, "s1")
	require.Len(t, gone, 3, "a deleted call per module, and the purge-only call")
	assert.Equal(t, domain.ModuleSessionDeleted, gone[0].Call)
	assert.Equal(t, domain.ModuleSessionPurged, gone[2].Call)
}

// FailNext("OwedLifecycleCalls") and FailNext("AckLifecycleCall") fail one
// list and one acknowledgment, changing nothing; the next call works.
func TestFailNextOwedLifecycleCalls(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	require.NoError(t, s.CommitStep(ctx, usingSession(t, s, "s1"), time.Date(2026, 10, 5, 13, 0, 0, 0, time.UTC)))
	owed := owedOf(t, s, "")
	require.Len(t, owed, 2)

	s.FailNext("OwedLifecycleCalls", nil)
	_, err := s.OwedLifecycleCalls(ctx, "", 0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Equal(t, owed, owedOf(t, s, ""), "one shot")

	s.FailNext("AckLifecycleCall", nil)
	assert.True(t, domain.HasCode(s.AckLifecycleCall(ctx, owed[0].Session, owed[0].ID), domain.CodeUnavailable))
	assert.Equal(t, owed, owedOf(t, s, ""), "the failed acknowledgment acknowledged nothing")
	require.NoError(t, s.AckLifecycleCall(ctx, owed[0].Session, owed[0].ID))
	assert.Equal(t, owed[1:], owedOf(t, s, ""))

	s.FailNext("DeferLifecycleCall", nil)
	assert.True(t, domain.HasCode(s.DeferLifecycleCall(ctx, owed[1].Session, owed[1].ID, time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC)), domain.CodeUnavailable))
	assert.Equal(t, owed[1:], owedOf(t, s, ""), "the failed deferral moved nothing")
}

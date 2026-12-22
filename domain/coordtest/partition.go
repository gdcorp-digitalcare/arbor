package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Partitions (model.md §2 "The hierarchy"): a session carries its
// partition for life; FindSessions filters by it; ListPartitions lists an
// app's partitions with their session counts and last activity; a fork
// stays in its origin's partition.
func testSessionPartitions(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	mk := func(id, app, partition string, at time.Time) forest {
		f := newForest(id)
		f.session.App = app
		f.session.Partition = partition
		f.session.CreatedAt = at
		f = replaced(f)
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
		return f
	}
	// each placed by its app, as the default placer places them
	p1, p2, p3, p4, p5 := sid("rpg", "p1"), sid("rpg", "p2"), sid("rpg", "p3"), sid("rpg", "p4"), sid("care", "p5")
	ash1 := mk(p1, "rpg", "ashfall", T0())
	mk(p2, "rpg", "ashfall", T0().Add(time.Minute))
	mk(p3, "rpg", "redmoor", T0().Add(2*time.Minute))
	mk(p4, "rpg", "", T0().Add(3*time.Minute))
	mk(p5, "care", "ashfall", T0().Add(4*time.Minute))
	_, err := s.TerminateSession(ctx, p2, T0().Add(5*time.Minute))
	require.NoError(t, err)

	ses, err := s.GetSession(ctx, p1)
	require.NoError(t, err)
	assert.Equal(t, "ashfall", ses.Partition)
	ses, err = s.GetSession(ctx, p4)
	require.NoError(t, err)
	assert.Equal(t, "", ses.Partition)

	ids := func(ss []domain.Session) []string {
		out := make([]string, 0, len(ss))
		for _, x := range ss {
			out = append(out, x.ID)
		}
		return out
	}
	got, err := s.FindSessions(ctx, domain.SessionFilter{App: "rpg", Partition: "ashfall"})
	require.NoError(t, err)
	assert.Equal(t, []string{p2, p1}, ids(got))
	assert.Equal(t, "ashfall", got[0].Partition)
	got, err = s.FindSessions(ctx, domain.SessionFilter{Partition: "ashfall"})
	require.NoError(t, err)
	assert.Equal(t, []string{p5, p2, p1}, ids(got), "across apps without one")
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "rpg", Partition: "ashfall", Status: domain.SessionRunning})
	require.NoError(t, err)
	assert.Equal(t, []string{p1}, ids(got))
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "rpg"})
	require.NoError(t, err)
	assert.Len(t, got, 4, "no partition filter: every session")

	// a turn is activity: p1's agent turns at T0()+10m
	one := bootAgent(t, s, ash1.one, T0().Add(10*time.Minute))
	_ = one

	parts, err := s.ListPartitions(ctx, "rpg")
	require.NoError(t, err)
	require.Len(t, parts, 2, "only named partitions: %v", parts)
	assert.Equal(t, "ashfall", parts[0].Partition)
	assert.Equal(t, 2, parts[0].Sessions)
	assert.Equal(t, 1, parts[0].Running)
	assert.Equal(t, p1, parts[0].RunningSession, "the newest running session")
	assert.True(t, parts[0].LastActivity.Equal(T0().Add(10*time.Minute)), "the latest turn: %v", parts[0].LastActivity)
	assert.Equal(t, "redmoor", parts[1].Partition)
	assert.Equal(t, 1, parts[1].Sessions)
	assert.Equal(t, p3, parts[1].RunningSession)
	assert.True(t, parts[1].LastActivity.Equal(T0().Add(2*time.Minute)), "no turn yet: its creation: %v", parts[1].LastActivity)
	none, err := s.ListPartitions(ctx, "nothing")
	require.NoError(t, err)
	assert.Empty(t, none)

	// a fork stays in its origin's partition
	all, err := s.LedgerSince(ctx, p1, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, all)
	var created int64 // the end of the session's creation, its first write
	for _, e := range all {
		if e.ForkPoint && created == 0 {
			created = e.Pos
		}
	}
	require.NotZero(t, created)
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: p1, At: created, NewID: beside(p1, id("pfork")),
		AgentIDs: map[string]string{ash1.one.ID: beside(p1, rawID("pf1")), ash1.two.ID: beside(p1, rawID("pf2"))}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "ashfall", fork.Partition)
	ses, err = s.GetSession(ctx, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, "ashfall", ses.Partition)
	parts, err = s.ListPartitions(ctx, "rpg")
	require.NoError(t, err)
	assert.Equal(t, p1, parts[0].RunningSession, "a fork is never the partition's running session")
}

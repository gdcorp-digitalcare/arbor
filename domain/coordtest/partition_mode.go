package coordtest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Partition modes (model.md §2.1): the store applies the session's pinned
// mode (domain.PartitionRefusal) in the transaction that creates it, so two
// opens of a one partition yield one session in every store.

// partitionForest is a forest in app care's partition p under mode.
func partitionForest(sessionID, partition string, mode domain.PartitionMode, at time.Time) forest {
	f := newForest(sid("care", sessionID))
	f.session.Partition, f.session.PartitionMode, f.session.CreatedAt = partition, mode, at
	return f
}

func createIn(ctx context.Context, s domain.Sessions, f forest) error {
	return s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil)
}

// refusedFor asserts err is the partition refusal code naming sessionID.
func refusedFor(t *testing.T, err error, code, sessionID string) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, code), "want %s, got %v", code, err)
	assert.Equal(t, sessionID, domain.PartitionSessionOf(err), "the refusal names the conflicting session: %v", domain.As(err).Details)
}

func testPartitionModeOne(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	a := partitionForest(id("pm"), "acme", domain.PartitionOne, T0())
	require.NoError(t, createIn(ctx, s, a))
	got, err := s.GetSession(ctx, a.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOne, got.PartitionMode, "the mode is pinned on the row")

	b := partitionForest(id("pm"), "acme", domain.PartitionOne, T0().Add(time.Minute))
	refusedFor(t, createIn(ctx, s, b), domain.CodePartitionRunning, a.session.ID)
	_, err = s.GetSession(ctx, b.session.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "a refused open writes nothing: %v", err)
	_, err = s.GetAgent(ctx, b.one.ID)
	assert.True(t, domain.HasCode(err, "not_found"), "nor its roots: %v", err)

	// another partition, another app, or a many open beside it: not refused
	require.NoError(t, createIn(ctx, s, partitionForest(id("pm"), "globex", domain.PartitionOne, T0())))
	other := inApp(partitionForest(id("pm"), "acme", domain.PartitionOne, T0()), "rpg")
	require.NoError(t, createIn(ctx, s, other))
	many := partitionForest(id("pm"), "acme", domain.PartitionMany, T0().Add(2*time.Minute))
	require.NoError(t, createIn(ctx, s, many))

	// the running many session counts for the next one open (the newest running is named)
	refusedFor(t, createIn(ctx, s, partitionForest(id("pm"), "acme", domain.PartitionOne, T0().Add(3*time.Minute))), domain.CodePartitionRunning, many.session.ID)

	// a fork of the running session is an operator's copy: never refused
	all, err := s.LedgerSince(ctx, a.session.ID, 0, 0)
	require.NoError(t, err)
	var created int64
	for _, e := range all {
		if e.ForkPoint && created == 0 {
			created = e.Pos
		}
	}
	require.NotZero(t, created)
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: a.session.ID, At: created, NewID: beside(a.session.ID, id("pmfork")),
		AgentIDs: map[string]string{a.one.ID: id("pmf1"), a.two.ID: id("pmf2")}, By: "op-1"}, T0().Add(4*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOne, fork.PartitionMode, "a fork keeps the mode with the partition")

	// closing does not count: once both running ones are terminated, the next opens
	found, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "acme", Status: domain.SessionRunning})
	require.NoError(t, err)
	for _, x := range found {
		if x.ForkedFrom == nil {
			_, err := s.TerminateSession(ctx, x.ID, T0().Add(5*time.Minute))
			require.NoError(t, err)
		}
	}
	got, err = s.GetSession(ctx, a.session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosing, got.Status)
	next := partitionForest(id("pm"), "acme", domain.PartitionOne, T0().Add(6*time.Minute))
	require.NoError(t, createIn(ctx, s, next), "a closing session takes nothing: the next opens")
	refusedFor(t, createIn(ctx, s, partitionForest(id("pm"), "acme", domain.PartitionOne, T0().Add(7*time.Minute))),
		domain.CodePartitionRunning, next.session.ID)
}

func testPartitionModeOnce(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	a := partitionForest(id("po"), "order-7", domain.PartitionOnce, T0())
	require.NoError(t, createIn(ctx, s, a))
	got, err := s.GetSession(ctx, a.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.PartitionOnce, got.PartitionMode)

	refusedFor(t, createIn(ctx, s, partitionForest(id("po"), "order-7", domain.PartitionOnce, T0().Add(time.Minute))),
		domain.CodePartitionRunning, a.session.ID)

	_, err = s.TerminateSession(ctx, a.session.ID, T0().Add(2*time.Minute))
	require.NoError(t, err)
	refusedFor(t, createIn(ctx, s, partitionForest(id("po"), "order-7", domain.PartitionOnce, T0().Add(3*time.Minute))),
		domain.CodePartitionClosed, a.session.ID)

	closeSession(t, s, a.session.ID, T0().Add(4*time.Minute))
	refusedFor(t, createIn(ctx, s, partitionForest(id("po"), "order-7", domain.PartitionOnce, T0().Add(5*time.Minute))),
		domain.CodePartitionClosed, a.session.ID)
	require.NoError(t, createIn(ctx, s, partitionForest(id("po"), "order-7", domain.PartitionOne, T0().Add(5*time.Minute))),
		"the opening session's mode decides: under one, a closed session does not count")
}

func testPartitionModeConcurrentOpens(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	const n = 8
	forests := make([]forest, n)
	for i := range forests {
		forests[i] = partitionForest(id("pc"), "acme", domain.PartitionOne, T0())
	}
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range forests {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for attempt := 0; attempt < 5; attempt++ {
				errs[i] = createIn(ctx, s, forests[i])
				if errs[i] == nil || !domain.HasCode(errs[i], domain.CodeStoreRetry) {
					return
				}
			}
		}(i)
	}
	wg.Wait()
	winner := ""
	for i := range forests {
		if errs[i] == nil {
			require.Empty(t, winner, "two opens of a one partition both created a session")
			winner = forests[i].session.ID
		}
	}
	require.NotEmpty(t, winner, "one open wins: %v", errs)
	for i := range forests {
		if errs[i] != nil {
			refusedFor(t, errs[i], domain.CodePartitionRunning, winner)
		}
	}
	running, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "acme", Status: domain.SessionRunning})
	require.NoError(t, err)
	require.Len(t, running, 1)
	assert.Equal(t, winner, running[0].ID)
}

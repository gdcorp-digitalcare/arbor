//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// An entry written beside a commit that makes a binding is delivered by
// one of the two (found by the stress test's concurrent mode): a commit
// holds its session row from its start to its end, so a write that adds
// entries to the session (AppendEvents here; a kill's close events too)
// waits for it, and then its binder sees the new binding. Without the
// wait, the appended event's binder ran before the binding existed and the
// commit's before the event did: nobody delivered it.
func TestEntriesBesideACommitThatBindsAreDelivered(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	parent := domain.Agent{ID: "parent", SessionID: "s1", DefinitionURN: "care:p:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{parent}, nil, nil))
	child := domain.Agent{ID: "child", DefinitionURN: "care:c:1", State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	c, ok, err := s.ClaimAgent(ctx, "parent", "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "parent", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot", Kind: domain.KindBoot, Payload: raw(`{}`)})}}}, t0))

	// the parent subscribes to its child's notes, from now on, in a
	// commit held open
	sub := domain.Binding{ID: "sub", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "child"}, Types: []string{"note"},
		Target: domain.BindingTarget{Actor: "parent"}, Made: domain.MadeByBehavior, StartNow: true}
	query, args, err := postgres.CommitCall(domain.StepCommit{AgentID: "parent", Epoch: c.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[]`), Subscribe: []domain.Binding{sub}}}, t0)
	require.NoError(t, err)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, query, args...)
	require.NoError(t, err)

	// beside it, a note in the child's name
	appended := make(chan error, 1)
	go func() {
		appended <- s.AppendEvents(ctx, "s1", []domain.LedgerEvent{{AgentID: "child", Kind: "note", Payload: raw(`{"n":1}`)}}, t0)
	}()
	// Either it waits for the commit's session row (a lock it is not
	// granted shows in pg_locks) or it returns without waiting, its binder
	// blind to the binding (the delivery below catches that): a fact
	// either way, never a pause.
	done := false
	guard := time.After(10 * time.Second)
	for waiting := false; !waiting && !done; {
		select {
		case err := <-appended:
			require.NoError(t, err)
			done = true
			continue
		case <-guard:
			t.Fatal("AppendEvents neither waited on a lock nor returned")
		default:
		}
		var blocked int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE NOT granted`).Scan(&blocked))
		waiting = blocked > 0
	}
	require.NoError(t, tx.Commit(ctx))
	if !done {
		select {
		case err := <-appended:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("AppendEvents did not finish once the commit did")
		}
	}

	due, err := s.PeekDue(ctx, "parent", t0)
	require.NoError(t, err)
	var got int
	for _, m := range due {
		if m.Via != nil && m.Via.Binding == "sub" {
			got++
		}
	}
	assert.Equal(t, 1, got, "the note is delivered, once")
}

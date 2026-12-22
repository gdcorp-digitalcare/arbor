//go:build integration

package postgres_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A binding's Created (F-11, binding.created_pos) is a position of its own
// write, never one another session drew: the ledger_pos sequence is shared by
// every session, so a created_pos read from the sequence's last value, taken
// after another session drew from it between this write's draw and its
// binding insert, would sit above the write's own end, and a fork at that end
// would drop a binding the write made.
//
// The interleave, with no wall clock: a trigger (test only) on the step row
// takes an advisory lock the test holds, so commit_step stops after it drew
// its positions and before it inserts the binding a step subscribes. Another session draws
// from the sequence meanwhile; the instance then goes on.

func TestBindingCreatedPos_IsTheWritesOwnNotTheSequences(t *testing.T) {
	k := newBlobKit(t, 12)
	ctx := k.ctx
	const sid, root = "ses-created", "c-root"
	k.createSession(sid, root)
	k.createSession("ses-other", "o-root")
	c := k.claim(root)
	child := k.agent("c-child", sid, root)
	require.NoError(t, k.s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: blobSeqs(c), Status: domain.AgentRunning,
			Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot-c-child", SessionID: sid, ToAgent: "c-child", FromAgent: root,
				Kind: domain.KindBoot, Payload: blobRaw(`{}`), DeliverAt: k.t0, CreatedAt: k.t0})}}}, k.t0))

	_, err := k.pool.Exec(ctx, `
		CREATE FUNCTION test_gate_step() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
		    PERFORM pg_advisory_xact_lock(770177, 1);
		    RETURN NULL;
		END $$;
		CREATE TRIGGER test_gate_step AFTER INSERT ON turn_step
		    FOR EACH ROW WHEN (NEW.agent_id = 'c-root') EXECUTE FUNCTION test_gate_step()`)
	require.NoError(t, err)

	hold, err := k.pool.Begin(ctx)
	require.NoError(t, err)
	held := true
	release := func() {
		if held {
			held = false
			_ = hold.Rollback(ctx)
		}
	}
	defer release()
	_, err = hold.Exec(ctx, `SELECT pg_advisory_xact_lock(770177, 1)`)
	require.NoError(t, err)

	sub := domain.Binding{ID: "b-sub", Session: sid, Source: domain.BindingSource{Kind: domain.BindActor, Actor: "c-child"}, Types: []string{"note"},
		Target: domain.BindingTarget{Actor: root}, Made: domain.MadeByBehavior, StartNow: true}
	var wg sync.WaitGroup
	var commitErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if commitErr != nil {
				t.Logf("commit: %v", commitErr)
			}
		}()
		commitErr = k.s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 2, Node: blobNode,
			Out: domain.Step{Recorded: blobRaw(`[]`), Done: true, Subscribe: []domain.Binding{sub}}}, k.t0)
	}()
	k.waitBlockedOn("commit_step stopped after its step row, before its binding", 0, "SELECT commit_step(")

	// another session draws from the shared sequence, past this write's own
	var drawn int64
	for range 5 {
		require.NoError(t, k.pool.QueryRow(ctx, `SELECT nextval('ledger_pos')`).Scan(&drawn))
	}
	release()
	wg.Wait()
	require.NoError(t, commitErr)

	var created, end int64
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT created_pos FROM binding WHERE id = 'b-sub'`).Scan(&created))
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT max(pos) FROM write_end WHERE session_id = $1`, sid).Scan(&end))
	require.Less(t, end, drawn, "the end of the write is below what the other session drew")
	assert.LessOrEqual(t, created, end, "the binding was made in the write: at or before its end, whatever others drew")
	assert.Positive(t, created)
}

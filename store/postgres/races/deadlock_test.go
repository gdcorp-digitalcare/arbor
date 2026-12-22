//go:build integration

package races_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// Found by the e2e (06-team on Postgres, about one run in three): a
// parent's and a child's commit_step deadlocked (SQLSTATE 40P01). Each
// locked its own agent row, then needed the other's: the child's commit
// re-checks agent.parent_id (an FK) with FOR KEY SHARE on the parent's row
// once its own row was updated twice in the transaction, and its report
// inserts a message whose to_agent FK does the same; the parent's message
// to the child takes FOR KEY SHARE on the child's row. FOR UPDATE conflicts
// with FOR KEY SHARE; FOR NO KEY UPDATE does not, and the procs never change
// an agent's id. The store's retry is off here (one attempt), so this
// checks the locking itself, not the retry that would hide a deadlock.
func TestCommitStep_ParentAndChildNeverDeadlock(t *testing.T) {
	ctx := context.Background()
	s, err := postgres.NewCoordinationStore(ctx, newPool(t), postgres.WithAttempts(1))
	require.NoError(t, err)

	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "ses-deadlock", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	parent := domain.Agent{ID: "parent", SessionID: ses.ID, DefinitionURN: "care:front:1", Status: domain.AgentInitializing,
		State: raw(`{}`), MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
	child := domain.Agent{ID: "child", SessionID: ses.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{parent},
		[]domain.Message{{ID: "boot-parent", SessionID: ses.ID, ToAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))

	const node, ttl = "node-a", time.Minute
	claim := func(id string, now time.Time) domain.Claim {
		c, ok, err := s.ClaimAgent(ctx, id, node, ttl, now)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", id)
		return c
	}
	seqsOf := func(ms []domain.Message) []int64 {
		out := make([]int64, 0, len(ms))
		for _, m := range ms {
			out = append(out, m.Seq)
		}
		return out
	}
	// The parent boots and spawns the child; the child boots.
	c := claim(parent.ID, t0)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot-child", SessionID: ses.ID, ToAgent: child.ID, FromAgent: parent.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: t0, CreatedAt: t0})}}}, t0))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	c = claim(child.ID, t0)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentRunning, Done: true}}, t0))
	require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))

	// Round after round, both commit at once: the parent writes its state
	// and a message to the child; the child writes its state, its task
	// status, and a report to the parent (the shape of a researcher's
	// report step meeting its parent's join step).
	const rounds = 300
	for i := 1; i <= rounds; i++ {
		now := t0.Add(time.Duration(i) * time.Second)
		pc, cc := claim(parent.ID, now), claim(child.ID, now)
		state := raw(fmt.Sprintf(`{"round":%d}`, i))
		commits := []domain.StepCommit{
			{AgentID: parent.ID, Epoch: pc.Agent.Epoch, Step: 1, Node: node, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(pc.Due), State: state, Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: fmt.Sprintf("to-child-%d", i), SessionID: ses.ID, ToAgent: child.ID, FromAgent: parent.ID,
				Kind: domain.KindUserMsg, Payload: raw(`{"text":"more"}`), DeliverAt: now, CreatedAt: now})}}},
			{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: node, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(cc.Due), State: state, Done: true, Send: []domain.Send{domain.StatusSend(child.ID, domain.TaskStatus{Text: fmt.Sprintf("round %d", i), At: now, By: domain.TaskStatusByAgent}), domain.MessageSend(domain.Message{ID: fmt.Sprintf("report-%d", i), SessionID: ses.ID, ToAgent: parent.ID, FromAgent: child.ID,
				Kind: domain.KindChildReport, Payload: raw(`{"text":"done"}`), DeliverAt: now, CreatedAt: now})}}},
		}
		errs := make([]error, len(commits))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for k, sc := range commits {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[k] = s.CommitStep(ctx, sc, now)
			}()
		}
		close(start)
		wg.Wait()
		for k, err := range errs {
			require.NoError(t, err, "round %d: %s's commit", i, commits[k].AgentID)
		}
		require.NoError(t, s.ReleaseLease(ctx, parent.ID, pc.Agent.Epoch))
		require.NoError(t, s.ReleaseLease(ctx, child.ID, cc.Agent.Epoch))
	}
}

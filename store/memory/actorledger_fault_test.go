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

// FailNext("ActorLedger") fails one read of an agent's own ledger (a
// dropped connection mid-page) and nothing else: the reader surfaces it
// from the iterator, retries the same page on its next call, and the
// ledger is as it was.
func TestFailNextActorLedgerFailsOneRead(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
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
	for n := 1; n <= 3; n++ {
		step := domain.Step{Recorded: raw(`[]`), Done: n == 3}
		if n == 1 {
			step.Consumed = []int64{c.Due[0].Seq}
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: n, Node: "n1", Out: step}, t0))
	}

	r := domain.NewLedgerReaderPaged(s, "s1", a.ID, 2)
	it := r.Back(ctx, 0)
	first, ok, err := it.Next(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, int64(4), first.Index)
	_, _, err = it.Next(ctx) // the rest of the first page is buffered
	require.NoError(t, err)

	s.FailNext("ActorLedger", nil)
	_, _, err = it.Next(ctx)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	rest, err := domain.ReadAll(ctx, it)
	require.NoError(t, err, "one shot: the iterator reads the same page again")
	var idx []int64
	for _, e := range rest {
		idx = append(idx, e.Index)
	}
	assert.Equal(t, []int64{2, 1}, idx, "nothing skipped, nothing repeated")

	s.FailNext("ActorLedger", nil)
	_, err = r.Head(ctx)
	require.Error(t, err)
	h, err := r.Head(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), h, "a failed read changes nothing")
}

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

// A ledger read is one snapshot (a CI flake on e2e scenario 08-guarded,
// three times): LedgerSince read the messages, outbox entries and facts
// with one statement and the steps with a second, so a commit landing
// between the two returned its step without the rows it wrote, and a
// reader following by position could pass a row the commit wrote below its
// step and never see it. A commit is in a read whole or not at all.
func TestLedgerSinceIsOneSnapshot(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:r:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	boot := domain.Message{ID: "boot", SessionID: "s1", ToAgent: "root", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	c, ok, err := s.ClaimAgent(ctx, "root", "n1", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, c.Due, "the boot is the claim's")

	// between the read's statements, a commit that consumes the boot (a row
	// below its step) and says something outside (a row above it)
	var fired bool
	s.BetweenLedgerReads(func() {
		if fired {
			return
		}
		fired = true
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1, Node: "n1", Out: domain.Step{
			Consumed: []int64{c.Due[0].Seq}, Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: "note", Body: raw(`{"n":1}`)}}}}, t0))
	})
	first, err := s.LedgerSince(ctx, "s1", 0, 1000)
	require.NoError(t, err)
	require.True(t, fired, "the commit must land inside the read for this test to say anything")

	count := func(es []domain.LedgerEntry) (steps, notes, processed int) {
		for _, e := range es {
			switch {
			case e.Entry == domain.EntryStep:
				steps++
			case e.Entry == "outbox" && e.Kind == "note":
				notes++
			case e.Entry == "processed":
				processed++
			}
		}
		return
	}
	steps, notes, processed := count(first)
	assert.Equal(t, steps, notes, "a step is read with the outbox entry its commit wrote, or not at all")
	assert.Equal(t, steps, processed, "and with the consumption its commit wrote")

	// a reader following by position misses nothing
	var last int64
	for _, e := range first {
		last = e.Pos
	}
	next, err := s.LedgerSince(ctx, "s1", last, 1000)
	require.NoError(t, err)
	s2, n2, p2 := count(next)
	assert.Equal(t, 1, steps+s2, "the step, once")
	assert.Equal(t, 1, notes+n2, "its outbox entry, once")
	assert.Equal(t, 1, processed+p2, "its consumption, once")
}

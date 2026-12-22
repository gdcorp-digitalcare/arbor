package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A turn whose first step is its model call commits that step only after the
// call returns, so the activity and the turn start when the work began (the
// message that woke it), not at the commit.
func TestAFirstStepsModelCallIsInTheTurnsAndActivitysDuration(t *testing.T) {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	done := t0.Add(10 * time.Second)
	resp := domain.AssistantText("hello")
	resp.Arbor = &domain.ItemMeta{Served: &domain.Served{Provider: "ollama", Model: "gemma"}, Usage: &domain.Usage{Input: 10, Output: 5}}
	entries, _ := json.Marshal([]domain.Item{resp})
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"hi"}`), At: t0, ForkPoint: true},
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"hi"}`), At: done},
		{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: done, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true, Entries: entries}, ForkPoint: true},
	}
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	b := ops.assemble(rows, nil)
	var got *Activity
	for _, ab := range b.activities().Slice() {
		if p := ab.public(); p.Actor == "front-1" {
			got = &p
		}
	}
	require.NotNil(t, got)
	assert.True(t, got.StartedAt.Equal(t0), "the activity starts when the message arrived, not at the commit: %v", got.StartedAt)
	require.NotNil(t, got.DurationMS)
	assert.Equal(t, int64(10000), *got.DurationMS)
	require.Len(t, got.Turns, 1)
	assert.True(t, got.Turns[0].StartedAt.Equal(t0), "the turn starts with its work: %v", got.Turns[0].StartedAt)
}

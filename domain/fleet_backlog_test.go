package domain_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A backlog read becomes the reflection's account of it: the rows, the
// oldest, and per session its rows and oldest, oldest first.
func TestBacklogOfCountsTheRowsAndTheOldestPerSession(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	swept, older := t0.Add(time.Hour), t0.Add(59*time.Minute)
	entries := []domain.StreamEntry{
		{SessionID: "s2", Pos: 4, CreatedAt: t0.Add(3 * time.Minute)},
		{SessionID: "s1", Pos: 7, CreatedAt: t0.Add(5 * time.Minute)},
		{SessionID: "s2", Pos: 9, CreatedAt: t0.Add(time.Minute)}, // not in age order: positions are not
		{SessionID: "s1", Pos: 11, CreatedAt: t0.Add(6 * time.Minute)},
	}
	b := domain.BacklogOf(entries, swept, older, 500)
	require.NotNil(t, b)
	assert.Equal(t, &domain.NodeBacklog{
		SweptAt: swept, OlderThan: older, Rows: 4, OldestAt: t0.Add(time.Minute),
		Sessions: []domain.NodeBacklogSession{
			{SessionID: "s2", Rows: 2, OldestAt: t0.Add(time.Minute)},
			{SessionID: "s1", Rows: 2, OldestAt: t0.Add(5 * time.Minute)},
		},
	}, b)
	assert.Nil(t, domain.BacklogOf(nil, swept, older, 500), "no rows: no backlog")
}

// A read that reached its limit says so, and the sessions are capped with
// the oldest kept and the rest counted.
func TestBacklogOfCapsTheSessionsAndSaysTheReadWasFull(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	var entries []domain.StreamEntry
	for i := 0; i < domain.MaxBacklogSessions+3; i++ {
		entries = append(entries, domain.StreamEntry{SessionID: fmt.Sprintf("s%02d", i), Pos: int64(i + 1), CreatedAt: t0.Add(-time.Duration(i) * time.Minute)})
	}
	b := domain.BacklogOf(entries, t0, time.Time{}, len(entries))
	require.NotNil(t, b)
	assert.True(t, b.Capped)
	assert.Equal(t, len(entries), b.Rows)
	require.Len(t, b.Sessions, domain.MaxBacklogSessions)
	assert.Equal(t, 3, b.SessionsLeftOut)
	assert.Equal(t, fmt.Sprintf("s%02d", len(entries)-1), b.Sessions[0].SessionID, "the oldest first")
	assert.False(t, domain.BacklogOf(entries, t0, time.Time{}, 0).Capped, "no limit: never capped")
}

// The reflection's backlog carries session ids and counts only: no
// payload, no audience, nothing of who an entry was for.
func TestTheBacklogOnTheReflectionCarriesNoPayloadOrAudience(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	b := domain.BacklogOf([]domain.StreamEntry{{SessionID: "s1", Pos: 3, Kind: "reply", Payload: json.RawMessage(`{"text":"secret words"}`),
		For: domain.ForParticipant("p-secret"), CreatedAt: t0}}, t0, time.Time{}, 0)
	raw, err := json.Marshal(domain.NodeReflection{ID: "n1", Backlog: b})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "secret")
	assert.Contains(t, string(raw), `"backlog":{"swept_at":"2026-11-12T09:00:00Z","rows":1,"oldest_at":"2026-11-12T09:00:00Z","sessions":[{"session_id":"s1","rows":1,"oldest_at":"2026-11-12T09:00:00Z"}],"sessions_left_out":0}`)
}

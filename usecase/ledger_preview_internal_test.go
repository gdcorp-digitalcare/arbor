package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A row the caller's read filter does not reach whole gets no preview of
// it: the rows are built for whoever holds the read, and a caller who
// reads the forest less than whole (domain.ReadFilter.Whole false) is
// shown the row's shape, never its content. The journal refuses such a
// caller before it reads (view/ledger is a ledger reader's), so this is
// the rows' own rule, not the route's.
func TestARowTheReadFilterDoesNotReachHasNoPreview(t *testing.T) {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	s := domain.Session{ID: "eu.s1", App: "desk", Status: domain.SessionRunning, CreatedAt: t0}
	agents := []domain.Agent{{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Status: domain.AgentRunning, CreatedAt: t0}}
	items, _ := json.Marshal([]domain.Item{
		{Type: domain.ItemFunctionCall, CallID: "k1", Name: "lookup", Arguments: `{"order":42}`},
		{Type: domain.ItemFunctionCallResult, CallID: "k1", Name: "lookup", Output: json.RawMessage(`"shipped"`)},
	})
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"my card is 4111"}`), At: t0},
		{Pos: 2, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Entries: items, Notes: []domain.Note{domain.SummaryNote("looked up 4111")}}},
		{Pos: 3, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"done"}`), At: t0, ForkPoint: true},
	}
	read := func(c domain.Caller) LedgerRow {
		r := sessionRead{c: c, get: GetSessionResult{Session: s, Agents: agents}, byID: map[string]domain.Agent{"front-1": agents[0]}}
		out := r.ledgerRows(rows, map[int64]int64{2: 1})
		require.Len(t, out, 1)
		return out[0]
	}

	whole := read(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s))
	assert.Equal(t, "my card is 4111", whole.Consumed[0].Preview)
	assert.Equal(t, "shipped", whole.Calls[0].ResultPreview)
	assert.Equal(t, "looked up 4111", whole.Summary)

	ana := read(domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s))
	require.Len(t, ana.Consumed, 1)
	assert.Empty(t, ana.Consumed[0].Preview)
	assert.Empty(t, ana.Calls[0].ArgsPreview)
	assert.Empty(t, ana.Calls[0].ResultPreview)
	assert.Empty(t, ana.Sent[0].Preview)
	assert.Nil(t, ana.Model)
	assert.Empty(t, ana.Summary)
}

// S9's results under the same rule: a row the read filter does not reach
// whole names its results' calls and tools, never what they returned.
func TestARowsResultsTheReadFilterDoesNotReachAreNamesOnly(t *testing.T) {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	s := domain.Session{ID: "eu.s1", App: "desk", Status: domain.SessionRunning, CreatedAt: t0}
	agents := []domain.Agent{{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Status: domain.AgentRunning, CreatedAt: t0}}
	items, _ := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCallResult, CallID: "k1", Name: "lookup", Output: json.RawMessage(`"shipped"`), Arbor: &domain.ItemMeta{DurationMS: 4}}})
	rows := []domain.LedgerEntry{{Pos: 2, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, ForkPoint: true, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 2, Entries: items}}}
	r := sessionRead{c: domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s), get: GetSessionResult{Session: s, Agents: agents}, byID: map[string]domain.Agent{"front-1": agents[0]}}
	out := r.ledgerRows(rows, map[int64]int64{2: 1})
	require.Len(t, out, 1)
	assert.Equal(t, []LedgerResult{{CallID: "k1", Tool: "lookup"}}, out[0].Results)
}

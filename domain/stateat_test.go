package domain_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// stepWith is a step row of agent at pos whose state became after, from
// before ("" for none).
func stepWith(agent string, pos int64, after, before json.RawMessage) domain.LedgerEntry {
	b := ""
	if len(before) > 0 {
		b = domain.StateHash(before)
	}
	return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, ForkPoint: true,
		Step: &domain.TurnStep{AgentID: agent, Pos: pos, Notes: []domain.Note{domain.StateNoteAfter(after, b)}}}
}

// An actor's state at a point: its last noted state at or before it, else
// what its first noted step after it changed from, else no answer (its
// state now is its state then).
func TestAnActorsStateAtAPointIsReadFromItsNotes(t *testing.T) {
	one, two, three := json.RawMessage(`{"n":1}`), json.RawMessage(`{"n":2}`), json.RawMessage(`{"n":3}`)
	boot := json.RawMessage(`{"n":0}`)
	rows := []domain.LedgerEntry{
		stepWith("a", 2, one, boot), stepWith("a", 4, two, one), stepWith("a", 6, three, two),
		stepWith("b", 5, one, boot), // b's first step is after the point
		stepWith("c", 7, one, nil),  // c had no state before its first step
		{Pos: 8, Entry: domain.EntryStep, ForkPoint: true, Step: &domain.TurnStep{AgentID: "d", Pos: 8}}, // d never noted a state
	}
	got := domain.StatesAt(rows, 4)
	assert.Equal(t, domain.StateAt{SHA256: domain.StateHash(two), Told: true, Later: true}, got["a"], "its last noted state at or before the point")
	assert.Equal(t, domain.StateAt{SHA256: domain.StateHash(boot), Told: true, Later: true}, got["b"], "the state its first step after the point changed from: its boot state")
	assert.Equal(t, domain.StateAt{SHA256: "", Told: true, Later: true}, got["c"], "no state then")
	_, told := got["d"]
	assert.False(t, told, "no note: its state now is its state then")
}

// A document no home holds refuses with not_found.state naming the actor and
// the hash; an error reading one is the read's own (the blob store down is
// unavailable, never a lost state).
func TestStatesForAForkRefuseALostDocumentAndPassAFailedRead(t *testing.T) {
	ctx := context.Background()
	two := json.RawMessage(`{"n":2}`)
	three := json.RawMessage(`{"n":3}`)
	// the state at the point (4) is two; a later step made it three, which
	// it is now: only a document gives two
	ledger := fixedLedger{"a": {
		{Index: 1, Kind: domain.ActorRecorded, Pos: 4, Recorded: &domain.TurnStep{AgentID: "a", Pos: 4, Notes: []domain.Note{domain.StateNoteAfter(two, "")}}},
		{Index: 2, Kind: domain.ActorRecorded, Pos: 6, Recorded: &domain.TurnStep{AgentID: "a", Pos: 6, Notes: []domain.Note{domain.StateNoteAfter(three, domain.StateHash(two))}}},
	}}
	agents := []domain.Agent{{ID: "a", State: three}}

	_, err := domain.StatesForFork(ctx, ledger, "s", agents, 4, func(string) (json.RawMessage, bool, error) { return nil, false, nil })
	require.Error(t, err)
	assert.Equal(t, "not_found.state", domain.CodeOf(err))
	var values []string
	for _, d := range domain.As(err).Details {
		values = append(values, d.Value)
	}
	assert.ElementsMatch(t, []string{"a", domain.StateHash(two)}, values)

	_, err = domain.StatesForFork(ctx, ledger, "s", agents, 4, func(string) (json.RawMessage, bool, error) {
		return nil, false, domain.Unavailable("the blob store is down", nil)
	})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the read's own error: %v", err)
	assert.True(t, domain.IsRetryable(err))

	states, err := domain.StatesForFork(ctx, ledger, "s", agents, 4, func(h string) (json.RawMessage, bool, error) {
		return two, h == domain.StateHash(two), nil
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":2}`, string(states["a"]))
}

// fixedLedger answers each actor's ledger from a fixed list, newest last.
type fixedLedger map[string][]domain.ActorEntry

func (l fixedLedger) ActorLedger(_ context.Context, _, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	rows := l[agentID]
	var out []domain.ActorEntry
	for i := len(rows) - 1; i >= 0 && backward; i-- {
		if (from <= 0 || rows[i].Index <= from) && (limit <= 0 || len(out) < limit) {
			out = append(out, rows[i])
		}
	}
	return out, nil
}

// With no note after the point an actor's state now is its state at the
// point; a state now whose hash differs was written outside a step, and is
// refused internal, naming the actor and both hashes.
func TestAStateWrittenOutsideAStepIsRefused(t *testing.T) {
	ctx := context.Background()
	two := json.RawMessage(`{"n":2}`)
	ledger := fixedLedger{"a": {{Index: 1, Kind: domain.ActorRecorded, Pos: 4, Recorded: &domain.TurnStep{AgentID: "a", Pos: 4, Notes: []domain.Note{domain.StateNoteAfter(two, "")}}}}}
	read := func(h string) (json.RawMessage, bool, error) { return two, true, nil }

	_, err := domain.StatesForFork(ctx, ledger, "s", []domain.Agent{{ID: "a", State: two}}, 4, read)
	require.NoError(t, err, "its state now is the noted one")
	_, err = domain.StatesForFork(ctx, ledger, "s", []domain.Agent{{ID: "a", State: json.RawMessage(`{"n":9}`)}}, 4, read)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err))
	var values []string
	for _, d := range domain.As(err).Details {
		values = append(values, d.Value)
	}
	assert.ElementsMatch(t, []string{"a", domain.StateHash(two), domain.StateHash(json.RawMessage(`{"n":9}`))}, values)

	arc := domain.Archive{Head: 6, Actors: []domain.Agent{{ID: "a", State: json.RawMessage(`{"n":9}`)}},
		Entries: []domain.LedgerEntry{stepWith("a", 4, two, nil), {Pos: 6, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true}},
		States:  []domain.StateDoc{{SHA256: domain.StateHash(two), Document: two}}}
	_, err = arc.Prefix(4)
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err), "a prefix holds the same rule")
}

// A step that wrote back the state it had notes a hash whose document no put
// carried: the actor's state now, when it has that hash, is the document.
func TestAStateAtThePointIsTheStateNowWhenItHasItsHash(t *testing.T) {
	ctx := context.Background()
	empty := json.RawMessage(`{}`)
	ledger := fixedLedger{"a": {{Index: 1, Kind: domain.ActorRecorded, Pos: 4, Recorded: &domain.TurnStep{AgentID: "a", Pos: 4, Notes: []domain.Note{domain.StateNoteAfter(empty, domain.StateHash(empty))}}}}}
	states, err := domain.StatesForFork(ctx, ledger, "s", []domain.Agent{{ID: "a", State: empty}}, 4, func(string) (json.RawMessage, bool, error) { return nil, false, nil })
	require.NoError(t, err, "no home kept it, and none needs to")
	assert.JSONEq(t, `{}`, string(states["a"]))
}

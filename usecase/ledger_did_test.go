package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// view/ledger's rows say what each step did as its commit recorded it,
// read off the row and its write: whether it changed its actor's state
// (the state note's hashes), the bindings it wrote (the bound note), the
// memory notes it wrote or deleted (the memory.note facts of its write:
// key, op and scope), and whether its write closed its actor.
func TestALedgerRowSaysWhatTheStepDid(t *testing.T) {
	f := newJournalFixture()
	a, b := json.RawMessage(`{"n":1}`), json.RawMessage(`{"n":2}`)
	bound := []domain.Bound{{Binding: "scout-1:spawn", Address: "scout-1", Actor: "front-1", Types: []string{"reply"}, Op: domain.BoundSpawn}}
	f.rows[4].Step.Notes = []domain.Note{domain.StateNoteAfter(b, domain.StateHash(a)), domain.BoundNote(bound)}
	// front's first write remembers a note (a fact of its call, in its write)
	f.rows[5] = domain.LedgerEntry{Pos: 6, Entry: domain.EntryEvent, Kind: "memory.note", FromAgent: "front-1", Payload: json.RawMessage(`{"key":"pet","op":"remember","scope":"session/actor"}`), At: f.rows[5].At}
	// its last step wrote the state it had, and closed it
	f.rows[13].Step.Notes = []domain.Note{domain.StateNoteAfter(b, domain.StateHash(b))}
	f.agents[0].ClosedPos = 14
	v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	require.Len(t, v.Rows, 4)
	first, last := v.Rows[0], v.Rows[3]
	assert.True(t, first.Changed)
	assert.Equal(t, bound, first.Bound)
	assert.Equal(t, []usecase.LedgerRemembered{{Key: "pet", Op: "remember", Scope: "session/actor"}}, first.Remembered)
	assert.False(t, first.Closed)
	assert.False(t, last.Changed, "the same state again")
	assert.Empty(t, last.Bound)
	assert.Empty(t, last.Remembered)
	assert.True(t, last.Closed)
	assert.False(t, v.Rows[1].Changed, "a step with no state note changed nothing")
	assert.NotNil(t, v.Rows[1].Bound, "an empty list, never null")
}

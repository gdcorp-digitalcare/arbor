package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A state document is named by the hash the step records: its content
// address is StateRef(StateHash(state)), whatever the spacing or key order
// it was written with, and a state that is not JSON is kept as written.
func TestAStateDocumentIsAddressedByTheStepsHash(t *testing.T) {
	state := json.RawMessage(`{ "b": [2], "a": 1 }`)
	doc := domain.StateDocument(state)
	assert.JSONEq(t, `{"a":1,"b":[2]}`, string(doc))
	assert.Equal(t, `{"a":1,"b":[2]}`, string(doc), "canonical: keys sorted, no spacing")
	assert.Equal(t, domain.ArtifactRef(doc), domain.StateRef(domain.StateHash(state)))
	raw := json.RawMessage(`not json`)
	assert.Equal(t, "not json", string(domain.StateDocument(raw)))
	assert.Equal(t, domain.ArtifactRef(domain.StateDocument(raw)), domain.StateRef(domain.StateHash(raw)))
}

// The state note says what the state became and what it was, so whether
// a step changed it is read off the step.
func TestTheStateNoteSaysWhatTheStateWas(t *testing.T) {
	a, b := json.RawMessage(`{"n":1}`), json.RawMessage(`{"n":2}`)
	n := domain.StateNoteAfter(b, domain.StateHash(a))
	got, ok := domain.StateChangeOf([]domain.Note{{Type: "loop.x"}, n})
	require.True(t, ok)
	assert.Equal(t, domain.StateChange{SHA256: domain.StateHash(b), Before: domain.StateHash(a), Changed: true}, got)
	assert.Equal(t, domain.StateHash(b), domain.StateHashOf([]domain.Note{n}))

	same, ok := domain.StateChangeOf([]domain.Note{domain.StateNoteAfter(b, domain.StateHash(b))})
	require.True(t, ok)
	assert.False(t, same.Changed, "a step that wrote the state it had changed nothing")

	first, ok := domain.StateChangeOf([]domain.Note{domain.StateNoteAfter(a, "")})
	require.True(t, ok)
	assert.True(t, first.Changed)
	assert.Empty(t, first.Before)
	var body map[string]any
	require.NoError(t, json.Unmarshal(domain.StateNoteAfter(a, "").Body, &body))
	assert.NotContains(t, body, "before", "an actor with no state before says none")

	_, ok = domain.StateChangeOf(nil)
	assert.False(t, ok)
}

// An archive's state documents are the ones its steps name; a prefix keeps
// those its kept steps name.
func TestAnArchivePrefixKeepsTheStateDocumentsItsStepsName(t *testing.T) {
	a, b, c := json.RawMessage(`{"n":1}`), json.RawMessage(`{"n":2}`), json.RawMessage(`{"n":3}`)
	step := func(pos int64, state json.RawMessage, before string) domain.LedgerEntry {
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, ForkPoint: true,
			Step: &domain.TurnStep{AgentID: "r", Pos: pos, Notes: []domain.Note{domain.StateNoteAfter(state, before)}}}
	}
	entries := []domain.LedgerEntry{step(1, b, domain.StateHash(a)), step(2, c, domain.StateHash(b)), {Pos: 3, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true}}
	assert.Equal(t, []string{domain.StateHash(a), domain.StateHash(b), domain.StateHash(c)}, domain.StateHashesOf(entries))
	doc := func(s json.RawMessage) domain.StateDoc {
		return domain.StateDoc{SHA256: domain.StateHash(s), Document: domain.StateDocument(s)}
	}
	arc := domain.Archive{Head: 3, Entries: entries, States: []domain.StateDoc{doc(a), doc(b), doc(c)}}
	cut, err := arc.Prefix(1)
	require.NoError(t, err)
	assert.Equal(t, []domain.StateDoc{doc(a), doc(b)}, cut.States, "the step past the head takes its document with it")
}

// What a step bound is computed from the step itself: each spawn's binding
// to the parent and the child's declared bindings, then its
// subscriptions.
func TestBoundByIsTheBindingsAStepWrites(t *testing.T) {
	parent := domain.Agent{ID: "p", SessionID: "s"}
	spawn := domain.Send{To: "c1", Type: "boot", Spawn: &domain.ChildSpec{Report: []string{"reply"},
		Bindings: []domain.Binding{{ID: "c1:w", Source: domain.BindingSource{Kind: domain.BindDefinition, Definition: "desk", Descendants: true}, Types: []string{"note"}}}}}
	sub := domain.Binding{ID: "b1", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "q"}, Target: domain.BindingTarget{Actor: "p"}}
	got := domain.BoundBy(parent, domain.Step{Send: []domain.Send{{To: "x", Type: "msg"}, spawn}, Subscribe: []domain.Binding{sub}})
	assert.Equal(t, []domain.Bound{
		{Binding: domain.SpawnBindingID("c1"), Address: "c1", Actor: "p", Types: []string{"reply"}, Op: domain.BoundSpawn},
		{Binding: "c1:w", Address: "@root:desk/*", Actor: "c1", Types: []string{"note"}, Op: domain.BoundDeclared},
		{Binding: "b1", Address: "q", Actor: "p", Op: domain.BoundSubscribe},
	}, got)
	assert.Equal(t, got, domain.BoundOf([]domain.Note{{Type: "loop.x"}, domain.BoundNote(got)}))
	assert.Nil(t, domain.BoundBy(parent, domain.Step{Send: []domain.Send{{To: "x"}}}))
	assert.Nil(t, domain.BoundOf(nil))
}

// A prefix's bindings carry their cursor no later than its head: a binding
// delivered past the head reads as delivered to it (a fork at the head reads
// it so, PlanFork's mapCursor), so two prefixes of one point are the same
// whatever the delivery did after it; a cursor short of the head stays.
func TestAnArchivePrefixCutsItsBindingsCursorsAtItsHead(t *testing.T) {
	entries := []domain.LedgerEntry{{Pos: 1, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true}, {Pos: 2, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true},
		{Pos: 3, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true}, {Pos: 4, Entry: domain.EntryEvent, Kind: "x.y", ForkPoint: true}}
	at := func(ahead, behind int64) domain.Archive {
		return domain.Archive{Head: 4, Entries: entries, Bindings: []domain.Binding{{ID: "ahead", Position: ahead}, {ID: "behind", Position: behind}}}
	}
	early, err := at(2, 1).Prefix(2)
	require.NoError(t, err)
	late, err := at(4, 1).Prefix(2)
	require.NoError(t, err)
	assert.Equal(t, early, late, "one point, one prefix, however far delivery went after it")
	assert.Equal(t, int64(2), late.Bindings[0].Position)
	assert.Equal(t, int64(1), late.Bindings[1].Position, "a cursor short of the head stays")
	whole := at(4, 1)
	assert.Equal(t, int64(4), whole.Bindings[0].Position, "the archive itself is not changed")
}

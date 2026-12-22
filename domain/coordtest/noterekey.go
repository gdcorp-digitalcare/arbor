package coordtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A fork or an import renames agent and binding ids, so every note body that
// names one is re-keyed with the same maps as the state and the entries
// (domain.RekeyNotes): the loop's notes ("loop.*", whose bodies name the
// call ids "<agent>:<epoch>:<calls>:<idx>", the agent, ...), the bound note
// (binding ids, addresses and actors) and the activity note. F-1, F-4, F-9
// of the copy sweep.

// noteRekeyFixture is a session whose supervisor, in two committed steps
// of one open turn, requested a call (a minted id), spawned a child with its
// spawn binding noted, answered the call in the second step (a decision note
// in a non-final step) and noted a fork_replayed of its own.
type noteRekeyFixture struct {
	f     forest
	child domain.Agent
	call  string
	// colliding is the id of a binding the spawn declares that is also an
	// agent's id (the second agent's): "" when the fixture has none.
	colliding string
}

func buildNoteRekeyFixture(t *testing.T, s SessionsStore, sessionID string) noteRekeyFixture {
	t.Helper()
	return buildNoteRekeyFixtureWith(t, s, sessionID, false)
}

// buildNoteRekeyFixtureWith is buildNoteRekeyFixture, and with collide the
// spawn declares a binding whose id is the second agent's id, the bound note
// naming both.
func buildNoteRekeyFixtureWith(t *testing.T, s SessionsStore, sessionID string, collide bool) noteRekeyFixture {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, sessionID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	call := mintedCallID(f.one.ID, c.Agent.Epoch)
	child := domain.Agent{ID: id("child"), SessionID: sessionID, ParentID: f.one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	loopNote := func(kind, body string) domain.Note {
		return domain.Note{Type: domain.LoopNoteType(kind), Body: raw(body)}
	}
	bs := []domain.Bound{{Binding: domain.SpawnBindingID(child.ID), Address: child.ID, Actor: f.one.ID, Op: domain.BoundSpawn}}
	var declared []domain.Binding
	colliding := ""
	if collide {
		colliding = f.two.ID
		declared = []domain.Binding{{ID: colliding, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.two.ID}, Types: []string{"reply"},
			Target: domain.BindingTarget{Actor: child.ID}, Made: domain.MadeByDefinition}}
		bs = append(bs, domain.Bound{Binding: colliding, Address: f.two.ID, Actor: child.ID, Op: domain.BoundDeclared})
	}
	bound := domain.BoundNote(bs)
	require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"type":"function_call","callId":"` + call + `","name":"refund","arguments":"{}"}]`),
			Consumed: seqs(c.Due), State: raw(`{}`), Status: domain.AgentRunning,
			Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: sessionID, ToAgent: child.ID, FromAgent: f.one.ID,
				Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: T0(), CreatedAt: T0()}, declared...)},
			Notes: []domain.Note{
				loopNote(domain.LedgerEventCallRequested, `{"call_id":"`+call+`","tool":"refund"}`),
				loopNote(domain.LedgerEventForkReplayed, `{"agent_id":"`+f.one.ID+`","tool":"refund","call_id":"`+call+`","origin_call_id":"origin:1:0:0"}`),
				bound}}}, T0()))
	require.NoError(t, CommitStamped(ctx, s, nil, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"type":"function_call_result","callId":"` + call + `","name":"refund","status":"completed","output":"{}"}]`),
			State: raw(`{}`), Notes: []domain.Note{loopNote(domain.LedgerEventCallAnswered, `{"call_id":"`+call+`"}`)}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	return noteRekeyFixture{f: f, child: child, call: call, colliding: colliding}
}

// allNotes are the notes of every step agent committed in sessionID, oldest
// first.
func allNotes(t *testing.T, s SessionsStore, sessionID, agent string) []domain.TurnStep {
	t.Helper()
	es, err := s.ActorLedger(context.Background(), sessionID, agent, 0, 0, false)
	require.NoError(t, err)
	var out []domain.TurnStep
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			out = append(out, domain.TurnStep{AgentID: agent, Notes: e.Recorded.Notes})
		}
	}
	require.NotEmpty(t, out, "%s has steps in %s", agent, sessionID)
	return out
}

// requireNoOriginIDs fails when a note body of steps holds one of origin's
// ids as a token.
func requireNoOriginIDs(t *testing.T, steps []domain.TurnStep, origin []string, what string) {
	t.Helper()
	ids := map[string]string{}
	for _, o := range origin {
		ids[o] = "\x00" + o
	}
	for _, st := range steps {
		for _, n := range st.Notes {
			if n.Type == domain.NoteState {
				continue
			}
			assert.Equal(t, string(n.Body), domain.RekeyIDs(string(n.Body), ids), "%s: the %s note names an origin id", what, n.Type)
		}
	}
}

func noteIDs(fx noteRekeyFixture) []string {
	return []string{fx.f.one.ID, fx.f.two.ID, fx.child.ID, domain.SpawnBindingID(fx.child.ID), fx.call}
}

func bodyOf(steps []domain.TurnStep, typ string) []json.RawMessage {
	var out []json.RawMessage
	for _, st := range steps {
		for _, n := range st.Notes {
			if n.Type == typ {
				out = append(out, n.Body)
			}
		}
	}
	return out
}

// prefixed is id with prefix glued to the part after its placement
// ("care.one-1" to "care.fk1-one-1"): a new id in the origin's placement
// that holds no origin id as a token, so a body naming an origin id is one
// the copy did not re-key.
func prefixed(id, prefix string) string {
	place, rest, ok := strings.Cut(id, ".")
	if !ok {
		return prefix + id
	}
	return place + "." + prefix + rest
}

func forkIDs(fx noteRekeyFixture, prefix string) map[string]string {
	out := map[string]string{}
	for _, a := range []string{fx.f.one.ID, fx.f.two.ID, fx.child.ID} {
		out[a] = prefixed(a, prefix)
	}
	return out
}

// testForkRekeysTheLoopNotesCallIds (F-1): the decision notes of a held call
// name the fork's call id, so the fork's DecidedCalls agree with its state's
// held record and a second answer is read as decided.
func testForkRekeysTheLoopNotesCallIds(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildNoteRekeyFixture(t, s, s1ID)
	ids1 := forkIDs(fx, "fk1-")
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	steps := allNotes(t, s, f1, ids1[fx.f.one.ID])
	call1 := domain.RekeyIDs(fx.call, ids1)
	require.NotEqual(t, fx.call, call1)
	assert.Equal(t, map[string]bool{call1: true}, domain.DecidedCalls(steps), "the fork's decided calls are its own call id")
	requireNoOriginIDs(t, steps, noteIDs(fx), "fork")
	// the origin keeps its own
	assert.Equal(t, map[string]bool{fx.call: true}, domain.DecidedCalls(allNotes(t, s, s1ID, fx.f.one.ID)))
}

// testForkRekeysTheBoundNote (F-4): a step's arbor.bound note names the
// fork's binding, address and actor.
func testForkRekeysTheBoundNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildNoteRekeyFixture(t, s, s1ID)
	ids1 := forkIDs(fx, "fk1-")
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	bound := domain.BoundOf(allNotes(t, s, f1, ids1[fx.f.one.ID])[0].Notes)
	require.Len(t, bound, 1)
	assert.Equal(t, domain.Bound{Binding: domain.SpawnBindingID(ids1[fx.child.ID]), Address: ids1[fx.child.ID], Actor: ids1[fx.f.one.ID], Op: domain.BoundSpawn}, bound[0])
}

// testForkOfAReplayForkKeepsTheReplayNotes (F-9): the fork_replayed notes of
// a fork name the fork's agent, and its fork's name that fork's: the loop
// reads a note only when its agent_id is its own.
func testForkOfAReplayForkKeepsTheReplayNotes(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildNoteRekeyFixture(t, s, s1ID)
	ids1 := forkIDs(fx, "fk1-")
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	ids2 := map[string]string{}
	for _, a := range ids1 {
		ids2[a] = prefixed(a, "fk2-")
	}
	f2 := beside(f1, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f1, At: lastPos(t, s, f1), NewID: f2, AgentIDs: ids2,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(2*time.Hour))
	require.NoError(t, err)
	agent2 := ids2[ids1[fx.f.one.ID]]
	for name, c := range map[string]struct{ session, agent string }{"fork": {f1, ids1[fx.f.one.ID]}, "fork of the fork": {f2, agent2}} {
		bodies := bodyOf(allNotes(t, s, c.session, c.agent), domain.LoopNoteType(domain.LedgerEventForkReplayed))
		require.Len(t, bodies, 1, name)
		var p domain.ForkReplayedPayload
		require.NoError(t, json.Unmarshal(bodies[0], &p))
		assert.Equal(t, c.agent, p.AgentID, "%s: the loop of %s reads the note", name, c.agent)
		assert.True(t, strings.HasPrefix(p.CallID, c.agent+":"), "%s: the call id is the fork's: %s", name, p.CallID)
		assert.Equal(t, "origin:1:0:0", p.OriginCallID, "%s: an id the map has no key for is kept", name)
	}
}

// testImportRekeysTheLoopNotesAndTheBoundNote: an import renames as a fork
// does, notes included.
func testImportRekeysTheLoopNotesAndTheBoundNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildNoteRekeyFixture(t, s, s1ID)
	cmd := importCmd(archiveFrom(t, s, s1ID))
	_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	agent := cmd.AgentIDs[fx.f.one.ID]
	steps := allNotes(t, s, cmd.NewID, agent)
	call := domain.RekeyIDs(fx.call, cmd.AgentIDs)
	require.NotEqual(t, fx.call, call)
	assert.Equal(t, map[string]bool{call: true}, domain.DecidedCalls(steps))
	requireNoOriginIDs(t, steps, noteIDs(fx), "import")
}

// testForkRekeysABoundNoteWhoseBindingIdIsAnAgentsId: a binding id and an
// agent id that are the same text, the fork giving them different new ids:
// the bound note is re-keyed by both maps at once and the binding's id wins
// wherever the text occurs in it (domain.RekeyNotes, Postgres's
// _fork_rekey_note: p_ids || p_bids).
func testForkRekeysABoundNoteWhoseBindingIdIsAnAgentsId(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildNoteRekeyFixtureWith(t, s, s1ID, true)
	ids1 := forkIDs(fx, "fk1-")
	newBinding := prefixed(fx.colliding, "bnd-")
	require.NotEqual(t, ids1[fx.colliding], newBinding)
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1,
		BindingIDs: map[string]string{fx.colliding: newBinding}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	bound := domain.BoundOf(allNotes(t, s, f1, ids1[fx.f.one.ID])[0].Notes)
	require.Len(t, bound, 2)
	assert.Equal(t, domain.Bound{Binding: domain.SpawnBindingID(ids1[fx.child.ID]), Address: ids1[fx.child.ID], Actor: ids1[fx.f.one.ID], Op: domain.BoundSpawn}, bound[0])
	assert.Equal(t, domain.Bound{Binding: newBinding, Address: newBinding, Actor: ids1[fx.child.ID], Op: domain.BoundDeclared}, bound[1],
		"the address names the agent whose id is the binding's too: one map, the binding's key wins")
}

// testForkRekeysNotesAtTheirEdges: the rule where the two implementations
// could differ.
//   - a loop note's body is re-keyed at any depth (objects in arrays in
//     objects);
//   - the activity note's lists keep a field the struct lacks, and re-key
//     their string elements; a number or a boolean is read as its text and
//     written as a string, a null stays null and sorts last, the strings
//     sorted bytewise (Postgres's jsonb_array_elements_text, then jsonb_agg
//     ordered by it);
//   - a body's "<", ">", "&", U+2028 and U+2029 are read as the characters, not
//     as the \u escapes encoding/json writes for them (memory keeps the
//     bytes it was given, SQLite the escaped form its marshal writes,
//     Postgres's jsonb the characters), so an id next to them is a token in
//     every store.
func testForkRekeysNotesAtTheirEdges(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	one, two := f.one.ID, f.two.ID
	notes := []domain.Note{
		{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: raw(`{"detail":{"items":[{"who":"` + two + `"},[{"deep":"` + one + `:1:0:0","n":7}]]},"x":null}`)},
		{Type: domain.LoopNoteType(domain.LedgerEventModelFailure), Body: raw(`{"a":"<` + one + `>","b":"&` + two + `&","c":"\u003c` + one + `\u003e","d":"\u0026` + two + `\u0026","e":"\\u003c` + one + `","f":"\u2028` + one + `\u2029"}`)},
		{Type: domain.NoteActivity, Body: raw(`{"epoch":1,"future":{"keep":[1,2]},"owed":["` + two + `",7,null,true],"held":[],"pending":"not a list"}`)},
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: raw(`{}`), Status: domain.AgentRunning, Done: true, Notes: notes}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one, c.Agent.Epoch))

	ids := map[string]string{one: prefixed(one, "fk1-"), two: prefixed(two, "fk1-")}
	f1 := beside(s1ID, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	got := allNotes(t, s, f1, ids[one])[0].Notes
	require.Len(t, got, len(notes))
	asValue := func(n domain.Note) any {
		var v any
		require.NoError(t, json.Unmarshal(n.Body, &v), n.Type)
		return v
	}
	assert.Equal(t, map[string]any{
		"detail": map[string]any{"items": []any{map[string]any{"who": ids[two]}, []any{map[string]any{"deep": ids[one] + ":1:0:0", "n": float64(7)}}}},
		"x":      nil}, asValue(got[0]), "a loop note is re-keyed at any depth")
	assert.Equal(t, map[string]any{
		"a": "<" + ids[one] + ">", "b": "&" + ids[two] + "&", "c": "<" + ids[one] + ">", "d": "&" + ids[two] + "&",
		"e": "\\u003c" + one, "f": "\u2028" + ids[one] + "\u2029"}, asValue(got[1]),
		"an id next to <, >, & or their escapes is a token, in every store")
	assert.Equal(t, map[string]any{"epoch": float64(1), "future": map[string]any{"keep": []any{float64(1), float64(2)}},
		"owed": []any{"7", ids[two], "true", nil}, "held": []any{}, "pending": "not a list"}, asValue(got[2]),
		"the activity note: other fields kept, a non-string element read as its text, null last")
}

package coordtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A fork re-keys the state it gives each copied actor (ForkCmd.States, the
// ids in it renamed), so the arbor.state note of a step it copies names the
// document re-keyed (ForkCmd.StateHashes: the origin's hash to the re-keyed
// document's), the hash of the state in the actor's row, and its before
// likewise; a hash the map does not name is kept.

// stateNoteSteps commits two state-changing steps of agent one, the second
// over the first's state, and returns the two hashes.
func stateNoteSteps(t *testing.T, s SessionsStore, f forest) (h1, h2 string) {
	t.Helper()
	ctx := context.Background()
	s1, s2 := raw(`{"children":["`+f.two.ID+`"],"n":1}`), raw(`{"children":["`+f.two.ID+`"],"n":2}`)
	for i, st := range []struct {
		state  []byte
		before string
	}{{s1, ""}, {s2, domain.StateHash(s1)}} {
		c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(time.Duration(i)*time.Minute))
		if i == 0 {
			require.NoError(t, err)
			require.True(t, ok)
		} else {
			if !ok {
				_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: f.one.SessionID, ToAgent: f.one.ID, Kind: domain.KindUserMsg,
					Payload: raw(`{"text":"again"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
				require.NoError(t, err)
				c, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0().Add(time.Duration(i)*time.Minute))
				require.NoError(t, err)
				require.True(t, ok)
			}
		}
		require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: st.state, Status: domain.AgentRunning, Done: true,
				Notes: []domain.Note{domain.StateNoteAfter(st.state, st.before)}}}, T0().Add(time.Duration(i)*time.Minute)))
		require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	}
	return domain.StateHash(s1), domain.StateHash(s2)
}

func stateNotesOf(t *testing.T, s SessionsStore, sessionID, agent string) []domain.StateChange {
	t.Helper()
	es, err := s.ActorLedger(context.Background(), sessionID, agent, 0, 0, false)
	require.NoError(t, err)
	var out []domain.StateChange
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			if ch, ok := domain.StateChangeOf(e.Recorded.Notes); ok {
				out = append(out, ch)
			}
		}
	}
	return out
}

// testForkRekeysTheStateNote: a fork given the re-keyed hashes copies each
// step's state note with them (sha256 and before), a hash not named stays,
// and a fork given none copies the notes as they are.
func testForkRekeysTheStateNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	h1, h2 := stateNoteSteps(t, s, f)
	origin := stateNotesOf(t, s, s1ID, f.one.ID)
	require.Equal(t, []domain.StateChange{{SHA256: h1, Changed: true}, {SHA256: h2, Before: h1, Changed: true}}, origin)

	ids := map[string]string{f.one.ID: f.one.ID + "~f1", f.two.ID: f.two.ID + "~f1"}
	n1, n2 := domain.StateHash(raw(`{"re":1}`)), domain.StateHash(raw(`{"re":2}`))
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids, BindingIDs: map[string]string{}, By: "op-1",
		StateHashes: map[string]string{h1: n1, h2: n2}}, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []domain.StateChange{{SHA256: n1, Changed: true}, {SHA256: n2, Before: n1, Changed: true}}, stateNotesOf(t, s, f1, ids[f.one.ID]), "the fork's notes name the re-keyed documents")
	assert.Equal(t, origin, stateNotesOf(t, s, s1ID, f.one.ID), "the origin's are as they were")

	// a hash the map does not name stays; before follows its own entry
	ids2 := map[string]string{f.one.ID: f.one.ID + "~f2", f.two.ID: f.two.ID + "~f2"}
	f2 := beside(s1ID, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f2, AgentIDs: ids2, BindingIDs: map[string]string{}, By: "op-1",
		StateHashes: map[string]string{h2: n2}}, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []domain.StateChange{{SHA256: h1, Changed: true}, {SHA256: n2, Before: h1, Changed: true}}, stateNotesOf(t, s, f2, ids2[f.one.ID]))

	// none: as today
	ids3 := map[string]string{f.one.ID: f.one.ID + "~f3", f.two.ID: f.two.ID + "~f3"}
	f3 := beside(s1ID, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f3, AgentIDs: ids3, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(3*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, origin, stateNotesOf(t, s, f3, ids3[f.one.ID]))
}

// stateDocs is the state documents of a session by hash, as the store
// beside the ledger would keep them.
type stateDocs map[string]json.RawMessage

func (d stateDocs) read(h string) (json.RawMessage, bool, error) {
	doc, ok := d[h]
	return doc, ok, nil
}

// rekeyed is what the use case does for a fork or an import that renames
// actors by ids: each document re-keyed, the hashes it changes mapped to
// the re-keyed document's, and the new documents by their hash.
func (d stateDocs) rekeyed(ids map[string]string) (map[string]string, stateDocs) {
	hashes, out := map[string]string{}, stateDocs{}
	for h, doc := range d {
		re := domain.RekeyJSON(doc, ids)
		nh := domain.StateHash(re)
		if nh != h {
			hashes[h] = nh
		}
		out[nh] = re
	}
	return hashes, out
}

// requireStatesHoldTheirNotes checks, as a fork or a prefix does, that each
// actor's state in its row is the state its steps' notes say at the
// session's head (domain.StateAt.Check), and returns the head.
func requireStatesHoldTheirNotes(t *testing.T, s SessionsStore, sessionID string, agents ...string) int64 {
	t.Helper()
	ctx := context.Background()
	at := lastPos(t, s, sessionID)
	for _, id := range agents {
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		st, err := domain.ActorStateAt(ctx, s, sessionID, id, at)
		require.NoError(t, err)
		require.True(t, st.Told, "%s noted its state", id)
		require.NoError(t, st.Check(id, a.State), "the state of %s is the state its last step noted", id)
	}
	return at
}

// forkWithStates forks from at its head as the use case does: the states
// each copied actor starts from and the hashes the re-key changes, the
// documents they name returned for the next fork.
func forkWithStates(t *testing.T, s SessionsStore, from string, agents []string, docs stateDocs, hours int) (string, map[string]string, stateDocs) {
	t.Helper()
	ctx := context.Background()
	var rows []domain.Agent
	ids := map[string]string{}
	for _, id := range agents {
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		rows = append(rows, a)
		ids[id] = id + "~" + rawID("k")
	}
	at := lastPos(t, s, from)
	states, err := domain.StatesForFork(ctx, s, from, rows, at, docs.read)
	require.NoError(t, err, "the fork reads its actors' states at the point")
	hashes, next := docs.rekeyed(ids)
	newID := beside(from, id("fork"))
	binds, err := s.ListBindings(ctx, from)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = beside(newID, rawID("fbind"))
	}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: from, At: at, NewID: newID, AgentIDs: ids, BindingIDs: bids, States: states, By: "op-1",
		StateHashes: hashes}, T0().Add(time.Duration(hours)*time.Hour))
	require.NoError(t, err)
	return newID, ids, next
}

// testForkOfAForkReadsItsOwnStates: a fork whose actor's state names an
// actor it copies, and that never changes the state again, holds a state
// its notes account for, so the fork of that fork (and its fork) starts
// from it: the notes name the documents the fork keeps, not the origin's.
func testForkOfAForkReadsItsOwnStates(t *testing.T, s SessionsStore) {
	f := createForest(t, s, s1ID)
	h1, h2 := stateNoteSteps(t, s, f)
	docs := stateDocs{h1: raw(`{"children":["` + f.two.ID + `"],"n":1}`), h2: raw(`{"children":["` + f.two.ID + `"],"n":2}`)}
	agents := []string{f.one.ID, f.two.ID}

	f1, ids1, docs1 := forkWithStates(t, s, s1ID, agents, docs, 1)
	one1, two1 := ids1[f.one.ID], ids1[f.two.ID]
	requireStatesHoldTheirNotes(t, s, f1, one1)
	a, err := s.GetAgent(context.Background(), one1)
	require.NoError(t, err)
	assert.JSONEq(t, `{"children":["`+two1+`"],"n":2}`, string(a.State), "the fork's actor names the fork's own child")

	f2, ids2, _ := forkWithStates(t, s, f1, []string{one1, two1}, docs1, 2)
	requireStatesHoldTheirNotes(t, s, f2, ids2[one1])
}

// testForkOfAnImportReadsItsOwnStates: an import renames the actors it
// writes, so the notes of its steps name the documents re-keyed to the new
// ids (ImportCmd.StateHashes), and a fork of the import starts from a state
// its notes account for.
func testForkOfAnImportReadsItsOwnStates(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	h1, h2 := stateNoteSteps(t, s, f)
	docs := stateDocs{h1: raw(`{"children":["` + f.two.ID + `"],"n":1}`), h2: raw(`{"children":["` + f.two.ID + `"],"n":2}`)}

	arc := archiveFrom(t, s, s1ID)
	cmd := importCmd(arc)
	hashes, importedDocs := docs.rekeyed(cmd.AgentIDs)
	cmd.StateHashes = hashes
	_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	one, two := cmd.AgentIDs[f.one.ID], cmd.AgentIDs[f.two.ID]
	requireStatesHoldTheirNotes(t, s, cmd.NewID, one)

	f1, ids1, _ := forkWithStates(t, s, cmd.NewID, []string{one, two}, importedDocs, 2)
	requireStatesHoldTheirNotes(t, s, f1, ids1[one])
}

// testPrefixOfAForksArchiveIsCut: the archive of a fork, with a later write
// of another actor, cut at the step of an actor that never rewrote the state
// it was forked with: the prefix reads that actor's state at the point from
// the documents its notes name, and holds it.
func testPrefixOfAForksArchiveIsCut(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	h1, h2 := stateNoteSteps(t, s, f)
	docs := stateDocs{h1: raw(`{"children":["` + f.two.ID + `"],"n":1}`), h2: raw(`{"children":["` + f.two.ID + `"],"n":2}`)}
	f1, ids1, docs1 := forkWithStates(t, s, s1ID, []string{f.one.ID, f.two.ID}, docs, 1)
	two1 := ids1[f.two.ID]
	forkHead := lastPos(t, s, f1)

	// a later write of the child, which has no state of its own to note
	c, ok, err := s.ClaimAgent(ctx, two1, nodeA, ttl, T0().Add(2*time.Hour))
	if !ok {
		_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: f1, ToAgent: two1, Kind: domain.KindUserMsg,
			Payload: raw(`{"text":"later"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
		require.NoError(t, err)
		c, ok, err = s.ClaimAgent(ctx, two1, nodeA, ttl, T0().Add(2*time.Hour))
	}
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: two1, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0().Add(2*time.Hour)))
	require.NoError(t, s.ReleaseLease(ctx, two1, c.Agent.Epoch))
	require.Greater(t, lastPos(t, s, f1), forkHead)

	arc := archiveFrom(t, s, f1)
	for h := range docs1 {
		arc.States = append(arc.States, domain.StateDoc{SHA256: h, Document: docs1[h]})
	}
	_, err = arc.Prefix(forkHead)
	require.NoError(t, err, "a prefix at a step whose state the fork never rewrote")
}

// testForkKeepsAStateNoteWithoutAHash: an arbor.state note that names no
// sha256 (missing, or empty) is no state change (StateChangeOf), so a fork
// copies it as it was, whatever its before names and whatever the fork's
// hashes map.
func testForkKeepsAStateNoteWithoutAHash(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	before := domain.StateHash(raw(`{"k":1}`))
	bodies := []string{`{"before":"` + before + `"}`, `{"sha256":"","before":"` + before + `"}`}
	for i, b := range bodies {
		at := T0().Add(time.Duration(i) * time.Minute)
		c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, at)
		if !ok {
			_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: s1ID, ToAgent: f.one.ID, Kind: domain.KindUserMsg,
				Payload: raw(`{"text":"again"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
			require.NoError(t, err)
			c, ok, err = s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, at)
		}
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true,
				Notes: []domain.Note{{Type: domain.NoteState, Body: raw(b)}}}}, at))
		require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	}
	notes := func(session, agent string) []string {
		es, err := s.ActorLedger(ctx, session, agent, 0, 0, false)
		require.NoError(t, err)
		var out []string
		for _, e := range es {
			if e.Kind == domain.ActorRecorded && e.Recorded != nil {
				for _, n := range e.Recorded.Notes {
					if n.Type == domain.NoteState {
						out = append(out, string(n.Body))
					}
				}
			}
		}
		return out
	}
	origin := notes(s1ID, f.one.ID)
	require.Len(t, origin, 2)
	ids := map[string]string{f.one.ID: f.one.ID + "~nh", f.two.ID: f.two.ID + "~nh"}
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids, BindingIDs: map[string]string{}, By: "op-1",
		StateHashes: map[string]string{before: domain.StateHash(raw(`{"k":2}`))}}, T0().Add(time.Hour))
	require.NoError(t, err)
	got := notes(f1, ids[f.one.ID])
	require.Len(t, got, 2)
	for i := range got {
		assert.JSONEq(t, origin[i], got[i], "a state note with no sha256 is copied as it was")
	}
}

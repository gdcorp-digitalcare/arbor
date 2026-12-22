package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The activity note of a step (domain.NoteActivity) carries the ids of the
// children that owe their parent a report (Owed), and a fork or an import
// renames agent ids, so it re-keys that note's body with the rest, and only
// that note: another note's body (arbor.state carries the sha of a document)
// stays byte for byte what the origin wrote.

const (
	// foreignNoteType is a note of some behavior that names an agent id in
	// its body: a copy leaves it as it is.
	foreignNoteType = "test.names_an_agent"
	// stateNoteType is arbor.state's, whose body holds a hash.
	stateNoteType = "arbor.state"
)

// activityFixture is a session whose supervisor spawned two reporting
// children in a committed step (its activity stays open on them), the step's
// notes the activity note and two others.
type activityFixture struct {
	f        forest
	children [2]domain.Agent
	foreign  domain.Note
	state    domain.Note
}

func buildActivityFixture(t *testing.T, s SessionsStore, sessionID string) activityFixture {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, sessionID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	fx := activityFixture{f: f}
	var sends []domain.Send
	for i := range fx.children {
		ch := domain.Agent{ID: id("child"), SessionID: sessionID, ParentID: f.one.ID, DefinitionURN: "care:researcher:1",
			Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
		fx.children[i] = ch
		sends = append(sends, domain.SpawnSend(ch, domain.Message{ID: id("boot"), SessionID: sessionID, ToAgent: ch.ID, FromAgent: f.one.ID,
			Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: T0(), CreatedAt: T0()}))
	}
	fx.foreign = domain.Note{Type: foreignNoteType, Body: raw(`{"told":"` + fx.children[0].ID + `"}`)}
	fx.state = domain.Note{Type: stateNoteType, Body: raw(`{"sha256":"0123abcd"}`)}
	require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: raw(`{}`), Status: domain.AgentRunning, Done: true, Send: sends,
			Notes: []domain.Note{fx.foreign, fx.state}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	return fx
}

// newestNotes are the notes of agent's newest step in sessionID.
func newestNotes(t *testing.T, s SessionsStore, sessionID, agent string) []domain.Note {
	t.Helper()
	es, err := s.ActorLedger(context.Background(), sessionID, agent, 0, 0, true)
	require.NoError(t, err)
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			return e.Recorded.Notes
		}
	}
	t.Fatalf("%s has no step in %s", agent, sessionID)
	return nil
}

// requireActivityNoteRekeyed checks the newest notes of agent in sessionID
// are the origin's with the activity note's owed ids as owed: the other
// notes byte for byte, the activity note as the origin's but for the ids.
func requireActivityNoteRekeyed(t *testing.T, s SessionsStore, sessionID, agent string, origin []domain.Note, owed []string) {
	t.Helper()
	got := newestNotes(t, s, sessionID, agent)
	require.Len(t, got, len(origin), "a copy keeps every note of the step")
	for i, n := range origin {
		if n.Type != domain.NoteActivity {
			assert.Equal(t, n.Type, got[i].Type)
			assert.Equal(t, string(n.Body), string(got[i].Body), "the %s note is copied byte for byte", n.Type)
			continue
		}
		want, err := domain.ActivityNoteIn(origin)
		require.NoError(t, err)
		have, err := domain.ActivityNoteIn(got)
		require.NoError(t, err)
		assert.Equal(t, owed, have.Owed, "the activity note names the copy's children")
		want.Owed = owed
		assert.Equal(t, want, have, "nothing else of the activity note changes")
	}
}

func sortedIDs(ids ...string) []string {
	out := append([]string(nil), ids...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// testForkRekeysTheOwedChildrenOfTheActivityNote: a supervisor forked while
// its activity is open on two children, and the fork forked again: each
// fork's newest activity note names its own children in owed, the origin's
// stays, and the step's other notes are byte for byte the origin's.
func testForkRekeysTheOwedChildrenOfTheActivityNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildActivityFixture(t, s, s1ID)
	origin := newestNotes(t, s, s1ID, fx.f.one.ID)
	on, err := domain.ActivityNoteIn(origin)
	require.NoError(t, err)
	require.Equal(t, sortedIDs(fx.children[0].ID, fx.children[1].ID), on.Owed, "the origin's supervisor owes both children")
	require.True(t, on.Open)

	// every new id holds its old one as a token (as testForkOfAForkRekeysOnce's
	// do), so a second pass over the copy's note would re-key it again
	ids1 := map[string]string{}
	for _, a := range []string{fx.f.one.ID, fx.f.two.ID, fx.children[0].ID, fx.children[1].ID} {
		ids1[a] = a + "~f1"
	}
	f1 := beside(s1ID, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	owed1 := sortedIDs(ids1[fx.children[0].ID], ids1[fx.children[1].ID])
	requireActivityNoteRekeyed(t, s, f1, ids1[fx.f.one.ID], origin, owed1)
	requireActivityNoteRekeyed(t, s, s1ID, fx.f.one.ID, origin, on.Owed)

	// the fork of the fork composes: its ids replace the fork's
	ids2 := map[string]string{}
	for _, a := range ids1 {
		ids2[a] = a + "~f2"
	}
	f2 := beside(f1, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f1, At: lastPos(t, s, f1), NewID: f2, AgentIDs: ids2, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(2*time.Hour))
	require.NoError(t, err)
	requireActivityNoteRekeyed(t, s, f2, ids2[ids1[fx.f.one.ID]], origin, sortedIDs(ids2[ids1[fx.children[0].ID]], ids2[ids1[fx.children[1].ID]]))
}

// testImportRekeysTheOwedChildrenOfTheActivityNote: an archive imported with
// renamed actors carries each step's activity note with the children's new
// ids in owed, its other notes byte for byte.
func testImportRekeysTheOwedChildrenOfTheActivityNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildActivityFixture(t, s, s1ID)
	origin := newestNotes(t, s, s1ID, fx.f.one.ID)
	arc := archiveFrom(t, s, s1ID)
	cmd := importCmd(arc)
	_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	requireActivityNoteRekeyed(t, s, cmd.NewID, cmd.AgentIDs[fx.f.one.ID], origin, sortedIDs(cmd.AgentIDs[fx.children[0].ID], cmd.AgentIDs[fx.children[1].ID]))
}

// A call the loop gives an id of its own (loop/generate.go: the model gave
// none, repeated one, or the response was replayed) is named
// "<agent>:<epoch>:<calls>:<idx>", so its id holds its actor's id as a token,
// and a fork or an import re-keys it in the journal as it re-keys the actor
// (domain.RekeyIDs). The activity note names the same call in held and
// pending, so it re-keys them by the same rule, or the copy's turn settles
// the call under an id its note does not hold and the activity never ends.

// mintedCallID is the id the loop mints for the idx-th call of agent's
// epoch.
func mintedCallID(agent string, epoch int64) string {
	return fmt.Sprintf("%s:%d:%d:%d", agent, epoch, 0, 0)
}

// heldCallFixture is a session whose agent one journaled a call with a
// minted id and held it in the same committed step: its activity is open on
// it (held and pending).
type heldCallFixture struct {
	f    forest
	call string
}

func buildHeldCallFixture(t *testing.T, s SessionsStore, sessionID string) heldCallFixture {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, sessionID)
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	call := mintedCallID(f.one.ID, c.Agent.Epoch)
	require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"type":"function_call","callId":"` + call + `","name":"refund","arguments":"{}"}]`),
			Consumed: seqs(c.Due), State: raw(`{}`), Status: domain.AgentRunning, Done: true,
			Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: raw(`{"call_id":"` + call + `","tool":"refund"}`)}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	n, err := domain.ActivityNoteIn(newestNotes(t, s, sessionID, f.one.ID))
	require.NoError(t, err)
	require.Equal(t, []string{call}, n.Held)
	require.Equal(t, []string{call}, n.Pending)
	require.True(t, n.Open)
	return heldCallFixture{f: f, call: call}
}

// requireSettledUnder answers call in sessionID's agent (its id re-keyed by
// ids from the origin's), as the copy's turn would: the result is journaled
// and the call settled under the re-keyed id. The activity must then be
// over, its note holding and pending nothing.
func requireSettledUnder(t *testing.T, s SessionsStore, sessionID, agent, call string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	before, err := domain.ActivityNoteIn(newestNotes(t, s, sessionID, agent))
	require.NoError(t, err)
	assert.Equal(t, []string{call}, before.Held, "the copy's note holds the call under its re-keyed id")
	assert.Equal(t, []string{call}, before.Pending, "and has it pending under that id")
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: sessionID, ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"answer"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, agent, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"type":"function_call_result","callId":"` + call + `","name":"refund","status":"completed","output":"{}"}]`),
			Consumed: seqs(c.Due), State: raw(`{}`), Done: true,
			Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallAnswered), Body: raw(`{"call_id":"` + call + `"}`)}}}}, at))
	require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
	after, err := domain.ActivityNoteIn(newestNotes(t, s, sessionID, agent))
	require.NoError(t, err)
	assert.False(t, after.Open, "the settled call ends the copy's activity: %+v", after)
	assert.Empty(t, after.Held, "nothing is held after the answer")
	assert.Empty(t, after.Pending, "nothing is pending after the result")
}

// testForkRekeysAHeldCallWhoseIdNamesItsActor: a fork taken while a call
// with a minted id is held, and the fork of that fork, each settle the call
// under the id its own journal names it by.
func testForkRekeysAHeldCallWhoseIdNamesItsActor(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildHeldCallFixture(t, s, s1ID)
	// every new id holds its old one as a token, as a fork of a fork's do
	ids1 := map[string]string{fx.f.one.ID: fx.f.one.ID + "~f1", fx.f.two.ID: fx.f.two.ID + "~f1"}
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids1, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	call1 := domain.RekeyIDs(fx.call, ids1)
	require.NotEqual(t, fx.call, call1)

	// the fork of the fork, taken while the call is still held
	ids2 := map[string]string{ids1[fx.f.one.ID]: ids1[fx.f.one.ID] + "~f2", ids1[fx.f.two.ID]: ids1[fx.f.two.ID] + "~f2"}
	f2 := beside(f1, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f1, At: lastPos(t, s, f1), NewID: f2, AgentIDs: ids2, BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(2*time.Hour))
	require.NoError(t, err)
	call2 := domain.RekeyIDs(call1, ids2)

	t.Run("fork", func(t *testing.T) { requireSettledUnder(t, s, f1, ids1[fx.f.one.ID], call1, T0().Add(3*time.Hour)) })
	t.Run("fork of a fork", func(t *testing.T) {
		requireSettledUnder(t, s, f2, ids2[ids1[fx.f.one.ID]], call2, T0().Add(3*time.Hour))
	})
}

// testImportRekeysAHeldCallWhoseIdNamesItsActor: an archive imported with
// renamed actors settles the call under its re-keyed id.
func testImportRekeysAHeldCallWhoseIdNamesItsActor(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildHeldCallFixture(t, s, s1ID)
	cmd := importCmd(archiveFrom(t, s, s1ID))
	_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	call := domain.RekeyIDs(fx.call, cmd.AgentIDs)
	require.NotEqual(t, fx.call, call)
	requireSettledUnder(t, s, cmd.NewID, cmd.AgentIDs[fx.f.one.ID], call, T0().Add(2*time.Hour))
}

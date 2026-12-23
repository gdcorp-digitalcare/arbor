package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The step that terminates says what it closed (docs/bugs.md K-11): a
// commit that moves actors to closing by a terminate carries the note
// arbor.closed (domain.NoteClosed) on its own step row, naming them in the
// order it closed them; a commit that closes nothing carries none. A fork or
// an import re-keys it, since it names actor ids.
var closedNoteScenarios = map[string]func(*testing.T, StepsStore){
	"ATerminateCommitNamesWhatItClosedInSubtreeOrder": testATerminateCommitNamesWhatItClosedInSubtreeOrder,
	"ACommitThatClosesNothingCarriesNoClosedNote":     testACommitThatClosesNothingCarriesNoClosedNote,
	"AnOwnCloseNamesItsEndedSubtree":                  testAnOwnCloseNamesItsEndedSubtree,
	"ATerminateSentTwiceToOneChildNamesItOnce":        testATerminateSentTwiceToOneChildNamesItOnce,
}

// closedFixture is the root one with the children k1 and k2 (k1 older), k1's
// children g1 and g2 and one step of one that sends terminates to k1 and
// then k2: k1, g1, g2, then k2.
type closedFixture struct {
	f              forest
	one            domain.Agent
	k1, k2, g1, g2 domain.Agent
	epoch          int64
}

func buildClosedFixture(t *testing.T, s StepsStore) closedFixture {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	k1 := bootAgent(t, s, kin(t, s, f, one, T0().Add(time.Second)), T0().Add(time.Second))
	k2 := bootAgent(t, s, kin(t, s, f, one, T0().Add(2*time.Second)), T0().Add(2*time.Second))
	g1 := bootAgent(t, s, kin(t, s, f, k1, T0().Add(3*time.Second)), T0().Add(3*time.Second))
	g2 := bootAgent(t, s, kin(t, s, f, k1, T0().Add(4*time.Second)), T0().Add(4*time.Second))
	at := T0().Add(5 * time.Second)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), State: raw(`{}`), Done: true, Send: []domain.Send{
			{To: domain.Address(k1.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"done"}`)},
			{To: domain.Address(k2.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"done"}`)}}}}, at))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	return closedFixture{f: f, one: one, k1: k1, k2: k2, g1: g1, g2: g2, epoch: c.Agent.Epoch}
}

// closedOfStep is what the actor's step (epoch, step) records it closed.
func closedOfStep(t *testing.T, s domain.Steps, agent string, epoch int64, step int) []string {
	t.Helper()
	steps, err := s.LoadSteps(context.Background(), agent, epoch)
	require.NoError(t, err)
	for _, st := range steps {
		if st.Step == step {
			return domain.ClosedOf(st.Notes)
		}
	}
	require.Failf(t, "no such step", "%s epoch %d step %d", agent, epoch, step)
	return nil
}

func testATerminateCommitNamesWhatItClosedInSubtreeOrder(t *testing.T, s StepsStore) {
	fx := buildClosedFixture(t, s)
	assert.Equal(t, []string{fx.k1.ID, fx.g1.ID, fx.g2.ID, fx.k2.ID}, closedOfStep(t, s, fx.one.ID, fx.epoch, 1),
		"each terminated child, then its live descendants, in the order sent")
	for _, a := range []domain.Agent{fx.k1, fx.k2, fx.g1, fx.g2} {
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status)
	}
}

// testACommitThatClosesNothingCarriesNoClosedNote: a plain step, and a
// terminate to a child that is closing already, close nothing.
func testACommitThatClosesNothingCarriesNoClosedNote(t *testing.T, s StepsStore) {
	ctx := context.Background()
	fx := buildClosedFixture(t, s)
	at := T0().Add(time.Minute)
	c, ok, err := s.ClaimAgent(ctx, fx.one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fx.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{}`)}}, at))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fx.one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{}`), Done: true, Send: []domain.Send{
			{To: domain.Address(fx.k1.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"again"}`)}}}}, at))
	assert.Empty(t, closedOfStep(t, s, fx.one.ID, c.Agent.Epoch, 1), "a plain step")
	assert.Empty(t, closedOfStep(t, s, fx.one.ID, c.Agent.Epoch, 2), "a terminate to what is closing already")
}

// testAnOwnCloseNamesItsEndedSubtree: an actor that commits its own closing
// ends its live descendants, and says so on the step: the older child, then
// the one born in the closing step.
func testAnOwnCloseNamesItsEndedSubtree(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	c, ok, err := s.ClaimAgent(ctx, p.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	early, late := kinSpec(f, p, T0()), kinSpec(f, p, T0().Add(time.Second))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{kinSend(f, p, early, T0())}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true, Send: []domain.Send{kinSend(f, p, late, T0().Add(time.Second))}}}, T0()))
	assert.Empty(t, closedOfStep(t, s, p.ID, c.Agent.Epoch, 1))
	assert.Equal(t, []string{early.ID, late.ID}, closedOfStep(t, s, p.ID, c.Agent.Epoch, 2))
}

// testATerminateSentTwiceToOneChildNamesItOnce: two terminates to one child in
// one commit close it once, and the step names it once (stress seed 2080900109
// found SQLite naming it twice, memory too, where the model and Postgres once).
func testATerminateSentTwiceToOneChildNamesItOnce(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	term := domain.Send{To: domain.Address(kid.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"twice"}`)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`{}`), Send: []domain.Send{term, term}}}, T0()))
	assert.Equal(t, []string{kid.ID}, closedOfStep(t, s, one.ID, c.Agent.Epoch, 1), "one child terminated twice is named once")
	assert.Equal(t, domain.AgentClosing, agentRow(t, s, kid.ID).Status)
}

func closedForkIDs(fx closedFixture, prefix string) map[string]string {
	out := map[string]string{}
	for _, a := range []string{fx.f.one.ID, fx.f.two.ID, fx.k1.ID, fx.k2.ID, fx.g1.ID, fx.g2.ID} {
		out[a] = prefixed(a, prefix)
	}
	return out
}

func requireClosedNoteRekeyed(t *testing.T, s SessionsStore, session string, ids map[string]string, fx closedFixture) {
	t.Helper()
	steps := allNotes(t, s, session, ids[fx.one.ID])
	var got []string
	for _, st := range steps {
		if c := domain.ClosedOf(st.Notes); c != nil {
			got = c
		}
	}
	assert.Equal(t, []string{ids[fx.k1.ID], ids[fx.g1.ID], ids[fx.g2.ID], ids[fx.k2.ID]}, got, "the copy's note names the copy's actors")
	requireNoOriginIDs(t, steps, []string{fx.k1.ID, fx.k2.ID, fx.g1.ID, fx.g2.ID, fx.one.ID}, "copy")
}

func testAForkRekeysTheClosedNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildClosedFixture(t, s)
	ids := closedForkIDs(fx, "fk1-")
	f1 := beside(s1ID, id("fork"))
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: lastPos(t, s, s1ID), NewID: f1, AgentIDs: ids,
		BindingIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	requireClosedNoteRekeyed(t, s, f1, ids, fx)
	assert.Equal(t, []string{fx.k1.ID, fx.g1.ID, fx.g2.ID, fx.k2.ID}, closedOfStep(t, s, fx.one.ID, fx.epoch, 1), "the origin keeps its own")
}

func testAnImportRekeysTheClosedNote(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildClosedFixture(t, s)
	cmd := importCmd(archiveFrom(t, s, s1ID))
	_, err := s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	requireClosedNoteRekeyed(t, s, cmd.NewID, cmd.AgentIDs, fx)
}

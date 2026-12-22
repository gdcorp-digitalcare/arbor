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

// An actor's own close ends its subtree (docs/model.md §2.8; K-5). A
// commit that moves its actor to closing, by any road, ends the actor's
// live descendants in the same commit by the walk a terminate takes, after
// the actor's own transition: parents first, level by level, oldest first,
// each live descendant closing with the kernel's terminate to itself
// (reason terminated), one ledger position and one work notice each; each
// then closes in a turn of its own.

var ownCloseScenarios = map[string]func(*testing.T, StepsStore){
	"OwnCloseEndsGrandchildrenParentsFirstInOneWrite":    testOwnCloseEndsGrandchildrenParentsFirstInOneWrite,
	"OwnCloseWithNoChildrenWritesWhatItWrote":            testOwnCloseWithNoChildrenWritesWhatItWrote,
	"ASendToAChildInTheClosingCommitArrivesBeforeItsEnd": testASendToAChildInTheClosingCommitArrivesBeforeItsEnd,
	"OwnCloseAfterATerminateToAChildSendsNoSecond":       testOwnCloseAfterATerminateToAChildSendsNoSecond,
	"OwnCloseByEndSessionSendsNoSecond":                  testOwnCloseByEndSessionSendsNoSecond,
	"AParkedChildIsClaimableForItsClose":                 testAParkedChildIsClaimableForItsClose,
	"AChildMidTurnLandsItsCommitThenCloses":              testAChildMidTurnLandsItsCommitThenCloses,
	"EveryRoadToClosingEndsTheSubtree":                   testEveryRoadToClosingEndsTheSubtree,
	"TheSessionClosesWithItsLastDescendant":              testTheSessionClosesWithItsLastDescendant,
	"ARefusedClosingCommitChangesNothingBelow":           testARefusedClosingCommitChangesNothingBelow,
	"AChildsLastSendToAClosingParentBounces":             testAChildsLastSendToAClosingParentBounces,
	"AChildsLastSendToAClosedParentBounces":              testAChildsLastSendToAClosedParentBounces,
	"AParentsHeldCallAnsweredByAClosingChildIsNotStored": testAParentsHeldCallAnsweredByAClosingChildIsNotStored,
}

// terminatesOf is the terminate messages stored for agent, in ledger order.
func terminatesTo(t *testing.T, s StepsStore, session, agent string) []domain.LedgerEntry {
	t.Helper()
	var out []domain.LedgerEntry
	for _, e := range messagesTo(t, s, session, agent) {
		if e.Kind == string(domain.KindTerminate) {
			out = append(out, e)
		}
	}
	return out
}

// closingCommit commits the claimed a's step with the status closing,
// sending sends, and releases it.
func closingCommit(t *testing.T, s StepsStore, a domain.Agent, sends []domain.Send, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosing, Done: true, Send: sends}}, at))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
}

// finishClose claims a for its close turn and commits closed.
func finishClose(t *testing.T, s StepsStore, a string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok, "%s is claimable for its close", a)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, at))
}

// ledgerLines is the session's rows after last, each as "entry kind from>to"
// with the actors by name.
func ledgerLines(t *testing.T, s StepsStore, session string, last int64, nameOf map[string]string) ([]string, []domain.LedgerEntry) {
	t.Helper()
	rows, err := s.LedgerSince(context.Background(), session, last, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range rows {
		got = append(got, fmt.Sprintf("%s %s %s>%s", e.Entry, e.Kind, nameOf[e.FromAgent], nameOf[e.ToAgent]))
	}
	return got, rows
}

func headOf(t *testing.T, s StepsStore, session string) int64 {
	t.Helper()
	all, err := s.LedgerSince(context.Background(), session, 0, 0)
	require.NoError(t, err)
	return all[len(all)-1].Pos
}

// testOwnCloseEndsGrandchildrenParentsFirstInOneWrite: p closes itself
// with two children, each with a child, one of the children running. The
// commit's rows are its step, p's own terminate, then the kernel's
// terminate of c1, c2 (oldest first), then g1, g2: one position each, a
// work notice each, and the write ends at the last row.
func testOwnCloseEndsGrandchildrenParentsFirstInOneWrite(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	tick := T0()
	at := func() time.Time { tick = tick.Add(time.Second); return tick }
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, at()), tick)
	c1 := bootAgent(t, s, kin(t, s, f, p, at()), tick)
	c2 := kin(t, s, f, p, at())
	g1 := kin(t, s, f, c1, at())
	g2 := bootAgent(t, s, kin(t, s, f, bootAgent(t, s, c2, at()), at()), tick)
	nameOf := map[string]string{p.ID: "p", c1.ID: "c1", c2.ID: "c2", g1.ID: "g1", g2.ID: "g2"}
	last := headOf(t, s, s1ID)
	work := watchWork(t, s)
	noticesUntilQuiet(t, s, work)

	closingCommit(t, s, p, nil, at())

	for _, a := range []domain.Agent{p, c1, c2, g1, g2} {
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status, nameOf[a.ID])
	}
	got, rows := ledgerLines(t, s, s1ID, last, nameOf)
	terminate := func(n string) string { return "message terminate " + n + ">" + n }
	require.Equal(t, []string{"step  p>", terminate("p"), terminate("c1"), terminate("c2"), terminate("g1"), terminate("g2")}, got,
		"the step, its own terminate, then the subtree's by level, oldest first")
	for _, e := range rows[:len(rows)-1] {
		assert.False(t, e.ForkPoint, "%s %s is not the write's end", e.Entry, e.Kind)
	}
	assert.True(t, rows[len(rows)-1].ForkPoint, "the write ends at the last row")
	for _, a := range []domain.Agent{c1, c2, g1, g2} {
		ts := terminatesTo(t, s, s1ID, a.ID)
		require.Len(t, ts, 1, nameOf[a.ID])
		assert.JSONEq(t, `{"reason":"terminated"}`, string(ts[0].Payload))
	}
	var heard []string
	for _, n := range noticesUntilQuiet(t, s, work) {
		heard = append(heard, nameOf[n.AgentID])
	}
	assert.ElementsMatch(t, []string{"p", "c1", "c2", "g1", "g2"}, heard, "one notice each")
	_ = ctx
}

// testOwnCloseWithNoChildrenWritesWhatItWrote: an actor with no child
// that closes itself writes its step and its own terminate and nothing
// more, and one notice, its own.
func testOwnCloseWithNoChildrenWritesWhatItWrote(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	sib := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	nameOf := map[string]string{p.ID: "p", sib.ID: "sib"}
	last := headOf(t, s, s1ID)
	work := watchWork(t, s)
	noticesUntilQuiet(t, s, work)
	closingCommit(t, s, p, nil, T0())
	got, rows := ledgerLines(t, s, s1ID, last, nameOf)
	require.Equal(t, []string{"step  p>", "message terminate p>p"}, got)
	assert.True(t, rows[len(rows)-1].ForkPoint)
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, sib.ID).Status, "a sibling is not a descendant")
	var heard []string
	for _, n := range noticesUntilQuiet(t, s, work) {
		heard = append(heard, nameOf[n.AgentID])
	}
	assert.Equal(t, []string{"p"}, heard)
}

// testASendToAChildInTheClosingCommitArrivesBeforeItsEnd: what the closing
// commit sends a live child is stored for it, and the child's terminate
// comes after it.
func testASendToAChildInTheClosingCommitArrivesBeforeItsEnd(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	k := bootAgent(t, s, kin(t, s, f, p, T0()), T0())
	closingCommit(t, s, p, []domain.Send{{To: domain.Address(k.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"goodbye"}`)}}, T0())
	due, err := s.PeekDue(context.Background(), k.ID, T0())
	require.NoError(t, err)
	require.Equal(t, []string{string(domain.KindPeerMsg), string(domain.KindTerminate)}, kinds(due), "the message, then the terminate")
	assert.Less(t, due[0].Seq, due[1].Seq)
}

// testOwnCloseAfterATerminateToAChildSendsNoSecond: a step that sends a
// terminate to one child and closes itself leaves that child one
// terminate (the sent one), the other child one (the kernel's).
func testOwnCloseAfterATerminateToAChildSendsNoSecond(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	k1 := bootAgent(t, s, kin(t, s, f, p, T0().Add(time.Second)), T0().Add(time.Second))
	k2 := bootAgent(t, s, kin(t, s, f, p, T0().Add(2*time.Second)), T0().Add(2*time.Second))
	g1 := kin(t, s, f, k1, T0().Add(3*time.Second))
	closingCommit(t, s, p, []domain.Send{domain.TerminateSend(k1.ID)}, T0().Add(4*time.Second))
	for _, a := range []domain.Agent{k1, k2, g1} {
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status)
		assert.Len(t, terminatesTo(t, s, s1ID, a.ID), 1, "exactly one terminate for %s", a.ID)
	}
}

// testOwnCloseByEndSessionSendsNoSecond: a root that ends its session and
// closes itself in one step: its live child and the other root each hold
// one terminate, and so do their descendants.
func testOwnCloseByEndSessionSendsNoSecond(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	kid := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	gk := kin(t, s, f, kid, T0())
	tw := kin(t, s, f, two, T0())
	closingCommit(t, s, one, []domain.Send{{To: domain.AddressEndSession, Type: string(domain.KindTerminate), Body: raw(`{"reason":"resolved"}`)}}, T0().Add(time.Second))
	for _, a := range []domain.Agent{two, kid, gk, tw} {
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status, a.ID)
		assert.Len(t, terminatesTo(t, s, s1ID, a.ID), 1, "exactly one terminate for %s", a.ID)
	}
	assert.Len(t, terminatesTo(t, s, s1ID, one.ID), 1, "the root's own")
}

// testAParkedChildIsClaimableForItsClose: a parked child is held from the
// due batch until a terminate is due; the closing commit makes it
// claimable, closing, and it closes.
func testAParkedChildIsClaimableForItsClose(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	k := bootAgent(t, s, kin(t, s, f, p, T0()), T0())
	c, ok, err := s.ClaimAgent(ctx, k.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: k.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, k.ID, c.Agent.Epoch))
	require.Equal(t, domain.AgentParked, agentRow(t, s, k.ID).Status)
	closingCommit(t, s, p, nil, T0().Add(time.Second))
	assert.Equal(t, domain.AgentClosing, agentRow(t, s, k.ID).Status)
	finishClose(t, s, k.ID, T0().Add(2*time.Second))
	assert.Equal(t, domain.AgentClosed, agentRow(t, s, k.ID).Status)
}

// testAChildMidTurnLandsItsCommitThenCloses: a child another node holds
// mid-turn when its parent closes itself: the child's own commit lands
// (its status asked, running, is absorbed by the terminate), it stays
// closing, and it then closes in a turn of its own.
func testAChildMidTurnLandsItsCommitThenCloses(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	k := bootAgent(t, s, kin(t, s, f, p, T0()), T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, k, "busy", T0()), T0())
	require.NoError(t, err)
	_ = seq
	kc, ok, err := s.ClaimAgent(ctx, k.ID, "node-b", ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	closingCommit(t, s, p, nil, T0())
	require.Equal(t, domain.AgentClosing, agentRow(t, s, k.ID).Status, "closing while another node holds it")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: k.ID, Epoch: kc.Agent.Epoch, Step: 1, Node: "node-b",
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(kc.Due), Status: domain.AgentRunning, Done: true}}, T0()), "its commit lands")
	assert.Equal(t, domain.AgentClosing, agentRow(t, s, k.ID).Status, "the status it asked is absorbed")
	require.NoError(t, s.ReleaseLease(ctx, k.ID, kc.Agent.Epoch))
	finishClose(t, s, k.ID, T0().Add(time.Second))
	assert.Equal(t, domain.AgentClosed, agentRow(t, s, k.ID).Status)
}

// testEveryRoadToClosingEndsTheSubtree: the kernel's terminate for a
// closing status, a terminate the step sent itself, and a terminate
// another actor sent that the step consumed: each ends the child, with
// the actor holding its one or two terminates as each road writes.
func testEveryRoadToClosingEndsTheSubtree(t *testing.T, s StepsStore) {
	ctx := context.Background()
	for _, road := range []string{"kernel", "self", "consumed"} {
		f := createForest(t, s, id("road"))
		one := bootAgent(t, s, f.one, T0())
		bootAgent(t, s, f.two, T0())
		p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
		k := bootAgent(t, s, kin(t, s, f, p, T0()), T0())
		g := kin(t, s, f, k, T0())
		var sends []domain.Send
		switch road {
		case "self":
			sends = []domain.Send{domain.TerminateSend(p.ID)}
		case "consumed":
			_, _, err := s.InsertMessage(ctx, domain.Message{ID: id("ext"), SessionID: f.session.ID, ToAgent: p.ID, Kind: domain.KindTerminate,
				Payload: raw(`{"reason":"terminated"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
			require.NoError(t, err)
		}
		closingCommit(t, s, p, sends, T0())
		assert.Equal(t, domain.AgentClosing, agentRow(t, s, p.ID).Status, road)
		for _, a := range []domain.Agent{k, g} {
			assert.Equal(t, domain.AgentClosing, agentRow(t, s, a.ID).Status, "%s: %s", road, a.ID)
			assert.Len(t, terminatesTo(t, s, f.session.ID, a.ID), 1, "%s: one terminate for %s", road, a.ID)
		}
		want := 1
		if road == "consumed" {
			want = 2 // the one sent, and the kernel's for the closing status
		}
		assert.Len(t, terminatesTo(t, s, f.session.ID, p.ID), want, "%s: the actor's own", road)
	}
}

// testTheSessionClosesWithItsLastDescendant: both roots close themselves
// with a live child; the session closes in the write that closes its last
// actor, and the outcome is the entry root's reason.
func testTheSessionClosesWithItsLastDescendant(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	k1 := kin(t, s, f, one, T0())
	k2 := kin(t, s, f, two, T0())
	closingCommit(t, s, one, nil, T0())
	closingCommit(t, s, two, nil, T0())
	order := []string{one.ID, two.ID, k1.ID, k2.ID}
	for i, a := range order {
		ses, err := s.GetSession(ctx, s1ID)
		require.NoError(t, err)
		require.Equal(t, domain.SessionRunning, ses.Status, "still running before %s closes", a)
		finishClose(t, s, a, T0().Add(time.Duration(i+1)*time.Second))
	}
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status, "closed with its last descendant")
	require.NotNil(t, ses.Outcome)
	assert.Equal(t, domain.EndReasonTerminated, ses.Outcome.EndReason, "the entry root's reason")
	assert.Equal(t, domain.OutcomeSucceeded, ses.Outcome.Status, "an ending with its parent is no failure of the session")
	for _, k := range []string{k1.ID, k2.ID} {
		assert.Zero(t, agentRow(t, s, k).FailedTurns, "no failed turn is counted for %s (the crash policy reads FailedTurns)", k)
	}
}

// testARefusedClosingCommitChangesNothingBelow: a closing commit the store
// refuses (a stale epoch) leaves every descendant as it was, with no
// terminate stored.
func testARefusedClosingCommitChangesNothingBelow(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())
	k := bootAgent(t, s, kin(t, s, f, p, T0()), T0())
	g := kin(t, s, f, k, T0())
	c, ok, err := s.ClaimAgent(ctx, p.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	last := headOf(t, s, s1ID)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch + 1, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosing, Done: true}}, T0())
	require.Error(t, err)
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, p.ID).Status)
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, k.ID).Status)
	assert.Equal(t, domain.AgentInitializing, agentRow(t, s, g.ID).Status)
	assert.Empty(t, terminatesTo(t, s, s1ID, k.ID))
	assert.Equal(t, last, headOf(t, s, s1ID), "nothing written")
}

// lastSend is the commit of the child k, closing, that sends text to to and
// closes itself: its last turn reporting upward.
func lastSend(t *testing.T, s StepsStore, k domain.Agent, to string, kind domain.MessageKind, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, k.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, domain.AgentClosing, c.Agent.Status)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: k.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true,
			Send: []domain.Send{{To: domain.Address(to), Type: string(kind), Body: raw(`{"text":"done"}`)}}}}, at),
		"a send to a closing or closed parent never refuses the commit")
}

// readingFixture is a parent and its child as the child's last turn meets
// them: the parent closing or closed and the child closing, built by an
// import (the cure makes the pair by a close; the rule for a send to
// either is the store's, the same before and after).
// storedFor is the messages of kind stored for agent in the session.
func storedFor(t *testing.T, s StepsStore, session, agent string, kind domain.MessageKind) int {
	t.Helper()
	n := 0
	for _, e := range messagesTo(t, s, session, agent) {
		if e.Kind == string(kind) {
			n++
		}
	}
	return n
}

func readingFixture(t *testing.T, s StepsStore, parentClosed bool) (importedForest, domain.Agent, domain.Agent) {
	t.Helper()
	src := createForest(t, s, id("rd"))
	one := bootAgent(t, s, src.one, T0())
	bootAgent(t, s, src.two, T0())
	p := bootAgent(t, s, kin(t, s, src, one, T0()), T0())
	k := bootAgent(t, s, kin(t, s, src, p, T0()), T0())
	closing, closed := []string{k.ID}, []string(nil)
	if parentClosed {
		closed = []string{p.ID}
	} else {
		closing = append(closing, p.ID)
	}
	imp := importForest(t, s, src, closing, closed, T0())
	return imp, agentRow(t, s, imp.ids[p.ID]), agentRow(t, s, imp.ids[k.ID])
}

// testAChildsLastSendToAClosingParentBounces: the child's last turn, with
// its parent closing, reports to it: nothing is stored for the parent, and
// the child gets the undeliverable (reason closed).
func testAChildsLastSendToAClosingParentBounces(t *testing.T, s StepsStore) {
	imp, p, k := readingFixture(t, s, false)
	sid := imp.forest.session.ID
	events := storedFor(t, s, sid, p.ID, domain.KindChildEvent)
	lastSend(t, s, k, p.ID, domain.KindPeerMsg, T0())
	assert.Zero(t, storedFor(t, s, sid, p.ID, domain.KindPeerMsg), "the report is not stored for the closing parent")
	assert.Equal(t, events+1, storedFor(t, s, sid, p.ID, domain.KindChildEvent), "the binder still delivers the child's close to a closing parent")
	b := bounces(t, s, sid, k.ID)
	require.Len(t, b, 1, "the child hears it did not arrive")
	u, err := domain.ParseUndeliverable(b[0].Payload)
	require.NoError(t, err)
	assert.Equal(t, domain.UndeliverableClosed, u.Reason)
	assert.Equal(t, domain.AgentClosed, agentRow(t, s, k.ID).Status)
}

// testAChildsLastSendToAClosedParentBounces: the same when the parent has
// already closed.
func testAChildsLastSendToAClosedParentBounces(t *testing.T, s StepsStore) {
	imp, p, k := readingFixture(t, s, true)
	sid := imp.forest.session.ID
	before := len(messagesTo(t, s, sid, p.ID))
	lastSend(t, s, k, p.ID, domain.KindPeerMsg, T0().Add(time.Second))
	assert.Len(t, messagesTo(t, s, sid, p.ID), before, "nothing is stored for the closed parent: no report, and the binder skips a closed target")
	b := bounces(t, s, sid, k.ID)
	require.Len(t, b, 1)
	u, err := domain.ParseUndeliverable(b[0].Payload)
	require.NoError(t, err)
	assert.Equal(t, domain.UndeliverableClosed, u.Reason)
}

// testAParentsHeldCallAnsweredByAClosingChildIsNotStored: a parent holding
// a call on its child closes; the child, closing, answers in its last
// turn: the answer is not stored for the parent (closing or closed), the
// child closes without waiting on it, and the parent's own close drops the
// hold with the actor, the hold being its state alone.
func testAParentsHeldCallAnsweredByAClosingChildIsNotStored(t *testing.T, s StepsStore) {
	for _, parentClosed := range []bool{false, true} {
		imp, p, k := readingFixture(t, s, parentClosed)
		sid := imp.forest.session.ID
		lastSend(t, s, k, p.ID, domain.KindChildReport, T0())
		assert.Zero(t, storedFor(t, s, sid, p.ID, domain.KindChildReport), "the answer is not stored (parent closed: %v)", parentClosed)
		assert.Equal(t, domain.AgentClosed, agentRow(t, s, k.ID).Status, "the child closes without its parent")
		if !parentClosed {
			finishClose(t, s, p.ID, T0().Add(time.Second))
			assert.Equal(t, domain.AgentClosed, agentRow(t, s, p.ID).Status)
		}
	}
}

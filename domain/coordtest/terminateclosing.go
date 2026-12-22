package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An actor's own close and its children (docs/model.md §2.2, §2.8): an
// actor that commits closing itself, by whatever road, ends its live
// descendants in the same commit, as a terminate does: each moves to
// closing with the kernel's terminate, and closes in a turn of its own.
// The kernel's other closes (the sweeper, an operator's terminate or
// kill, the session's terminate) walk the same subtree. An import can
// still present a live actor under a closing or closed one; the scenarios
// below that walk through such an actor build it by an import.

// terminateClosingScenarios are these contract scenarios, in the Steps group.
var terminateClosingScenarios = map[string]func(*testing.T, StepsStore){
	"AnActorsOwnCloseEndsItsSubtree":                                testAnActorsOwnCloseEndsItsSubtree,
	"TheKernelsClosesReachThroughAClosedActor":                      testTheKernelsClosesReachThroughAClosedActor,
	"ATerminateToAClosingOrClosedChildEndsItsLiveDescendants":       testATerminateToAClosingOrClosedChildEndsItsLiveDescendants,
	"TerminatesToClosedAndLiveChildrenCloseInTheOrderSent":          testTerminatesToClosedAndLiveChildrenCloseInTheOrderSent,
	"ATerminateToAClosingOrClosedChildWithNothingLiveWritesNothing": testATerminateToAClosingOrClosedChildWithNothingLiveWritesNothing,
	"ACommitsTerminateToAParkedChildMakesItClosingInTheSameWrite":   testACommitsTerminateToAParkedChildMakesItClosingInTheSameWrite,
	"AParkingCommitsTerminateToItselfIsClaimedToClose":              testAParkingCommitsTerminateToItselfIsClaimedToClose,
}

// kin spawns a child of parent at at, as the spawn tool does: the default
// child's idle, a lifetime of six hours. The parent is claimed for the
// commit and released.
func kin(t *testing.T, s StepsStore, f forest, parent domain.Agent, at time.Time) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok, "%s is claimed to spawn", parent.ID)
	child := kinSpec(f, parent, at)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{kinSend(f, parent, child, at)}}}, at))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	return got
}

// kinSpec is a fresh child row of parent, spawned at at.
func kinSpec(f forest, parent domain.Agent, at time.Time) domain.Agent {
	return domain.Agent{ID: id("kin"), SessionID: f.session.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(6 * time.Hour), CreatedAt: at,
		Idle: domain.ChildLifetime(domain.DefaultLifetime()).Idle}
}

// kinSend is the spawn of child by parent, its boot due at at.
func kinSend(f forest, parent, child domain.Agent, at time.Time) domain.Send {
	return domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: parent.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: at, CreatedAt: at})
}

// closeItself commits a's own closing (running to closing: the kernel's
// terminate to it, due at once), and with closed its close turn too.
func closeItself(t *testing.T, s StepsStore, a string, at time.Time, closed bool) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosing, Done: true}}, at))
	require.NoError(t, s.ReleaseLease(ctx, a, c.Agent.Epoch))
	if !closed {
		return
	}
	c, ok, err = s.ClaimAgent(ctx, a, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok, "%s is claimed to close", a)
	require.Equal(t, domain.AgentClosing, c.Agent.Status)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, at))
}

// statuses is each named actor's status.
func statuses(t *testing.T, s StepsStore, names map[string]string) map[string]domain.AgentStatus {
	t.Helper()
	out := map[string]domain.AgentStatus{}
	for name, id := range names {
		a, err := s.GetAgent(context.Background(), id)
		require.NoError(t, err)
		out[name] = a.Status
	}
	return out
}

// testAnActorsOwnCloseEndsItsSubtree: an actor that spawns a child in one
// step of a turn and another in the step that commits its own closing
// ends both with itself: the first is closing at that commit, with the
// kernel's terminate after its boot, and so is the one born in the closing
// commit itself. Their close turns are their own: each is claimed for it,
// commits closed, and the session, whose roots live, still runs. The
// closed actor's close turn reaches nothing more (the children are
// already closing), and the sweeper has nothing to close for idle.
func testAnActorsOwnCloseEndsItsSubtree(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	p := bootAgent(t, s, kin(t, s, f, one, T0()), T0())

	c, ok, err := s.ClaimAgent(ctx, p.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	early, late := kinSpec(f, p, T0()), kinSpec(f, p, T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{kinSend(f, p, early, T0())}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing, Done: true, Send: []domain.Send{kinSend(f, p, late, T0())}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, p.ID, c.Agent.Epoch))
	names := map[string]string{"p": p.ID, "early": early.ID, "late": late.ID}
	assert.Equal(t, map[string]domain.AgentStatus{"p": domain.AgentClosing, "early": domain.AgentClosing, "late": domain.AgentClosing},
		statuses(t, s, names), "its own closing ends its subtree, the child born in that commit among it")
	for _, k := range []string{early.ID, late.ID} {
		due, err := s.PeekDue(ctx, k, T0())
		require.NoError(t, err)
		require.Equal(t, []string{string(domain.KindBoot), string(domain.KindTerminate)}, kinds(due), "%s has its boot, then the kernel's terminate", k)
		assert.JSONEq(t, `{"reason":"terminated"}`, string(due[1].Payload))
		assert.Equal(t, k, due[1].FromAgent, "from itself to itself")
		assert.Equal(t, fmt.Sprintf("terminate-%s-%d", k, due[1].Seq), due[1].ID)
	}

	// its close turn closes it; they are as they were, closing
	c, ok, err = s.ClaimAgent(ctx, p.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0()))
	assert.Equal(t, map[string]domain.AgentStatus{"p": domain.AgentClosed, "early": domain.AgentClosing, "late": domain.AgentClosing},
		statuses(t, s, names))

	// each closes in a turn of its own, not a kill: the epoch does not move
	for _, k := range []string{early.ID, late.ID} {
		before := agentRow(t, s, k).Epoch
		cc, ok, err := s.ClaimAgent(ctx, k, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok, "%s is claimable for its last turn", k)
		assert.Equal(t, domain.AgentClosing, cc.Agent.Status)
		assert.Equal(t, before+1, cc.Agent.Epoch, "a last turn, never a kill: the claim's epoch, no bump from the close")
		assert.Contains(t, kinds(cc.Due), string(domain.KindTerminate))
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: k, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentClosed, Done: true}}, T0()))
	}
	assert.Equal(t, map[string]domain.AgentStatus{"p": domain.AgentClosed, "early": domain.AgentClosed, "late": domain.AgentClosed}, statuses(t, s, names))
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, ses.Status, "the roots live")
	res, err := s.Sweep(ctx, T0().Add(domain.DefaultChildIdle+time.Second))
	require.NoError(t, err)
	assert.Equal(t, 0, res.Terminated, "nothing of the subtree is live for the sweeper")
}

// testTheKernelsClosesReachThroughAClosedActor: the live child of an actor
// that closed itself is reached by the operator's terminate of that closed
// actor, by the session's terminate, and by a kill of an ancestor: each
// walks the subtree through the closed actor.
func testTheKernelsClosesReachThroughAClosedActor(t *testing.T, s StepsStore) {
	ctx := context.Background()
	build := func(session string) (forest, domain.Agent, domain.Agent) {
		// a closed actor with a live child is a state only an import makes
		src := createForest(t, s, session)
		one := bootAgent(t, s, src.one, T0())
		bootAgent(t, s, src.two, T0())
		p := bootAgent(t, s, kin(t, s, src, one, T0()), T0())
		g := kin(t, s, src, p, T0())
		imp := importForest(t, s, src, nil, []string{p.ID}, T0())
		p, g = agentRow(t, s, imp.ids[p.ID]), agentRow(t, s, imp.ids[g.ID])
		require.Equal(t, domain.AgentClosed, p.Status)
		require.Equal(t, domain.AgentInitializing, g.Status)
		return imp.forest, p, g
	}
	status := func(id string) domain.AgentStatus {
		a, err := s.GetAgent(ctx, id)
		require.NoError(t, err)
		return a.Status
	}

	_, p, g := build(s1ID)
	n, err := s.TerminateSubtree(ctx, p.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the operator's terminate of the closed actor")
	assert.Equal(t, domain.AgentClosing, status(g.ID))
	assert.Equal(t, domain.AgentClosed, status(p.ID))

	f, _, g := build(s2ID)
	_, err = s.TerminateSession(ctx, f.session.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, status(g.ID), "the session's terminate")

	f, p, g = build(s3ID)
	n, err = s.KillSubtree(ctx, f.one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the kill of the root: the root and the grandchild")
	assert.Equal(t, domain.AgentClosed, status(g.ID))
	assert.Equal(t, domain.AgentClosed, status(p.ID))
}

// testATerminateToAClosingOrClosedChildEndsItsLiveDescendants: a parent's
// terminate to a child that is closing, and to one that is closed, each
// with an initializing and a running child of its own, the running one
// with an initializing child, ends the whole live subtree under each: every
// live descendant is closing, with the kernel's terminate of its own (its
// id its seq, reason terminated) in subtree order, a work notice each, and
// nothing else. The terminate itself is not stored for the target, takes
// no index of the parent's own ledger and bounces nothing; the target is
// as it was and hears nothing; an actor closed on the way (a grandchild that
// closed itself) is walked through, its live child reached; actors outside
// the two subtrees are untouched.
func testATerminateToAClosingOrClosedChildEndsItsLiveDescendants(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	tick := T0()
	at := func() time.Time { tick = tick.Add(time.Second); return tick }
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	// under pc, closing: gci initializing, gcr running with ggc initializing,
	// gcx closed with ggx initializing; under pd, closed: gdi initializing,
	// gdr running with ggd initializing; sib, a running child outside both
	pc := bootAgent(t, s, kin(t, s, f, one, at()), tick)
	pd := bootAgent(t, s, kin(t, s, f, one, at()), tick)
	sib := bootAgent(t, s, kin(t, s, f, one, at()), tick)
	gci := kin(t, s, f, pc, at())
	gcr := bootAgent(t, s, kin(t, s, f, pc, at()), tick)
	gcx := bootAgent(t, s, kin(t, s, f, pc, at()), tick)
	gdi := kin(t, s, f, pd, at())
	gdr := bootAgent(t, s, kin(t, s, f, pd, at()), tick)
	ggc := kin(t, s, f, gcr, at())
	ggx := kin(t, s, f, gcx, at())
	ggd := kin(t, s, f, gdr, at())
	// live actors under a closing and under closed ones: an import's state
	imp := importForest(t, s, f, []string{pc.ID}, []string{gcx.ID, pd.ID}, at())
	f = imp.forest
	mapped := func(a domain.Agent) domain.Agent { return agentRow(t, s, imp.ids[a.ID]) }
	one, two, sib, pc, pd = mapped(one), mapped(two), mapped(sib), mapped(pc), mapped(pd)
	gci, gcr, gcx, gdi, gdr = mapped(gci), mapped(gcr), mapped(gcx), mapped(gdi), mapped(gdr)
	ggc, ggx, ggd = mapped(ggc), mapped(ggx), mapped(ggd)
	names := map[string]string{"one": one.ID, "two": two.ID, "sib": sib.ID, "pc": pc.ID, "pd": pd.ID,
		"gci": gci.ID, "gcr": gcr.ID, "gcx": gcx.ID, "ggc": ggc.ID, "ggx": ggx.ID, "gdi": gdi.ID, "gdr": gdr.ID, "ggd": ggd.ID}
	nameOf := map[string]string{}
	for n, id := range names {
		nameOf[id] = n
	}
	before := statuses(t, s, names)
	require.Equal(t, map[string]domain.AgentStatus{"one": domain.AgentRunning, "two": domain.AgentRunning, "sib": domain.AgentRunning,
		"pc": domain.AgentClosing, "pd": domain.AgentClosed, "gci": domain.AgentInitializing, "gcr": domain.AgentRunning,
		"gcx": domain.AgentClosed, "ggc": domain.AgentInitializing, "ggx": domain.AgentInitializing, "gdi": domain.AgentInitializing,
		"gdr": domain.AgentRunning, "ggd": domain.AgentInitializing}, before, "the forest before the terminate")
	pcDue, err := s.PeekDue(ctx, pc.ID, tick.Add(time.Hour))
	require.NoError(t, err)
	toTargets := len(messagesTo(t, s, f.session.ID, pc.ID)) + len(messagesTo(t, s, f.session.ID, pd.ID))

	now := at()
	c, _ := claimed(t, s, f, one, "end them", now)
	all, err := s.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	last := all[len(all)-1].Pos
	head := c.Agent.LedgerHead
	work := watchWork(t, s)
	noticesUntilQuiet(t, s, work) // what earlier writes notified
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{domain.TerminateSend(pc.ID), domain.TerminateSend(pd.ID)}}}, now))

	// every live descendant of either is closing; the rest as they were
	want := map[string]domain.AgentStatus{}
	for n, st := range before {
		want[n] = st
	}
	live := []string{"gci", "gcr", "ggc", "ggx", "gdi", "gdr", "ggd"}
	for _, n := range live {
		want[n] = domain.AgentClosing
	}
	assert.Equal(t, want, statuses(t, s, names))

	// the rows the commit wrote: the consumed messages (pd's close among
	// them), the step, then the
	// kernel's terminate of each live descendant, pc's subtree before pd's,
	// level by level, oldest first
	rows, err := s.LedgerSince(ctx, f.session.ID, last, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range rows {
		var payload string
		if e.Entry != domain.EntryStep { // a step's row carries its step, not a payload
			var v any
			require.NoError(t, json.Unmarshal(e.Payload, &v))
			b, err := json.Marshal(v) // one spelling: Postgres's jsonb respaces and reorders
			require.NoError(t, err)
			payload = string(b)
		}
		for id, n := range nameOf {
			payload = strings.ReplaceAll(payload, `"`+id+`"`, `"`+n+`"`)
		}
		got = append(got, fmt.Sprintf("%s %s %s>%s %s", e.Entry, e.Kind, nameOf[e.FromAgent], nameOf[e.ToAgent], payload))
	}
	terminate := func(n string) string { return "message terminate " + n + ">" + n + ` {"reason":"terminated"}` }
	assert.Equal(t, []string{
		`processed child_event pd>one {"child":"pd","event":"closed","status":"closed","template":"care:researcher:1"}`,
		`processed user_msg >one {"text":"end them"}`,
		"step  one> ",
		terminate("gci"), terminate("gcr"), terminate("ggc"), terminate("ggx"),
		terminate("gdi"), terminate("gdr"), terminate("ggd"),
	}, got)
	// one write: the step and the closes it caused end at the last close's
	// row, the only one a fork may be taken at
	var ends []string
	for i, e := range rows {
		if e.ForkPoint {
			ends = append(ends, got[i])
		}
	}
	assert.Equal(t, []string{terminate("ggd")}, ends, "the commit is one write, its end the last close")
	for _, n := range live {
		due, err := s.PeekDue(ctx, names[n], now)
		require.NoError(t, err)
		require.NotEmpty(t, due, n)
		m := due[len(due)-1]
		assert.Equal(t, domain.KindTerminate, m.Kind, n)
		assert.Equal(t, fmt.Sprintf("terminate-%s-%d", names[n], m.Seq), m.ID, "%s: the kernel's terminate, its id its seq", n)
	}

	// the terminate itself: not stored, no index of the sender's, no bounce
	assert.Len(t, append(messagesTo(t, s, f.session.ID, pc.ID), messagesTo(t, s, f.session.ID, pd.ID)...), toTargets, "nothing stored for either target")
	assert.Empty(t, bounces(t, s, f.session.ID, one.ID), "a terminate bounces nothing")
	own, err := s.ActorLedger(ctx, f.session.ID, one.ID, head+1, 0, false)
	require.NoError(t, err)
	var entries []string
	for _, e := range own {
		entries = append(entries, string(e.Kind)+" "+e.Type)
	}
	assert.Equal(t, []string{"received child_event", "received user_msg", "recorded step"}, entries, "the sender's own ledger: what it took and its step, no send")
	got2, err := s.PeekDue(ctx, pc.ID, tick.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, kinds(pcDue), kinds(got2), "the closing target's inbox as it was")

	// a notice for each live descendant, once, and for no one else
	var heard []string
	for _, n := range noticesUntilQuiet(t, s, work) {
		heard = append(heard, nameOf[n.AgentID])
	}
	assert.ElementsMatch(t, live, heard)
}

// testTerminatesToClosedAndLiveChildrenCloseInTheOrderSent: one commit's
// terminate to a closed child, then to a live one, closes their subtrees
// in the order sent: the live child's terminate is stored for it (its
// row among the step's sends), then the closed child's live child gets
// the kernel's terminate, then the live child's.
func testTerminatesToClosedAndLiveChildrenCloseInTheOrderSent(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	gone := bootAgent(t, s, kin(t, s, f, one, T0().Add(time.Second)), T0().Add(time.Second))
	here := bootAgent(t, s, kin(t, s, f, one, T0().Add(2*time.Second)), T0().Add(2*time.Second))
	g1 := kin(t, s, f, gone, T0().Add(3*time.Second))
	g2 := kin(t, s, f, here, T0().Add(4*time.Second))
	imp := importForest(t, s, f, nil, []string{gone.ID}, T0().Add(5*time.Second))
	f = imp.forest
	one, gone, here = agentRow(t, s, imp.ids[one.ID]), agentRow(t, s, imp.ids[gone.ID]), agentRow(t, s, imp.ids[here.ID])
	g1, g2 = agentRow(t, s, imp.ids[g1.ID]), agentRow(t, s, imp.ids[g2.ID])
	nameOf := map[string]string{one.ID: "one", gone.ID: "gone", here.ID: "here", g1.ID: "g1", g2.ID: "g2"}

	now := T0().Add(6 * time.Second)
	c, _ := claimed(t, s, f, one, "end them", now)
	all, err := s.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	last := all[len(all)-1].Pos
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{domain.TerminateSend(gone.ID), domain.TerminateSend(here.ID)}}}, now))
	rows, err := s.LedgerSince(ctx, f.session.ID, last, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range rows {
		if e.Entry == "message" {
			got = append(got, fmt.Sprintf("%s %s>%s", e.Kind, nameOf[e.FromAgent], nameOf[e.ToAgent]))
		}
	}
	assert.Equal(t, []string{"terminate one>here", "terminate g1>g1", "terminate g2>g2"}, got)
	st := statuses(t, s, map[string]string{"gone": gone.ID, "here": here.ID, "g1": g1.ID, "g2": g2.ID})
	assert.Equal(t, map[string]domain.AgentStatus{"gone": domain.AgentClosed, "here": domain.AgentClosing, "g1": domain.AgentClosing, "g2": domain.AgentClosing}, st)
}

// testATerminateToAClosingOrClosedChildWithNothingLiveWritesNothing: a
// parent's terminate to a closed child and to a closing one, neither with a
// live descendant (the closed one's only child closed too), writes nothing
// for them: the commit's rows are what it consumed and its step, no
// kernel terminate, no bounce, no notice to anyone, the sender's own
// ledger what it took and its step, every status as it was.
func testATerminateToAClosingOrClosedChildWithNothingLiveWritesNothing(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	pd := bootAgent(t, s, kin(t, s, f, one, T0().Add(time.Second)), T0().Add(time.Second))
	pc := bootAgent(t, s, kin(t, s, f, one, T0().Add(2*time.Second)), T0().Add(2*time.Second))
	gd := bootAgent(t, s, kin(t, s, f, pd, T0().Add(3*time.Second)), T0().Add(3*time.Second))
	closeItself(t, s, gd.ID, T0().Add(4*time.Second), true)
	closeItself(t, s, pd.ID, T0().Add(5*time.Second), true)
	closeItself(t, s, pc.ID, T0().Add(6*time.Second), false)
	names := map[string]string{"one": one.ID, "two": f.two.ID, "pd": pd.ID, "pc": pc.ID, "gd": gd.ID}
	nameOf := map[string]string{}
	for n, id := range names {
		nameOf[id] = n
	}
	before := statuses(t, s, names)
	require.Equal(t, map[string]domain.AgentStatus{"one": domain.AgentRunning, "two": domain.AgentRunning,
		"pd": domain.AgentClosed, "pc": domain.AgentClosing, "gd": domain.AgentClosed}, before)
	pcDue, err := s.PeekDue(ctx, pc.ID, T0().Add(time.Hour))
	require.NoError(t, err)

	now := T0().Add(7 * time.Second)
	c, _ := claimed(t, s, f, one, "end them", now)
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	last := all[len(all)-1].Pos
	head := c.Agent.LedgerHead
	work := watchWork(t, s)
	noticesUntilQuiet(t, s, work) // what earlier writes notified
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{domain.TerminateSend(pd.ID), domain.TerminateSend(pc.ID)}}}, now))

	rows, err := s.LedgerSince(ctx, s1ID, last, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range rows {
		got = append(got, fmt.Sprintf("%s %s %s>%s", e.Entry, e.Kind, nameOf[e.FromAgent], nameOf[e.ToAgent]))
	}
	assert.Equal(t, []string{"processed child_event pd>one", "processed user_msg >one", "step  one>"}, got,
		"what it consumed and its step, nothing more")
	assert.True(t, rows[len(rows)-1].ForkPoint, "the step's row ends the write")
	assert.Equal(t, before, statuses(t, s, names), "every status as it was")
	assert.Empty(t, bounces(t, s, s1ID, one.ID), "no bounce")
	own, err := s.ActorLedger(ctx, s1ID, one.ID, head+1, 0, false)
	require.NoError(t, err)
	var entries []string
	for _, e := range own {
		entries = append(entries, string(e.Kind)+" "+e.Type)
	}
	assert.Equal(t, []string{"received child_event", "received user_msg", "recorded step"}, entries)
	got2, err := s.PeekDue(ctx, pc.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, kinds(pcDue), kinds(got2), "the closing target's inbox as it was")
	assert.Empty(t, noticesUntilQuiet(t, s, work), "no notice to anyone")
}

// noticesUntilQuiet is every work notice on ch ahead of a sentinel's (as
// assertQuiet's: a session of its own, whose two boots notify after
// whatever was written before them), the sentinel's own left out.
func noticesUntilQuiet(t *testing.T, s quieter, ch <-chan domain.WorkNotice) []domain.WorkNotice {
	t.Helper()
	f := createForest(t, s, id("quiet"))
	owed := map[string]bool{f.one.ID: true, f.two.ID: true}
	var out []domain.WorkNotice
	timeout := time.After(10 * time.Second)
	for len(owed) > 0 {
		select {
		case n, ok := <-ch:
			require.True(t, ok, "channel closed early")
			if owed[n.AgentID] {
				delete(owed, n.AgentID)
				continue
			}
			out = append(out, n)
		case <-timeout:
			require.Failf(t, "timeout", "no notice from the sentinel %v", owed)
		}
	}
	for _, a := range []domain.Agent{f.one, f.two} {
		_, ok, err := s.ClaimAgent(context.Background(), a.ID, "quiet-node", 1000*time.Hour, T0())
		require.NoError(t, err)
		require.True(t, ok, "the sentinel is claimed")
	}
	return out
}

// A commit's terminate send to a parked child makes the child closing in
// the commit's own write, as an operator's terminate (TerminateSubtree) and
// a session's (TerminateSession) do for a parked actor: no claim of a parked
// actor waits on the terminate message for its close.
func testACommitsTerminateToAParkedChildMakesItClosingInTheSameWrite(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := bootAgent(t, s, kin(t, s, f, one, T0().Add(time.Second)), T0().Add(time.Second))
	// the child parks: a final step setting the status, with its park event
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)})}}}, T0().Add(2*time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
	require.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status)

	// the parent's commit sends it a terminate
	pc, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(3*time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: pc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(pc.Due), Done: true,
		Send: []domain.Send{{To: domain.Address(child.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"done"}`)}}}}, T0().Add(3*time.Second)))
	assert.Equal(t, domain.AgentClosing, agentRow(t, s, child.ID).Status, "closing in the commit's own write")
}

// A commit that parks its actor and sends the actor a terminate leaves it
// parked with the terminate due: a terminate that is only a message, which
// domain.ParkHolds' terminate clause lets a claim take, to close.
func testAParkingCommitsTerminateToItselfIsClaimedToClose(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)}),
			{To: domain.Address(one.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"done"}`)}}}}, T0().Add(time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Equal(t, domain.AgentParked, agentRow(t, s, one.ID).Status, "still parked: the terminate is a message")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, []string{string(domain.KindTerminate)}, kinds(due))
	cc, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(2*time.Second))
	require.NoError(t, err)
	assert.True(t, ok, "the due terminate claims the parked actor, to close")
	assert.Contains(t, kinds(cc.Due), string(domain.KindTerminate))
}

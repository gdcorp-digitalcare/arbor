package runtime

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The wake path's promise for a closing actor (docs/wake-path.md §9, the
// closing rows C1 to C9 and windows W21 to W23). The explorer's table
// (wakeexplore_test.go) never made an actor closing: no ordering had a
// terminate, so it was silent about the one status a defect lived in twice
// (a message accepted for a closed actor and never consumed, 2026-11-05; a
// closing actor with due work under a live lease). These orderings are an
// added set, with a count of their own (wpClosingCount), so the proof of the
// first set stays as it was: the same explorer, the same oracle and the same
// assertions run them, a terminate being an event.
//
// What a terminate is, read off the code. TerminateSubtree (store) moves the
// actor to closing and inserts one terminate message due at once, with one
// work notice (hint: the lease holder), whatever the actor's status was but
// closing or closed. The wake policy always accepts it, a parked actor
// included (domain.ParkHolds). A running turn never takes it (the drain
// stops before it); the claim it brings runs the close: the behavior is
// handed the terminate with every message due, and its step moves the actor
// to closed, which releases the lease and marks whatever is left in the inbox
// processed (a message not yet due too). A post after the terminate is
// refused in the insert (conflict.agent_closed, detail closing; closed: the
// code alone). So a terminate rides the wake path as any message due at once
// does, and the oracle reads it as one (wpTranslate), with the rows the
// close adds (wpCompose's closed flag; the C-rows of the table below).

const (
	wpTerminate        = "terminate"         // TerminateSubtree of the actor, its notice delivered
	wpTerminateDropped = "terminate-dropped" // the same, its notice lost (e2)
	wpPostRefused      = "post-refused"      // a post to the actor after the terminate: refused in the insert

	// the parent's close reaching the child under test (wpChildOrderings):
	// TerminateSubtree of the parent (an operator's terminate, a session's
	// end, the sweeper's), and the parent's own step moving it to closing,
	// which ends its live descendants in the same commit (K-5); each with
	// the notices of its write delivered or lost
	wpParentTerminate        = "parent-terminate"
	wpParentTerminateDropped = "parent-terminate-dropped"
	wpParentCloses           = "parent-closes"
	wpParentClosesDropped    = "parent-closes-dropped"

	// wpTwoStep: the positive hold, the setup's turn with two steps, held in
	// its first: what lands while it is held meets the runtime's drain before
	// the second (a running turn merges what came before a terminate and never
	// the terminate: model.md §2.3)
	wpTwoStep = "two-step"
)

// wpReceive is one Receive the behavior was handed: the turn's epoch, the
// actor's status as the turn saw it, the node that holds the lease, the
// clock, and the terminate in its batch (its seq; 0 none).
type wpReceive struct {
	agent     string
	epoch     int64
	status    domain.AgentStatus
	failed    int // the actor's failed turns as the activation shows them
	node      string
	at        time.Time
	terminate int64
}

// wpTranslate is the event the oracle reads a closing event as: a terminate
// is a message due at once whose notice always wakes (the policy never
// declines it), so it is a msg; for an actor that is parked (a cap's stop
// and the park policies) the rows are the unpark's, which the terminate
// shares: a parked actor is claimed only for one of them (domain.ParkHolds).
func wpTranslate(config, ev string) string {
	parked := config == wpParked || config == wpWatchdogParked || config == wpStopped
	switch ev {
	case wpTerminate:
		if parked {
			return wpUnpark
		}
		return wpMsg
	case wpTerminateDropped:
		if parked {
			return wpUnparkDropped
		}
		return wpMsgDropped
	}
	return ev
}

// wpAsTerminate is the event a parent's close is to its child: a terminate
// of its own, in a write the child did not make (one write closing the
// subtree top-down, each actor its terminate message and its notice, hinted
// at its own lease holder: memory transitionAt), so the child rides the
// terminate's rows; any other event is itself.
func wpAsTerminate(ev string) string {
	switch ev {
	case wpParentTerminate, wpParentCloses:
		return wpTerminate
	case wpParentTerminateDropped, wpParentClosesDropped:
		return wpTerminateDropped
	}
	return ev
}

// wpClosingTable holds the rows where a terminate differs from the message
// or the unpark wpTranslate reads it as, keyed by the closing event itself
// (docs/wake-path.md §9, C4): the terminate moves a parked actor to closing,
// and a closing actor is not parked, so idleFor holds it the full H where it
// held the parked one for zero.
var wpClosingTable = map[wpKey]wpEntry{
	{wsFW, wpCrashAgain, wpTerminate}: ent("§4 F released is N; N/e1 → G → T: a terminate claims during the wait (K-40, W24; as for a park, ParkHolds)",
		wpNow, lingerStarted),
	{wsFW, wpCrashAgain, wpTerminateDropped}: ent("§4 N/e2: the poll claims a terminate during the wait (K-40, W24)",
		wpPoll, nil, "W8"),
	{wsAAsked, wpParked, wpTerminate}: ent("§9 C4: the terminate makes the parked actor closing, held the full H (ParkHolds false); the hold's select reads the notice's wake and asks again",
		wpNow, residentIn(domain.ResidentPhaseAsking)),
	{wsAAsked, wpParked, wpTerminateDropped}: ent("§9 C4: the terminate makes the parked actor closing, held the full H where the parked one was held for zero; its notice lost, nothing reads the inbox until the hold's end (W1)",
		wpHoldThenPoll, nil, "W1"),
}

// wpLookup is the oracle's row for a key, the closing table's first for a
// terminate.
func wpLookup(key wpKey, evName string) (wpEntry, bool) {
	if evName == wpTerminate || evName == wpTerminateDropped {
		if e, ok := wpClosingTable[wpKey{key.state, key.config, evName}]; ok {
			return e, true
		}
	}
	e, ok := wpTable[key]
	return e, ok
}

// wpClosingBefore are the events that may come before a terminate (a post
// after it is refused, so a message-carrying event never follows one but the
// post that is refused); wpClosingAfter those that may come after.
var (
	wpClosingBefore = []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpOtherSendDue, wpPollOtherNode, wpWatchLost, wpWatchRestored}
	wpClosingAfter  = []string{wpPostRefused, wpPollTick, wpOwnTimerDue, wpPollOtherNode, wpWatchLost, wpWatchRestored}
	wpTerminates    = []string{wpTerminate, wpTerminateDropped}
)

// wpClosingSet is a point and configuration with the sequences run there.
type wpClosingSet struct {
	point, config string
	events        [][]string
}

// wpClosingOrderings is every ordering of the closing set: the first
// set's points and holds with a terminate among their events (depth 1 and 2
// whole, depth 3 a message or poll, the terminate, and a post or a poll);
// the parked actor; and the fault configurations the terminate meets.
func wpClosingOrderings() []wpOrdering {
	var sets []wpClosingSet
	one := func(point, config string, evs ...[]string) {
		sets = append(sets, wpClosingSet{point: point, config: config, events: evs})
	}
	for _, c := range wpConfigs {
		for _, cfg := range c.configs {
			var evs [][]string
			for _, t := range wpTerminates {
				evs = append(evs, []string{t})
				for _, b := range wpClosingAfter {
					evs = append(evs, []string{t, b})
				}
				for _, a := range wpClosingBefore {
					evs = append(evs, []string{a, t})
				}
				for _, a := range []string{wpMsg, wpMsgDropped, wpOwnTimerDue, wpPollOtherNode} {
					for _, b := range []string{wpPostRefused, wpPollTick, wpPollOtherNode} {
						evs = append(evs, []string{a, t, b})
					}
				}
			}
			one(c.point, cfg, evs...)
		}
	}
	// a parked actor: a terminate claims it as an unpark does (ParkHolds)
	for _, p := range []struct{ point, config string }{
		{wpAsking, wpParked}, {wpLeaving, wpParked}, {wpUnregistered, wpParked}, {wpAsked, wpParked},
		{wpAsking, wpWatchdogParked}, {wpLeaving, wpWatchdogParked}, {wpUnregistered, wpWatchdogParked},
	} {
		one(p.point, p.config, []string{wpTerminate}, []string{wpTerminate, wpPostRefused})
	}
	one(wpAsked, wpParked, []string{wpTerminateDropped}, []string{wpTerminateDropped, wpPostRefused})
	one(wpForgotten, wpStopped, []string{wpTerminate}, []string{wpTerminate, wpPostRefused},
		[]string{wpTerminateDropped}, []string{wpTerminateDropped, wpPostRefused}, []string{wpTerminateDropped, wpPollTick})
	// the faults of the first set: the terminate is crossed with the events
	// the fault's rows have (a terminate alone, lost, then a post, then a poll)
	four := [][]string{{wpTerminate}, {wpTerminateDropped}, {wpTerminate, wpPostRefused}, {wpTerminateDropped, wpPollTick}}
	for _, p := range []string{wpLeaving, wpUnregistered, wpReleased} {
		one(p, wpReleaseFails, four...)
	}
	for _, cfg := range []string{wpWatchdog, wpWatchdogFirst} {
		one(wpForgotten, cfg, four...)
	}
	for _, cfg := range []string{wpCrash, wpCrashFirst, wpCrashAgain} {
		one(wpForgotten, cfg, []string{wpTerminate}, []string{wpTerminateDropped}, []string{wpTerminate, wpPostRefused}, []string{wpTerminateDropped, wpPollTick})
	}
	one(wpFull, wpOneSlot, []string{wpTerminate}, []string{wpTerminateDropped}, []string{wpTerminateDropped, wpPollTick})
	// the lapse: the terminate lands on a resident the node gave up, and the
	// other node's poll claims it (the close runs there)
	for _, p := range []string{wpInTurn, wpHold} {
		one(p, wpPositive,
			[]string{wpRenewalsLapse, wpTerminate}, []string{wpRenewalsLapse, wpTerminateDropped},
			[]string{wpRenewalsLapse, wpTerminate, wpPollOtherNode}, []string{wpRenewalsLapse, wpTerminateDropped, wpPollOtherNode},
			[]string{wpRenewalsLapse, wpTerminate, wpPollTick}, []string{wpTerminate, wpRenewalsLapse, wpPollOtherNode})
	}
	// the node's shutdown, before and after the terminate
	for _, p := range []string{wpInTurn, wpHold} {
		one(p, wpPositive, []string{wpShutdown, wpTerminate}, []string{wpShutdown, wpTerminateDropped}, []string{wpTerminate, wpShutdown})
	}
	// the terminate lands while a turn of two steps is running: its drain never
	// takes it, and takes what came before
	one(wpInTurn, wpTwoStep, []string{wpTerminate}, []string{wpTerminateDropped}, []string{wpMsg, wpTerminate}, []string{wpMsgDropped, wpTerminate},
		[]string{wpOwnTimerDue, wpTerminate}, []string{wpTerminate, wpOwnTimerDue}, []string{wpTerminate, wpPostRefused}, []string{wpTerminate, wpPollTick},
		[]string{wpMsg, wpTerminateDropped}, []string{wpMsg, wpTerminate, wpPostRefused})
	one(wpBeforeRun, wpPositive, []string{wpTerminate}, []string{wpTerminateDropped}, []string{wpTerminate, wpPostRefused})
	one(wpLingering, wpPositive, []string{wpTerminate}, []string{wpTerminateDropped}, []string{wpTerminate, wpPostRefused})

	var out []wpOrdering
	for _, s := range sets {
		for _, evs := range s.events {
			out = append(out, wpOrdering{point: s.point, config: s.config, events: evs})
		}
	}
	return out
}

// wpClosingCount pins the closing set, so it cannot grow or shrink unseen:
// the first set's 11 point and hold configurations, each a terminate alone
// and lost (2), crossed with 6 after (12) and 8 before (16) at depth 2 and
// with 4 events before and 3 after at depth 3 (24); the parked table's 7
// points with 2 orderings each, the lost terminate at asked and at the cap's
// stop (2 and 5); the failed release at 3 points, the watchdog and its first
// step, with 4 each; the crash, its first step and (K-40) the crash again with 4 each; the full node
// with 3; the lapse with 6 in a turn and in the hold; the shutdown with 3 in
// a turn and in the hold; before Run and the linger with 3 each; the turn of two steps with 10.
const wpClosingCount = 11*(2*(1+6+8+12)) + 7*2 + 2 + 5 + 3*4 + 2*4 + 3*4 + 3 + 2*6 + 2*3 + 3 + 3 + 10

// wpChildOrderings is the closing parent with children (docs/wake-path.md
// §9.3 C13): the actor under test is a child whose parent another node holds
// (forestOpts.child), at each of the first set's points and holds, and the
// parent's close reaches it: by TerminateSubtree of the parent, or by the
// parent's own step to closing (K-5), each with its notices delivered or
// lost, alone, then a post (refused), and a lost one then a poll. The oracle
// reads each as the child's own terminate (wpAsTerminate); what it adds to
// the checks is the parent: still another node's when the child has closed,
// and the session closed only once the parent closes too (checkClosing).
func wpChildOrderings() []wpOrdering {
	var out []wpOrdering
	for _, c := range wpConfigs {
		for _, cfg := range c.configs {
			for _, evs := range [][]string{
				{wpParentTerminate}, {wpParentTerminateDropped}, {wpParentCloses}, {wpParentClosesDropped},
				{wpParentTerminate, wpPostRefused}, {wpParentCloses, wpPostRefused},
				{wpParentTerminateDropped, wpPollTick}, {wpParentClosesDropped, wpPollTick},
			} {
				out = append(out, wpOrdering{point: c.point, config: cfg, events: evs, child: true})
			}
		}
	}
	return out
}

// wpChildCount pins the closing parent's set: the first set's 11 point and
// hold configurations, each with 8 orderings.
const wpChildCount = 11 * 8

func TestWakePathClosingParentOrderingsArePinned(t *testing.T) {
	all := wpChildOrderings()
	require.Len(t, all, wpChildCount, "the closing parent's orderings changed: pin the new count with the reason")
	for _, o := range all {
		x, err := wpCompose(o)
		require.NoError(t, err)
		require.True(t, x.closes, "%s: the parent's close reached the child and the oracle does not say it closes", o.Name())
	}
}

// TestWakePathClosingParentOrderings runs the closing parent's set, each in
// a bubble of its own with a fresh node, as the closing set does.
func TestWakePathClosingParentOrderings(t *testing.T) {
	orderings := wpChildOrderings()
	require.Len(t, orderings, wpChildCount)
	sum := &wpSummary{}
	t.Cleanup(func() { sum.print(t) })
	for _, o := range orderings {
		x, err := wpCompose(o)
		require.NoError(t, err)
		t.Run(o.Name(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := wpResult{name: o.Name(), expect: x, failed: true}
				defer func() {
					r.failed = r.failed || t.Failed()
					sum.add(r)
				}()
				r = wpExplore(t, o, x)
			})
		})
	}
}

// wpClosingReducedOrderings is the set the real stores run (the integration
// tag, wakestores_integration_test.go), cut by what the stores can differ in:
// every closing ordering of one event (every closing event in every state,
// the terminate's own write lost or not among them), and of two only a
// terminate and then a post, which the insert must refuse, and a lost
// terminate and then a poll, the claim that finds it and runs the close's
// commit. Left out: every other ordering of two, which only reorders
// node-side events (a message, an own timer, another node's poll, the watch
// lost and restored, the shutdown, the lapse, a poll after a delivered
// terminate) that the memory set runs whole. The full depth is not run on the
// SQL stores: the explorer reads no variable that asks for one.
func wpClosingReducedOrderings() []wpOrdering {
	var out []wpOrdering
	for _, o := range wpClosingOrderings() {
		switch n := len(o.events); {
		case n == 1:
		case n == 2 && (o.events[0] == wpTerminate && o.events[1] == wpPostRefused || o.events[0] == wpTerminateDropped && o.events[1] == wpPollTick):
		default:
			continue
		}
		out = append(out, o)
	}
	return out
}

// wpClosingStoreCount pins each store's closing orderings: 107 of the 692 (of one event: 56; of two: 51).
const wpClosingStoreCount = 107

func TestWakePathClosingReducedOrderingsArePinned(t *testing.T) {
	require.Len(t, wpClosingReducedOrderings(), wpClosingStoreCount, "the reduced closing orderings changed: pin the new count with the reason")
}

func TestWakePathClosingOrderingsArePinned(t *testing.T) {
	all := wpClosingOrderings()
	require.Len(t, all, wpClosingCount, "the closing orderings changed: pin the new count with the reason")
	seen := map[string]bool{}
	for _, o := range all {
		require.False(t, seen[o.Name()], "two closing orderings named %s", o.Name())
		seen[o.Name()] = true
	}
	t.Logf("%d closing orderings in all", len(all))
}

// TestTheWakePathOracleHasRowsForTheClosingOrderings: every closing
// ordering composes (the oracle has no default), and every one of them says
// the actor ends closed.
func TestTheWakePathOracleHasRowsForTheClosingOrderings(t *testing.T) {
	for _, o := range wpClosingOrderings() {
		x, err := wpCompose(o)
		if err != nil {
			t.Error(err)
			continue
		}
		if !x.closes {
			t.Errorf("%s: a terminate was delivered and the oracle does not say the actor closes", o.Name())
		}
	}
}

// TestWakePathClosingOrderings runs every closing ordering, each in a
// bubble of its own with a fresh node, as TestWakePathOrderings does.
func TestWakePathClosingOrderings(t *testing.T) {
	orderings := wpClosingOrderings()
	require.Len(t, orderings, wpClosingCount)
	sum := &wpSummary{}
	t.Cleanup(func() { sum.print(t) })
	for _, o := range orderings {
		x, err := wpCompose(o)
		require.NoError(t, err)
		t.Run(o.Name(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := wpResult{name: o.Name(), expect: x, failed: true}
				defer func() {
					r.failed = r.failed || t.Failed()
					sum.add(r)
				}()
				r = wpExplore(t, o, x)
			})
		})
	}
}

// ---- delivering the closing events ------------------------------------------

// deliverClosing delivers a closing event; false when ev is not one.
func (e *explorer) deliverClosing(i int, ev string, now time.Time) bool {
	ctx := context.Background()
	root := e.f.root.ID
	switch ev {
	case wpTerminate, wpTerminateDropped:
		if ev == wpTerminateDropped {
			e.dropNext()
		}
		n, err := e.h.store.TerminateSubtree(ctx, root, now)
		if ev == wpTerminateDropped {
			e.dropEnd()
		}
		require.NoError(e.t, err)
		if n != 1 {
			e.failf("event %d (%s): the terminate moved %d actors to closing, not the one", i, ev, n)
		}
		// read from the ledger, not the inbox: a resident its notice woke can
		// have consumed the terminate before this line runs
		seq := int64(0)
		rows, err := e.h.store.LedgerSince(ctx, e.f.session.ID, 0, 0)
		require.NoError(e.t, err)
		for _, r := range rows {
			if r.Entry == "message" && r.ToAgent == root && domain.MessageKind(r.Kind) == domain.KindTerminate {
				seq = r.Seq
			}
		}
		if seq == 0 {
			e.failf("event %d (%s): the terminate wrote the actor no terminate message", i, ev)
		}
		e.seqs = append(e.seqs, seq)
	case wpParentTerminate, wpParentTerminateDropped, wpParentCloses, wpParentClosesDropped:
		// the lost variant loses the notices of the parent's write: on the
		// memory store every one (the parent's, another node's, and the
		// child's), on a real store the child's (wpBacking.dropNext)
		lost := ev == wpParentTerminateDropped || ev == wpParentClosesDropped
		if lost {
			if e.back != nil {
				e.back.dropNext(root)
			} else {
				e.h.coord.DropWorkNotices(-1)
			}
		}
		parent := e.f.parent
		if ev == wpParentTerminate || ev == wpParentTerminateDropped {
			n, err := e.h.store.TerminateSubtree(ctx, parent.ID, now)
			require.NoError(e.t, err)
			if n != 2 {
				e.failf("event %d (%s): the parent's terminate moved %d actors to closing, not the parent and its child", i, ev, n)
			}
		} else {
			// the parent's own step to closing, on the node that holds it
			// (forestOpts.child: nodeB, epoch 1): K-5 ends its live
			// descendants in the same commit
			require.NoError(e.t, e.h.store.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: parent.Epoch, Step: 1, Node: nodeB,
				Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing}}, now))
		}
		if lost && e.back == nil {
			e.h.coord.DropWorkNotices(0)
		}
		if lost && e.back != nil {
			// the store raised one notice for the child, as the memory store
			// does (transitionAt), and lost it
			e.settle()
			if n := e.back.dropped(); n >= 0 && n != 1 {
				e.failf("event %d (%s): the store raised %d work notices for the child's terminate where the memory store raises one", i, ev, n)
			}
		}
		if a := e.h.agent(root); a.Status != domain.AgentClosing && a.Status != domain.AgentClosed {
			e.failf("event %d (%s): the parent's close left the child %s", i, ev, a.Status)
		}
		seq := int64(0)
		rows, err := e.h.store.LedgerSince(ctx, e.f.session.ID, 0, 0)
		require.NoError(e.t, err)
		for _, r := range rows {
			if r.Entry == "message" && r.ToAgent == root && domain.MessageKind(r.Kind) == domain.KindTerminate {
				seq = r.Seq
			}
		}
		if seq == 0 {
			e.failf("event %d (%s): the parent's close wrote the child no terminate message", i, ev)
		}
		e.seqs = append(e.seqs, seq)
	case wpPostRefused:
		a := e.h.agent(root)
		before := len(e.pending())
		_, _, err := e.h.store.InsertMessage(ctx, domain.Message{ID: id("late"), SessionID: e.f.session.ID, ToAgent: root, Kind: domain.KindUserMsg,
			Payload: raw(`{"text":"late"}`), DeliverAt: now, CreatedAt: now}, now)
		switch {
		case err == nil:
			e.failf("event %d (%s): a post to the actor, %s, was accepted", i, ev, a.Status)
		case !domain.HasCode(err, domain.CodeAgentClosed):
			e.failf("event %d (%s): the post to the %s actor was refused as %v, not conflict.agent_closed", i, ev, a.Status, err)
		default:
			de := domain.As(err)
			closing := de != nil && len(de.Details) == 1 && de.Details[0].Code == "closing"
			if closing != (a.Status == domain.AgentClosing) {
				e.failf("event %d (%s): the post to the %s actor was refused with detail closing = %v", i, ev, a.Status, closing)
			}
		}
		if after := len(e.pending()); after != before {
			e.failf("event %d (%s): the refused post left %d messages in the inbox, there were %d", i, ev, after, before)
		}
	default:
		return false
	}
	return true
}

// pending is every unprocessed message of the actor, due or not.
func (e *explorer) pending() []domain.Message {
	ms, err := e.h.store.PeekDue(context.Background(), e.f.root.ID, e.h.clock.Now().Add(inboxHorizon))
	require.NoError(e.t, err)
	return ms
}

// resolved says the message is no longer pending: a step consumed it, or the
// close marked it processed.
func (e *explorer) resolved(seq int64) bool {
	return !slices.ContainsFunc(e.pending(), func(m domain.Message) bool { return m.Seq == seq })
}

// checkClosing asserts the promise for a closing actor once the ordering has
// run (docs/wake-path.md §9): the terminate's close ran once, on one node, in
// a turn that saw the actor closing; the actor is closed and holds no lease;
// its inbox is resolved and its session closed; no resident holds it a
// renewal interval later; and nothing wakes it again.
func (e *explorer) checkClosing() {
	if !e.x.closes {
		return
	}
	ctx := context.Background()
	root := e.f.root.ID
	a, err := e.h.store.GetAgent(ctx, root)
	require.NoError(e.t, err)
	if a.Status != domain.AgentClosed {
		e.failf("closing: the terminate was delivered and the actor is %s, not closed, after every bound (lease holder %q, due: %d messages)", a.Status, a.LeaseHolder, len(e.pending()))
		return
	}
	if a.LeaseHolder != "" || a.LeaseExpiresAt != nil {
		e.failf("closing: the actor is closed and its lease is still held by %q (expires %v)", a.LeaseHolder, a.LeaseExpiresAt)
	}
	if n := len(e.pending()); n != 0 {
		e.failf("closing: the actor is closed with %d messages unprocessed", n)
	}
	if e.o.child {
		// the parent is another node's: closing, its session open while it
		// lives; that node's close of it closes the session with it
		p := e.h.agent(e.f.parent.ID)
		if p.Status != domain.AgentClosing {
			e.failf("closing: the child closed and its parent is %s, not closing", p.Status)
		}
		if ses, err := e.h.store.GetSession(ctx, e.f.session.ID); err == nil && ses.Status == domain.SessionClosed {
			e.failf("closing: the session closed with the child while its parent was %s", p.Status)
		}
		step := 1
		if steps, err := e.h.store.LoadSteps(ctx, p.ID, p.Epoch); err == nil {
			step = len(steps) + 1
		}
		require.NoError(e.t, e.h.store.CommitStep(ctx, domain.StepCommit{AgentID: p.ID, Epoch: p.Epoch, Step: step, Node: nodeB,
			Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}}, e.h.clock.Now()))
	}
	if ses, err := e.h.store.GetSession(ctx, e.f.session.ID); err != nil || ses.Status != domain.SessionClosed {
		e.failf("closing: the actor's session is %v (%v), not closed with its last actor", ses.Status, err)
	}
	rcs := e.receivesOf(root)
	var closes []wpReceive
	for _, r := range rcs {
		if r.terminate != 0 {
			closes = append(closes, r)
		}
	}
	// the close commits once (wpSafety: the terminate consumed once, handed
	// again only at a later epoch after a turn that committed nothing
	// consuming it); a close's turn the node gave up commits nothing, so the
	// behavior may be handed the terminate again (§2, handing at least once)
	switch {
	case len(closes) == 0:
		e.failf("closing: the actor is closed and no turn was handed its terminate (turns: %s)", wpReceives(rcs))
	default:
		for _, c := range closes {
			if c.status != domain.AgentClosing {
				e.failf("closing: a close's turn saw the actor %s, not closing (turns: %s)", c.status, wpReceives(rcs))
			}
		}
		if rcs[len(rcs)-1] != closes[len(closes)-1] {
			e.failf("closing: a turn ran after the close's (turns: %s)", wpReceives(rcs))
		}
	}

	// no resident holds the closed actor once the close's commit has returned
	// (C11): the host stands down at once, whatever the renewals are doing
	if r, ok := e.resident(); ok && !e.down {
		e.failf("closing: a resident still holds the closed actor after the close's commit (%s)", r.Phase)
	}
	// nothing wakes it again: a poll, another node's poll, and the lease's
	// TTL with a poll after it
	turns := len(e.receivesOf(root))
	e.pollTick("closing: a poll after the close")
	e.otherNodePolls()
	e.advance(e.h.cfg.LeaseTTL)
	e.pollTick("closing: the lease's TTL over, a poll")
	if n := len(e.receivesOf(root)); n != turns {
		e.failf("closing: the closed actor was woken again: %d turns after the close's, %d before (turns: %s)", n, turns, wpReceives(e.receivesOf(root)))
	}
	if _, ok := e.resident(); ok {
		e.failf("closing: a resident holds the closed actor after the lease's TTL")
	}
	rf := e.h.node.Reflection()
	if len(rf.Lingering) > 0 {
		e.failf("closing: the node is lingering toward a claim of a closed actor: %v", rf.Lingering)
	}
}

func (e *explorer) receivesOf(agent string) []wpReceive {
	e.beh.mu.Lock()
	defer e.beh.mu.Unlock()
	var out []wpReceive
	for _, r := range e.beh.receives {
		if r.agent == agent {
			out = append(out, r)
		}
	}
	return out
}

func wpReceives(rs []wpReceive) string {
	var out []string
	for _, r := range rs {
		out = append(out, fmt.Sprintf("epoch %d on %q saw %s, terminate %d, at t0+%s", r.epoch, r.node, r.status, r.terminate, r.at.Sub(t0)))
	}
	return fmt.Sprint(out)
}

// ---- the closing walk ---------------------------------------------------------

// wkClosingEvents are the walk's events and a terminate, lost or delivered.
// The first walk's seeds draw from wkEvents alone and keep drawing what they
// drew; this walk is a second one, with its own seeds (docs/wake-path.md §9):
// two nodes, two actors, a random walk of holds, let-gos and events, a
// terminate among them. A post to an actor a terminate has reached is
// refused in the insert (the step is the refusal, checked), and at quiescence
// every terminated actor is held to the closing promise (closingChecks).
//
// The node's shutdown is among them: a turn held past it overlaps the next
// holder's as the residue (wpResidue, docs/wake-path.md §2).
var wkClosingEvents = append(slices.Clone(wkEvents), wpTerminate, wpTerminateDropped)

// wkRefused says a step posts to its actor.
func wkRefused(kind string) bool {
	switch kind {
	case wpMsg, wpMsgDropped, wpOwnTimerDue, wpOtherSendDue:
		return true
	}
	return false
}

// refused is a post step to an actor a terminate reached: the insert refuses
// it as conflict.agent_closed, the actor closing or closed.
func (w *wkWalk) refused(i int, st wkStep, now time.Time) {
	f := w.f[st.Actor]
	m := domain.Message{ID: id("late"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg, Payload: raw(`{"text":"late"}`), DeliverAt: now, CreatedAt: now}
	switch st.Kind {
	case wpOwnTimerDue:
		m.Kind, m.FromAgent, m.DeliverAt = domain.KindWake, f.root.ID, now.Add(wpDelta)
	case wpOtherSendDue:
		m.Kind, m.FromAgent, m.DeliverAt = domain.KindPeerMsg, "peer-of-"+f.root.ID, now.Add(wpDelta)
	}
	if _, _, err := w.h.coord.InsertMessage(context.Background(), m, now); !domain.HasCode(err, domain.CodeAgentClosed) {
		w.late = append(w.late, fmt.Sprintf("step %d (%s): a post to a terminated actor was %v, not refused as conflict.agent_closed", i, st, err))
	}
	if st.Kind == wpOwnTimerDue || st.Kind == wpOtherSendDue {
		w.advance(wpDelta)
	}
	w.settle()
}

// terminate delivers a terminate step; 1 when it moved the actor to closing,
// 0 when the actor was not live (an earlier terminate reached it).
func (w *wkWalk) terminate(st wkStep, now time.Time) int {
	f := w.f[st.Actor]
	if st.Kind == wpTerminateDropped {
		w.h.coord.DropWorkNotices(1)
	}
	n, err := w.h.coord.TerminateSubtree(context.Background(), f.root.ID, now)
	w.h.coord.DropWorkNotices(0)
	require.NoError(w.t, err)
	if n == 0 {
		return 0
	}
	w.terminated[st.Actor] = true
	// the terminate's own message is not followed: a node may have closed the
	// actor before it could be read here, and closingChecks holds the close
	return 1
}

func (w *wkWalk) pending(f forest) []domain.Message {
	ms, err := w.h.coord.PeekDue(context.Background(), f.root.ID, w.h.clock.Now().Add(inboxHorizon))
	require.NoError(w.t, err)
	return ms
}

// resolved says a message of a terminated actor is no longer pending: a step
// consumed it or the close marked it processed.
func (w *wkWalk) resolved(m wkMsg) bool {
	if !w.terminated[m.actor] {
		return false
	}
	return !slices.ContainsFunc(w.pending(w.f[m.actor]), func(p domain.Message) bool { return p.Seq == m.seq })
}

// closingChecks holds every terminated actor to the closing promise
// (docs/wake-path.md §9) once the walk has settled: closed with no lease,
// its inbox resolved and its session closed; its close's turn run once, in a
// turn that saw it closing, and no turn after it; and no resident on any
// node holding it, a renewal interval after (a node whose renewals failed:
// the lease's TTL).
func (w *wkWalk) closingChecks() []string {
	out := slices.Clone(w.late)
	var idx []int
	for a := range w.terminated {
		idx = append(idx, a)
	}
	slices.Sort(idx)
	receives := func(id string) []wpReceive {
		w.beh.mu.Lock()
		defer w.beh.mu.Unlock()
		var rs []wpReceive
		for _, r := range w.beh.receives {
			if r.agent == id {
				rs = append(rs, r)
			}
		}
		return rs
	}
	turns := map[string]int{}
	for _, a := range idx {
		f := w.f[a]
		id := f.root.ID
		ag := w.h.agent(id)
		if ag.Status != domain.AgentClosed {
			out = append(out, fmt.Sprintf("a%d: the terminate was delivered and the actor is %s, not closed, after every bound (lease holder %q, %d messages pending)", a, ag.Status, ag.LeaseHolder, len(w.pending(f))))
			continue
		}
		if ag.LeaseHolder != "" || ag.LeaseExpiresAt != nil {
			out = append(out, fmt.Sprintf("a%d: closed, and its lease is still held by %q", a, ag.LeaseHolder))
		}
		if n := len(w.pending(f)); n != 0 {
			out = append(out, fmt.Sprintf("a%d: closed with %d messages unprocessed", a, n))
		}
		if ses, err := w.h.coord.GetSession(context.Background(), f.session.ID); err != nil || ses.Status != domain.SessionClosed {
			out = append(out, fmt.Sprintf("a%d: its session is %v (%v), not closed with its last actor", a, ses.Status, err))
		}
		rs := receives(id)
		var closes []wpReceive
		for _, r := range rs {
			if r.terminate != 0 {
				closes = append(closes, r)
			}
		}
		switch {
		case len(closes) == 0:
			out = append(out, fmt.Sprintf("a%d: the actor is closed and no turn was handed its terminate (turns: %s)", a, wpReceives(rs)))
		case slices.ContainsFunc(closes, func(c wpReceive) bool { return c.status != domain.AgentClosing }):
			out = append(out, fmt.Sprintf("a%d: a close's turn saw the actor not closing (turns: %s)", a, wpReceives(rs)))
		case rs[len(rs)-1] != closes[len(closes)-1]:
			out = append(out, fmt.Sprintf("a%d: a turn ran after the close's (turns: %s)", a, wpReceives(rs)))
		}
		turns[id] = len(rs)
	}
	holds := func(n *wkNode, id string) bool {
		if n.down {
			return false
		}
		for _, r := range n.node.Reflection().Residents {
			if r.AgentID == id {
				return true
			}
		}
		return false
	}
	for _, a := range idx {
		for _, n := range w.nodes {
			if holds(n, w.f[a].root.ID) {
				out = append(out, fmt.Sprintf("a%d: %s still holds the closed actor after the close's commit", a, n.name))
			}
		}
	}
	w.advance(w.h.cfg.LeaseTTL)
	w.pollAll("closing: the lease's TTL over, a poll")
	for _, a := range idx {
		id := w.f[a].root.ID
		for _, n := range w.nodes {
			if holds(n, id) {
				out = append(out, fmt.Sprintf("a%d: %s still holds the closed actor after the lease's TTL", a, n.name))
			}
		}
		if rs := receives(id); turns[id] != 0 && len(rs) != turns[id] {
			out = append(out, fmt.Sprintf("a%d: the closed actor was woken again (turns: %s)", a, wpReceives(rs)))
		}
	}
	return out
}

// TestStressTwoNodesWakePathClosingWalk is the walk with a terminate among
// its steps, over seeds of its own.
func TestStressTwoNodesWakePathClosingWalk(t *testing.T) {
	var mu sync.Mutex
	failed := []int64{}
	closed := 0
	seeds := wkSeeds(24)
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(failed)
		t.Logf("wake path closing walk: %d seeds, depth %d, %d actors on two nodes, %d terminates delivered, %d failed %v", len(seeds), wkDepth()+4, wkActors, closed, len(failed), failed)
	})
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				w := newWalkOf(t, seed, wkWalkWith(seed, wkDepth()+4, wkClosingEvents))
				fails := w.run()
				mu.Lock()
				closed += len(w.terminated)
				if len(fails) > 0 {
					failed = append(failed, seed)
				}
				mu.Unlock()
				if len(fails) > 0 {
					var steps []string
					for i, st := range w.steps {
						steps = append(steps, fmt.Sprintf("  %d %s", i, st))
					}
					t.Errorf("closing walk seed %d failed\nreplay: ARBOR_STRESS_SEED=%d go test ./runtime/ -race -run '^TestStressTwoNodesWakePathClosingWalk$'\nsteps:\n%s\nfailed:\n  %s\n%s",
						seed, seed, strings.Join(steps, "\n"), strings.Join(fails, "\n  "), w.dump())
				}
				w.gate.letAll()
				w.stop()
			})
		})
	}
}

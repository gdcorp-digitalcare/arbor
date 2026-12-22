package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The wake path's promise tested as a whole (docs/2026-11-12-plan-wake-path.md W3,
// docs/wake-path.md): an explorer holds the one resident of a fresh node
// at a named point of the wake path, delivers a short sequence of events
// while it is held, lets it go, lets the node settle, and asserts safety
// always (the behavior never entered twice at once for the actor, but for
// the stated residue the oracle names: another node's turn entering while a
// turn its node gave up at the margin, cancelled, is held in the behavior
// by a gate that ignores its cancel, checked narrowly by residueOf and
// counted; epochs only rise; every message consumed exactly once), the
// notice W2's notice
// event shows for each event that raises one, and liveness within the
// bound the oracle (wakeoracle_test.go) gives for the row each message
// lands in. Only upper bounds are asserted: a message taken sooner than its
// row is counted, never failed.
//
// Each ordering runs in a synctest bubble, so the node settles when every
// goroutine of it is durably blocked (synctest.Wait): on the gate, on a
// timer the explorer has not fired, on a notice. Nothing waits on time.

// wpDelta is how far a clock event (own-timer-due, other-send-due) moves
// the clock: short of the poll interval, so no ordering's events reach a
// reopen or a renewal.
const wpDelta = 100 * time.Millisecond

// wpLater is how far ahead an own-timer-later is due: within the hold (3m),
// past every event and the poll.
const wpLater = time.Minute

// wpDepth is how deep the unit suite explores (docs/2026-11-12-plan-wake-path.md
// W3, the budget): depths 1 and 2 whole, for the positive hold and the
// hold of zero alike, and depth 3 pruned (wpPruned). The whole explorer
// runs in about two seconds under -race.
const wpDepth = 3

// wpOrderingCount pins the number of orderings the generator makes, so it
// cannot grow or shrink unseen: 11 point and hold configurations, each 8
// orderings of depth 1, 64 of depth 2 and 323 of depth 3 once pruned; the
// parked table's 3; and the fault sets (wpFaultSets), each fault event
// alone and before and after each event it is crossed with (1 + 2e), each
// fault configuration every one and two of its events (e + e*e).
const wpOrderingCount = 11*(8+64+323) + 3 +
	2*(1+2*5) + 2*2 + // W6: two reads at asked, five events; parked, two unparks, never alone
	3*(4+4*4) + // W12: the release fails, at leaving, unregistered and released, four events
	(4 + 4*4) + 3 + // W11: the watchdog end, at forgotten, four events; under park, the parked table's three
	(4 + 4*4) + // W10: the node full, four events
	(1 + 2*5) + (1 + 2*5) + 2 + // W17, W20: the lapse, in a turn and in the hold (five events each), and two of depth 3
	2*(1+2*4) + 1 + // W20: one renewal failing, in a turn and in the hold (four events); the lapse with a behavior that honours its cancel
	2*(2+1) + // W20: the claim off the ticks (100 ms after one, past half an interval): the lapse alone and with the other node's poll, and that with a behavior that honours its cancel
	4*(1+2*4) + (1 + 2*4) + // W14: two reads at asking in both holds, four events; the reload in the hold
	(4 + 4*4) + (3 + 3*3) + // W15: the crash, four events; the cap's stop, three (two unparks and a poll)
	(3 + 3*3) + // K-13: the cap's stop and the resumed turn's Receive failing, the same three
	(3 + 3*3) + 2*(1+2*3) + // W16: before Run, three events; the shutdown in a turn and in the hold, three
	2*(1+2*2) + // W7: the claim's peek and the claim failing at the linger, two events
	2*(4+4*4) + // W11, W15: the stall and the crash in the turn's first step, four events
	(6 + 6*6) // K-40, W24: the crash and the resumed turn's, before its not-before, six events

// wpConfigs is each point and the hold configurations it is run in: the
// points that lead into a hold in both, the hold itself in its positive
// configuration, leaving and unregistered through a hold of zero (the
// shortest way there), none with no resident at all.
var wpConfigs = []struct {
	point   string
	configs []string
}{
	{wpInTurn, []string{wpPositive}},
	{wpTurnEnd, []string{wpPositive, wpZero}},
	{wpAsking, []string{wpPositive, wpZero}},
	{wpAsked, []string{wpPositive, wpZero}},
	{wpHold, []string{wpPositive}},
	{wpLeaving, []string{wpZero}},
	{wpUnregistered, []string{wpZero}},
	{wpNone, []string{wpPositive}},
}

var wpEvents = []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpOtherSendDue, wpPollOtherNode, wpWatchLost, wpWatchRestored}

// wpParkedPoints is the parked table (§6 d): a parked resident held where
// an operator's unpark can meet it.
var wpParkedPoints = []string{wpAsking, wpLeaving, wpUnregistered}

// wpFaultSet is a fault (docs/wake-path.md §5, the rows the events above
// never reach) and the events it is crossed with: at depth 1 and 2 only,
// with the events that matter to its row, never at depth 3 with every
// event (the budget). A fault is an event (fault) or the configuration
// itself (fault empty: config names it).
type wpFaultSet struct {
	point, config string
	fault         string
	events        []string
	// paired: the fault never alone (a parked actor's message is the
	// unpark's to take; with none the setup's message waits for it)
	paired bool
	// alone: a fault configuration's events one at a time only (the
	// parked table's, an unpark at each point)
	alone bool
	// extra: sequences of depth 3 run as well, where the row needs one
	extra [][]string
}

// wpFaultSets is every fault the explorer delivers and where.
var wpFaultSets = []wpFaultSet{
	// W6: idleFor's own reads fail, at asked: a message missed since asked
	// (own-timer-due), the own future timer (own-timer-later), a notice, a
	// lost notice, a poll; and the parked resident, with an unpark
	{point: wpAsked, config: wpPositive, fault: wpAgentReadFails, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpOwnTimerLater}},
	{point: wpAsked, config: wpPositive, fault: wpInboxReadFails, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpOwnTimerLater}},
	{point: wpAsked, config: wpParked, fault: wpAgentReadFails, events: []string{wpUnpark, wpUnparkDropped}, paired: true},
	// W12: the hibernation's release fails; a notice before the release,
	// after it, a lost one, a poll, an own timer coming due
	{point: wpLeaving, config: wpReleaseFails, events: wpFaultEvents},
	{point: wpUnregistered, config: wpReleaseFails, events: wpFaultEvents},
	{point: wpReleased, config: wpReleaseFails, events: wpFaultEvents},
	// W11: a watchdog end under the retry policy, held once forgotten;
	// under the park policy, the parked table's points and an unpark
	{point: wpForgotten, config: wpWatchdog, events: wpFaultEvents},
	{point: wpAsking, config: wpWatchdogParked, events: []string{wpUnpark}, alone: true},
	{point: wpLeaving, config: wpWatchdogParked, events: []string{wpUnpark}, alone: true},
	{point: wpUnregistered, config: wpWatchdogParked, events: []string{wpUnpark}, alone: true},
	// the stall and the crash in the turn's first step, whose batch was
	// handed to the behavior and not committed: the resumed turn is handed
	// it again (wake-path.md §2, handing at least once)
	{point: wpForgotten, config: wpWatchdogFirst, events: wpFaultEvents},
	{point: wpForgotten, config: wpCrashFirst, events: wpFaultEvents},
	// K-40, W24: the turn crashes and the resumed turn too: forgotten with an
	// open turn and a failed turn, before its not-before (5 s after the second
	// marker). The poll, a notice and a linger find it claimed by nothing
	// until the clock passes it; an unpark claims at once
	{point: wpForgotten, config: wpCrashAgain, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpUnpark, wpUnparkDropped}},
	// W10: the node full, its one slot another actor's turn
	{point: wpFull, config: wpOneSlot, events: wpFaultEvents},
	// W15: a crash, a cap's stop, held once forgotten (released)
	{point: wpForgotten, config: wpCrash, events: wpFaultEvents},
	{point: wpForgotten, config: wpStopped, events: []string{wpUnpark, wpUnparkDropped, wpPollTick}},
	// K-13: the same, the resumed turn's Receive failing: the unpark carried across the crash
	{point: wpForgotten, config: wpStoppedCrash, events: []string{wpUnpark, wpUnparkDropped, wpPollTick}},
	// W16: notices raised before Ready; a node's shutdown, in a turn and
	// in the hold (no poll of its own after it)
	{point: wpBeforeRun, config: wpPositive, events: []string{wpMsg, wpMsgDropped, wpOwnTimerDue}},
	{point: wpInTurn, config: wpPositive, fault: wpShutdown, events: []string{wpMsg, wpMsgDropped, wpOwnTimerDue}},
	{point: wpHold, config: wpPositive, fault: wpShutdown, events: []string{wpMsg, wpMsgDropped, wpOwnTimerDue}},
	// W7: the linger's claim does not happen: claimOne's peek, or its
	// claim, fails; a notice that joins the linger, a lost one
	{point: wpLingering, config: wpPositive, fault: wpInboxReadFails, events: []string{wpMsg, wpMsgDropped}},
	{point: wpLingering, config: wpPositive, fault: wpClaimFails, events: []string{wpMsg, wpMsgDropped}},
	// W14: a read fails while asking: at asking the reload or the peek
	// just ahead, in both holds; in the hold, the next wake's reload
	{point: wpAsking, config: wpPositive, fault: wpAgentReadFails, events: wpFaultEvents},
	{point: wpAsking, config: wpPositive, fault: wpInboxReadFails, events: wpFaultEvents},
	{point: wpAsking, config: wpZero, fault: wpAgentReadFails, events: wpFaultEvents},
	{point: wpAsking, config: wpZero, fault: wpInboxReadFails, events: wpFaultEvents},
	{point: wpHold, config: wpPositive, fault: wpAgentReadFails, events: wpFaultEvents},
	// W20, W17: renewals failing, in a turn and in the hold: the resident
	// is given up at the margin on the way and the lease runs out in the
	// store; the other node's poll is what claims elsewhere. In the hold a
	// message whose notice was lost before the lapse is what a poll then
	// finds: re-hosted here, or claimed elsewhere (depth 3). In a turn the
	// other node's claim meets the lost turn still in the behavior, held by
	// the gate that ignores its cancel: the residue (wpExpect.residue);
	// with a behavior that honours its cancel the two never meet.
	{point: wpInTurn, config: wpPositive, fault: wpRenewalsLapse, events: []string{wpMsg, wpMsgDropped, wpOwnTimerDue, wpPollTick, wpPollOtherNode}},
	{point: wpHold, config: wpPositive, fault: wpRenewalsLapse, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpPollOtherNode},
		extra: [][]string{{wpMsgDropped, wpRenewalsLapse, wpPollTick}, {wpMsgDropped, wpRenewalsLapse, wpPollOtherNode}}},
	{point: wpInTurn, config: wpHonours, extra: [][]string{{wpRenewalsLapse, wpPollOtherNode}}},
	// W20: the setup's claim off the renewal's ticks (wpClaimOff), its lease
	// ending off them too: 100 ms after a tick (given up at the second tick,
	// T/3 + 100 ms before its end) and just past half an interval (at the
	// third, T/6 + 100 ms before)
	{point: wpInTurn, config: wpClaimAfterTick, extra: [][]string{{wpRenewalsLapse}, {wpRenewalsLapse, wpPollOtherNode}}},
	{point: wpInTurn, config: wpClaimAfterTickHonours, extra: [][]string{{wpRenewalsLapse, wpPollOtherNode}}},
	{point: wpInTurn, config: wpClaimPastHalf, extra: [][]string{{wpRenewalsLapse}, {wpRenewalsLapse, wpPollOtherNode}}},
	{point: wpInTurn, config: wpClaimPastHalfHonours, extra: [][]string{{wpRenewalsLapse, wpPollOtherNode}}},
	// W20: one renewal failing loses nothing, in a turn and in the hold
	{point: wpInTurn, config: wpPositive, fault: wpRenewalFails, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpPollOtherNode}},
	{point: wpHold, config: wpPositive, fault: wpRenewalFails, events: []string{wpMsg, wpMsgDropped, wpPollTick, wpPollOtherNode}},
}

// wpFaultEvents are the events a fault is crossed with by default: a
// message with its notice, one with its notice lost, a poll, the own timer.
var wpFaultEvents = []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue}

// wpFaultOrderings is every ordering of the fault sets.
func wpFaultOrderings() []wpOrdering {
	var out []wpOrdering
	for _, f := range wpFaultSets {
		add := func(events ...string) {
			out = append(out, wpOrdering{point: f.point, config: f.config, events: events})
		}
		for _, ev := range f.extra {
			add(ev...)
		}
		if f.fault != "" {
			if !f.paired {
				add(f.fault)
			}
			for _, ev := range f.events {
				add(f.fault, ev)
				add(ev, f.fault)
			}
			continue
		}
		for _, ev := range f.events {
			add(ev)
		}
		if f.alone {
			continue
		}
		for _, a := range f.events {
			for _, b := range f.events {
				add(a, b)
			}
		}
	}
	return out
}

// wpFaulty says the ordering is one of the fault sets': its node's store is
// a faultStore.
func wpFaulty(o wpOrdering) bool {
	for _, f := range wpFaultSets {
		if f.point != o.point || f.config != o.config {
			continue
		}
		if f.fault == "" || slices.Contains(o.events, f.fault) {
			return true
		}
	}
	return false
}

// wpOrderings is every ordering the unit suite runs.
func wpOrderings() []wpOrdering {
	var out []wpOrdering
	for _, c := range wpConfigs {
		for _, cfg := range c.configs {
			var walk func(prefix []string)
			walk = func(prefix []string) {
				if len(prefix) > 0 && (len(prefix) < 3 || !wpPruned(prefix)) {
					out = append(out, wpOrdering{point: c.point, config: cfg, events: slices.Clone(prefix)})
				}
				if len(prefix) == wpDepth {
					return
				}
				for _, ev := range wpEvents {
					walk(append(prefix, ev))
				}
			}
			walk(nil)
		}
	}
	for _, p := range wpParkedPoints {
		out = append(out, wpOrdering{point: p, config: wpParked, events: []string{wpUnpark}})
	}
	return append(out, wpFaultOrderings()...)
}

// wpRepeatsNothing are the events that, given twice in a row, do no more
// than once: a second poll finds what the first left, a second loss of a
// lost watch and a second return of a returned one are no-ops.
var wpRepeatsNothing = map[string]bool{wpPollTick: true, wpPollOtherNode: true, wpWatchLost: true, wpWatchRestored: true}

// wpPruned says a depth-3 sequence cannot differ from one the explorer
// runs already: a watch restored with no loss before it (it cannot
// happen), or the same no-op twice in a row. Depths 1 and 2 are run whole.
func wpPruned(events []string) bool {
	lost := false
	for i, ev := range events {
		switch ev {
		case wpWatchLost:
			lost = true
		case wpWatchRestored:
			if !lost {
				return true
			}
		}
		if i > 0 && ev == events[i-1] && wpRepeatsNothing[ev] {
			return true
		}
	}
	return false
}

func TestWakePathOrderingsArePinned(t *testing.T) {
	all := wpOrderings()
	require.Len(t, all, wpOrderingCount, "the explorer's orderings changed: pin the new count with the reason")
	byDepth := map[string]int{}
	seen := map[string]bool{}
	for _, o := range all {
		byDepth[fmt.Sprintf("idle=%s depth %d", o.config, len(o.events))]++
		require.False(t, seen[o.Name()], "two orderings named %s", o.Name())
		seen[o.Name()] = true
	}
	keys := make([]string, 0, len(byDepth))
	for k := range byDepth {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("%s: %d orderings", k, byDepth[k])
	}
	t.Logf("%d orderings in all", len(all))
}

// ---- the summary ----------------------------------------------------------

// wpResult is what one ordering came to.
type wpResult struct {
	name   string
	expect wpExpect
	taken  []int // per message, the stage it was taken at (wpStage*; -1: never)
	failed bool
	sooner bool
	// residue: the entries into the behavior while a turn told to stop at
	// the margin was still in it (wpExpect.residue), each checked narrowly
	residue int
}

type wpSummary struct {
	mu      sync.Mutex
	results []wpResult
	store   string // the store the orderings ran over ("": the memory store)
}

func (s *wpSummary) add(r wpResult) {
	s.mu.Lock()
	s.results = append(s.results, r)
	s.mu.Unlock()
}

func (s *wpSummary) print(t *testing.T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	windows := map[string]int{}
	bounds := map[wpBound]int{}
	var sooner, failed, residue []string
	open, soonerOpen, overlaps := 0, 0, 0
	for _, r := range s.results {
		if r.residue > 0 {
			residue = append(residue, r.name)
			overlaps += r.residue
		}
		ws, bs := map[string]bool{}, map[wpBound]bool{}
		for _, m := range r.expect.msgs {
			for _, w := range m.windows {
				ws[w] = true
			}
			bs[m.bound] = true
		}
		if len(r.expect.msgs) == 0 {
			bs[wpNA] = true
		}
		for _, c := range r.expect.cannot {
			if c != "" {
				bs[wpCannotHappen] = true
			}
		}
		if r.expect.open {
			ws["W19"] = true // a wake and the hold's timer both ready
		}
		for w := range ws {
			windows[w]++
		}
		for b := range bs {
			bounds[b]++
		}
		if r.expect.open {
			open++
		}
		if r.sooner {
			sooner = append(sooner, r.name)
			if r.expect.open {
				soonerOpen++
			}
		}
		if r.failed {
			failed = append(failed, r.name)
		}
	}
	var b strings.Builder
	on := ""
	if s.store != "" {
		on = " on " + s.store
	}
	fmt.Fprintf(&b, "wake path explorer%s: %d orderings, %d failed\n", on, len(s.results), len(failed))
	b.WriteString("orderings by window (an ordering counts once for each window one of its messages waits in):\n")
	for i := 1; i <= 24; i++ {
		w := fmt.Sprintf("W%d", i)
		fmt.Fprintf(&b, "  %-4s %d\n", w, windows[w])
	}
	b.WriteString("orderings by bound (once for each bound one of its messages has):\n")
	for bd := wpNA; bd <= wpCannotHappen; bd++ {
		fmt.Fprintf(&b, "  %-16s %d\n", bd, bounds[bd])
	}
	fmt.Fprintf(&b, "sooner than its row: %d orderings (%d of them among the %d where the hold's select has a wake and its timer both ready, W19, where the select takes either; that share varies run to run)\n",
		len(sooner), soonerOpen, open)
	if testing.Verbose() {
		sort.Strings(sooner)
		for _, n := range sooner {
			fmt.Fprintf(&b, "  %s\n", n)
		}
	}
	fmt.Fprintf(&b, "residue: a behaviour that ignores its cancel: %d orderings, %d entries into the behavior while a turn told to stop at the margin was still in it (counted, not failed)\n", len(residue), overlaps)
	sort.Strings(residue)
	for _, n := range residue {
		fmt.Fprintf(&b, "  %s\n", n)
	}
	sort.Strings(failed)
	for _, n := range failed {
		fmt.Fprintf(&b, "  FAILED %s\n", n)
	}
	t.Log(b.String())
}

// TestWakePathOrderings runs every ordering, each in a bubble of its own
// with a fresh node, and prints the summary at the end (with -v, and
// always when one failed).
func TestWakePathOrderings(t *testing.T) {
	orderings := wpOrderings()
	require.Len(t, orderings, wpOrderingCount)
	sum := &wpSummary{}
	t.Cleanup(func() { sum.print(t) })
	for _, o := range orderings {
		x, err := wpCompose(o)
		require.NoError(t, err)
		t.Run(o.Name(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := wpResult{name: o.Name(), expect: x, failed: true} // what a fatal stop leaves
				defer func() {
					r.failed = r.failed || t.Failed()
					sum.add(r)
				}()
				r = wpExplore(t, o, x)
			})
		})
	}
}

// ---- the timers -------------------------------------------------------------

// wpTimer is one armed timer: poll (the dispatcher's poll tick), reopen (a
// lost watch's next attempt) or any other.
type wpTimer struct {
	at    time.Time
	ch    chan time.Time
	label string
	seq   int
	d     time.Duration // what it was armed for
}

const (
	wpLabelPoll   = "poll"
	wpLabelReopen = "reopen"
)

// wpTimers is the explorer's TimerSource: FakeTimers' deadlines against the
// injected clock, each timer fired on its own so that the explorer decides
// the order of everything that is due at once. The dispatcher's poll timer
// is told apart by when it is armed: by Run first of all its timers, and
// then by the dispatcher straight after each tick the explorer fires, from
// a settled node, before the tick does anything else (dispatch).
type wpTimers struct {
	mu       sync.Mutex
	clock    domain.Clock
	pending  []*wpTimer
	nextPoll bool
	seq      int
}

func (x *wpTimers) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	now := x.clock.Now()
	if d <= 0 {
		ch <- now
		return ch
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	t := &wpTimer{at: now.Add(d), ch: ch, seq: x.seq, d: d}
	x.seq++
	if x.nextPoll {
		t.label, x.nextPoll = wpLabelPoll, false
	}
	x.pending = append(x.pending, t)
	return ch
}

// armPoll marks the next timer armed as the poll's.
func (x *wpTimers) armPoll() {
	x.mu.Lock()
	x.nextPoll = true
	x.mu.Unlock()
}

// take removes and returns the first pending timer f accepts, in arming
// order; nil when none.
func (x *wpTimers) take(f func(*wpTimer) bool) *wpTimer {
	x.mu.Lock()
	defer x.mu.Unlock()
	best := -1
	for i, t := range x.pending {
		if f(t) && (best < 0 || t.at.Before(x.pending[best].at) || t.at.Equal(x.pending[best].at) && t.seq < x.pending[best].seq) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	t := x.pending[best]
	x.pending = slices.Delete(x.pending, best, best+1)
	return t
}

// earliest is the deadline of the earliest pending timer that is not the
// poll's.
func (x *wpTimers) earliest() (time.Time, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var at time.Time
	for _, t := range x.pending {
		if t.label != wpLabelPoll && (at.IsZero() || t.at.Before(at)) {
			at = t.at
		}
	}
	return at, !at.IsZero()
}

// labelSince labels the unlabelled timers armed at or after seq.
func (x *wpTimers) labelSince(seq int, label string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	n := 0
	for _, t := range x.pending {
		if t.seq >= seq && t.label == "" {
			t.label = label
			n++
		}
	}
	return n
}

func (x *wpTimers) nextSeq() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.seq
}

func (x *wpTimers) String() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var parts []string
	for _, t := range x.pending {
		l := t.label
		if l == "" {
			l = "timer"
		}
		parts = append(parts, fmt.Sprintf("%s@%s", l, t.at.Sub(t0)))
	}
	return strings.Join(parts, " ")
}

// ---- the behavior and the gate ---------------------------------------------

// wpBehavior ends every turn in one final step. It counts the calls inside
// it per actor (two at once is two turns at once), the epochs its turns
// were claimed at, in order, and every message it was handed, with the
// epoch of each handing.
type wpBehavior struct {
	mu         sync.Mutex
	clock      domain.Clock
	inside     map[string]int
	calls      map[string][]*wpCall // per actor, the calls inside it now
	overlaps   []wpOverlap          // entries while every call inside had been told to stop (lease lost)
	epochs     map[string][]int64
	handed     map[int64]*wpHandings
	steps      map[string]int
	violations []string
	gate       wpHolder
	failFirst  bool    // the actor's first step fails: the crash policy parks it (the parked table)
	pre        *wpGate // holds the setup's step in turn before the point (a stall's), when set
	// twoStep: the actor's first step is not final: it commits the
	// setup's batch, and the turn's second step is the one a fault meets
	// (a resumed turn is then handed nothing it was handed before)
	twoStep bool
	failAt  int // the actor's step (counted over its turns) that fails, 0 none
	// failFirstN: the actor's first N steps (counted over its turns) fail, 0
	// none (wpCrashAgain: the setup's turn and its resumed turn crash)
	failFirstN int
	// failReceive: the actor's Receive (counted over its turns) that fails
	// before its turn commits anything, 0 none (wpStoppedCrash)
	failReceive int
	meter       int64 // the actor's first step's cost (micros), to cross a cap's stop
	// honours: a step held at the gate returns once its context is done
	// (wpHonours), as a behavior that honours its cancel does
	honours bool
	// receives is every Receive the behavior was handed, in order (the
	// closing orderings read the close's turn off it, wakeclosing_test.go)
	receives []wpReceive
}

// wpCall is one call inside the behavior: its context, its turn's epoch,
// and the node whose turn it is (the activation's lease holder).
type wpCall struct {
	ctx   context.Context
	epoch int64
	node  string
}

// wpHolder is what holds an actor at a named point: the explorer's gate,
// or the walk's.
type wpHolder interface{ at(point, agent string) }

// wpOverlap is an entry into the behavior for an actor while other calls
// for it were inside, every one of them told to stop: its context done,
// the lease lost (errLeaseLost). safety decides whether it is the stated
// residue; any other double entry is a violation at once.
type wpOverlap struct {
	agent, where string
	epoch        int64     // the entering turn's
	node         string    // the entering turn's node
	shutdown     []bool    // per turn still inside: told to stop by its node's shutdown (its context cancelled with no cause of ours), not by the lapse
	earlier      []int64   // the epochs of the turns still inside
	nodes        []string  // and their nodes, where the caller knows them ("" each in the explorer: wpResidue's provenAt and lapsedAt are handed it)
	at           time.Time // the clock at the entry
}

// enterLocked counts a call into the behavior and returns its handle for
// leaveLocked; the caller holds b.mu.
func (b *wpBehavior) enterLocked(ctx context.Context, id, where string, a domain.Agent) *wpCall {
	b.inside[id]++
	if b.inside[id] > 1 {
		told, earlier, nodes, shutdown := true, []int64{}, []string{}, []bool{}
		for _, c := range b.calls[id] {
			earlier, nodes = append(earlier, c.epoch), append(nodes, c.node)
			down := c.ctx.Err() != nil && context.Cause(c.ctx) == context.Canceled // the node's root context, done
			shutdown = append(shutdown, down)
			if c.ctx.Err() == nil || !errors.Is(context.Cause(c.ctx), errLeaseLost) && !down {
				told = false
			}
		}
		if told {
			b.overlaps = append(b.overlaps, wpOverlap{agent: id, where: where, epoch: a.Epoch, node: a.LeaseHolder, earlier: earlier, nodes: nodes, shutdown: shutdown, at: b.clock.Now()})
		} else {
			b.violations = append(b.violations, fmt.Sprintf("%s: the behavior entered twice at once for %s (epoch %d on %s), a turn inside not told to stop first (epochs inside %v on %v)", where, id, a.Epoch, a.LeaseHolder, earlier, nodes))
		}
	}
	c := &wpCall{ctx: ctx, epoch: a.Epoch, node: a.LeaseHolder}
	b.calls[id] = append(b.calls[id], c)
	return c
}

// leaveLocked counts call out of the behavior; the caller holds b.mu.
func (b *wpBehavior) leaveLocked(id string, call *wpCall) {
	b.inside[id]--
	b.calls[id] = slices.DeleteFunc(b.calls[id], func(c *wpCall) bool { return c == call })
}

func (b *wpBehavior) Receive(ctx context.Context, act domain.Activation) (domain.Turn, error) {
	id := act.Agent.ID
	b.mu.Lock()
	defer b.mu.Unlock()
	call := b.enterLocked(ctx, id, "Receive", act.Agent)
	if es := b.epochs[id]; len(es) > 0 && act.Agent.Epoch <= es[len(es)-1] {
		b.violations = append(b.violations, fmt.Sprintf("a turn of %s at epoch %d after one at %d: epochs must rise", id, act.Agent.Epoch, es[len(es)-1]))
	}
	b.epochs[id] = append(b.epochs[id], act.Agent.Epoch)
	rc := wpReceive{agent: id, epoch: act.Agent.Epoch, status: act.Agent.Status, failed: act.Agent.FailedTurns, node: act.Agent.LeaseHolder, at: b.clock.Now()}
	for _, m := range act.Batch {
		b.hand(id, act.Agent.Epoch, m.Seq)
		if m.Kind == domain.KindTerminate {
			rc.terminate = m.Seq
		}
	}
	b.receives = append(b.receives, rc)
	b.leaveLocked(id, call)
	if b.failReceive > 0 && len(b.epochs[id]) == b.failReceive {
		return nil, errors.New("boom on resume")
	}
	return &wpTurn{b: b, act: act}, nil
}

// wpHandings is one message's handings to the behavior: its actor and,
// in order, the epoch of the turn each handing was to.
type wpHandings struct {
	agent  string
	epochs []int64
}

// hand records that the actor's turn at epoch was handed the message; the
// caller holds b.mu.
func (b *wpBehavior) hand(agent string, epoch int64, seq int64) {
	h := b.handed[seq]
	if h == nil {
		h = &wpHandings{agent: agent}
		b.handed[seq] = h
	}
	h.epochs = append(h.epochs, epoch)
}

type wpTurn struct {
	b   *wpBehavior
	act domain.Activation
}

func (t *wpTurn) Step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	b, id := t.b, t.act.Agent.ID
	b.mu.Lock()
	call := b.enterLocked(ctx, id, "Step", t.act.Agent)
	for _, m := range merged {
		b.hand(id, t.act.Agent.Epoch, m.Seq)
	}
	b.steps[id]++
	fail := b.failFirst && b.steps[id] == 1 || b.failAt > 0 && b.steps[id] == b.failAt || b.steps[id] <= b.failFirstN
	done := !b.twoStep || b.steps[id] > 1
	var meter domain.Meter
	if b.meter > 0 && b.steps[id] == 1 {
		meter = domain.Meter{domain.CounterCostMicros: b.meter}
	}
	honours := b.honours
	// the close: a batch with a terminate in it is the actor's last turn, and
	// its step closes the actor as the loop's host does (it lets the terminate
	// go, and the step moves the actor to closed)
	closes := slices.ContainsFunc(t.act.Batch, func(m domain.Message) bool { return m.Kind == domain.KindTerminate })
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.leaveLocked(id, call)
		b.mu.Unlock()
	}()
	if b.pre != nil {
		b.pre.at(wpInTurn, id)
	}
	if g, ok := b.gate.(*wpGate); ok && honours {
		if g.atOrDone(ctx, wpInTurn, id) {
			return domain.Step{}, ctx.Err()
		}
	} else {
		b.gate.at(wpInTurn, id)
	}
	if fail {
		return domain.Step{}, errors.New("boom")
	}
	if closes {
		return domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}, nil
	}
	return domain.Step{Recorded: raw(`[]`), Done: done, Meter: meter}, nil
}

// wpGate holds the actor under test at one point, at its first visit
// there, until let go; every other visit, and every visit once let go,
// passes. Every point's hook calls it.
type wpGate struct {
	mu      sync.Mutex
	agent   string
	point   string
	visits  map[string]int
	visit   int // the visit to point it holds at (0: the first)
	open    bool
	arrived chan struct{}
	release chan struct{}
	note    func(string)
}

func newGate(point string, note func(string)) *wpGate {
	return &wpGate{point: point, visits: map[string]int{}, arrived: make(chan struct{}), release: make(chan struct{}), note: note}
}

func (g *wpGate) at(point, agent string) { g.atOrDone(nil, point, agent) }

// atOrDone is at, given up when ctx (nil: never) is done first: true says
// it was.
func (g *wpGate) atOrDone(ctx context.Context, point, agent string) bool {
	g.mu.Lock()
	if agent != g.agent {
		g.mu.Unlock()
		return false
	}
	g.visits[point]++
	visit := g.visits[point]
	hold := !g.open && point == g.point && visit == max(g.visit, 1)
	g.mu.Unlock()
	g.note(fmt.Sprintf("hook %s (visit %d)", point, visit))
	if !hold {
		return false
	}
	g.note("held at " + point)
	close(g.arrived)
	var done <-chan struct{}
	if ctx != nil {
		done = ctx.Done()
	}
	select {
	case <-g.release:
		g.note("let go at " + point)
		return false
	case <-done:
		g.note("its context done at " + point + ": it returns")
		return true
	}
}

// let opens the gate for good.
func (g *wpGate) let() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.open {
		g.open = true
		close(g.release)
	}
}

// ---- one ordering -----------------------------------------------------------

// The stages of the liveness check, in order: what a message was taken by.
const (
	wpStageNow       = iota // released and settled, no poll tick
	wpStagePoll             // one poll tick
	wpStageNotBefore        // the clock at an open turn's not-before (K-40, W24), one poll tick; only for wpCrashAgain
	wpStageHold             // the rest of the hold, its timers, one poll tick
	wpStageLease            // the lease's TTL, its timers, one poll tick
	wpStageLater            // ten minutes more, for the dump only: past every bound
)

var wpStageNames = []string{"now", "after one poll", "after the not-before and a poll", "after the hold and a poll", "after the lease and a poll", "only ten minutes later"}

// boundStage is the last stage within a bound.
func boundStage(b wpBound) int {
	switch b {
	case wpNow:
		return wpStageNow
	case wpPoll:
		return wpStagePoll
	case wpHoldThenPoll:
		return wpStageHold
	case wpLeaseThenPoll:
		return wpStageLease
	case wpNotBefore:
		return wpStageNotBefore
	}
	return -1
}

type explorer struct {
	t   *testing.T
	o   wpOrdering
	x   wpExpect
	h   *harness
	rec *recordingActivity
	tm  *wpTimers
	beh *wpBehavior
	g   *wpGate
	pre *wpGate // the setup's stall (wpBehavior.pre); nil when none
	f   forest

	mu    sync.Mutex
	trail []string // what the explorer did and what the hooks said, in order

	seqs      []int64       // per expected message, its seq
	setup     []int64       // the setup's messages
	filler    *forest       // the actor that fills the node (wpFull); nil otherwise
	fillerMsg int64         // its setup message
	own       map[int]int64 // per own-timer-due event, the timer it brings due
	watchDown bool
	failures  []string

	fs    *faultStore    // the node's store in a fault set's ordering (wpFaulty); nil otherwise
	fired map[string]int // per store call, the injected failures the node met
	down  bool           // the node was shut down (wpShutdown): another node polls in its place

	atRelease int // the behavior's Receives once the held resident was let go (checkUnparkAcrossACrash)

	residue int // the overlaps safety found to be the stated residue

	back wpBacking // the real store the ordering runs over; nil: the harness's memory store
}

// wpBacking is a real store an ordering runs over (SQLite or Postgres,
// wakestores_integration_test.go) in place of the harness's memory store.
// Its store is what the node, the other node and the harness's helpers are
// handed; the rest stands in for what the explorer asks of the memory
// store by name (DropWorkNotices, DropWatches) and for the part of the
// settle a bubble cannot do over a real store.
type wpBacking interface {
	// store is the store the nodes and the helpers use
	store() Store
	// dropNext loses the next work notice the store raises for agent, as
	// DropWorkNotices(1) does for the memory store's next one; dropped ends
	// it and says how many it lost (-1: it could not see the store's
	// notices, no watch being open)
	dropNext(agent string)
	dropped() int
	// dropWatches ends every watch open now, as DropWatches does
	dropWatches()
	// pump is the settle's second half: after synctest.Wait, it waits for
	// every notice the store raised so far to reach it and hands them to
	// the nodes' watches; it says whether it handed any (the settle then
	// waits again)
	pump(t *testing.T) bool
	// replay is the test the ordering runs under and its build tags, for
	// the replay line
	replay() (test, tags string)
}

func (e *explorer) note(s string) {
	e.mu.Lock()
	e.trail = append(e.trail, fmt.Sprintf("[%s] %s", e.h.clock.Now().Sub(t0), s))
	e.mu.Unlock()
}

func (e *explorer) failf(format string, args ...any) {
	e.failures = append(e.failures, fmt.Sprintf(format, args...))
}

// settle lets what the last action started run until every goroutine of
// the node is durably blocked, and counts the injected failures it met.
// Over a real store whose notices reach the node from outside the bubble
// (wpBacking.pump), it hands them on and waits again until none is left.
func (e *explorer) settle() {
	synctest.Wait()
	for e.back != nil && e.back.pump(e.t) {
		synctest.Wait()
	}
	if e.fs == nil {
		return
	}
	for {
		select {
		case f := <-e.fs.failed:
			e.note("injected failure: " + f.op)
			e.fired[f.op]++
		default:
			return
		}
	}
}

// handOn lets the setup's notices reach the node before the explorer
// waits for the resident to arrive at its point: over a store whose
// notices reach the node from outside the bubble only a settle hands them
// on (wpBacking.pump). On the memory store and SQLite the notice is in the
// node's channel already, and this does nothing.
func (e *explorer) handOn() {
	if e.back != nil {
		e.settle()
	}
}

// disarm takes back every fault armed and not yet spent but the renewals'
// (a lapse fails them for good): a one-shot fault is the node's next call
// of its kind once the resident is let go, and spent by then or never, so
// a later turn's call is never the one it fails.
func (e *explorer) disarm() {
	if e.fs == nil {
		return
	}
	e.fs.mu.Lock()
	defer e.fs.mu.Unlock()
	for op := range e.fs.armed {
		if op != "RenewLeases" {
			delete(e.fs.armed, op)
		}
	}
}

// wpExplore runs one ordering over the memory store; the caller is inside
// its bubble.
func wpExplore(t *testing.T, o wpOrdering, x wpExpect) wpResult { return wpExploreOn(t, o, x, nil) }

// wpExploreOn runs one ordering over back (nil: the memory store); the
// caller is inside its bubble.
func wpExploreOn(t *testing.T, o wpOrdering, x wpExpect, back wpBacking) wpResult {
	e := &explorer{t: t, o: o, x: x, rec: &recordingActivity{}, tm: &wpTimers{}, own: map[int]int64{}, fired: map[string]int{}, back: back}
	gatePoint := o.point
	if o.point == wpFull {
		gatePoint = wpInTurn // the filler's turn
	}
	e.g = newGate(gatePoint, e.note)
	e.beh = &wpBehavior{inside: map[string]int{}, calls: map[string][]*wpCall{}, epochs: map[string][]int64{}, handed: map[int64]*wpHandings{}, steps: map[string]int{},
		gate: e.g, failFirst: o.config == wpParked, honours: wpHonoursCancel(o.config)}
	e.h = newHarnessDeps(t, func(c *Config) {
		if o.config == wpZero || o.config == wpReleaseFails {
			c.IdleHibernate = 0
		}
		if o.config == wpOneSlot {
			c.MaxResidents = 1
		}
	}, func(d *Deps) {
		e.tm.clock = d.Clock
		d.Timers = e.tm
		d.Behavior = e.beh
		d.Activity = e.rec
		d.Logger = slog.New(slog.DiscardHandler)
		if back != nil {
			d.Coord = back.store()
		}
		if wpFaulty(o) {
			e.fs = &faultStore{Store: d.Coord, armed: map[string][]faultMode{}, failed: make(chan failedCall, 64), renewals: make(chan error, 64)}
			d.Coord = e.fs
		}
	})
	if back != nil {
		e.h.store = back.store()
	}
	e.beh.clock = e.h.clock
	t.Cleanup(func() { // before the harness stops the node (cleanups run last first)
		e.g.let()
		if e.pre != nil {
			e.pre.let()
		}
	})
	n := e.h.node
	n.hooks.turnEnd = func(id string, epoch int64, exit turnExit) {
		e.note(fmt.Sprintf("turn end epoch %d: %s (parked %v)", epoch, exit, exit.Parked))
		if exit.Final {
			e.g.at(wpTurnEnd, id)
		} else {
			e.g.at(wpForgotten, id)
		}
	}
	n.hooks.asking = func(id string) { e.g.at(wpAsking, id) }
	n.hooks.asked = func(id string) { e.g.at(wpAsked, id) }
	n.hooks.idle = func(id string) { e.g.at(wpHold, id) }
	n.hooks.leaving = func(id string) { e.g.at(wpLeaving, id) }
	n.hooks.unregistered = func(id string) { e.g.at(wpUnregistered, id) }
	n.hooks.hibernated = func(id string) {
		e.note("hibernated")
		e.g.at(wpReleased, id)
	}
	n.hooks.linger = func(id string, d time.Duration) {
		e.note(fmt.Sprintf("linger %s", d))
		e.g.at(wpLingering, id)
	}
	n.hooks.waitingAlone = func(string) { e.note("a re-host waits for the previous host") }
	n.hooks.watch = func(name, state string) { e.note("watch " + name + " " + state) }
	n.hooks.notice = func(_, outcome, state string) { e.note("notice " + outcome + " " + state) }

	var mods map[string]json.RawMessage
	if o.config == wpParked || o.config == wpWatchdogParked {
		mods = parked()
	}
	stalls := o.config == wpWatchdog || o.config == wpWatchdogParked || o.config == wpWatchdogFirst
	if stalls {
		e.pre = newGate(wpInTurn, func(s string) { e.note("pre-gate: " + s) })
		e.beh.pre = e.pre
	}
	if o.config == wpWatchdog {
		// the stall is in the turn's second step, its first committed
		e.beh.twoStep, e.pre.visit = true, 2
	}
	var caps []domain.Cap
	switch o.config {
	case wpCrash:
		e.beh.twoStep, e.beh.failAt = true, 2 // the second step fails, the first committed
	case wpCrashFirst:
		e.beh.failAt = 1 // the first step fails, its batch not committed
	case wpCrashAgain:
		e.beh.failFirstN = 2 // the first step fails and so does the resumed turn's: the second marker is the held one
		e.g.visit = 2        // held at the second turn's end, the first passes
	case wpTwoStep:
		e.beh.twoStep = true // the setup's turn has a second step, whose drain meets what came while the first was held
	case wpStopped:
		e.beh.twoStep, e.beh.meter, caps = true, 120, stopAt(100) // the first step's commit crosses the stop
	case wpStoppedCrash:
		e.beh.twoStep, e.beh.meter, caps = true, 120, stopAt(100)
		e.beh.failReceive = 2 // the resumed turn's Receive fails: the setup's was the first
	}
	e.f = e.h.createForestWith(forestOpts{modules: mods, caps: caps, child: o.child})
	e.g.agent = e.f.root.ID
	if e.pre != nil {
		e.pre.agent = e.f.root.ID
	}
	e.h.bootDirect(e.f)
	if o.point == wpFull {
		f := e.h.createForest(nil)
		e.h.bootDirect(f)
		e.filler = &f
		e.g.agent = f.root.ID
	}
	// an own timer is one the actor's last turn set: in the inbox before
	// the point, coming due at the clock event that brings it due (past
	// whatever the setup moved the clock by: a stall)
	clock := t0.Add(wpClaimOff(o.config, e.h.cfg.LeaseTTL))
	if stalls {
		clock = clock.Add(e.h.node.cfg.StallTimeout)
	}
	for i, ev := range o.events {
		switch ev {
		case wpOwnTimerDue, wpOtherSendDue:
			clock = clock.Add(wpDelta)
		case wpRenewalsLapse:
			clock = clock.Add(e.h.cfg.LeaseTTL)
		case wpRenewalFails:
			clock = clock.Add(e.h.cfg.LeaseTTL / 3)
		}
		if ev == wpOwnTimerDue {
			e.own[i] = e.h.timer(e.f, clock)
		}
	}
	if o.config == wpReleaseFails {
		e.fs.arm("ReleaseLease", failError) // the node's first release: the setup's hibernation
	}
	if o.point != wpBeforeRun {
		e.tm.armPoll() // Run arms the poll's timer first
		e.h.start()
	}
	if o.point == wpBeforeRun {
		// no resident and no node yet: the events come before Run
	} else if e.filler != nil {
		// the node fills: the other actor's turn, held in its step
		e.fillerMsg = e.h.post(*e.filler, "first", e.h.clock.Now())
		e.handOn()
		select {
		case <-e.g.arrived:
		case <-time.After(waitFor):
			t.Fatalf("ordering %s: the other actor never filled the node\n%s", o.Name(), e.dump())
		}
	} else if o.point != wpNone {
		if off := wpClaimOff(o.config, e.h.cfg.LeaseTTL); off > 0 {
			e.advance(off) // the claim lands off the renewal's ticks
		}
		first := e.h.post(e.f, "first", e.h.clock.Now())
		e.setup = append(e.setup, first)
		if len(x.msgs) > 0 && x.msgs[0].event < 0 {
			e.seqs = append(e.seqs, first) // the oracle measures it (wpCompose)
		}
		if e.pre != nil {
			// the setup's turn stalls: held in its step past StallTimeout,
			// the watchdog aborts it, then the step returns
			e.handOn()
			select {
			case <-e.pre.arrived:
			case <-time.After(waitFor):
				t.Fatalf("ordering %s: the setup's turn never reached its step\n%s", o.Name(), e.dump())
			}
			e.settle()
			e.note("the setup's turn stalls")
			e.advance(e.h.node.cfg.StallTimeout)
			e.pre.let()
		}
		e.handOn()
		if o.config == wpCrashAgain {
			// the setup's turn crashed (the gate passed its first end); the
			// poll resumes it at once (no failed turn yet), and it crashes
			// again: the second end is the one held
			e.settle()
			e.firePoll("setup: the poll resumes the crashed turn")
		}
		select {
		case <-e.g.arrived:
		case <-time.After(waitFor): // a hang guard: in the bubble it fires once nothing else can move
			t.Fatalf("ordering %s: the resident never reached %s\n%s", o.Name(), o.point, e.dump())
		}
	}
	e.settle()
	e.note("at " + o.point)

	for i, ev := range o.events {
		e.deliver(i, ev)
	}
	if o.point == wpBeforeRun {
		e.note("Run")
		e.tm.armPoll()
		e.h.start()
		e.settle()
	}

	// liveness
	e.note("let go")
	e.g.let()
	e.settle()
	e.atRelease = len(e.receivesOf(e.f.root.ID))
	taken := make([]int, len(e.seqs))
	for i := range taken {
		taken[i] = -1
	}
	check := func(stage int) bool {
		done := e.processed()
		all := true
		for i, seq := range e.seqs {
			if taken[i] < 0 && (done[seq] > 0 || e.x.closes && e.resolved(seq)) {
				taken[i] = stage
			}
			if taken[i] < 0 {
				all = false
			}
		}
		return all
	}
	for stage := wpStageNow; stage <= wpStageLater; stage++ {
		switch stage {
		case wpStagePoll:
			e.pollTick("liveness: one poll tick")
		case wpStageNotBefore:
			if e.o.config != wpCrashAgain {
				continue
			}
			e.advanceTo(e.notBefore())
			e.pollTick("liveness: the open turn's not-before reached, one poll tick")
		case wpStageHold:
			if r, ok := e.resident(); ok && r.Until != nil {
				e.advanceTo(*r.Until)
			}
			e.pollTick("liveness: the hold over, one poll tick")
		case wpStageLease:
			e.advance(e.h.cfg.LeaseTTL)
			e.pollTick("liveness: the lease's TTL over, one poll tick")
		case wpStageLater:
			e.advance(10 * time.Minute)
			e.pollTick("ten minutes later, one poll tick")
		}
		if stage == wpStageNow {
			e.disarm()
		}
		if check(stage) {
			break
		}
	}
	e.checkFires()
	e.checkLapse()
	e.checkClosing()
	e.checkUnparkAcrossACrash(taken)

	r := wpResult{name: o.Name(), expect: x, taken: taken}
	for i, m := range x.msgs {
		want := boundStage(m.bound)
		switch {
		case taken[i] < 0:
			e.failf("message %d (event %d, %s) was never taken; its row: %s %v, bound %s", i, m.event, wpEventName(o, m.event), m.row, m.windows, m.bound)
		case taken[i] > want:
			e.failf("message %d (event %d, %s) was taken %s; its row: %s %v, bound %s", i, m.event, wpEventName(o, m.event), wpStageNames[taken[i]], m.row, m.windows, m.bound)
		case taken[i] < want && m.bound == wpNotBefore && !e.x.closes:
			e.failf("message %d (event %d, %s) was taken %s, before its open turn's not-before; its row: %s %v, bound %s", i, m.event, wpEventName(o, m.event), wpStageNames[taken[i]], m.row, m.windows, m.bound)
		case taken[i] < want:
			r.sooner = true
		}
	}
	e.safety()
	r.residue = e.residue
	if len(e.failures) > 0 {
		r.failed = true
		test, tags := "TestWakePathOrderings", ""
		if e.back != nil {
			test, tags = e.back.replay()
		}
		if e.x.closes {
			test = strings.Replace(test, "TestWakePath", "TestWakePathClosing", 1)
		}
		t.Errorf("ordering %s\nreplay: go test%s ./runtime/ -race -run '%s'\nexpected:\n%s\nfailed:\n  %s\n%s",
			o.Name(), tags, wpReplayIn(test, o), e.expected(taken), strings.Join(e.failures, "\n  "), e.dump())
	}
	return r
}

// wpEventName is event i's name; -1 is the setup's message.
func wpEventName(o wpOrdering, i int) string {
	if i < 0 {
		return "the setup's message"
	}
	return o.events[i]
}

func wpReplay(o wpOrdering) string { return wpReplayIn("TestWakePathOrderings", o) }

// wpReplayIn is the -run pattern that replays o under the test named.
func wpReplayIn(test string, o wpOrdering) string {
	parts := []string{"^" + test + "$"}
	for _, p := range strings.Split(o.Name(), "/") {
		parts = append(parts, "^"+p+"$")
	}
	return strings.Join(parts, "/")
}

// deliver delivers the ordering's event i and checks its notice.
func (e *explorer) deliver(i int, ev string) {
	t := e.t
	e.h.node.FlushEvents()
	notices := len(e.noticeEvents())
	restored := len(e.rec.of(domain.NodeEventWatchRestored))
	now := e.h.clock.Now()
	e.note("event " + ev)
	switch ev {
	case wpMsg:
		e.seqs = append(e.seqs, e.h.post(e.f, fmt.Sprintf("m%d", i), now))
	case wpMsgDropped:
		e.dropNext()
		e.seqs = append(e.seqs, e.h.post(e.f, fmt.Sprintf("m%d", i), now))
		e.dropEnd()
	case wpPollTick:
		e.firePoll("event: a poll tick")
	case wpOwnTimerDue:
		e.seqs = append(e.seqs, e.own[i])
		e.advance(wpDelta)
	case wpOtherSendDue:
		seq, _, err := e.h.store.InsertMessage(context.Background(), domain.Message{
			ID: id("peer"), SessionID: e.f.session.ID, ToAgent: e.f.root.ID, FromAgent: "peer-of-" + e.f.root.ID,
			Kind: domain.KindPeerMsg, Payload: raw(`{"text":"later"}`), DeliverAt: now.Add(wpDelta), CreatedAt: now,
		}, now)
		require.NoError(t, err)
		e.seqs = append(e.seqs, seq)
		e.advance(wpDelta)
	case wpPollOtherNode:
		e.otherNodePolls()
	case wpWatchLost:
		if !e.watchDown {
			since := e.tm.nextSeq()
			if e.back != nil {
				e.back.dropWatches()
			} else {
				e.h.coord.DropWatches()
			}
			e.settle()
			if got := e.tm.labelSince(since, wpLabelReopen); got != 2 {
				e.failf("event %d (watch-lost): %d reopen timers armed, not the two watches' (%s)", i, got, e.tm)
			}
			e.watchDown = true
		}
	case wpWatchRestored:
		if e.watchDown {
			for {
				rt := e.tm.take(func(t *wpTimer) bool { return t.label == wpLabelReopen })
				if rt == nil {
					break
				}
				rt.ch <- e.h.clock.Now()
				e.settle()
			}
			e.watchDown = false
		}
	case wpUnpark:
		seq, _, err := e.h.store.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: e.f.session.ID, ToAgent: e.f.root.ID,
			Kind: domain.KindUnpark, Payload: raw(`{"by":"` + domain.UnparkByOperator + `","reason":"crash"}`), DeliverAt: now, CreatedAt: now}, now)
		require.NoError(t, err)
		e.seqs = append(e.seqs, seq)
	case wpUnparkDropped:
		e.dropNext()
		seq, _, err := e.h.store.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: e.f.session.ID, ToAgent: e.f.root.ID,
			Kind: domain.KindUnpark, Payload: raw(`{"by":"` + domain.UnparkByOperator + `","reason":"crash"}`), DeliverAt: now, CreatedAt: now}, now)
		e.dropEnd()
		require.NoError(t, err)
		e.seqs = append(e.seqs, seq)
	case wpOwnTimerLater:
		// the actor's own timer, due within the hold: future-dated, so no
		// notice (§3.2 e7)
		e.seqs = append(e.seqs, e.h.timer(e.f, now.Add(wpLater)))
	case wpAgentReadFails, wpInboxReadFails, wpClaimFails:
		e.fs.arm(wpFaultOp[ev], failError)
	case wpShutdown:
		e.h.cancel()
		e.down = true
	case wpRenewalsLapse:
		// every renewal from here on fails (for good: disarm keeps these),
		// and the lease's TTL passes with its renewal ticks
		for range 1000 {
			e.fs.arm("RenewLeases", failError)
		}
		e.advance(e.h.cfg.LeaseTTL)
	case wpRenewalFails:
		// the next renewal fails, and one renewal interval passes with its
		// tick
		e.fs.arm("RenewLeases", failError)
		e.advance(e.h.cfg.LeaseTTL / 3)
	default:
		if !e.deliverClosing(i, ev, now) {
			t.Fatalf("no event %q", ev)
		}
	}
	e.settle()
	e.h.node.FlushEvents()
	if e.back != nil && (ev == wpMsgDropped || ev == wpUnparkDropped || ev == wpTerminateDropped) {
		// the notice the event's insert raises is the one it loses: the
		// memory store raises one for a due message (InsertMessage); a real
		// store that raises none, or more, differs from it
		if n := e.back.dropped(); n >= 0 && n != 1 {
			e.failf("event %d (%s): the store raised %d work notices for its message where the memory store raises one", i, ev, n)
		}
	}

	// the notice W2's event shows for it
	var got []string
	for _, ne := range e.noticeEvents()[notices:] {
		count := 1
		fmt.Sscan(ne.Fields[domain.NodeFieldCount], &count)
		w := &wpNotice{outcome: ne.Fields[domain.NodeFieldOutcome], state: ne.Fields[domain.NodeFieldState]}
		for range count {
			got = append(got, w.String())
		}
	}
	want := []string{}
	if n := e.x.notices[i]; n != nil {
		want = []string{n.String()}
	}
	if !slices.Equal(want, got) {
		e.failf("event %d (%s) matches no row: its notice event says %v, the oracle %v", i, ev, got, want)
	}
	if why := e.x.cannot[i]; why != "" {
		if len(e.rec.of(domain.NodeEventWatchRestored)) != restored {
			e.failf("event %d (%s) cannot happen (%s), and the node restored a watch", i, ev, why)
		}
	}
}

// dropNext loses the next work notice for the actor under test; the memory
// store loses its next notice whatever it is for, which inside a settled
// node is the insert's. dropEnd ends it: on a real store after the settle
// that waits for the notice (deliver checks what it lost).
func (e *explorer) dropNext() {
	if e.back != nil {
		e.back.dropNext(e.f.root.ID)
		return
	}
	e.h.coord.DropWorkNotices(1)
}

func (e *explorer) dropEnd() {
	if e.back == nil {
		e.h.coord.DropWorkNotices(0)
	}
}

// checkFires asserts that each armed fault failed as many of the node's
// calls as the oracle says (wpExpect.fires; -1 at least one).
func (e *explorer) checkFires() {
	if e.fs == nil {
		return
	}
	ops := map[string]bool{}
	for op := range e.x.fires {
		ops[op] = true
	}
	for op := range e.fired {
		ops[op] = true
	}
	for op := range ops {
		want, got := e.x.fires[op], e.fired[op]
		if want < 0 && got == 0 || want >= 0 && got != want {
			e.failf("the fault on %s failed %d of the node's calls, the oracle %d (-1: at least one)", op, got, want)
		}
	}
}

// noticeEvents is every notice event written for the actor under test.
func (e *explorer) noticeEvents() []domain.NodeEvent {
	var out []domain.NodeEvent
	for _, ne := range e.rec.of(domain.NodeEventNotice) {
		if ne.Fields[agentKey] == e.f.root.ID {
			out = append(out, ne)
		}
	}
	return out
}

// pollTick is a liveness stage's poll tick: the dispatcher's, and in a
// fault set's ordering also every resident's retry timer (a timer of P a
// resident arms after a failed read while asking: §4 A/e16 "a retry timer
// of P", the poll interval on purpose), which comes due by the same tick.
func (e *explorer) pollTick(why string) {
	if e.down {
		e.note(why + ": the node is down, another node's")
		e.otherNodePolls()
		return
	}
	e.firePoll(why)
	if e.fs == nil {
		return
	}
	var due []*wpTimer
	for {
		rt := e.tm.take(func(t *wpTimer) bool { return t.label == "" && t.d == e.h.cfg.PollInterval })
		if rt == nil {
			break
		}
		due = append(due, rt)
	}
	for _, rt := range due {
		e.note("timer fires: a resident's retry")
		rt.ch <- e.h.clock.Now()
		e.settle()
	}
}

// notBefore is the instant the actor under test's open turn may be claimed
// from (K-40: its newest step's commit time plus the backoff of its failed
// turns, domain.OpenTurnNotBefore), read from the store.
func (e *explorer) notBefore() time.Time {
	id := e.f.root.ID
	a := e.h.agent(id)
	st := e.h.steps(id, a.Epoch)
	for ep := a.Epoch; len(st) == 0 && ep > 1; {
		ep--
		st = e.h.steps(id, ep)
	}
	if len(st) == 0 {
		e.t.Fatalf("no step of %s to take a not-before from\n%s", id, e.dump())
	}
	return domain.OpenTurnNotBefore(st[len(st)-1].CommittedAt, a.FailedTurns)
}

// firePoll fires the dispatcher's poll tick now and lets it run.
func (e *explorer) firePoll(why string) {
	pt := e.tm.take(func(t *wpTimer) bool { return t.label == wpLabelPoll })
	if pt == nil {
		e.t.Fatalf("%s: no poll timer is armed (%s)\n%s", why, e.tm, e.dump())
	}
	e.note(why)
	e.tm.armPoll() // the dispatcher re-arms first thing on the tick
	pt.ch <- e.h.clock.Now()
	e.settle()
}

// advance moves the clock by d, firing every timer but the poll's that
// comes due on the way, each at its deadline and one at a time.
func (e *explorer) advance(d time.Duration) { e.advanceTo(e.h.clock.Now().Add(d)) }

func (e *explorer) advanceTo(to time.Time) {
	for {
		at, ok := e.tm.earliest()
		if !ok || at.After(to) {
			break
		}
		if at.After(e.h.clock.Now()) {
			e.h.clock.Set(at)
		}
		tm := e.tm.take(func(t *wpTimer) bool { return t.label != wpLabelPoll && !t.at.After(at) })
		e.note("timer fires: " + cmp.Or(tm.label, "timer"))
		tm.ch <- e.h.clock.Now()
		e.settle()
	}
	if to.After(e.h.clock.Now()) {
		e.h.clock.Set(to)
	}
}

// otherNodePolls has a second node on the same store run one poll tick;
// it then stops (handing back whatever it took and holds), so the node
// under test is again the only one.
func (e *explorer) otherNodePolls() {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := e.h.cfg
	cfg.NodeID = "node-c"
	other := New(cfg, Deps{Coord: e.h.store, Streams: e.h.eph, Behavior: e.beh, Clock: e.h.clock,
		Timers: NewFakeTimers(e.h.clock), Logger: slog.New(slog.DiscardHandler)})
	done := make(chan error, 1)
	go func() { done <- other.Run(ctx) }()
	recv(e.t, other.Ready(), "the other node ready")
	other.Kick()
	e.settle()
	e.note(fmt.Sprintf("the other node polled; it holds %d", other.Residents()))
	cancel()
	require.NoError(e.t, recv(e.t, done, "the other node stops"))
	e.settle()
}

// processed counts each message's consumption over every committed step.
func (e *explorer) processed() map[int64]int { return e.processedOf(e.f.root.ID) }

func (e *explorer) processedOf(agentID string) map[int64]int {
	a := e.h.agent(agentID)
	out := map[int64]int{}
	for ep := int64(1); ep <= a.Epoch; ep++ {
		for _, st := range e.h.steps(a.ID, ep) {
			for _, s := range st.Processed {
				out[s]++
			}
		}
	}
	return out
}

func (e *explorer) resident() (domain.NodeResident, bool) {
	for _, r := range e.h.node.Reflection().Residents {
		if r.AgentID == e.f.root.ID {
			return r, true
		}
	}
	return domain.NodeResident{}, false
}

// safety: the behavior never ran twice at once for the actor, its epochs
// rose, every message was consumed at most once (the setup's exactly
// once), and handed by the rule of docs/wake-path.md §2: handing is at
// least once by design (a turn that commits nothing leaves the inbox as it
// was), so a message may be handed again, but only at a later epoch and
// only after a turn that committed no step consuming it; the handing whose
// turn consumed it is its last. Each breach says which of these it is.
func (e *explorer) safety() {
	for _, f := range wpSafety(e.beh, []string{e.f.root.ID}, e.h.agent, e.h.steps) {
		e.failf("%s", f)
	}
	e.beh.mu.Lock()
	overlaps := slices.Clone(e.beh.overlaps)
	e.beh.mu.Unlock()
	for _, ov := range overlaps {
		e.residueOf(ov)
	}
	done := e.processed()
	if e.filler != nil {
		if got := e.processedOf(e.filler.root.ID)[e.fillerMsg]; got != 1 {
			e.failf("the other actor's message %d consumed %d times", e.fillerMsg, got)
		}
	}
	for _, seq := range e.setup {
		if done[seq] != 1 {
			e.failf("the setup's message %d consumed %d times", seq, done[seq])
		}
	}
}

// wpSafety is the safety the explorer and the walk check over what the
// behavior saw and what the store committed (agent and steps read it):
// the behavior's own violations (entered twice at once, epochs not
// rising), the handing rule, and no message consumed more than once by the
// actors named or any the behavior was handed a message for.
func wpSafety(beh *wpBehavior, actors []string, agent func(string) domain.Agent, steps func(string, int64) []domain.TurnStep) []string {
	var out []string
	failf := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	beh.mu.Lock()
	for _, v := range beh.violations {
		failf("safety: %s", v)
	}
	handed := make(map[int64]wpHandings, len(beh.handed))
	for seq, h := range beh.handed {
		handed[seq] = wpHandings{agent: h.agent, epochs: slices.Clone(h.epochs)}
	}
	beh.mu.Unlock()
	// per message, the epochs whose committed steps consumed it
	consumedAt := map[int64][]int64{}
	agents := map[string]bool{}
	for _, id := range actors {
		agents[id] = true
	}
	for _, h := range handed {
		agents[h.agent] = true
	}
	for id := range agents {
		a := agent(id)
		for ep := int64(1); ep <= a.Epoch; ep++ {
			for _, st := range steps(id, ep) {
				for _, seq := range st.Processed {
					consumedAt[seq] = append(consumedAt[seq], ep)
				}
			}
		}
	}
	seqs := slices.Sorted(maps.Keys(handed))
	for _, seq := range seqs {
		h := handed[seq]
		eps := h.epochs
		for i := 1; i < len(eps); i++ {
			switch {
			case eps[i] == eps[i-1]:
				failf("safety: message %d handed twice at epoch %d (handed at epochs %v)", seq, eps[i], eps)
			case eps[i] < eps[i-1]:
				failf("safety: message %d handed at epoch %d after epoch %d: the epochs it is handed at must rise (handed at epochs %v)", seq, eps[i], eps[i-1], eps)
			}
		}
		for _, ep := range eps[:len(eps)-1] {
			if slices.Contains(consumedAt[seq], ep) {
				failf("safety: message %d handed again after the turn at epoch %d committed a step consuming it (handed at epochs %v)", seq, ep, eps)
			}
		}
		if c := consumedAt[seq]; len(c) > 0 && !slices.Contains(c, eps[len(eps)-1]) {
			failf("safety: message %d consumed at epoch %v, not by the turn of its last handing (handed at epochs %v)", seq, c, eps)
		}
	}
	for _, seq := range slices.Sorted(maps.Keys(consumedAt)) {
		if n := len(consumedAt[seq]); n > 1 {
			failf("safety: message %d consumed %d times", seq, n)
		}
	}
	return out
}

// residueOf checks one entry into the behavior made while every call
// inside for the actor had been told to stop (wpOverlap), narrowly: it is
// the stated residue (docs/wake-path.md §2: a behavior that does not honour
// its context can overlap another node's turn until it returns) only where
// the oracle says this ordering reaches it (wpExpect.residue), and only by
// the residue's rule (wpResidue). Anything else is a failure.
func (e *explorer) residueOf(ov wpOverlap) {
	if !e.x.residue {
		e.failf("safety: %s: the behavior entered for %s at epoch %d while turns at epochs %v, told to stop, were still in it: the oracle allows no overlap here", ov.where, ov.agent, ov.epoch, ov.earlier)
		return
	}
	on := func(f func(string, int64) (time.Time, bool)) func(string, string, int64) (time.Time, bool) {
		return func(_, agent string, epoch int64) (time.Time, bool) { return f(agent, epoch) }
	}
	n, fails := wpResidue(ov, e.h.cfg.LeaseTTL, on(e.claimedAt), on(e.lapsedAt), e.committedAt)
	e.residue += n
	for _, f := range fails {
		e.failf("%s", f)
	}
}

// wpResidue is the residue's rule (docs/wake-path.md §2, W20): each turn
// still inside (ov.earlier, its node ov.nodes[i] where known) was given up
// by its own node's lapse (lease_lost, cause lapsed, at its epoch), the
// cancel at least T/12 before proven + T, and the entering turn came at or
// after proven + T, the lease's end in the store: the turn was told to stop
// before another node's claim could succeed. The lease_lost event is
// stamped at the cancel, which follows the renewal call; the verdict's own
// clock reading (at least T/6 before proven + T) is not on it, so this rule
// holds the cancel's bound, and the explorer, whose failed renewals return
// at their tick's reading, holds the verdict's too (checkLapse). provenAt
// is when the node named last proved its lease at the epoch (the
// explorer's claim, its renewals failing from then on; the walk's last kept
// renewal), lapsedAt when it gave it up by the lapse. It returns how many
// of the turns inside are the residue, and a failure for each that is not.
func wpResidue(ov wpOverlap, ttl time.Duration, provenAt, lapsedAt func(node, agent string, epoch int64) (time.Time, bool), committed func(agent string, epoch int64) bool) (int, []string) {
	n := 0
	var fails []string
	failf := func(format string, args ...any) { fails = append(fails, fmt.Sprintf(format, args...)) }
	for i, ep := range ov.earlier {
		node := ""
		if i < len(ov.nodes) {
			node = ov.nodes[i]
		}
		if i < len(ov.shutdown) && ov.shutdown[i] {
			// a node's shutdown cancelled the turn before the other turn
			// entered (told is read at the entry), and the lease runs out
			// unrenewed: the same residue as the lapse's, narrowly (§2): the
			// old turn committed nothing, so its epoch is refused if it ever
			// does, and the entering turn is of a later epoch
			switch {
			case committed(ov.agent, ep):
				failf("safety: %s: the turn at epoch %d, cancelled by its node's shutdown and still in the behavior, had committed a step", ov.where, ep)
			case ov.epoch <= ep:
				failf("safety: %s: epoch %d entered beside the shut-down turn of epoch %d, not a later epoch", ov.where, ov.epoch, ep)
			default:
				n++
			}
			continue
		}
		proven, ok := provenAt(node, ov.agent, ep)
		if !ok {
			failf("safety: %s: no claim event for %s at epoch %d to read proven from", ov.where, ov.agent, ep)
			continue
		}
		end := proven.Add(ttl)
		lapsed, ok := lapsedAt(node, ov.agent, ep)
		switch {
		case !ok:
			failf("safety: %s: the turn at epoch %d was still in the behavior and its node never gave it up by the lapse (lease_lost, cause lapsed)", ov.where, ep)
		case end.Sub(lapsed) < ttl/12:
			failf("safety: %s: the turn at epoch %d was given up at t0+%s, less than T/12 before its lease's end (t0+%s)", ov.where, ep, lapsed.Sub(t0), end.Sub(t0))
		case ov.at.Before(end):
			failf("safety: %s: epoch %d entered at t0+%s, before the lease of epoch %d could have run out (t0+%s)", ov.where, ov.epoch, ov.at.Sub(t0), ep, end.Sub(t0))
		default:
			n++
		}
	}
	return n, fails
}

// committedAt says the actor's turn at epoch committed a step.
func (e *explorer) committedAt(agent string, epoch int64) bool {
	return len(e.h.steps(agent, epoch)) > 0
}

// claimedAt is when this node claimed agent at epoch (its claim or held
// event): the claim's now, proven at the claim.
func (e *explorer) claimedAt(agent string, epoch int64) (time.Time, bool) {
	return wpClaimedIn(e.rec, agent, epoch)
}

// wpClaimedIn is when the node whose events rec holds claimed agent at
// epoch.
func wpClaimedIn(rec *recordingActivity, agent string, epoch int64) (time.Time, bool) {
	ep := fmt.Sprint(epoch)
	for _, kind := range []string{domain.NodeEventClaim, domain.NodeEventHeld} {
		for _, ne := range rec.of(kind) {
			if ne.Fields[agentKey] == agent && ne.Fields[epochKey] == ep {
				return ne.At, true
			}
		}
	}
	return time.Time{}, false
}

// lapsedAt is when this node gave agent's lease at epoch up by the lapse.
func (e *explorer) lapsedAt(agent string, epoch int64) (time.Time, bool) {
	return wpLapsedIn(e.rec, agent, epoch)
}

// wpLapsedIn is when the node whose events rec holds gave agent's lease at
// epoch up by the lapse.
func wpLapsedIn(rec *recordingActivity, agent string, epoch int64) (time.Time, bool) {
	ep := fmt.Sprint(epoch)
	for _, ne := range rec.of(domain.NodeEventLeaseLost) {
		if ne.Fields[agentKey] == agent && ne.Fields[epochKey] == ep && ne.Fields[domain.NodeFieldCause] == domain.LeaseLostCauseLapsed {
			return ne.At, true
		}
	}
	return time.Time{}, false
}

// checkLapse asserts what the oracle says of the renewals: a lapse gives
// the resident up once, by the lapse, at a verdict with at least T/6 left
// before proven + T (§4 T/e12, I/e12; W20); the explorer's failed renewals
// return at their tick's reading, so the event's instant, the cancel's, is
// the verdict's. One renewal failing loses nothing.
func (e *explorer) checkLapse() {
	var lost []domain.NodeEvent
	for _, ne := range e.rec.of(domain.NodeEventLeaseLost) {
		if ne.Fields[agentKey] == e.f.root.ID {
			lost = append(lost, ne)
		}
	}
	switch {
	case e.x.lapsed:
		if len(lost) != 1 || lost[0].Fields[domain.NodeFieldCause] != domain.LeaseLostCauseLapsed {
			e.failf("lapse: the resident was to be given up once by the lapse; lease_lost events: %v", lost)
			return
		}
		var epoch int64
		fmt.Sscan(lost[0].Fields[epochKey], &epoch)
		proven, ok := e.claimedAt(e.f.root.ID, epoch)
		ttl := e.h.cfg.LeaseTTL
		switch {
		case !ok:
			e.failf("lapse: no claim event at epoch %d to read proven from", epoch)
		case proven.Add(ttl).Sub(lost[0].At) < ttl/6:
			e.failf("lapse: given up at t0+%s, less than T/6 before its lease's end (t0+%s)", lost[0].At.Sub(t0), proven.Add(ttl).Sub(t0))
		}
	case e.x.kept:
		if len(lost) != 0 {
			e.failf("lapse: one failed renewal lost the resident: %v", lost)
		}
	}
}

// expected prints the oracle's expectation beside what happened.
func (e *explorer) expected(taken []int) string {
	var b strings.Builder
	for i, ev := range e.o.events {
		fmt.Fprintf(&b, "  event %d %s: notice %s", i, ev, e.x.notices[i])
		if c := e.x.cannot[i]; c != "" {
			fmt.Fprintf(&b, " (cannot happen: %s)", c)
		}
		b.WriteString("\n")
	}
	for i, m := range e.x.msgs {
		got := "never"
		if taken[i] >= 0 {
			got = wpStageNames[taken[i]]
		}
		fmt.Fprintf(&b, "  message %d (event %d %s, seq %d): row %s %v, bound %s, taken %s", i, m.event, wpEventName(e.o, m.event), e.seqs[i], m.row, m.windows, m.bound, got)
		if len(m.rules) > 0 {
			fmt.Fprintf(&b, "; composed by %s", strings.Join(m.rules, "; "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// dump is the node as W2's reads show it: the residents with their phase
// and until against the clock, lingering, releasing, the notices and the
// node's events in order, the actor's pending messages with their due
// times, its lease; and the explorer's trail.
func (e *explorer) dump() string {
	e.h.node.FlushEvents()
	now := e.h.clock.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "dump at t0+%s:\n", now.Sub(t0))
	r := e.h.node.Reflection()
	b.WriteString("  residents:\n")
	for _, res := range r.Residents {
		until := "-"
		if res.Until != nil {
			until = fmt.Sprintf("%s (in %s)", res.Until.Sub(t0), res.Until.Sub(now))
		}
		fmt.Fprintf(&b, "    %s epoch %d state %s phase %s until %s\n", res.AgentID, res.Epoch, res.State, res.Phase, until)
	}
	fmt.Fprintf(&b, "  lingering: %v\n  releasing: %v\n", r.Lingering, r.Releasing)
	b.WriteString("  notices:\n")
	for _, ne := range e.rec.of(domain.NodeEventNotice) {
		fmt.Fprintf(&b, "    t0+%s %v\n", ne.At.Sub(t0), ne.Fields)
	}
	b.WriteString("  events:\n")
	e.rec.mu.Lock()
	for _, ne := range e.rec.events {
		if ne.Kind == domain.NodeEventNotice || ne.Kind == domain.NodeEventPump {
			continue
		}
		fmt.Fprintf(&b, "    t0+%s %s %v\n", ne.At.Sub(t0), ne.Kind, ne.Fields)
	}
	e.rec.mu.Unlock()
	b.WriteString("  pending messages:\n")
	inbox, err := e.h.store.PeekDue(context.Background(), e.f.root.ID, now.Add(inboxHorizon))
	if err != nil {
		fmt.Fprintf(&b, "    (read failed: %v)\n", err)
	}
	for _, m := range inbox {
		fmt.Fprintf(&b, "    seq %d %s due t0+%s (due now: %v)\n", m.Seq, m.Kind, m.DeliverAt.Sub(t0), m.Due(now))
	}
	a, err := e.h.store.GetAgent(context.Background(), e.f.root.ID)
	if err == nil {
		exp := "-"
		if a.LeaseExpiresAt != nil {
			exp = fmt.Sprintf("t0+%s (live: %v)", a.LeaseExpiresAt.Sub(t0), a.LeaseLive(now))
		}
		fmt.Fprintf(&b, "  lease: holder %q epoch %d expires %s status %s\n", a.LeaseHolder, a.Epoch, exp, a.Status)
	}
	fmt.Fprintf(&b, "  timers: %s\n", e.tm)
	e.beh.mu.Lock()
	fmt.Fprintf(&b, "  turns at epochs: %v\n", e.beh.epochs[e.f.root.ID])
	e.beh.mu.Unlock()
	b.WriteString("  trail:\n")
	e.mu.Lock()
	for _, s := range e.trail {
		fmt.Fprintf(&b, "    %s\n", s)
	}
	e.mu.Unlock()
	return b.String()
}

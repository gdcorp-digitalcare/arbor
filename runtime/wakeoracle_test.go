package runtime

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The wake path's oracle (docs/2026-11-12-plan-wake-path.md W3): what docs/wake-path.md
// says becomes of each event the explorer (wakeexplore_test.go) delivers
// at each point where it holds the resident. It is written from the
// document, not generated from it and not from the code: every entry cites
// the row of the document it rests on, and where the document has no row
// for a cell the entry says what it composes instead (each such gap is in
// the explorer's report). The document as it stands is the contract.
//
// An entry says, for the message an event carries, the row it lands in,
// the window of §5 when it waits on someone other than the resident in
// hand, the bound (wpBound) and the notice W2's notice event shows for it.
// What a later event does to an earlier message's wait is compose's,
// written as rules over the model, each citing the document.

// wpBound is how long a message may wait, as the explorer measures it:
// from the moment the resident is let go after the ordering's events.
type wpBound int

const (
	// wpNA: the event carries no message to take (a bare poll, a watch
	// event).
	wpNA wpBound = iota
	// wpNow: taken with no poll tick (bound 0, L or L + D).
	wpNow
	// wpPoll: taken after the one poll tick.
	wpPoll
	// wpHoldThenPoll: taken after the rest of the hold passes and then one
	// poll tick (W1, W5, W6, W18).
	wpHoldThenPoll
	// wpLeaseThenPoll: taken after the lease's TTL and a poll (W11, W12,
	// W17; the renewals' lapse passes the TTL itself, so what waits on it
	// is wpPoll there).
	wpLeaseThenPoll
	// wpNotBefore: taken once the clock passes an open turn's not-before
	// (K-40, W24: its newest step's commit time plus domain.OpenTurnBackoff)
	// and a poll; no claim, notice or poll takes it before.
	wpNotBefore
	// wpCannotHappen: the event cannot be delivered here; the explorer
	// asserts it did not happen.
	wpCannotHappen
)

var wpBoundNames = []string{"not_applicable", "now", "poll", "hold_then_poll", "lease_then_poll", "not_before", "cannot_happen"}

func (b wpBound) String() string { return wpBoundNames[b] }

// The explorer's points (where the one resident is held) and its events.
const (
	wpInTurn       = "in_turn"
	wpTurnEnd      = "turn_end"
	wpAsking       = "asking"
	wpAsked        = "asked"
	wpHold         = "hold"
	wpLeaving      = "leaving"
	wpUnregistered = "unregistered"
	wpNone         = "none"
	wpReleased     = "released"   // a hibernation's release has returned, its host not yet (hooks.hibernated)
	wpForgotten    = "forgotten"  // a turn that did not end final is forgotten: unregistered, released or not, its host not yet returned (turnEnd)
	wpFull         = "full"       // no resident for the actor, and the node full: another actor's turn holds its one slot
	wpBeforeRun    = "before_run" // the node not yet running: its events come before Run opens the watches (Ready)
	wpLingering    = "lingering"  // a notice's linger toward a claim, after its own peek, before claimOne (hooks.linger)

	wpMsg           = "msg"
	wpMsgDropped    = "msg-dropped"
	wpPollTick      = "poll"
	wpOwnTimerDue   = "own-timer-due"
	wpOtherSendDue  = "other-send-due"
	wpPollOtherNode = "poll-other-node"
	wpWatchLost     = "watch-lost"
	wpWatchRestored = "watch-restored"
	wpUnpark        = "unpark"

	// the fault events (docs/wake-path.md §5, the rows the events above
	// never reach) and the events crossed with them alone
	wpAgentReadFails = "agent-read-fails" // the node's next read of the actor's row fails (faultStore GetAgent)
	wpInboxReadFails = "inbox-read-fails" // the node's next read of an inbox fails (faultStore PeekDue)
	wpOwnTimerLater  = "own-timer-later"  // the actor's own timer, due within the hold and after the events (no notice)
	wpUnparkDropped  = "unpark-dropped"   // an operator's unpark whose notice is lost (e2)
	wpRenewalsLapse  = "renewals-lapse"   // the node's renewals fail from now on (faultStore RenewLeases) and the lease's TTL passes (e12 for longer than T)
	wpRenewalFails   = "renewal-fails"    // the node's next renewal fails and one renewal interval (T/3) passes with its tick (e12 once)
	wpShutdown       = "shutdown"         // the node's Run context is done (e13)
	wpClaimFails     = "claim-fails"      // the node's next ClaimAgent fails (faultStore)

	wpPositive = "positive" // a positive idle hold (the harness's IdleHibernate, 3m for one resident)
	wpZero     = "zero"     // a hold of zero: IdleHibernate 0 (wake-path.md §4 A "policy declines, hold zero")
	wpParked   = "parked"   // a resident parked for a fault: idleFor is zero for it (wake-path.md §6 d)

	// the fault configurations
	wpReleaseFails   = "release-fails"   // a hold of zero, and the hibernation's release fails (faultStore ReleaseLease; §4 X e15)
	wpWatchdog       = "watchdog"        // the setup's turn stalls past StallTimeout under the retry policy (§4 T e10 watchdog)
	wpWatchdogParked = "watchdog-parked" // the same under the park policy (lifetime.onCrash park)
	wpOneSlot        = "one-slot"        // MaxResidents 1 (§4 N e1 "unless the node is full")
	wpCrash          = "crash"           // the setup's turn crashes in its second step, its first committed (§4 T e10 crash; the retry policy)
	wpStopped        = "stopped"         // the setup's turn crosses a cap's stop in its first step's commit (§4 T e10 stopped)
	// the cap's stop as above, and the resumed turn's Receive fails before it
	// commits anything: the crash marker carries the unpark (K-13)
	wpStoppedCrash = "stopped-crash"
	// the fault in the turn's first step, its batch handed and not committed
	wpWatchdogFirst = "watchdog-first-step" // the setup's turn stalls in its first step (§4 T e10 watchdog)
	wpCrashFirst    = "crash-first-step"    // the setup's turn crashes in its first step (§4 T e10 crash)
	// the setup's turn crashes in its first step and so does the resumed turn
	// (the poll resumes it at once: no failure yet): forgotten with an open
	// turn and one failed turn, its not-before 5 s after the second marker
	// (K-40, W24)
	wpCrashAgain = "crash-again"
	// the positive hold, the behavior honouring its context: the setup's
	// step, held at the gate, returns once its context is cancelled
	wpHonours = "honours-cancel"
	// the positive hold, the setup's claim off the renewal's ticks (W20):
	// 100 ms after the tick at t0 (wpClaimOff), and just past half an
	// interval (T/6 + 100 ms); each also with the behavior honouring its
	// cancel
	wpClaimAfterTick        = "claim-100ms-after-tick"
	wpClaimAfterTickHonours = "claim-100ms-after-tick-honours-cancel"
	wpClaimPastHalf         = "claim-past-half-interval"
	wpClaimPastHalfHonours  = "claim-past-half-interval-honours-cancel"
)

// wpClaimOff is how long after the renewal tick at t0 the setup's claim
// lands under cfg (0: on it).
func wpClaimOff(cfg string, ttl time.Duration) time.Duration {
	switch cfg {
	case wpClaimAfterTick, wpClaimAfterTickHonours:
		return 100 * time.Millisecond
	case wpClaimPastHalf, wpClaimPastHalfHonours:
		return ttl/6 + 100*time.Millisecond
	}
	return 0
}

// wpHonoursCancel says the behavior under cfg returns once its context is
// cancelled.
func wpHonoursCancel(cfg string) bool {
	return cfg == wpHonours || cfg == wpClaimAfterTickHonours || cfg == wpClaimPastHalfHonours
}

// wpState is the actor as the oracle models it: one state per point (the
// resident held there, its gate closed), and two reached only inside an
// ordering.
type wpState string

const (
	wsT       wpState = "T"          // in_turn: a turn, held inside its step (§3.1 T)
	wsAEnd    wpState = "A.turn_end" // turn_end: after a final turn's commit, before it asks (§4 T e9 → A)
	wsAAsking wpState = "A.asking"   // asking: before the inbox read (§3.1 A, nextTurn's peek)
	wsAAsked  wpState = "A.asked"    // asked: the policy declined, before idleFor (§3.1 A)
	wsIHeld   wpState = "I.held"     // hold: in its idle hold, held as it enters the select (§3.1 I)
	wsO       wpState = "O"          // leaving: on its way out, still in the table (§3.1 O)
	wsX       wpState = "X"          // unregistered: out of the table, lease still the node's (§3.1 X)
	wsN       wpState = "N"          // none: no resident (§3.1 N)
	// reached inside an ordering, never a point
	wsXW wpState = "X+W" // X, and a linger's claim re-hosted the actor: a new resident waits for the held host (§3.1 W)
	wsI  wpState = "I"   // a resident in its idle hold that no gate holds: N's claim, then its turn's end (§4 N e1, T e9, A → I)
	// reached by a fault event
	wsAAskedRF  wpState = "A.asked/read-fails"  // asked, and idleFor's own read is to fail (§4 A "idleFor's own reads fail")
	wsNStar     wpState = "N*"                  // no resident, the lease still this node's (§3.1 N*: a failed release, a watchdog end)
	wsNFull     wpState = "N.full"              // no resident, the node full (§4 N e1, W10)
	wsFW        wpState = "F.wait"              // forgotten after a second crash: released, an open turn with one failed turn, before its not-before (K-40, W24)
	wsF         wpState = "F"                   // forgotten after a crash or a cap's stop: released, so N, its host not yet returned (§3.1 F)
	wsZBefore   wpState = "Z.before"            // no node running for it: before Run has opened its watches (§3.1 Z)
	wsZShut     wpState = "Z.shut"              // no node running for it: the node's context is done (§3.1 Z, e13)
	wsG         wpState = "G"                   // lingering toward a claim (§3.1 G)
	wsGRF       wpState = "G/claim-fails"       // lingering, and claimOne's peek or claim is to fail (§4 G e16)
	wsAAskingRF wpState = "A.asking/read-fails" // asking, and nextTurn's reload or peek is to fail (§4 A e16)
	wsIHeldRF   wpState = "I.held/read-fails"   // in its hold, and the reload of the next wake's ask is to fail (§4 I e5, A e16)
	wsTLost     wpState = "T/lost"              // in its turn, renewals failing: given up at the margin, the turn cancelled and held in the behavior, the lease run out in the store (§4 T e12, W20, W17)
	wsILost     wpState = "I.held/lost"         // in its hold, the same: given up, held at the hold's hook until let go (§4 I e12, W20)
	wsRehost    wpState = "Lo+W"                // the poll re-hosted the actor here: the resident lost, a new one waits for its host (§4 T e3)
	wsLo        wpState = "Lo"                  // another node claimed the actor: the resident lost (§4 T e12, e11)
)

// wpStartState is the state an ordering's point holds the resident in;
// forgotten's depends on how the turn ended.
func wpStartState(o wpOrdering) (wpState, bool) {
	if o.point == wpForgotten {
		switch o.config {
		case wpWatchdog, wpWatchdogFirst:
			return wsNStar, true // §4 T e10 watchdog (retry policy): → F, lease left to expire → N*
		case wpCrash, wpStopped, wpCrashFirst, wpStoppedCrash:
			return wsF, true // §4 T e10 crash, stopped: → F, released → N
		case wpCrashAgain:
			return wsFW, true // §4 T e10 crash, the resumed turn's too: → F, released → N, the open turn waits its backoff (K-40, W24)
		}
		return "", false
	}
	st, ok := wpPointState[o.point]
	return st, ok
}

// wpPointState is the state each point holds the resident in.
var wpPointState = map[string]wpState{
	wpInTurn: wsT, wpTurnEnd: wsAEnd, wpAsking: wsAAsking, wpAsked: wsAAsked,
	wpHold: wsIHeld, wpLeaving: wsO, wpUnregistered: wsX, wpNone: wsN,
	wpReleased: wsNStar, wpFull: wsNFull, wpBeforeRun: wsZBefore, wpLingering: wsG,
}

// wpNotice is the notice event W2 writes for a notice (outcome, state).
type wpNotice struct{ outcome, state string }

func (n *wpNotice) String() string {
	if n == nil {
		return "none"
	}
	if n.state == "" {
		return n.outcome
	}
	return n.outcome + "/" + n.state
}

// wpEntry is one cell of the oracle.
type wpEntry struct {
	row     string    // the document's row: "§4 I/e2"
	windows []string  // §5's windows the message's wait lies in (none: the resident or a linger takes it)
	bound   wpBound   // for the message the event carries
	notice  *wpNotice // the notice event its notice shows; nil: none raised
	// idle: the bound rests on idleFor's reads (a cut to an own timer, a
	// missed message, a parked actor's hold of zero), which a failed read
	// takes away (§4 A "idleFor's own reads fail", W6)
	idle bool
}

// idleEnt is ent for a bound that rests on idleFor's reads.
func idleEnt(row string, b wpBound, n *wpNotice, windows ...string) wpEntry {
	e := ent(row, b, n, windows...)
	e.idle = true
	return e
}

type wpKey struct {
	state  wpState
	config string
	event  string
}

func ent(row string, b wpBound, n *wpNotice, windows ...string) wpEntry {
	return wpEntry{row: row, windows: windows, bound: b, notice: n}
}

func residentIn(phase string) *wpNotice {
	return &wpNotice{outcome: domain.NoticeResident, state: phase}
}

var lingerStarted = &wpNotice{outcome: domain.NoticeLingerStarted}

// wpTable is the oracle: every (state, configuration, event) the
// generator reaches. A message event is msg (its notice delivered) or
// msg-dropped (its notice lost, e2); a msg while the work watch is lost is
// read as msg-dropped (compose: §3.2 e2, "the watch ended").
var wpTable = func() map[wpKey]wpEntry {
	t := map[wpKey]wpEntry{}
	put := func(s wpState, cfgs []string, ev string, e wpEntry) {
		for _, c := range cfgs {
			t[wpKey{s, c, ev}] = e
		}
	}
	pos, zero, both := []string{wpPositive}, []string{wpZero}, []string{wpPositive, wpZero}
	// what never carries a message, wherever it lands: a watch's loss
	// (§3.2 e2, "the watch ended": the notices after it are lost) and its
	// return (§3.2 e14, watch_restored: a poll, then the residents asked
	// again; compose applies both)
	watch := func(s wpState, cfgs []string) {
		put(s, cfgs, wpWatchLost, ent("§3.2 e2 (the watch ended)", wpNA, nil))
		put(s, cfgs, wpWatchRestored, ent("§3.2 e14 (watch_restored: a poll, then the residents ask again)", wpNA, nil))
	}

	// T, a turn held inside its step (positive only).
	put(wsT, pos, wpMsg, ent("§4 T/e1: buffered in wake; the resident's ask after a final end", wpNow, residentIn(domain.ResidentPhaseInTurn)))
	put(wsT, pos, wpMsgDropped, ent("§4 T/e2: nextTurn after a final end re-reads the inbox", wpNow, nil))
	put(wsT, pos, wpPollTick, ent("§4 T/e3: ClaimDue skips the live lease", wpNA, nil))
	// T has no e7 or e17 row: a message that comes due during the turn is
	// read as T/e2's is, by nextTurn after the final end (§2 "a message
	// that arrived during the turn is taken after L")
	put(wsT, pos, wpOwnTimerDue, ent("§4 T/e2 (no e7 row): nextTurn after a final end re-reads the inbox", wpNow, nil))
	put(wsT, pos, wpOtherSendDue, ent("§4 T/e2 (no e17 row): nextTurn after a final end re-reads the inbox", wpNow, nil))
	put(wsT, pos, wpPollOtherNode, ent("§4 T/e3: any node's poll skips the live lease", wpNA, nil))
	watch(wsT, pos)

	// A at turn_end and at asking: the peek in nextTurn is still to come;
	// it reads whatever is due by then (§4 A/e1 "Before the peek in
	// nextTurn, the peek sees the message"; §6 b "a message inserted
	// before that peek is taken in place"). Both holds: the peek comes
	// before idleFor.
	for _, s := range []wpState{wsAEnd, wsAAsking} {
		put(s, both, wpMsg, ent("§4 A/e1: before the peek, the peek sees the message", wpNow, residentIn(domain.ResidentPhaseAsking)))
		put(s, both, wpMsgDropped, ent("§4 A/e1 (no e2 row): before the peek, the peek reads the inbox; §4 T/e2", wpNow, nil))
		put(s, both, wpPollTick, ent("§4 I/e3 (A has no e3 row): ClaimDue skips the live lease", wpNA, nil))
		put(s, both, wpOwnTimerDue, ent("§4 A/e1, §6 b: due before the peek, the peek sees it", wpNow, nil))
		put(s, both, wpOtherSendDue, ent("§4 A/e1, §6 b: due before the peek, the peek sees it", wpNow, nil))
		put(s, both, wpPollOtherNode, ent("§4 I/e3: any node's poll skips the live lease", wpNA, nil))
		watch(s, both)
	}

	// A at asked: the policy declined (nothing was due at the peek);
	// idleFor is next.
	put(wsAAsked, pos, wpMsg, ent("§4 A/e1: after the peek, the hold's select reads the buffered wake and asks again", wpNow, residentIn(domain.ResidentPhaseAsking)))
	// A has no e2 row. The message came after the peek, at the instant
	// asked was read (the explorer's clock does not move), so it did not
	// come due "between asked and idleFor's read" (§4 A e7/e17) and is not
	// missed: the resident holds with it unread, which is I/e2.
	put(wsAAsked, pos, wpMsgDropped, ent("§4 A/e2 for a message due at exactly asked: not missed, unread through the hold", wpHoldThenPoll, nil, "W18"))
	put(wsAAsked, zero, wpMsg, ent("§4 A/policy declines, hold zero: lost if it arrived after the peek; §4 O/e1 in O", wpPoll, residentIn(domain.ResidentPhaseAsking), "W2"))
	put(wsAAsked, zero, wpMsgDropped, ent("§4 A/policy declines, hold zero → O → X → N, then N/e2", wpPoll, nil, "W8"))
	put(wsAAsked, pos, wpOwnTimerDue, idleEnt("§4 A/e7 between asked and idleFor's read: missed, rewake (e6)", wpNow, nil))
	put(wsAAsked, pos, wpOtherSendDue, idleEnt("§4 A/e17 between asked and idleFor's read: missed, rewake (e6)", wpNow, nil))
	put(wsAAsked, zero, wpOwnTimerDue, ent("§4 A/e7, missed with a hold of zero: hibernates anyway", wpPoll, nil, "W3"))
	put(wsAAsked, zero, wpOtherSendDue, ent("§4 A/e17, missed with a hold of zero: hibernates anyway", wpPoll, nil, "W3"))
	put(wsAAsked, both, wpPollTick, ent("§4 I/e3 (A has no e3 row): ClaimDue skips the live lease", wpNA, nil))
	put(wsAAsked, both, wpPollOtherNode, ent("§4 I/e3: any node's poll skips the live lease", wpNA, nil))
	watch(wsAAsked, both)

	// I, the idle hold, held or not.
	for _, s := range []wpState{wsIHeld, wsI} {
		put(s, pos, wpMsg, ent("§4 I/e1: wakes it, it asks again", wpNow, residentIn(domain.ResidentPhaseIdleHold)))
		put(s, pos, wpMsgDropped, ent("§4 I/e2: nothing reads the inbox; ClaimDue skips the live lease", wpHoldThenPoll, nil, "W1"))
		put(s, pos, wpPollTick, ent("§4 I/e3: lease live, renewed", wpNA, nil))
		put(s, pos, wpOwnTimerDue, ent("§4 I/e7: the hold was cut to it, so e4 follows (I/e4 → O → X → N, the poll)", wpPoll, nil, "W4"))
		put(s, pos, wpOtherSendDue, ent("§4 I/e17: no notice, no cut, the poll skips the lease", wpHoldThenPoll, nil, "W5"))
		put(s, pos, wpPollOtherNode, ent("§4 I/e3: any node's poll skips the live lease", wpNA, nil))
		watch(s, pos)
	}

	// O, on its way out (a hold of zero; a parked resident below).
	put(wsO, zero, wpMsg, ent("§4 O/e1 in O: goes to wake, never read, lost with the resident", wpPoll, residentIn(domain.ResidentPhaseLeaving), "W2"))
	put(wsO, zero, wpMsgDropped, ent("§4 O/release done → N, then N/e2", wpPoll, nil, "W8"))
	put(wsO, zero, wpPollTick, ent("§4 N* and e3: ClaimDue skips a live lease, this node's too", wpNA, nil))
	put(wsO, zero, wpOwnTimerDue, ent("§4 O/release done → N, then N/e7", wpPoll, nil, "W9"))
	put(wsO, zero, wpOtherSendDue, ent("§4 O/release done → N, then N/e7 (§3.2 e17)", wpPoll, nil, "W9"))
	put(wsO, zero, wpPollOtherNode, ent("§4 N* and e3: ClaimDue skips a live lease", wpNA, nil))
	watch(wsO, zero)

	// X, leaving: out of the table, the release not yet made.
	put(wsX, zero, wpMsg, ent("§4 O/e1 in X: a linger starts and re-claims the node's own live lease", wpNow, lingerStarted))
	put(wsX, zero, wpMsgDropped, ent("§4 O/release done → N, then N/e2", wpPoll, nil, "W8"))
	put(wsX, zero, wpPollTick, ent("§4 N* and e3: ClaimDue skips a live lease, this node's too", wpNA, nil))
	put(wsX, zero, wpOwnTimerDue, ent("§4 O/release done → N, then N/e7", wpPoll, nil, "W9"))
	put(wsX, zero, wpOtherSendDue, ent("§4 O/release done → N, then N/e7 (§3.2 e17)", wpPoll, nil, "W9"))
	put(wsX, zero, wpPollOtherNode, ent("§4 N* and e3: ClaimDue skips a live lease", wpNA, nil))
	watch(wsX, zero)

	// X+W: the linger's claim registered a new resident, waiting for the
	// held host (§4 W).
	put(wsXW, zero, wpMsg, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, zero, wpMsgDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))
	put(wsXW, zero, wpPollTick, ent("§4 W (never renewed, lease live): ClaimDue skips it", wpNA, nil))
	put(wsXW, zero, wpOwnTimerDue, ent("§4 W → T, then T/e2", wpNow, nil))
	put(wsXW, zero, wpOtherSendDue, ent("§4 W → T, then T/e2", wpNow, nil))
	put(wsXW, zero, wpPollOtherNode, ent("§4 W: any node's poll skips the live lease", wpNA, nil))
	watch(wsXW, zero)

	// N, no resident.
	put(wsN, pos, wpMsg, ent("§4 N/e1 → G → T", wpNow, lingerStarted))
	put(wsN, pos, wpMsgDropped, ent("§4 N/e2", wpPoll, nil, "W8"))
	put(wsN, pos, wpPollTick, ent("§4 N/e3: ClaimDue claims what is due", wpNA, nil))
	put(wsN, pos, wpOwnTimerDue, ent("§4 N/e7", wpPoll, nil, "W9"))
	put(wsN, pos, wpOtherSendDue, ent("§4 N/e7 (§3.2 e17)", wpPoll, nil, "W9"))
	put(wsN, pos, wpPollOtherNode, ent("§4 N/e3: any node's poll", wpNA, nil))
	watch(wsN, pos)

	// The parked table (§6 d): a resident parked for a fault goes A then
	// O (idleFor is zero for it); an operator's unpark arrives.
	t[wpKey{wsAAsking, wpParked, wpUnpark}] = ent("§4 A/e1 before the peek; §6 d: an unpark inserted before nextTurn's peek is claimed in place", wpNow, residentIn(domain.ResidentPhaseAsking))
	t[wpKey{wsO, wpParked, wpUnpark}] = ent("§4 O/e1 in O; §6 d: after the peek and before the unregister", wpPoll, residentIn(domain.ResidentPhaseLeaving), "W2")
	t[wpKey{wsX, wpParked, wpUnpark}] = ent("§4 O/e1 in X; §6 d: after the unregister, taken by a linger", wpNow, lingerStarted)

	// ---- the fault events and configurations ----

	// W6: idleFor's own store reads fail (the agent row, the inbox), held
	// at asked, the read just ahead. §4 A "idleFor's own reads fail (agent
	// row, inbox) → I with the full H: no cut, no missed, no retry; the
	// resident at H; up to I + P (W6)"; §5 W6 "a parked resident holds H
	// instead of zero".
	readFails := []string{wpAgentReadFails, wpInboxReadFails}
	for _, f := range readFails {
		put(wsAAsked, pos, f, ent("§4 A, idleFor's own reads fail: the full H, no cut, no missed, no retry", wpNA, nil))
	}
	put(wsAAsked, []string{wpParked}, wpAgentReadFails, ent("§4 A, idleFor's own reads fail; §5 W6: a parked resident holds H instead of zero", wpNA, nil))
	put(wsAAsked, pos, wpOwnTimerLater, idleEnt("§4 A/policy declines, hold H > 0 → I; §4 I/e7: the hold was cut to the own timer, e4 at it → O → X → N, the poll", wpHoldThenPoll, nil, "W4"))
	put(wsAAsked, []string{wpParked}, wpUnpark, idleEnt("§4 A/policy declines, hold zero (parked) → O → X: lost if it arrived after the peek; §4 O/e1 in O", wpPoll, residentIn(domain.ResidentPhaseAsking), "W2"))
	put(wsAAsked, []string{wpParked}, wpUnparkDropped, idleEnt("§4 A/policy declines, hold zero (parked) → O → X → N, then N/e2", wpPoll, nil, "W8"))
	put(wsAAskedRF, pos, wpMsg, ent("§4 A/e1: after the peek, the hold's select reads the buffered wake and asks again (the hold is the full H)", wpNow, residentIn(domain.ResidentPhaseAsking)))
	put(wsAAskedRF, pos, wpMsgDropped, ent("§4 A/e2 for a message due at exactly asked: not missed, unread through the hold", wpHoldThenPoll, nil, "W18"))
	put(wsAAskedRF, pos, wpPollTick, ent("§4 I/e3 (A has no e3 row): ClaimDue skips the live lease", wpNA, nil))
	put(wsAAskedRF, pos, wpOwnTimerDue, ent("§4 A, idleFor's own reads fail: no missed; the resident at H", wpHoldThenPoll, nil, "W6"))
	put(wsAAskedRF, pos, wpOwnTimerLater, ent("§4 A, idleFor's own reads fail: no cut to the own timers; the resident at H", wpHoldThenPoll, nil, "W6"))
	put(wsAAskedRF, []string{wpParked}, wpUnpark, ent("§5 W6: the parked resident holds H; §4 A/e1: the hold's select reads the buffered wake and asks again", wpNow, residentIn(domain.ResidentPhaseAsking)))
	put(wsAAskedRF, []string{wpParked}, wpUnparkDropped, ent("§5 W6: the parked resident holds H instead of zero; §4 I/e2: unread through the hold, then the poll", wpHoldThenPoll, nil, "W6"))

	// W12: the hibernation's release fails (§4 O and X, e15 "→ N*: the
	// lease stays the node's for up to T; a notice here re-claims at once;
	// otherwise the poll after T; L + D, or T + P (W12)"), held at leaving
	// (O), unregistered (X) and once the release has returned (N*).
	rf := []string{wpReleaseFails}
	put(wsO, rf, wpMsg, ent("§4 O/e1 in O: lost with the resident; then e15 → N*: the poll after T", wpLeaseThenPoll, residentIn(domain.ResidentPhaseLeaving), "W2", "W12"))
	put(wsO, rf, wpMsgDropped, ent("§4 O/e15 → N*, then N* and e3: the poll after the lease expires", wpLeaseThenPoll, nil, "W12"))
	put(wsO, rf, wpPollTick, ent("§4 N* and e3: ClaimDue skips a live lease, this node's too", wpNA, nil))
	put(wsO, rf, wpOwnTimerDue, ent("§4 O/e15 → N*, then N* and e3 (N/e7): the poll after the lease expires", wpLeaseThenPoll, nil, "W9", "W12"))
	for _, s := range []wpState{wsX, wsNStar} {
		put(s, rf, wpMsg, ent("§4 N* and e1: a linger, and ClaimAgent re-claims the node's own live lease at once", wpNow, lingerStarted))
		put(s, rf, wpMsgDropped, ent("§4 O/e15 → N*, then N* and e3: the poll after the lease expires", wpLeaseThenPoll, nil, "W12"))
		put(s, rf, wpPollTick, ent("§4 N* and e3: ClaimDue skips a live lease, this node's too", wpNA, nil))
		put(s, rf, wpOwnTimerDue, ent("§4 O/e15 → N*, then N* and e3 (N/e7): the poll after the lease expires", wpLeaseThenPoll, nil, "W9", "W12"))
	}
	put(wsXW, rf, wpMsg, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, rf, wpMsgDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))
	put(wsXW, rf, wpPollTick, ent("§4 W (never renewed, lease live): ClaimDue skips it", wpNA, nil))
	put(wsXW, rf, wpOwnTimerDue, ent("§4 W → T, then T/e2", wpNow, nil))

	// W11: a watchdog end under the retry policy (§4 T/e10 watchdog
	// "→ F, lease left to expire (renewal stopped at the abort) → N*; any
	// poll once the lease expires; a notice on this node re-claims at
	// once; T + P after the abort; L + D on a notice here"), held once the
	// turn is forgotten; under the park policy "a park is final: → A → O"
	// (§4 T/e10 watchdog (park policy)), as for a parked actor (§6 d).
	wd := []string{wpWatchdog, wpWatchdogFirst}
	put(wsNStar, wd, wpMsg, ent("§4 T/e10 watchdog: a notice on this node re-claims at once (§4 N* and e1)", wpNow, lingerStarted))
	put(wsNStar, wd, wpMsgDropped, ent("§4 T/e10 watchdog → N*, then N* and e3: any poll once the lease expires", wpLeaseThenPoll, nil, "W11"))
	put(wsNStar, wd, wpPollTick, ent("§4 N* and e3: ClaimDue skips a live lease, this node's too", wpNA, nil))
	put(wsNStar, wd, wpOwnTimerDue, ent("§4 T/e10 watchdog → N*, then N* and e3 (N/e7): any poll once the lease expires", wpLeaseThenPoll, nil, "W9", "W11"))
	put(wsXW, wd, wpMsg, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, wd, wpMsgDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))
	put(wsXW, wd, wpPollTick, ent("§4 W (never renewed, lease live): ClaimDue skips it", wpNA, nil))
	put(wsXW, wd, wpOwnTimerDue, ent("§4 W → T, then T/e2", wpNow, nil))
	t[wpKey{wsAAsking, wpWatchdogParked, wpUnpark}] = ent("§4 T/e10 watchdog (park policy): a park is final → A; §4 A/e1 before the peek; §6 d", wpNow, residentIn(domain.ResidentPhaseAsking))
	t[wpKey{wsO, wpWatchdogParked, wpUnpark}] = ent("§4 T/e10 watchdog (park policy): → A → O; §4 O/e1 in O; §6 d", wpPoll, residentIn(domain.ResidentPhaseLeaving), "W2")
	t[wpKey{wsX, wpWatchdogParked, wpUnpark}] = ent("§4 T/e10 watchdog (park policy): → A → O → X; §4 O/e1 in X; §6 d", wpNow, lingerStarted)

	// W20 and W17: renewals failing (§4 T/e12 "→ Lo at the first tick with
	// less than T/3 + T/6 left: the turn is cancelled (errLeaseLost), commits nothing, nothing is
	// released; the lease runs out in the store; any poll after T + P"; §4
	// I/e12 the same through lostCh; §5 W20, W17). The event fails every
	// renewal and passes the TTL itself, so the resident is lost on the way
	// (at its second failed tick, proven on one) and the lease has run out by the event's
	// end: what is left of the bound is the poll. A notice reaching the lost
	// resident is buffered and dropped with it (§4 Lo).
	lostIn := residentIn(domain.ResidentPhaseLost)
	put(wsT, pos, wpRenewalsLapse, ent("§4 T/e12: renewals fail; the resident is given up at the margin, the lease runs out past T", wpNA, nil))
	put(wsIHeld, pos, wpRenewalsLapse, ent("§4 I/e12: renewals fail; the resident is given up at the margin, the lease runs out past T", wpNA, nil))
	put(wsTLost, pos, wpMsg, ent("§4 Lo: buffered, dropped with the lost resident; §4 T/e12: the poll once the lease ran out", wpPoll, lostIn, "W17", "W20"))
	put(wsTLost, pos, wpMsgDropped, ent("§4 T/e12: the poll once the lease ran out (N/e2)", wpPoll, nil, "W17", "W20"))
	put(wsTLost, pos, wpOwnTimerDue, ent("§4 T/e12: the poll once the lease ran out (N/e7)", wpPoll, nil, "W17", "W20"))
	put(wsTLost, pos, wpPollTick, ent("§4 T/e3: the lease ran out, the poll re-claims it here: a new W, which runs once the lost turn leaves; 0 after the tick", wpNA, nil))
	put(wsILost, pos, wpMsg, ent("§4 Lo: buffered, dropped with the lost resident; §4 I/e12: the poll once the lease ran out", wpPoll, lostIn, "W17", "W20"))
	put(wsILost, pos, wpMsgDropped, ent("§4 I/e12: the poll once the lease ran out (N/e2)", wpPoll, nil, "W17", "W20"))
	put(wsILost, pos, wpOwnTimerDue, ent("§4 I/e12: the poll once the lease ran out (N/e7)", wpPoll, nil, "W17", "W20"))
	put(wsILost, pos, wpPollTick, ent("§4 I/e12: the poll re-hosts what is due here (nothing is)", wpNA, nil))
	put(wsILost, pos, wpPollOtherNode, ent("§4 I/e12: another node claims what is due (nothing is)", wpNA, nil))
	// The other node's poll once the lease ran out in the store (§4 T/e12,
	// W20, W17): it claims at the next epoch and its turn takes what is
	// due. The lost turn was cancelled at the margin, at least T/12 before
	// that claim could succeed (a renewal interval for a lease proven on a
	// tick); the explorer's gate holds it in the
	// behavior whatever its context says, so the two are in the behavior at
	// once: the stated residue of a behavior that ignores its cancel (§2),
	// which the explorer checks narrowly and counts (wpExpect.residue). A
	// behavior that honours its context has left by then (wpHonours).
	put(wsTLost, pos, wpPollOtherNode, ent("§4 T/e12: another node claims once the lease ran out; the lost turn, told to stop at the margin, ignores its cancel (the residue)", wpNA, nil))
	hon := []string{wpHonours}
	put(wsT, hon, wpRenewalsLapse, ent("§4 T/e12: renewals fail; the resident is given up at the margin, its behavior returns on the cancel", wpNA, nil))
	put(wsTLost, hon, wpPollOtherNode, ent("§4 T/e12: another node claims once the lease ran out; the lost turn left the behavior at the margin", wpNA, nil))
	// The setup's claim off the ticks (§4 T/e12; W20): 100 ms after a tick
	// it is kept at the first tick (T/3 + T/3 + 100 ms left) and given up at
	// the second (T/3 + 100 ms left); just past half an interval it is kept
	// at two and given up at the third (T/6 + 100 ms left). Either way the
	// lease runs out by the event's end, as for a lease proven on a tick, so
	// the rows are T's; with the gate ignoring the cancel the other node's
	// turn meets the lost one (the residue), honouring it never.
	offTick := []string{wpClaimAfterTick, wpClaimPastHalf}
	offTickHon := []string{wpClaimAfterTickHonours, wpClaimPastHalfHonours}
	put(wsT, offTick, wpRenewalsLapse, ent("§4 T/e12, W20: the claim off the ticks; renewals fail; given up at the first tick with less than T/3 + T/6 left", wpNA, nil))
	put(wsT, offTickHon, wpRenewalsLapse, ent("§4 T/e12, W20: the claim off the ticks; renewals fail; given up at the first tick with less than T/3 + T/6 left, its behavior returns on the cancel", wpNA, nil))
	put(wsTLost, offTick, wpPollOtherNode, ent("§4 T/e12, W20: another node claims once the lease ran out; the lost turn, told to stop at least T/12 before, ignores its cancel (the residue)", wpNA, nil))
	put(wsTLost, offTickHon, wpPollOtherNode, ent("§4 T/e12, W20: another node claims once the lease ran out; the lost turn left the behavior at the margin", wpNA, nil))
	// One renewal fails (§4 T/e12, I/e12; W20): proven + T is still more
	// than a renewal interval past the next tick, so nothing is lost; the
	// state and every row after it are as without it.
	put(wsT, pos, wpRenewalFails, ent("§4 T/e12 once: one failed renewal; the lease's end is still past the next tick's margin: nothing lost", wpNA, nil))
	put(wsIHeld, pos, wpRenewalFails, ent("§4 I/e12 once: one failed renewal; the lease's end is still past the next tick's margin: nothing lost", wpNA, nil))

	// W14: a store read fails while asking (§4 A/e16 "(reload, peek,
	// re-claim) → I with a retry timer of P; buffered as e1; the resident
	// at its retry; P"; §4 I/e5; §5 W14), held at asking, the reads just
	// ahead, and in the hold, where the next wake's reload fails.
	for _, f := range readFails {
		put(wsAAsking, both, f, ent("§4 A/e16: the reload or the peek fails", wpNA, nil))
	}
	put(wsIHeld, pos, wpAgentReadFails, ent("§4 A/e16 at the next wake's ask (§4 I/e1 → A)", wpNA, nil))
	put(wsAAskingRF, both, wpMsg, ent("§4 A/e16: buffered as e1 and drained; the resident at its retry (a hold of zero: the poll after the release)", wpPoll, residentIn(domain.ResidentPhaseAsking), "W14"))
	put(wsAAskingRF, both, wpMsgDropped, ent("§4 A/e16: the peek does not read it; the resident at its retry (a hold of zero: the poll after the release)", wpPoll, nil, "W14"))
	put(wsAAskingRF, both, wpPollTick, ent("§4 I/e3 (A has no e3 row): ClaimDue skips the live lease", wpNA, nil))
	put(wsAAskingRF, pos, wpOwnTimerDue, ent("§4 A/e16 → I; §4 A/e7 between asked and idleFor's read: missed, rewake (e6)", wpNow, nil))
	put(wsAAskingRF, zero, wpOwnTimerDue, ent("§4 A/e16; §4 A/e7, missed with a hold of zero: hibernates anyway", wpPoll, nil, "W3", "W14"))
	put(wsIHeldRF, pos, wpMsg, ent("§4 I/e1 → A, then A/e16: the reload fails; the resident at its retry", wpPoll, residentIn(domain.ResidentPhaseIdleHold), "W14"))
	put(wsIHeldRF, pos, wpMsgDropped, ent("§4 I/e2: nothing reads the inbox (no wake, so no read to fail); ClaimDue skips the live lease", wpHoldThenPoll, nil, "W1"))
	put(wsIHeldRF, pos, wpPollTick, ent("§4 I/e3: lease live, renewed", wpNA, nil))
	put(wsIHeldRF, pos, wpOwnTimerDue, ent("§4 I/e7: the hold was cut to it, so e4 follows (I/e4 → O → X → N, the poll)", wpPoll, nil, "W4"))

	// W15: a crash or a cap's stop (§4 T/e10 crash, stopped "→ F,
	// released → N; the poll (or a notice); P"; §4 F "F released (crash,
	// stopped, shutdown) is N"; §5 W15), held once forgotten. A crashed
	// turn is due work for the poll as it stands (its newest step not
	// final); a stopped actor is the kernel's until an unpark (§4 T e10
	// "the kernel holds the actor").
	cr, sp, sc := []string{wpCrash, wpCrashFirst}, []string{wpStopped}, []string{wpStoppedCrash}
	stops := append(slices.Clone(sp), sc...)
	put(wsF, cr, wpMsg, ent("§4 F released is N; N/e1 → G → T: the linger claims", wpNow, lingerStarted))
	put(wsF, cr, wpMsgDropped, ent("§4 T/e10 crash → F released → N, then N/e2: the poll", wpPoll, nil, "W8", "W15"))
	put(wsF, cr, wpPollTick, ent("§4 F released is N; N/e3: ClaimDue claims the unfinished turn", wpNA, nil))
	put(wsF, cr, wpOwnTimerDue, ent("§4 T/e10 crash → F released → N, then N/e7: the poll", wpPoll, nil, "W9", "W15"))
	put(wsF, stops, wpUnpark, ent("§4 F released is N; N/e1 → G → T: the linger claims an unpark (ParkHolds false)", wpNow, lingerStarted))
	put(wsF, stops, wpUnparkDropped, ent("§4 T/e10 stopped → F released → N, then N/e2: the poll claims an unpark", wpPoll, nil, "W8", "W15"))
	put(wsF, stops, wpPollTick, ent("§4 N/e3: a parked actor with no unpark is handed back or skipped (ClaimDue passes over it)", wpNA, nil))
	put(wsXW, append(slices.Clone(cr), wpCrashAgain), wpMsg, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, append(slices.Clone(cr), wpCrashAgain), wpMsgDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))
	put(wsXW, append(slices.Clone(cr), wpCrashAgain), wpPollTick, ent("§4 W (never renewed, lease live): ClaimDue skips it", wpNA, nil))
	put(wsXW, append(slices.Clone(cr), wpCrashAgain), wpOwnTimerDue, ent("§4 W → T, then T/e2", wpNow, nil))
	put(wsXW, sp, wpUnpark, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, sp, wpUnparkDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))
	// K-13: the resumed turn's Receive fails, so its turn ends in a crash and the
	// resident never asks again (§4 T/e10 crash → F, released → N): an unpark
	// that came after the claim's read is not in the marker's batch and is
	// the next claim's, the poll's (§4 N/e3; the crash schedules no retry)
	put(wsXW, sc, wpUnpark, ent("§4 W/previous host returns → T, whose Receive fails; §4 T/e10 crash → F → N: no ask follows, the poll", wpPoll, residentIn(domain.ResidentPhaseWaiting), "W15"))
	put(wsXW, sc, wpUnparkDropped, ent("§4 W/previous host returns → T, whose Receive fails; §4 T/e10 crash → F → N: no ask follows, the poll", wpPoll, nil, "W15"))
	put(wsXW, stops, wpPollTick, ent("§4 W (never renewed, lease live): ClaimDue skips it", wpNA, nil))

	// K-40, W24: a crashed turn's retry waits a backoff. After a second
	// crash the actor is forgotten and released with an open turn and one
	// failed turn: no claim before its newest step's commit time plus 5 s
	// (domain.OpenTurnBackoff), whatever notice, linger or poll asks, and
	// the poll takes what waits once the clock has passed it. A due unpark
	// (and a terminate, in the closing table) claims during the wait, as it
	// does a park (domain.ParkHolds), taking every message due with it.
	ca := []string{wpCrashAgain}
	put(wsFW, ca, wpMsg, ent("§4 F released is N; N/e1 → G: the linger's claim is refused, the open turn waits its backoff (K-40, W24); the poll once the clock passes the not-before", wpNotBefore, lingerStarted, "W24"))
	put(wsFW, ca, wpMsgDropped, ent("§4 N/e2: the poll's ClaimDue passes over the open turn until its not-before (K-40, W24)", wpNotBefore, nil, "W8", "W24"))
	put(wsFW, ca, wpPollTick, ent("§4 N/e3: ClaimDue passes over an open turn before its not-before (K-40, W24)", wpNA, nil))
	put(wsFW, ca, wpOwnTimerDue, ent("§4 N/e7: the poll's ClaimDue passes over the open turn until its not-before (K-40, W24)", wpNotBefore, nil, "W9", "W24"))
	put(wsFW, ca, wpUnpark, ent("§4 F released is N; N/e1 → G → T: an unpark claims during the wait (K-40, W24; as for a park, ParkHolds)", wpNow, lingerStarted))
	put(wsFW, ca, wpUnparkDropped, ent("§4 N/e2: the poll claims an unpark during the wait (K-40, W24)", wpPoll, nil, "W8"))
	put(wsXW, ca, wpUnpark, ent("§4 W/previous host returns: buffered in wake, read when it first asks after its turn", wpNow, residentIn(domain.ResidentPhaseWaiting)))
	put(wsXW, ca, wpUnparkDropped, ent("§4 W/previous host returns → T, then T/e2", wpNow, nil))

	// W16: notices raised before Ready, and a node's shutdown (§4 Z
	// "before Ready: notices raised before the watch opened are lost; the
	// first poll, armed at Run; P after Run"; "after shutdown: none
	// received; other nodes; P"; §4 T/e13 "the turn's step in flight
	// commits detached, then as e10 shutdown; another node; P"; §4 I/e13
	// "released, unregistered; another node; P"; §5 W16). After a shutdown
	// the liveness polls are another node's.
	put(wsZBefore, pos, wpMsg, ent("§4 Z before Ready: its notice lost; the first poll, armed at Run", wpPoll, nil, "W16"))
	put(wsZBefore, pos, wpMsgDropped, ent("§4 Z before Ready: the first poll, armed at Run (N/e2)", wpPoll, nil, "W8", "W16"))
	put(wsZBefore, pos, wpOwnTimerDue, ent("§4 Z before Ready: the first poll, armed at Run (N/e7)", wpPoll, nil, "W9", "W16"))
	put(wsT, pos, wpShutdown, ent("§4 T/e13: the step in flight commits detached, then as e10 shutdown: released", wpNA, nil))
	put(wsIHeld, pos, wpShutdown, ent("§4 I/e13: released, unregistered", wpNA, nil))
	put(wsZShut, pos, wpMsg, ent("§4 Z after shutdown: none received; another node's poll", wpPoll, nil, "W16"))
	put(wsZShut, pos, wpMsgDropped, ent("§4 Z after shutdown: another node's poll (N/e2)", wpPoll, nil, "W8", "W16"))
	put(wsZShut, pos, wpOwnTimerDue, ent("§4 Z after shutdown: another node's poll (N/e7)", wpPoll, nil, "W9", "W16"))

	// W7: the linger's claim does not happen (§4 G/e16 "(agent read, peek
	// at the claim, claim) → N; the poll; P"; §4 G/e1 "Before claimOne's
	// peek, the peek sees its message"; §5 W7), held at the linger's hook,
	// after its own peek and before claimOne's.
	lingerJoined := &wpNotice{outcome: domain.NoticeLingerJoined}
	put(wsG, pos, wpInboxReadFails, ent("§4 G/e16: the peek at the claim fails → N", wpNA, nil))
	put(wsG, pos, wpClaimFails, ent("§4 G/e16: the claim fails → N", wpNA, nil))
	put(wsG, pos, wpMsg, ent("§4 G/e1: ignored; before claimOne's peek, the peek sees its message", wpNow, lingerJoined))
	put(wsG, pos, wpMsgDropped, ent("§4 G (no e2 row): before claimOne's peek, the peek reads the inbox", wpNow, nil))
	put(wsGRF, pos, wpMsg, ent("§4 G/e1, then G/e16: → N, the poll", wpPoll, lingerJoined, "W7"))
	put(wsGRF, pos, wpMsgDropped, ent("§4 G/e16: → N, the poll (N/e2)", wpPoll, nil, "W7", "W8"))

	// W10: the node is full (§4 N/e1 "unless the node is full (residents
	// + pending ≥ R), when it stays N; dropped if full; the poll; if full,
	// see W10"; §5 W10 "until a slot frees on some node, then P"). The
	// explorer frees the slot when it lets the other actor's turn go: its
	// resident's hold is zero on a full node (§4 A "policy declines, hold
	// zero (... node full ...)"), so it leaves.
	one := []string{wpOneSlot}
	put(wsNFull, one, wpMsg, ent("§4 N/e1, the node full: the notice dropped, the poll once a slot frees", wpPoll, &wpNotice{outcome: domain.NoticeDeferredFull}, "W10"))
	put(wsNFull, one, wpMsgDropped, ent("§4 N/e2, the node full: the poll once a slot frees", wpPoll, nil, "W8", "W10"))
	put(wsNFull, one, wpPollTick, ent("§4 N/e3: stays N (no slot)", wpNA, nil))
	put(wsNFull, one, wpOwnTimerDue, ent("§4 N/e7, the node full: the poll once a slot frees", wpPoll, nil, "W9", "W10"))
	return t
}()

// wpOrdering is one ordering: the point the resident is held at, the hold
// configuration, and the events delivered while it is held.
type wpOrdering struct {
	point, config string
	events        []string
	// child: the actor under test is a child whose parent another node
	// holds, and the parent's close reaches it (wakeclosing_test.go,
	// wpChildOrderings)
	child bool
}

// Name is the subtest's name, which replays it with -run.
func (o wpOrdering) Name() string {
	name := "hold=" + o.point + "/idle=" + o.config + "/" + strings.Join(o.events, "/")
	if o.child {
		name = "child/" + name
	}
	return name
}

// wpExpect is what the oracle expects of an ordering: per event, its
// notice (the event raises one) and whether it cannot happen; per message
// an event carries, its row, windows and bound once composed.
type wpExpect struct {
	notices []*wpNotice // per event: nil when it raises none
	cannot  []string    // per event: why it cannot happen ("" when it can)
	msgs    []wpMsgExpect
	keys    []wpKey // the table's entries read, in order
	// open: the held resident's hold has a wake and its timer both ready
	// when it is let go, and the select takes either (§4 I and Hd, "e1
	// buffered and e4 fired"; W19): the bound is the timer's branch
	open bool
	// fires: per store call a fault was armed for (faultStore), how many
	// of its arms fail a call of the node: -1 at least one
	fires map[string]int
	// lapsed: the renewals' lapse gives the resident up at the margin (§4
	// T/e12, I/e12; W20): one lease_lost, cause lapsed, at a verdict with at
	// least T/6 left before proven + T. kept: one renewal fails and nothing
	// is lost: no lease_lost.
	lapsed, kept bool
	// residue: another node's turn may enter the behavior while the lost
	// turn, cancelled at the margin, is still in it, held by a gate that
	// ignores its cancel (§2, the residue): allowed only so, and counted
	residue bool
	// closes: a terminate was delivered, so the actor must end closed (the
	// closing orderings, wakeclosing_test.go: wpCompose reads a terminate as
	// the message it is, and wpCompose's closed flag says the close committed
	// inside the ordering)
	closes bool
}

type wpMsgExpect struct {
	event   int // the index of the event that carries it
	row     string
	windows []string
	bound   wpBound
	rules   []string // the composition rules that changed its bound
	idle    bool     // the bound rests on idleFor's reads (wpEntry.idle)
}

func (m *wpMsgExpect) set(b wpBound, rule string) {
	if m.bound != b {
		m.bound = b
		m.rules = append(m.rules, rule)
	}
}

// window adds a window of §5 to the message's wait, once.
func (m *wpMsgExpect) window(w string) {
	if !slices.Contains(m.windows, w) {
		m.windows = append(m.windows, w)
	}
}

// carriesMessage says the event delivers a message.
func carriesMessage(ev string) bool {
	switch ev {
	case wpMsg, wpMsgDropped, wpOwnTimerDue, wpOtherSendDue, wpUnpark, wpOwnTimerLater, wpUnparkDropped:
		return true
	}
	return false
}

// wpFaultOp is the store call a fault event fails (faultStore's op).
var wpFaultOp = map[string]string{wpAgentReadFails: "GetAgent", wpInboxReadFails: "PeekDue", wpClaimFails: "ClaimAgent"}

// wpCompose walks an ordering through the oracle. The model is the
// actor's state, whether the work watch is lost, whether a wake is
// buffered for the held resident, and whether its hold's timer has fired;
// each rule below says which row of the document it rests on. An entry
// missing from the table is an error: the oracle has no default.
func wpCompose(o wpOrdering) (wpExpect, error) {
	// the turn that is not final (wakeclosing_test.go wpTwoStep) is the
	// positive hold's in the table: its rows are the same, and the drain
	// between its steps takes what the next turn's ask would
	if o.config == wpTwoStep {
		o.config = wpPositive
	}
	st, ok := wpStartState(o)
	if !ok {
		return wpExpect{}, fmt.Errorf("no state for point %q, idle=%s", o.point, o.config)
	}
	var (
		x          wpExpect
		watchDown  bool
		wake       bool // a wake is buffered for the held resident (A.asked, I.held)
		clockMoved bool // the clock moved since the point (A.asking: a message is due after asked)
		missedWake bool // A.asked: a message came due since asked, so idleFor reports it missed and rewakes (e6)
		holdEnded  bool // I.held: its hold's timer fired while it was held
		closed     bool // the close committed inside the ordering (a terminate's claim ran to its end): the actor is closed and its inbox resolved
		tseen      bool // a terminate was delivered
		exempt     bool // an unpark or a terminate waits for an open turn's claim (wsFW)
	)
	x.fires = map[string]int{}
	if o.config == wpReleaseFails {
		x.fires["ReleaseLease"] = 1 // the hibernation's, the node's first
	}
	// the setup's message (event -1) where the point holds it unclaimed:
	// the lingering notice's own
	if o.point == wpLingering {
		x.msgs = append(x.msgs, wpMsgExpect{event: -1, row: "§4 G/linger ends, policy accepts, claim ok → T", bound: wpNow})
	}
	// a fault in the turn's first step leaves its batch, the setup's
	// message, unconsumed (§4 T/e10: the next claim resumes)
	switch o.config {
	case wpWatchdogFirst:
		x.msgs = append(x.msgs, wpMsgExpect{event: -1, row: "§4 T/e10 watchdog (retry policy): → N*; any poll once the lease expires", windows: []string{"W11"}, bound: wpLeaseThenPoll})
	case wpCrashFirst:
		x.msgs = append(x.msgs, wpMsgExpect{event: -1, row: "§4 T/e10 crash: → F, released → N; the poll (or a notice)", windows: []string{"W15"}, bound: wpPoll})
	case wpCrashAgain:
		x.msgs = append(x.msgs, wpMsgExpect{event: -1, row: "§4 T/e10 crash twice: → F, released → N; the open turn waits its backoff (K-40, W24), then the poll", windows: []string{"W15", "W24"}, bound: wpNotBefore})
	}
	waiting := func() []*wpMsgExpect {
		var out []*wpMsgExpect
		for i := range x.msgs {
			if x.msgs[i].bound > wpNow {
				out = append(out, &x.msgs[i])
			}
		}
		return out
	}
	takeAll := func(rule string) {
		for _, m := range waiting() {
			m.set(wpNow, rule)
		}
	}
	// R-shutdown: the node's shutdown releases the held resident's lease
	// (§4 T/e13, I/e13): nothing it holds is taken here, every message is
	// another node's poll's (W16)
	shutdown := func() {
		for j := range x.msgs {
			x.msgs[j].set(wpPoll, "R-shutdown: released at the shutdown; another node's poll (§4 T/e13, I/e13, W16)")
			x.msgs[j].window("W16")
		}
		st, wake, holdEnded = wsZShut, false, false
	}
	for i, evName := range o.events {
		// the parent's close reaches the child as a terminate of its own
		// (wakeclosing_test.go, wpAsTerminate): its rows are a terminate's
		evName = wpAsTerminate(evName)
		x.notices = append(x.notices, nil)
		x.cannot = append(x.cannot, "")
		// a terminate is a message due at once whose notice always wakes
		// (wakeclosing_test.go, wpTranslate), and a post after it is refused
		// in the insert: it carries nothing and changes nothing
		ev := wpTranslate(o.config, evName)
		if evName == wpPostRefused {
			continue
		}
		if closed {
			// the close committed: the inbox is resolved (what was unread was
			// marked processed at the close), nothing more is due and nothing
			// wakes the actor (wakeclosing_test.go C-rows)
			switch ev {
			case wpPollTick, wpPollOtherNode:
			case wpWatchLost:
				watchDown = true
			case wpWatchRestored:
				if !watchDown {
					x.cannot[i] = "no watch was lost: nothing to restore (§3.2 e14 follows e2's watch end)"
				}
				watchDown = false
			case wpOwnTimerDue:
				x.msgs = append(x.msgs, wpMsgExpect{event: i, row: "closed: the timer was unread at the close, marked processed with it (model.md, the bounce, at the close)", bound: wpNow})
			default:
				return x, fmt.Errorf("the oracle has no closed-actor rule for event %s (ordering %s)", ev, o.Name())
			}
			continue
		}
		if evName == wpTerminate || evName == wpTerminateDropped {
			tseen = true
		}
		closeNow := false
		look := ev
		if ev == wpMsg && watchDown {
			look = wpMsgDropped // §3.2 e2: a notice is lost when the watch ended
		}
		key := wpKey{st, o.config, look}
		x.keys = append(x.keys, key)
		e, ok := wpLookup(key, evName)
		if !ok {
			return x, fmt.Errorf("the oracle has no entry for state %s, idle=%s, event %s (ordering %s)", st, o.config, look, o.Name())
		}
		if ev == wpWatchRestored && !watchDown {
			// §3.2 e14: watch_restored follows a lost watch; none was lost,
			// so no reopen is armed and nothing can restore it
			x.cannot[i] = "no watch was lost: nothing to restore (§3.2 e14 follows e2's watch end)"
			continue
		}
		if carriesMessage(ev) {
			m := wpMsgExpect{event: i, row: e.row, windows: slices.Clone(e.windows), bound: e.bound, idle: e.idle}
			if ev == wpMsg && watchDown {
				m.row += "; §3.2 e2: the watch ended"
				m.windows = append(m.windows, "W13")
			}
			x.msgs = append(x.msgs, m)
		}
		if ev == wpMsg && !watchDown || ev == wpUnpark {
			x.notices[i] = e.notice
		}

		// The effects on what is already waiting, and on the state.
		notice := (ev == wpMsg && !watchDown) || ev == wpUnpark
		// a poll tick of this node while the work watch is lost asks the
		// residents again (§3.2 e14, cause watch_lost); the watch back is a
		// poll and then the same (§3.2 e14, watch_restored)
		poll := ev == wpPollTick || ev == wpWatchRestored
		asksAgain := (ev == wpPollTick && watchDown) || ev == wpWatchRestored
		switch ev {
		case wpWatchLost:
			watchDown = true
		case wpWatchRestored:
			watchDown = false
		case wpOwnTimerDue, wpOtherSendDue:
			clockMoved = true
		}
		switch st {
		case wsN:
			// R-claim: a claim at N reads every due message (§4 N/e3
			// "ClaimDue ... → T"; N/e1 → G → T: the linger's claim reads
			// the inbox, §4 G "linger ends, policy accepts, claim ok"); any
			// node's (§4: "Poll" means any node's poll).
			if notice || poll || ev == wpPollOtherNode {
				if len(waiting()) > 0 || notice {
					takeAll("R-claim: a claim at N takes every due message (§4 N/e1, N/e3)")
					if ev != wpPollOtherNode {
						st = wsI // the claim's turn ends final and holds (§4 T/e9 → A → I)
					}
					// the other node's resident leaves with it (the
					// explorer stops that node): N again
				}
			}
		case wsI:
			// R-read: a wake has the resident ask again, which reads every
			// due message (§4 I/e1 "→ A", I/e14 "as e1"; §3.1 A
			// "nextTurn (reload, peek...)").
			if notice || asksAgain {
				takeAll("R-read: a wake has the resident read its inbox (§4 I/e1, I/e14)")
			}
			// R-hold-ends: its own timer ends the hold (§4 I/e7, then e4 →
			// O → X → N): what waits is the poll's after the release.
			if ev == wpOwnTimerDue {
				for _, m := range waiting() {
					if m.bound > wpPoll {
						m.set(wpPoll, "R-hold-ends: the hold ended at its own timer; the poll after the release (§4 I/e4, W4)")
					}
				}
				st = wsN
			}
		case wsAAsked:
			// R-wake: a notice (§4 A/e1), a message missed since the policy
			// was asked (§4 A/e7, e17: rewake, e6) or a wake of the
			// residents (§3.2 e14) leaves a wake buffered for the held
			// resident.
			if notice || asksAgain {
				wake = true
			}
			if ev == wpOwnTimerDue || ev == wpOtherSendDue {
				missedWake = true
			}
			// R-idle-read-fails: idleFor's own read fails, so it reports
			// nothing missed, cuts the hold at nothing and holds a parked
			// actor the full H: what rested on its reads waits out the hold
			// (§4 A "idleFor's own reads fail"; W6). A wake a notice left
			// stands: the hold's select reads it.
			if op := wpFaultOp[ev]; op != "" {
				x.fires[op]++
				st, missedWake = wsAAskedRF, false
				for j := range x.msgs {
					if x.msgs[j].idle {
						x.msgs[j].set(wpHoldThenPoll, "R-idle-read-fails: idleFor's read failed: the full H, no cut, no missed (§4 A, W6)")
						x.msgs[j].window("W6")
					}
				}
			}
		case wsAAskedRF:
			if notice || asksAgain {
				wake = true
			}
		case wsG:
			// R-claim-fails: claimOne's peek or claim fails, so the linger
			// takes nothing: the actor is N and the poll's (§4 G/e16, W7)
			if op := wpFaultOp[ev]; op != "" {
				x.fires[op]++
				st = wsGRF
				for j := range x.msgs {
					x.msgs[j].set(wpPoll, "R-claim-fails: the linger's claim does not happen; the poll (§4 G/e16, W7)")
					x.msgs[j].window("W7")
				}
			}
		case wsF:
			// R-claim at F, as at N: a notice's linger claims, and so does a
			// poll when there is due work: always after a crash (the turn
			// is unfinished), after a stop only an unpark (§4 F "is N", N/e1,
			// N/e3). The new resident waits for the held host (§4 W).
			if notice || poll && (o.config == wpCrash || o.config == wpCrashFirst || len(waiting()) > 0) {
				takeAll("R-claim: a claim at F takes every due message (§4 F is N; N/e1, N/e3)")
				st = wsXW
			}
		case wsFW:
			// R-backoff: an open turn before its not-before is claimed by
			// nothing (a notice's linger refused, a poll passing over it),
			// but for a due unpark or terminate, which claims it at once, by
			// a notice's linger or a poll, and takes every message due with
			// it (K-40, W24; domain.OpenTurnWaits).
			if ev == wpUnpark || ev == wpUnparkDropped || evName == wpTerminate || evName == wpTerminateDropped {
				exempt = true
			}
			if (notice && (ev == wpUnpark || evName == wpTerminate)) || poll && exempt {
				takeAll("R-backoff exception: a due unpark or terminate claims during the wait and takes every due message (K-40, W24)")
				st = wsXW
			}
			if exempt && st == wsFW {
				// the unpark or terminate waits for the poll, whose claim
				// takes every message due with it
				for _, m := range waiting() {
					m.set(wpPoll, "R-backoff exception: the poll's claim of a due unpark or terminate takes every due message with it (K-40, W24)")
				}
			}
		case wsAAsking:
			// R-ask-read-fails: the reload or the peek fails, so nextTurn
			// reads nothing (the wake it drained is spent): the resident
			// holds with a retry of P, or with a hold of zero hibernates
			// (§4 A/e16, W14)
			if op := wpFaultOp[ev]; op != "" {
				x.fires[op]++
				st = wsAAskingRF
				for j := range x.msgs {
					x.msgs[j].set(wpPoll, "R-ask-read-fails: nextTurn's read failed; the resident at its retry, P (§4 A/e16, W14)")
					x.msgs[j].window("W14")
				}
			}
		case wsIHeldRF:
			if notice || asksAgain {
				wake = true
			}
			if ev == wpOwnTimerDue {
				holdEnded = true
			}
		case wsT:
			if ev == wpRenewalFails {
				x.fires["RenewLeases"], x.kept = 1, true // R-one-failure: nothing lost (§4 T/e12, W20)
			}
			if ev == wpRenewalsLapse {
				// R-lapse-lost: the resident is given up at the margin (§4
				// T/e12, W20): its turn is cancelled and commits nothing, and
				// its ask after a final end never comes. The setup's batch,
				// handed to the cancelled step, and every message that
				// waited for that ask are the poll's once the lease has run
				// out in the store (W17), which the event passes.
				st, x.fires["RenewLeases"], x.lapsed = wsTLost, -1, true
				lapseLost(&x)
				x.msgs = append([]wpMsgExpect{{event: -1, row: "§4 T/e12: the setup's batch, handed to the cancelled step and not committed; the poll once the lease ran out", windows: []string{"W17", "W20"}, bound: wpPoll}}, x.msgs...)
			}
			if ev == wpShutdown {
				shutdown()
			}
		case wsTLost:
			// R-rehost: the poll claims the run-out lease of an actor with
			// due work (the setup's batch) and re-hosts it here; the new
			// resident waits for the lost turn to leave the behavior, then
			// reads the inbox (§4 T/e3, §4 W).
			if ev == wpPollTick {
				takeAll("R-rehost: the poll re-hosts the run-out lease here (§4 T/e3)")
				st = wsRehost
			}
			// R-claimed-elsewhere: another node's poll claims the run-out
			// lease and its turn takes what is due (§4 T/e12, "Poll" means
			// any node's). With the gate ignoring the lost turn's cancel the
			// two meet in the behavior: the residue (§2).
			if ev == wpPollOtherNode {
				takeAll("R-claimed-elsewhere: another node claims the run-out lease (§4 T/e12)")
				st, x.residue = wsLo, !wpHonoursCancel(o.config)
			}
		case wsILost:
			if ev == wpPollTick && len(waiting()) > 0 {
				takeAll("R-rehost: the poll re-hosts the run-out lease of an actor with due work here (§4 I/e12)")
				st = wsRehost
			}
			if ev == wpPollOtherNode && len(waiting()) > 0 {
				takeAll("R-claimed-elsewhere: another node claims the run-out lease of an actor with due work (§4 I/e12)")
				st = wsLo
			}
		case wsIHeld:
			if notice || asksAgain {
				wake = true
			}
			if ev == wpShutdown {
				shutdown()
			}
			if ev == wpAgentReadFails {
				st = wsIHeldRF
				if wake {
					for j := range x.msgs {
						x.msgs[j].set(wpPoll, "R-ask-read-fails: the buffered wake's reload fails; the resident at its retry, P (§4 A/e16, W14)")
						x.msgs[j].window("W14")
					}
				}
			}
			// R-lapse-lost: renewals failing give the resident up at the
			// margin (§4 I/e12, W20): its hold's lostCh case unregisters it
			// once let go, so neither a buffered wake nor the hold's end is
			// read; what waits is the poll's once the lease has run out in
			// the store (W17), which the event passes.
			if ev == wpRenewalsLapse {
				st, x.fires["RenewLeases"], x.lapsed = wsILost, -1, true
				lapseLost(&x)
			}
			if ev == wpRenewalFails {
				x.fires["RenewLeases"], x.kept = 1, true // R-one-failure: nothing lost (§4 I/e12, W20)
			}
			if ev == wpOwnTimerDue {
				holdEnded = true // §4 I/e7: the hold was cut to it; its timer has fired
			}
		case wsX, wsNStar:
			// R-reclaim: a notice in X starts a linger whose claim
			// re-claims the lease; the new resident reads the whole inbox
			// when it runs (§4 O/e1 in X, W "read when it first asks"). In
			// N* the same (§4 N* and e1).
			if notice {
				takeAll("R-reclaim: a linger re-claims the lease in X; its resident reads the inbox (§4 O/e1 in X, §4 W)")
				st = wsXW
			}
		}
		// a claim that ran to its end inside the event (the resident or a
		// linger not held by the gate) closed the actor, when the terminate
		// is among what it took
		if closeNow && tseen {
			closed = true
		}
	}
	x.closes = tseen

	// The release: what the held resident does once let go.
	switch {
	case st == wsAAsked && o.config == wpPositive && (wake || missedWake):
		// §4 A/e1: "the hold's select reads the buffered wake and asks
		// again": it reads every due message
		takeAll("R-wake: the buffered wake is read once the hold begins (§4 A/e1)")
	case st == wsAAsked && o.config == wpParked && tseen && wake:
		// the terminate moved the parked actor to closing: idleFor holds it
		// the full H (ParkHolds is false for it), and the hold's select reads
		// the notice's wake (wakeclosing_test.go C-rows)
		takeAll("R-wake: the terminate made the parked actor closing, which holds the full H; the buffered wake is read (§4 A/e1; wake-path.md §9 C4)")
	case st == wsAAskedRF && wake:
		// the hold is the full H (a parked actor's too), and its select
		// reads the notice's wake (§4 A/e1)
		takeAll("R-wake: the buffered wake is read once the full hold begins (§4 A/e1, W6)")
	case st == wsIHeld && holdEnded:
		x.open = wake
		// §4 I/e4: the hold's timer fired; the resident hibernates and the
		// poll after the release takes what waits. A wake buffered beside
		// it (§4 I/e1) races it in the hold's select, which takes either
		// (W19): the bound is the later of the two, e4's.
		for i := range x.msgs {
			if x.msgs[i].bound != wpPoll {
				x.msgs[i].set(wpPoll, "R-hold-ends: the hold's timer fired while held; the poll after the release bounds it (§4 I/e4)")
			}
		}
	case st == wsIHeld && wake:
		takeAll("R-wake: the buffered wake is read in the hold's select (§4 I/e1)")
	case st == wsAAskingRF && o.config == wpPositive && clockMoved:
		// idleFor, after the failed read, finds a message due since asked
		// (the clock moved) and rewakes: the hold's select asks again
		takeAll("R-missed: a message came due since asked: missed, rewake, the hold's select asks again (§4 A/e7, e6)")
	case st == wsIHeldRF && holdEnded:
		x.open = wake
		for i := range x.msgs {
			if x.msgs[i].bound != wpPoll {
				x.msgs[i].set(wpPoll, "R-hold-ends: the hold's timer fired while held; the poll after the release bounds it (§4 I/e4)")
			}
		}
	}
	// R-watch-lost: with the work watch still lost after the events, the
	// first poll tick after the release asks a holding resident again
	// (§3.2 e14, cause watch_lost; §4 I/e14 "as e1"), so nothing waits out
	// the hold for it. (§5 W13 says dispatch never opens another watch and
	// W1 applies to every idle resident's message until the node restarts;
	// §3.2 e14 says a poll tick while the watch is lost, and the watch back,
	// wake the residents. The two disagree; the oracle reads e14, the later
	// and the more specific, and the report says so.)
	if watchDown && (st == wsI || st == wsIHeld || st == wsAAsked && o.config == wpPositive) {
		for _, m := range waiting() {
			if m.bound == wpHoldThenPoll {
				m.set(wpPoll, "R-watch-lost: a poll tick while the watch is lost asks the residents again (§3.2 e14)")
			}
		}
	}
	if st == wsIHeldRF && wake && !holdEnded {
		x.fires["GetAgent"] = 1 // the wake's reload; with no wake nothing asks
	}
	return x, nil
}

// lapseLost moves what waited for the lost resident (its ask after the
// turn's end, its buffered wake, the rest of its hold) to the poll once the
// lease has run out: R-lapse-lost (§4 T/e12, I/e12; W20, W17).
func lapseLost(x *wpExpect) {
	for i := range x.msgs {
		if m := &x.msgs[i]; m.bound == wpNow || m.bound == wpHoldThenPoll {
			m.set(wpPoll, "R-lapse-lost: the resident given up at the margin; the poll once the lease ran out (§4 T/e12, I/e12, W20)")
			m.window("W17")
			m.window("W20")
		}
	}
}

// TestTheWakePathOracleIsTotal fails on any ordering the generator makes
// that the oracle has no entry for, and on an entry no ordering reaches:
// the oracle has no default.
func TestTheWakePathOracleIsTotal(t *testing.T) {
	used := map[wpKey]bool{}
	for _, o := range wpOrderings() {
		x, err := wpCompose(o)
		if err != nil {
			t.Error(err)
			continue
		}
		for _, k := range x.keys {
			used[k] = true
		}
	}
	for k := range wpTable {
		if !used[k] {
			t.Errorf("the oracle's entry %v is reached by no ordering", k)
		}
	}
}

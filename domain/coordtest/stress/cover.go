package stress

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Coverage: a situation the generator never produces is an invariant (or a
// comparison with the model) that never runs on it. Each situation below is
// named for what a broken store can get wrong there, with the check that
// would see it; a run counts how often each occurred, from the model's
// state as each operation is applied (Model.cover: so the counts are exact
// and the same on every store, the sequential mode's generator reading only
// the model), and prints the counts at its end. The generator reads the
// same counts to direct its operations toward what has not occurred yet
// (directed.go). A store's stress test at its per-push budget
// (Budget.Cover) fails when a situation did not occur at all. Held calls
// are modelled as the loop commits them (held.go): a state that carries
// the held record, the call_waiting row and a timer for the timeout in one
// step; the answer is a client event posted to the actor, the answering
// step consumes it, clears the record and withdraws the timer.

// Situation is one named situation of a run.
type Situation struct {
	Name string
	Mode string // "sequential" or "concurrent"
	// Serves is the check that sees a broken store there: an invariant, or
	// the comparison with the model ("state"), which in the sequential mode
	// runs first (run.step).
	Serves string
	Why    string
}

// The sequential mode's situations.
const (
	SitCloseUnreadOpenSender   = "close-unread-from-open-sender"
	SitCloseUnreadClosedSender = "close-unread-from-closed-sender"
	SitSendToClosingBounces    = "send-to-closing-or-closed-bounces"
	SitTerminateEndedNone      = "terminate-to-closing-or-closed-without-live-descendants"
	SitOwnCloseEndsChildren    = "own-close-ends-live-children"
	SitOwnCloseSpawn           = "own-close-ends-a-child-spawned-in-it"
	SitOwnCloseParked          = "own-close-ends-a-parked-child"
	SitClosingSpawns           = "closing-actor-spawns"
	SitClaimAfterLapse         = "claim-after-a-lapse"
	SitClaimAtExpiry           = "claim-at-the-expiry-instant"
	SitResumedByAnotherNode    = "unfinished-turn-resumed-by-another-node"
	SitTurnThreeEpochs         = "turn-spanning-three-epochs"
	SitDueHandedAgain          = "due-message-handed-to-a-second-epoch"
	SitFencedCommit            = "stale-epoch-commit-refused"
	SitForkMidTurn             = "fork-mid-turn"
	SitForkAtTurnEnd           = "fork-at-a-turns-end"
	SitForkPastAClose          = "fork-past-a-close"
	SitArchiveThenImport       = "archive-then-import"
	SitPurgeArchived           = "purge-of-an-archived-session"
	SitKillUnread              = "kill-of-an-actor-with-unread-mail"
	SitParkedReceives          = "parked-actor-receives-mail"
	SitUnpark                  = "unpark"
	SitCapStop                 = "cap-stop"
	SitCapNotify               = "cap-notify-reached"
	SitWithdraw                = "withdraw-of-a-pending-self-sent-message"
	SitAdvanceMoves            = "advance-clock-moves-a-pending-message"
	SitDescendantDelivery      = "binding-delivers-a-descendants-entry"
	SitStartNow                = "subscription-that-starts-now"
	SitMadeClosing             = "subscription-made-in-its-targets-closing-step"
	SitWhisper                 = "entry-for-one-of-two-participants"
	SitOwedAcked               = "owed-lifecycle-call-acknowledged"
	SitEveryEntryKind          = "step-receives-withdraws-and-sends"
	SitDeepMeter               = "commit-at-depth-two-or-more"

	SitPurgeBesideRows     = "purge-while-another-session-holds-rows"
	SitForkBornClosed      = "fork-born-closed"
	SitForkOwesForked      = "fork-owes-session-forked"
	SitSessionFactDelivery = "binding-delivers-a-session-fact"
	SitForestDelivery      = "binding-delivers-a-forest-entry"
	SitSubtreeCapReached   = "subtree-cap-reached"
	SitSessionCapReached   = "session-cap-reached"
	SitEndLeavesClosing    = "session-ended-with-actors-closing"

	SitCallHeld         = "call-held"
	SitHeldCallAnswered = "held-call-answered"
	SitHeldCallTimesOut = "held-call-times-out"
	SitKillHoldingCall  = "kill-of-an-actor-holding-a-call"
	SitAnswerAfterKill  = "answer-to-a-killed-actors-held-call-refused"
)

// refusal is one class of illegal operation the generator attempts
// (illegalClasses), the codes the kernel refuses it with, and what it is.
// RefusedChangesNothing is checked on every refusal, but a run that never
// made one class has not asked it of that refusal: each class is a
// situation of its own, counted when the model refused an operation made
// as that class with one of its codes (Model.coverRefusal).
type refusal struct {
	class string
	codes []string
	why   string
}

var refusals = []refusal{
	{"stale-epoch", []string{"conflict.stale_epoch"}, "a commit at an epoch the actor has moved past is refused, and writes nothing"},
	{"step-order", []string{"conflict.step_order"}, "a commit at a step other than the turn's next is refused"},
	{"not-held", []string{"conflict.not_addressable"}, "a commit sends to an address its actor does not hold: refused whole"},
	{"transition", []string{"conflict.invalid_transition"}, "a commit asks a status change the actor's status does not allow"},
	{"turn-final", []string{"conflict.turn_final"}, "a commit after the turn's final step is refused"},
	{"dup-spawn", []string{"conflict.duplicate"}, "a commit spawns a child whose id is taken"},
	{"subscribe-not-held", []string{"conflict.not_addressable"}, "a commit subscribes to a source its actor does not hold"},
	{"bad-shape", []string{"req.invalid.params"}, "a commit with a send of no type is refused for its shape"},
	{"stale-holder", []string{"conflict.stale_epoch", "conflict.agent_closed"}, "a node commits an epoch it no longer holds (a later claim, or the actor closed)"},
	{"consume-not-due", []string{"conflict.not_consumable"}, "a commit consumes a message not yet due"},
	{"consume-consumed", []string{"conflict.not_consumable"}, "a commit consumes a message already consumed"},
	{"release-stale", []string{"conflict.stale_epoch"}, "a release at an epoch the actor has moved past"},
	{"delete-open", []string{"conflict.session_open"}, "a delete of a session neither closed nor archived"},
	{"post-not-held", []string{"conflict.not_addressable"}, "a message from one actor to an address it does not hold"},
	{"fork-position", []string{"req.invalid.params"}, "a fork at a position inside a write or past the ledger"},
	{"caps-invalid", []string{"req.invalid.params"}, "caps with an action the kernel does not know"},
	{"join-present", []string{"conflict.participant_present"}, "a participant joins a session it is in"},
	{"send-before-spawn", []string{"req.invalid.params"}, "a commit sends to a child ahead of the send that spawns it"},
	{"archive-open", []string{"conflict.session_open"}, "an archive of a session that is not closed"},
	{"archive-stale", []string{"conflict.archive_stale"}, "an archive at a head a write has moved past"},
	{"write-archived", []string{"conflict.session_archived"}, "a write to an archived session"},
}

// RefusedSituation is the name of the situation of one illegal class.
func RefusedSituation(class string) string { return "refused-" + class }

// coverRefusal counts the class op was made as when the model refused it
// with one of the class's codes.
func (m *Model) coverRefusal(op Op, r Result) {
	if op.Illegal == "" || r.Code == "" {
		return
	}
	for _, x := range refusals {
		if x.class == op.Illegal && slices.Contains(x.codes, r.Code) {
			m.cover.saw(RefusedSituation(x.class))
		}
	}
}

// The concurrent mode's situations, read off its call log and its ends.
const (
	SitConcClaimAfterLapse   = "concurrent-claim-after-a-lapse"
	SitConcRenewOverlaps     = "concurrent-renewal-overlapping-a-claim"
	SitConcFencedCommit      = "concurrent-stale-epoch-commit-refused"
	SitConcArchiveRetried    = "concurrent-archive-retried-stale"
	SitConcPurgedMidRace     = "concurrent-purge-mid-race"
	SitConcSessionArchivedOn = "concurrent-write-refused-archived"
	SitConcRenewNotHeld      = "concurrent-renewal-of-an-actor-not-held"
	SitConcRenewClosed       = "concurrent-renewal-of-a-closed-actor"
	SitConcStaleRelease      = "concurrent-release-at-a-fenced-epoch"
	SitConcFencedOwnClaim    = "concurrent-commit-fenced-by-its-own-nodes-claim"
	SitConcFollowedArchived  = "concurrent-follower-read-rows-of-an-archived-session"
)

// Situations are every named situation, in the order printed.
func Situations() []Situation {
	seq := func(name, serves, why string) Situation {
		return Situation{Name: name, Mode: "sequential", Serves: serves, Why: why}
	}
	conc := func(name, serves, why string) Situation {
		return Situation{Name: name, Mode: "concurrent", Serves: serves, Why: why}
	}
	out := []Situation{
		seq(SitCloseUnreadOpenSender, "state; NothingSentIsLostAtAClose", "an actor closes with a message another actor sent it unread, its sender still open: the bounce is owed"),
		seq(SitCloseUnreadClosedSender, "state; NothingSentIsLostAtAClose", "the same, its sender closed already: nobody to tell, no bounce"),
		seq(SitSendToClosingBounces, "state; NothingSentIsLostAtAClose", "a commit sends to a closing or closed actor: not stored, bounced at the send"),
		seq(SitTerminateEndedNone, "state", "a terminate to a closing or closed child with no live descendant: nothing changes"),
		seq(SitOwnCloseEndsChildren, "state; ClosingCloses", "an actor's own step moves it to closing while it has live descendants: they close with it, in its commit"),
		seq(SitOwnCloseSpawn, "state; ClosingCloses", "the same step spawns a child: it is born live and ends in the commit, its terminate after its boot"),
		seq(SitOwnCloseParked, "state; ClosingCloses", "an actor's own close ends a parked child: it is claimable for its close"),
		seq(SitClosingSpawns, "state; ClosingCloses", "a closing actor spawns: the child is born closing"),
		seq(SitClaimAfterLapse, "state; LeaseExclusive", "a node claims an actor another node's lapsed lease still names"),
		seq(SitClaimAtExpiry, "state; LeaseExclusive", "a claim by another node at the instant the lease runs out"),
		seq(SitResumedByAnotherNode, "state; FinalEpochIsTheNewestFinalStep", "a claim resumes a turn another node left unfinished"),
		seq(SitTurnThreeEpochs, "state; ActorLedgerIsGapless", "a commit to a turn whose steps span three or more epochs"),
		seq(SitDueHandedAgain, "state; ConsumedAtMostOnce", "a claim hands over a message an earlier epoch was handed and did not consume"),
		seq(SitFencedCommit, "result; FencedCommit", "a commit at an epoch the actor has moved past is refused"),
		seq(SitForkMidTurn, "state; ForkCopiesItsOrigin", "a fork at a position inside an actor's unfinished turn"),
		seq(SitForkAtTurnEnd, "state; ForkCopiesItsOrigin", "a fork where every actor's newest step is its turn's last"),
		seq(SitForkPastAClose, "state; ForkCopiesItsOrigin", "a fork past an actor's close: its copy is born closed"),
		seq(SitArchiveThenImport, "state; FinalEpochIsTheNewestFinalStep", "a closed session archived, then its archive imported as a new session"),
		seq(SitPurgeArchived, "state; GoneIsGone; LifecycleCallsOwedOrAcked", "an archived session purged"),
		seq(SitKillUnread, "state; NothingSentIsLostAtAClose", "a kill of a subtree an actor of which has unread mail"),
		seq(SitParkedReceives, "state; ParkHolds", "a message for a parked actor"),
		seq(SitUnpark, "state; ParkHolds", "a parked actor's step consumes an unpark"),
		seq(SitCapStop, "state; CapsFireOnce; ParkHolds", "a commit reaches a stop cap and is parked"),
		seq(SitCapNotify, "state; CapsFireOnce", "a commit reaches a notify threshold"),
		seq(SitWithdraw, "state; ActorLedgerIsGapless", "a commit withdraws a pending message it sent itself"),
		seq(SitAdvanceMoves, "state; DeliveredExactlyOnce", "a session's clock advanced past a pending message"),
		seq(SitDescendantDelivery, "state; DeliveredExactlyOnce", "a binding with descendants delivers an entry from below its source"),
		seq(SitStartNow, "state; DeliveredExactlyOnce", "a commit subscribes with a binding that starts now"),
		seq(SitMadeClosing, "state; DeliveredExactlyOnce", "a closing actor's last step subscribes it to a source (its history, or from now): nothing is owed to it"),
		seq(SitWhisper, "state; WhisperReachesOnlyItsAudience", "an entry for one participant while two are present"),
		seq(SitOwedAcked, "state; LifecycleCallsOwedOrAcked", "an owed lifecycle call acknowledged"),
		seq(SitEveryEntryKind, "state; ActorLedgerIsGapless", "one step that receives, records, withdraws and sends"),
		seq(SitDeepMeter, "state; MeterIsTheSumOfSteps", "a commit by an actor two or more levels down: its meter rolls up"),
		seq(SitPurgeBesideRows, "state; DeleteTouchesNoOtherSession", "a session purged (deleted closed, or archived) while another session still holds rows"),
		seq(SitForkBornClosed, "state; ForkCopiesItsOrigin", "a fork whose actors are all closed at the fork point: the session is born closed"),
		seq(SitForkOwesForked, "state; LifecycleCallsOwedOrAcked", "a fork of a session whose app uses modules: its session_forked calls are owed"),
		seq(SitSessionFactDelivery, "state; DeliveredExactlyOnce", "a binding on the session's facts (a join, a leave) delivers one to its actor"),
		seq(SitForestDelivery, "state; DeliveredExactlyOnce", "a binding on the forest delivers an entry of another root's tree"),
		seq(SitSubtreeCapReached, "state; CapsFireOnce", "a commit reaches a threshold of a subtree cap"),
		seq(SitSessionCapReached, "state; CapsFireOnce", "a commit reaches a threshold of the session's cap"),
		seq(SitEndLeavesClosing, "state; ClosingCloses", "a session ended with actors still to close: it is closing until each has"),
		seq(SitCallHeld, "state; HeldCallsKeepTheirTimers", "a step commits a held call: the state carrying it, the call_waiting row and the timer for its timeout, all or none"),
		seq(SitHeldCallAnswered, "state; HeldCallsKeepTheirTimers", "a step consumes a held call's answer, clears the record and withdraws the timer: no timeout reaches the actor afterwards"),
		seq(SitHeldCallTimesOut, "state; HeldCallsKeepTheirTimers", "a held call's timeout comes due and a step consumes it, clearing the record"),
		seq(SitKillHoldingCall, "state; NoCallMessageAfterAClose", "a kill of an actor with a call held: its timer, unread, is consumed by the close and never delivered"),
		seq(SitAnswerAfterKill, "state; NoCallMessageAfterAClose", "an answer to the held call of an actor a kill closed: refused as closed, nothing stored for it"),
		conc(SitConcClaimAfterLapse, "LeaseExclusive", "a claim by another node past the lease the store can be proven to hold"),
		conc(SitConcRenewOverlaps, "LeaseExclusive", "a node's renewal in flight while another node's claim is (a ClaimDue, or a ClaimAgent of an actor it renews)"),
		conc(SitConcFencedCommit, "FencedCommit", "a node's commit under an epoch the log proves fenced by another node's claim (it returned before the commit began)"),
		conc(SitConcArchiveRetried, "ArchiveHoldsEveryWrite", "an archive refused as stale by a write under it, then read again"),
		conc(SitConcPurgedMidRace, "PurgeLeavesNothing", "a session purged while the workers still write it"),
		conc(SitConcSessionArchivedOn, "ArchiveHoldsEveryWrite", "a worker's write refused because the session was archived under it"),
		conc(SitConcRenewNotHeld, "RenewHeld", "a renewal asks for an actor the log proves its node does not hold (another node's claim or a release returned first, and no claim of its own at a higher epoch since)"),
		conc(SitConcRenewClosed, "RenewHeld", "a renewal asks for an actor a commit closed before it began"),
		conc(SitConcStaleRelease, "ReleaseHeld", "a release at an epoch the log proves fenced (a claim at a higher epoch returned before it began)"),
		conc(SitConcFencedOwnClaim, "FencedCommit", "a node's commit under an epoch the log proves fenced by a claim under its own name"),
		conc(SitConcFollowedArchived, "ArchiveIsWhatAFollowerRead", "a session archived after the follower read rows of it: what it read is a prefix of the archive"),
	}
	for _, x := range refusals {
		out = append(out, seq(RefusedSituation(x.class), "state; RefusedChangesNothing", x.why))
	}
	return out
}

// SituationsOf are the situations of one mode.
func SituationsOf(mode string) []Situation {
	var out []Situation
	for _, s := range Situations() {
		if s.Mode == mode {
			out = append(out, s)
		}
	}
	return out
}

// Coverage counts the situations a run produced, by name.
type Coverage map[string]int

func (c Coverage) saw(name string) {
	if c != nil {
		c[name]++
	}
}

func (c Coverage) merge(o Coverage) {
	if c == nil {
		return
	}
	for k, n := range o {
		c[k] += n
	}
}

// Missing is the situations of mode that did not occur.
func (c Coverage) Missing(mode string) []string {
	var out []string
	for _, s := range SituationsOf(mode) {
		if c[s.Name] == 0 {
			out = append(out, s.Name)
		}
	}
	return out
}

// Table is the counts of mode's situations, one per line, in order.
func (c Coverage) Table(mode string) string {
	var b strings.Builder
	for _, s := range SituationsOf(mode) {
		fmt.Fprintf(&b, "  %-58s %d\n", s.Name, c[s.Name])
	}
	return b.String()
}

// checkCoverage is a store's per-push coverage test: the run's budget, as
// the store's test gave it (b.Cover) and unchanged by the environment, must
// produce every situation of mode at least once. Any other budget only
// prints its counts.
//
// The default seeds are fixed, and they reach every named situation; a
// different pair of seeds would not always (with the model as the store,
// 42 of 50 two-seed windows did at 150 operations). What holds it is the
// weighting's setting (directed.go's shares, and the concurrent mode's
// node loop), not the seeds' luck being general: so a change to the
// generator or to a store's default seeds reruns the coverage, on every
// store, and is not assumed to keep it.
func checkCoverage(t *testing.T, mode string, given, b Budget, c Coverage) {
	t.Helper()
	if !given.Cover {
		return
	}
	t.Run("coverage", func(t *testing.T) {
		missing, skip := coverageVerdict(mode, given, b, c)
		if skip != "" {
			t.Skip(skip)
		}
		for _, m := range missing {
			t.Error(m)
		}
	})
}

// coverageVerdict is what a run's coverage subtest says: a message per
// situation that never occurred, or why it is skipped. Coverage is asserted
// at the per-push default budget, and at any other when ARBOR_STRESS_COVER
// is set (the nightly's thousands of seeds, where a situation missing is a
// gap of the generator, never noise); each message names the situation and
// the seeds the run took, so whoever reads it can replay them.
func coverageVerdict(mode string, given, b Budget, c Coverage) (missing []string, skip string) {
	atDefault := given.Seeds == b.Seeds && given.First == b.First && given.Ops == b.Ops
	if !atDefault && b.Process.getenv("ARBOR_STRESS_COVER") == "" {
		return nil, fmt.Sprintf("the budget is not the per-push default (%d seeds from %d × %d ops): coverage is checked at the default only, or with ARBOR_STRESS_COVER set", b.Seeds, b.First, b.Ops)
	}
	for _, name := range c.Missing(mode) {
		missing = append(missing, fmt.Sprintf("situation %s never occurred in the %s run (seeds %d to %d × %d ops, generator %d): the checks that serve it never ran on it",
			name, mode, b.First, b.First+int64(b.Seeds)-1, b.Ops, GeneratorVersion))
	}
	return missing, ""
}

// coverage counts the concurrent mode's situations off its log and its
// ends.
func (w *world) coverage(c Coverage) {
	claims := map[string][]call{}
	for _, x := range w.log.calls {
		switch {
		case x.Kind == "claim":
			claims[x.Agent] = append(claims[x.Agent], x)
		}
	}
	// a release or a commit under an epoch the log proves fenced: a correct
	// store refuses each (ReleaseHeld, FencedCommit)
	idx := indexCalls(w.log.calls)
	for _, x := range w.log.calls {
		if x.Kind != "release" && x.Kind != "commit" {
			continue
		}
		d, ok := idx.fencedBy(x)
		switch {
		case !ok:
		case x.Kind == "release":
			c.saw(SitConcStaleRelease)
		case d.Node == x.Node:
			c.saw(SitConcFencedOwnClaim)
		default:
			c.saw(SitConcFencedCommit)
		}
	}
	for agent, cs := range claims {
		slices.SortFunc(cs, func(a, b call) int { return int(a.Epoch - b.Epoch) })
		for i := 1; i < len(cs); i++ {
			a, b := cs[i-1], cs[i]
			if a.Node == b.Node || b.Epoch != a.Epoch+1 {
				continue
			}
			released := false
			setters := []call{a}
			for _, x := range w.log.calls {
				switch {
				case x.Kind == "release" && x.Agent == agent && x.Epoch == a.Epoch && x.OK:
					released = true
				case x.Kind == "renew" && x.Node == a.Node && x.OK && slices.Contains(x.Renewed, agent) && x.End > a.Begin && x.Begin < b.End:
					setters = append(setters, x)
				}

			}
			if released {
				continue
			}
			if expiry, _, ok := provenExpiry(setters, a, b); ok && !b.At.Before(expiry) {
				c.saw(SitConcClaimAfterLapse)
			}
		}
	}
	// a node's renewal in flight while another node's claim call is
	// (ClaimDue, or ClaimAgent of an actor the renewal names): the store
	// applies them in an order nobody knows
	var renews, attempts []call
	for _, x := range w.log.calls {
		switch x.Kind {
		case "renew":
			if len(x.Asked) > 0 {
				renews = append(renews, x)
			}
		case "claim", "claimdue", "claimagent":
			attempts = append(attempts, x)
		}
	}
	for _, r := range renews {
		for _, x := range attempts {
			byDue := x.Kind == "claimdue" || (x.Kind == "claim" && x.By == x.Node) // a node's ClaimDue (its claims carry the call's span)
			if x.Node != r.Node && x.End > r.Begin && x.Begin < r.End && (byDue || slices.Contains(r.Asked, x.Agent)) {
				c.saw(SitConcRenewOverlaps)
			}
		}
	}
	// a renewal that asked for an actor its node provably does not hold, or
	// one a commit closed: a correct store leaves each out (RenewHeld)
	for _, r := range renews {
		if !r.OK {
			continue
		}
		for _, x := range r.Asked {
			if _, ok := idx.dispossessed(r.Node, x, r); ok {
				c.saw(SitConcRenewNotHeld)
			}
			if _, ok := idx.closedBefore(x, r); ok {
				c.saw(SitConcRenewClosed)
			}
		}
	}
	w.ends.mu.Lock()
	defer w.ends.mu.Unlock()
	for _, a := range w.ends.archives {
		if a.stale > 0 {
			c.saw(SitConcArchiveRetried)
		}
	}
	for _, sid := range w.ends.ids {
		if w.ends.state[sid] == endPurged {
			c.saw(SitConcPurgedMidRace)
		}
	}
	c[SitConcSessionArchivedOn] += int(w.archivedRefusals.Load())
	c[SitConcFollowedArchived] += int(w.followedArchived.Load())
}

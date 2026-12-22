package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// turnExit is how a turn ended: final (its final step committed; a park is
// a final step, and Parked says so) or not, with the reason it did not
// (domain.TurnEnd*: crash, lease_lost, watchdog, shutdown, stale, stopped:
// a cap's stop cut it at its crossing commit). There is
// nothing else to know about a turn's end (model.md §7.2 "The step is the
// only unit"): what the turn did is in its committed steps, and why a turn
// that did not finish ended is a turn_crashed row on the ledger (written by
// this node when it still can, else by the turn that resumes it).
//
// host acts on Final alone. A final turn stays resident (held, then
// hibernated). Any other turn is forgotten: the resident leaves the table,
// so its lease is no longer renewed and the store reclaims it by TTL.
// Releasing a lease is rare on purpose: a release is a latency
// optimisation, never a correctness step; the epoch fence is what keeps a
// late commit out. It happens at a clean end (a final step and nothing due,
// by hibernation), on shutdown (hand the agents back promptly), and after a
// crash (the end is witnessed and recorded, so the next poll may resume at
// once rather than a TTL later), and after a cap's stop (the kernel holds
// the actor: nothing is left for this node to do). A lost lease, a fenced
// commit or a watchdog cancel releases nothing.
type turnExit struct {
	Final  bool
	Parked bool   // the final step was a park (the crash policy, a stall under park, max_retries)
	Reason string // why a turn that is not final ended (domain.TurnEnd*); "" when final
}

var (
	exitFinal  = turnExit{Final: true}
	exitParked = turnExit{Final: true, Parked: true}
)

// ended is a turn that ended without its final step, for reason.
func ended(reason string) turnExit { return turnExit{Reason: reason} }

// String is the turn's exit on its span, its metric and its node event:
// final, or the reason (a park is final; it has a metric of its own).
func (e turnExit) String() string {
	if e.Final {
		return "final"
	}
	return e.Reason
}

// Why a turn's context was cancelled: the cause runTurn's CancelCauseFunc is
// called with (context.Cause reads it back). A shutdown has no cause of
// ours: the node's root context is done and the turn context inherits it.
var (
	// errLeaseLost: the lease is no longer ours (an evict notice for a newer
	// epoch, a renewal that did not keep it, a lease the node can no longer
	// prove by its own clock (lapse), a poll that re-hosted the agent).
	// Nothing more is committed; the store would fence it, or, given up
	// unproven, may still hold it until it runs out.
	errLeaseLost = errors.New("the lease is no longer ours")
	// errWatchdogAbort: the watchdog ended the turn (stall or
	// max_turn_duration); timedOut decides what is written.
	errWatchdogAbort = errors.New("aborted by the watchdog")
)

// shutdownCommitTimeout bounds the commit of a step that finished after
// shutdown began, and of the marker a watchdog end writes: each runs
// detached from the cancelled turn so the work lands, but never holds the
// node (or its exit) for long.
const shutdownCommitTimeout = 5 * time.Second

// stopReason is why a turn's context is done, read from its cancel cause.
type stopReason int

const (
	stopNone     stopReason = iota // the context is live
	stopLost                       // errLeaseLost: commit nothing
	stopWatchdog                   // errWatchdogAbort: the timedOut path
	stopShutdown                   // the node's root context is done; the lease is still ours
)

// host owns one resident from claim to hibernation: it runs turns back to
// back while messages are due and holds the lease through an idle window
// otherwise. A turn that does not end final forgets the agent (see
// turnExit for when that releases). With run false the claim is only held
// (the wake policy declined its batch): the resident starts in the idle
// window and the next notice re-asks the policy.
func (n *Node) host(ctx context.Context, r *resident, c domain.Claim, run bool, via turnVia) {
	for {
		epoch := c.Agent.Epoch
		if run {
			exit := n.runTurn(ctx, r, c, via)
			if !exit.Final {
				if !n.backOff(ctx, r, epoch, exit) {
					return
				}
			} else if n.finalEnd(r, epoch, exit) {
				return
			}
		}
		run = true
		if n.isLost(r) {
			n.unregister(r)
			return
		}
		asked := n.d.Clock.Now()
		next, ok, failed := n.nextTurn(ctx, r, viaResidentAsking)
		if ok {
			c = next
			via = viaResidentAsking // work was waiting: it read without waiting
			continue
		}
		if n.hooks.asked != nil {
			n.hooks.asked(r.id)
		}
		idle, missed := n.idleFor(ctx, r, asked)
		if missed {
			n.d.Metrics.WakeLate(ctx, telemetry.WakeLateMissedDue)
			n.rewake(r)
		}
		if idle <= 0 {
			n.hibernate(ctx, r, epoch, 0)
			return
		}
		timer := n.d.Timers.After(idle)
		held := n.d.Clock.Now()
		deadline := held.Add(idle)
		n.setHolding(r, deadline)
		if n.hooks.idle != nil {
			n.hooks.idle(r.id)
		}
		// A store read that failed while asking (the reload, the peek, the
		// claim) is asked again at the next poll tick, not at the next
		// notice or the hold's end: the poll does not claim a leased agent,
		// so a resident that waited for either would hold its message up to
		// the whole hold.
		var retry <-chan time.Time
		if failed {
			retry = n.d.Timers.After(n.cfg.PollInterval)
		}
		woke := false
		for !woke {
			select {
			case <-ctx.Done():
				n.release(r, epoch)
				n.unregister(r)
				return
			case <-r.lostCh:
				n.unregister(r)
				return
			case <-timer:
				n.hibernate(ctx, r, epoch, idle)
				return
			case <-retry:
				n.setPhase(r, phaseAsking)
				retry = nil
				next, ok, failed := n.nextTurn(ctx, r, viaResidentWoken)
				if ok {
					c = next
					via = viaResidentWoken // it waited in its hold (the retry timer or a wake) and read
					woke = true
					continue
				}
				if failed {
					retry = n.d.Timers.After(n.cfg.PollInterval)
				}
				n.setHolding(r, deadline)
			case <-r.wake:
				n.setPhase(r, phaseAsking)
				asked := n.d.Clock.Now()
				next, ok, failed := n.nextTurn(ctx, r, viaResidentWoken)
				if ok {
					c = next
					via = viaResidentWoken // it waited in its hold (the retry timer or a wake) and read
					woke = true
					continue
				}
				if failed && retry == nil {
					retry = n.d.Timers.After(n.cfg.PollInterval)
				}
				// Declined: what woke us may come due sooner than the hold
				// ends (a held batch's age, a future-dated message). Pull
				// the hold in to that moment; never push it out.
				now := n.d.Clock.Now()
				cut, missed := n.idleFor(ctx, r, asked)
				if missed {
					n.d.Metrics.WakeLate(ctx, telemetry.WakeLateMissedDue)
					n.rewake(r)
				}
				if cut <= 0 {
					n.hibernate(ctx, r, epoch, idle)
					return
				}
				pulled := false
				if at := now.Add(cut); at.Before(deadline) {
					timer, deadline = n.d.Timers.After(cut), at
					idle = deadline.Sub(held) // the whole hold, as hibernate reports it
					pulled = true
				}
				n.setHolding(r, deadline)
				if pulled && n.hooks.idle != nil {
					n.hooks.idle(r.id)
				}
			}
		}
	}
}

// forget ends a residency whose turn did not end final: the resident leaves
// the table, so nothing renews its lease any more and the store reclaims it
// by TTL. Three endings also hand the lease back, as a latency optimisation
// (turnExit): shutdown, a crash, and a cap's stop (the kernel holds the
// agent; nothing claims it until its unpark). Never a lost lease.
func (n *Node) forget(ctx context.Context, r *resident, epoch int64, exit turnExit) {
	if !n.isLost(r) && (ctx.Err() != nil || exit.Reason == domain.TurnEndCrash || exit.Reason == domain.TurnEndStopped) {
		n.release(r, epoch)
	}
	n.unregister(r)
	n.onTurnEnd(r, epoch, exit)
}

// finalEnd ends a host's final turn: the resident is held from here on
// (renewed without a turn's activity) and its count of unrecorded crashes
// is cleared, the turn's commits having landed. It reports whether the
// host stands down: the turn closed the actor, so its commit cleared the
// lease, an insert refuses every message for it, and the commit's pump and
// the session's close notice are done; nothing can be due and nothing is
// left to release, and the resident leaves the table as any does
// (unregister), with no lease_lost event.
func (n *Node) finalEnd(r *resident, epoch int64, exit turnExit) bool {
	n.mu.Lock()
	r.act = nil
	r.unrecorded = 0
	closed := r.closed
	n.mu.Unlock()
	n.onTurnEnd(r, epoch, exit)
	if closed {
		n.unregister(r)
	}
	return closed
}

// backOff ends a host's turn that was not final. A crash its marker could
// not record (crashMarker: the store took the claim but refuses the
// actor's commits) leaves nothing a store counts, so the next claim would
// run the behavior, its model calls included, at once and at every poll:
// the resident keeps its lease instead (the poll does not claim a leased
// actor) and waits domain.OpenTurnBackoff of the crashes it could not
// record in a row, the store's schedule for an open turn (the first retry
// at once, then 5 s, doubling, capped at 60 s), and reports true when the
// host asks for its next turn. The count is the node's own, nothing
// durable: the actor's next final turn clears it, and it goes with the
// resident. Any other ending forgets the agent (forget) and reports false.
func (n *Node) backOff(ctx context.Context, r *resident, epoch int64, exit turnExit) bool {
	n.mu.Lock()
	lost := r.markerLost
	r.markerLost = false
	if lost {
		r.act = nil // held through the wait: renewed without a turn's activity
		r.unrecorded++
	}
	failed := r.unrecorded
	n.mu.Unlock()
	if !lost {
		n.forget(ctx, r, epoch, exit)
		return false
	}
	n.onTurnEnd(r, epoch, exit)
	d := domain.OpenTurnBackoff(failed - 1)
	n.d.Logger.WarnContext(ctx, "a crash its marker could not record: the actor waits before its next turn",
		slog.String(string(telemetry.KeyAgentID), r.id), slog.String(string(telemetry.KeySessionID), r.session),
		slog.Int("unrecorded", failed), slog.Duration("wait", d))
	n.setPhase(r, phaseAsking)
	wait := n.d.Timers.After(d)
	if n.hooks.backingOff != nil {
		n.hooks.backingOff(r.id, d)
	}
	select {
	case <-ctx.Done():
		n.release(r, epoch)
		n.unregister(r)
		return false
	case <-r.lostCh:
		n.unregister(r)
		return false
	case <-wait:
		return true
	}
}

func (n *Node) onTurnEnd(r *resident, epoch int64, o turnExit) {
	if n.hooks.turnEnd != nil {
		n.hooks.turnEnd(r.id, epoch, o)
	}
}

// hibernate gives an idle resident's lease back after holding it idle for
// idle (zero when the node was too full to hold it at all). The resident
// leaves the table before the lease is released: the other way round, a
// poll landing between the two claims the freed agent and finds it still
// resident, and would re-host it over a resident that is on its way out.
// In this order a claim in between bumps the epoch and the release below
// is a stale no-op.
func (n *Node) hibernate(ctx context.Context, r *resident, epoch int64, idle time.Duration) {
	n.setPhase(r, phaseLeaving)
	if n.hooks.leaving != nil {
		n.hooks.leaving(r.id)
	}
	n.unregisterReleasing(r, true, epoch)
	n.noteGaveBack(r, n.d.Clock.Now())
	n.release(r, epoch)
	n.released(r.id, epoch)
	n.d.Metrics.Hibernated(context.Background(), n.dims(r.urn))
	if n.d.Activity != nil {
		n.flushIdle()
		f := agentFields(r.id, r.session, epoch)
		f[domain.NodeFieldIdleFor] = idle.String()
		n.emit(domain.NodeEventHibernate, f)
	}
	n.d.Logger.DebugContext(ctx, "hibernated", slog.String(string(telemetry.KeyAgentID), r.id))
	if n.hooks.hibernated != nil {
		n.hooks.hibernated(r.id)
	}
}

// rewake has a resident ask its wake policy again at once: a message came
// due between the policy's read of the inbox and the idle window's
// (idleFor's missed), and no notice is owed for it.
func (n *Node) rewake(r *resident) {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// scaledIdle shrinks the idle hold as the node fills:
// idle * (1 - residents/MaxResidents), never below zero.
func (n *Node) scaledIdle() time.Duration {
	n.mu.Lock()
	residents := len(n.residents)
	n.mu.Unlock()
	frac := 1 - float64(residents)/float64(n.maxResidents())
	if frac <= 0 {
		return 0
	}
	return time.Duration(float64(n.idleHibernate()) * frac)
}

// nextTurn re-claims a resident agent for another turn when the wake policy
// says its inbox warrants one. The same node re-claiming a live lease bumps
// the epoch without ever giving the lease up. failed says a store call
// failed on the way (the reload, a peek, the claim), so the answer is not
// the policy's: the caller asks again at the next poll tick.
func (n *Node) nextTurn(ctx context.Context, r *resident, via turnVia) (c domain.Claim, ok, failed bool) {
	if n.hooks.asking != nil {
		n.hooks.asking(r.id)
	}
	// Drain a wake that arrived during the turn; the inbox is re-read here.
	select {
	case <-r.wake:
	default:
	}
	read := n.d.Clock.Now()
	n.mu.Lock()
	r.read = read // the instant of this read (lateWake)
	n.mu.Unlock()
	log := n.d.Logger.With(slog.String(string(telemetry.KeyAgentID), r.id))
	a, err := n.d.Coord.GetAgent(ctx, r.id)
	if err != nil {
		log.WarnContext(ctx, "reload agent failed", slog.Any("error", err))
		return domain.Claim{}, false, true
	}
	wake, err := domain.WakeOf(a)
	if err != nil {
		log.WarnContext(ctx, "malformed wake config; using default", slog.Any("error", err))
	}
	// Nothing due: no linger, the resident holds idle and the next notice
	// asks again. Something due: the linger it warrants (Linger reads the
	// batch), then the policy over what is due by then.
	batch, inbox, err := n.peekBatch(ctx, a)
	if err != nil {
		log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))
		return domain.Claim{}, false, true
	}
	if len(batch) == 0 {
		return domain.Claim{}, false, false
	}
	delay := n.d.Policy.Linger(a, wake, batch)
	if !n.linger(ctx, a.ID, delay) {
		return domain.Claim{}, false, false
	}
	if delay > 0 {
		if batch, inbox, err = n.peekBatch(ctx, a); err != nil {
			log.WarnContext(ctx, "peek batch failed", slog.Any("error", err))
			return domain.Claim{}, false, true
		}
	}
	if !n.d.Policy.ShouldClaim(a, wake, batch, inbox, n.d.Clock.Now()) {
		return domain.Claim{}, false, false
	}
	// Checked under claimMu, shared: a poll that re-hosts this agent (its
	// lease lapsed) marks r lost while holding it exclusively, so either the
	// poll's claim comes first and r stands down here, or ours does and the
	// poll finds the lease live. Checked outside it, r could re-claim over
	// the poll's fresh resident and two turns would race for the agent.
	// Beside it other residents re-claim and lingers claim: this agent's own
	// host is the only caller of nextTurn for r, and a linger never claims an
	// agent that is resident.
	span := n.spanOf("next")
	n.claimMu.RLock()
	span.held()
	if n.isLost(r) {
		n.claimMu.RUnlock()
		span.done()
		return domain.Claim{}, false, false
	}
	at := n.d.Clock.Now() // the re-claim's now: the lease's end from here on is at + LeaseTTL
	c, ok, err = n.d.Coord.ClaimAgent(ctx, r.id, n.cfg.NodeID, n.cfg.LeaseTTL, at)
	n.claimMu.RUnlock()
	if ok {
		r.claim = claimTiming{began: at, ended: n.d.Clock.Now(), via: via}
	}
	span.done()
	if err != nil {
		log.WarnContext(ctx, "re-claim failed", slog.Any("error", err))
		return domain.Claim{}, false, true
	}
	if ok {
		n.mu.Lock()
		r.mint(c.Agent.Epoch)
		n.mu.Unlock()
		n.prove(r, at)
		n.claimEvent(c)
	}
	return c, ok, false
}

// claimTiming is the claim that gave a resident the turn it runs next: the
// store call's now, the clock after it, and the route that claimed it. The
// resident's host owns it (set before the host runs, or by the host's own
// re-claim).
type claimTiming struct {
	began, ended time.Time
	via          turnVia
}

// claimSpan records the claim of the turn about to run as arbor.kernel.claim,
// the turn's first span (its times the claim's, before the turn's own
// start), the agent's facets and the route that claimed it; then forgets
// it, so a turn that follows without a claim records none.
func (n *Node) claimSpan(ctx context.Context, r *resident, f telemetry.Facets) {
	c := r.claim
	r.claim = claimTiming{}
	if c.began.IsZero() {
		return
	}
	_, span := n.d.Tracer.Start(ctx, "arbor.kernel.claim", trace.WithTimestamp(c.began),
		trace.WithAttributes(append(f.Attributes(), telemetry.KeyTurnVia.String(string(c.via)))...))
	span.End(trace.WithTimestamp(c.ended))
}

// turnRun is the state of one turn (one epoch).
type turnRun struct {
	n *Node
	// res is the resident the turn runs for: a committed close marks it
	// (resident.closed)
	res *resident
	// speaker is who woke this turn (turnSpeaker): what the platform stamps
	// on a user message the actor forwards.
	speaker *domain.Speaker
	// root is the node's context and ctx the turn's; stopped reads why ctx
	// is done from the two.
	root  context.Context
	ctx   context.Context
	agent domain.Agent // State follows the turn's commits; the rest is the claim-time row
	// stateOf and stateSHA cache the hash of agent.State (stateBefore):
	// stateOf the bytes it was taken of. Under xmu.
	stateOf  json.RawMessage
	stateSHA string
	// stateKept says the actor's state (agent.State) is known to be kept
	// as a document (keepState): false at a claim (an open's, a spawn's, a
	// fork's or an import's state no step wrote) and after a put that
	// failed, so the next state-changing commit keeps it as its before.
	stateKept bool
	wake      domain.WakeConfig
	log       *slog.Logger
	act       *activity // progress record sampled by the watchdog
	// xmu guards consumed and agent.State against the new-message listener
	// (listen), which reads them off the turn's goroutine. A leaf lock:
	// nothing is acquired while it is held.
	xmu      sync.Mutex
	consumed map[int64]bool // seqs already handed to a step this turn
	// reports are the child reports and child events handed to a step this
	// turn, by seq: the reporting child (the step's activity, activity_note.go)
	reports map[int64]string
	// man is the session's pinned manifest (hasMan: one was read), which
	// says whether an actor is told inline and whether a child reports
	man        domain.Manifest
	hasMan     bool
	retryWakes map[int64]bool          // the retry wakes among them: a retrying park consumes these alone
	resume     []domain.TurnStep       // the steps of the open turn this claim resumes (domain.FailuresSince, RetryAttemptSince read them)
	markers    map[domain.StepRef]bool // those of them that are crash markers (domain.CrashMarkerOf): no progress
	retried    []domain.Message        // those wakes: the next attempt is one more than theirs (domain.NextRetryAttempt)
	// claimed is the seqs of the batch the turn was claimed with: what a
	// turn_crashed marker records it held (TurnCrashedPayload.Batch)
	claimed []int64
	// heldKept is the seqs of the claimed batch that settle a call the
	// claimed state holds and no step of the resumed epoch decided (an
	// answer, a timeout wake): a park leaves them for the turn after the
	// unpark (heldMessagesKept)
	heldKept map[int64]bool

	// Step state shared with Checkpoint, which runs on the behavior's
	// goroutine mid-step. pending is what the step in flight consumed and
	// has not committed yet; a checkpoint takes it with the row it writes.
	mu      sync.Mutex
	step    int
	pending pending
	done    bool // the turn is over: no more commits
	// sealed: the behavior has returned (Receive or a step), so nothing it
	// started may commit through Checkpoint; set under mu, which a checkpoint
	// in flight holds across its commit, so the end the runtime writes next
	// is ordered after it. Cleared before the next step runs (unseal).
	sealed bool
	// stepGen counts the steps unsealed; under mu. A straggler of step n that
	// read it before step n+1 began takes nothing into n+1.
	stepGen uint64
	fatal   error // a checkpoint commit failed; the turn ends with exitOf(fatal)
	// meter is the activation's view of the meter (Activation.Meter): the
	// sums and caps at the claim plus what the turn staged since.
	meter *domain.MeterView
	// budget is the session's pinned budget policy (domain.BudgetOf): a
	// crash once its pool is spent ends the turn, not retried (crashed).
	budget domain.BudgetConfig
	// crash is the last crash a park for a crash ended on, bounded: the
	// park's and its error entry's "crash" (parkLimit). Set by crashed's
	// park and the max_retries park.
	crash *domain.CrashCause
	// capStopped says a commit of this turn reached a stop threshold and
	// the kernel held the agent (docs/2026-10-04-design-kernel.md §7): the turn is cut
	// after that step (cut).
	capStopped atomic.Bool
	// unparks are the unpark messages of a claim that resumes a turn a
	// stop cut: the turn's first commit carries the unpark
	// (withUnpark). Read and cleared by commit: from a checkpoint (under
	// mu) while a step is in flight, else on the turn's goroutine.
	unparks []domain.Message
	stepNo  atomic.Int64
	// release and revision are what the session pinned (read with it):
	// facets of the turn's telemetry
	release  string
	revision int
	ingress  string
	kind     string // the session's kind (domain.SessionKind)
	// lastCommitted is the highest step number committed this turn: the
	// steps a turn_final node event reports.
	lastCommitted atomic.Int64
	// stepMark is where the step being built began on the node's clock
	// (UnixNano): the behavior's Receive, then each commit's end; a commit
	// records its step's time from it (MetricRuntimeStepTime).
	stepMark atomic.Int64
}

// pending is what a step consumed and has not yet committed, plus what
// checkpoints the commit policy declined recorded: it rides ahead of
// whatever commits next, so a declined checkpoint never drops a journal
// entry.
type pending struct {
	processed []int64
	entries   []json.RawMessage // declined checkpoint entries, in order
	meter     domain.Meter      // what declined checkpoints added to the counters, carried to the next commit
	facts     []domain.Send     // declined checkpoints' published facts (ToNoOne), in order
	notes     []domain.Note     // declined checkpoints' notes (Step.Notes), in order
}

// facets are the turn's facets at step: the agent's, and the release and
// revision its session pinned.
func (t *turnRun) facets(step int) telemetry.Facets {
	t.xmu.Lock()
	a := t.agent
	t.xmu.Unlock()
	f := t.n.facets(a, a.Epoch, step)
	f.BundleRelease, f.BundleRevision, f.Ingress, f.SessionKind = t.release, t.revision, t.ingress, t.kind
	return f
}

// dims are the turn's metric dimensions: the agent's definition, and the
// release and revision its session pinned.
func (t *turnRun) dims() telemetry.Dims {
	d := t.n.dims(t.agent.DefinitionURN)
	d.Release, d.Revision = t.release, t.revision
	d.Ingress, d.Kind = t.ingress, t.kind
	return d
}

// currentStep is the step in flight; lock-free for the watchdog's logs.
func (t *turnRun) currentStep() int { return int(t.stepNo.Load()) }

// begin sets the step in flight and what it consumed.
func (t *turnRun) begin(step int, processed []int64) {
	t.mu.Lock()
	t.step = step
	t.pending = pending{processed: processed}
	t.mu.Unlock()
	t.stepNo.Store(int64(step))
}

// snapshot returns the step in flight, what it still has to commit, and
// the checkpoint failure that ends the turn, if any.
func (t *turnRun) snapshot() (int, []int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.step, t.pending.processed, t.fatal
}

// declined returns the entries handed to checkpoints the policy declined
// since the last commit; the next commit journals them first.
func (t *turnRun) declined() []json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pending.entries
}

// declinedFacts are the published facts of the declined checkpoints the
// next commit carries, in order, ahead of its own sends.
func (t *turnRun) declinedFacts() []domain.Send {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pending.facts
}

// declinedNotes are the notes of the declined checkpoints the next commit
// carries, in order, ahead of its own.
func (t *turnRun) declinedNotes() []domain.Note {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pending.notes
}

// withDeclinedNotes is the declined checkpoints' notes followed by own.
func (t *turnRun) withDeclinedNotes(own []domain.Note) []domain.Note {
	declined := t.declinedNotes()
	if len(declined) == 0 {
		return own
	}
	return append(append([]domain.Note(nil), declined...), own...)
}

// declinedMeter is what the declined checkpoints the next commit carries
// added to the counters.
func (t *turnRun) declinedMeter() domain.Meter {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pending.meter
}

// appendEntries splits a JSON array of entries onto acc.
func appendEntries(acc []json.RawMessage, raw json.RawMessage) []json.RawMessage {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return acc
	}
	return append(acc, items...)
}

// joinEntries returns one JSON array: the declined entries followed by raw's.
func joinEntries(declined []json.RawMessage, raw json.RawMessage) json.RawMessage {
	if len(declined) == 0 {
		if len(bytes.TrimSpace(raw)) == 0 {
			return json.RawMessage(`[]`)
		}
		return raw
	}
	all := append(append([]json.RawMessage(nil), declined...), appendEntries(nil, raw)...)
	out, err := json.Marshal(all)
	if err != nil {
		return raw
	}
	return out
}

// advance moves to the next step with nothing pending.
func (t *turnRun) advance() {
	t.mu.Lock()
	t.step++
	t.pending = pending{}
	step := t.step
	t.mu.Unlock()
	t.stepNo.Store(int64(step))
}

// sharedNodeID runs when a commit was refused stale: if the actor's row names
// this node as the holder at an epoch this process never claimed, another
// live process carries this node's id (a different id's claim would have
// changed the holder; this process's own re-claims and re-hosts are epochs it
// minted). It logs one error line an episode per actor, until the next claim
// of it. A read that fails changes nothing: the turn ends stale as it would.
func (t *turnRun) sharedNodeID(ctx context.Context, step int) {
	n, r := t.n, t.res
	if r == nil {
		return
	}
	n.mu.Lock()
	reported := r.sharedReported
	n.mu.Unlock()
	if reported {
		return
	}
	a, err := n.d.Coord.GetAgent(ctx, r.id)
	if err != nil || a.LeaseHolder != n.cfg.NodeID {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	// the actor's current resident here may be a later host of it than r
	cur := n.residents[r.id]
	if r.sharedReported || r.mintedEpoch(a.Epoch) || (cur != nil && (cur.mintedEpoch(a.Epoch) || cur.sharedReported)) {
		return
	}
	r.sharedReported = true
	if cur != nil {
		cur.sharedReported = true
	}
	t.log.ErrorContext(ctx, "another live process carries this node's id: a node id must be unique among live processes",
		slog.Int64("actor_epoch", a.Epoch), slog.Int64("own_epoch", r.epoch), slog.Int(string(telemetry.KeyTurnStep), step))
}

// seal is called once the behavior has returned: a checkpoint from anything
// it left running (a host operation that outlived its cancel) is refused from
// here on, and one already committing finishes first (seal waits on mu), so
// no commit from the behavior's side follows the end the runtime writes.
func (t *turnRun) seal() {
	t.mu.Lock()
	t.sealed = true
	t.mu.Unlock()
}

func (t *turnRun) unseal() {
	t.mu.Lock()
	t.sealed = false
	t.stepGen++
	t.mu.Unlock()
}

// end marks the turn over: later checkpoints are refused.
func (t *turnRun) end() {
	t.mu.Lock()
	t.done = true
	t.mu.Unlock()
}

// runTurn executes one epoch: Receive, then steps until done, MaxSteps,
// or failure. Step numbering starts at 1 for every epoch, including resumed
// ones; a behavior is handed the turn it resumes (Activation.Resume, the
// claim's own, the turn domain.UnfinishedTurn reads from its ledger).
func (n *Node) runTurn(ctx context.Context, r *resident, c domain.Claim, via turnVia) (exit turnExit) {
	a := c.Agent
	began := n.d.Clock.Now()
	var t *turnRun
	defer func() {
		dims := n.dims(a.DefinitionURN)
		if t != nil {
			dims = t.dims()
		}
		n.d.Metrics.TurnEnded(context.Background(), dims, exit.String(), n.d.Clock.Now().Sub(began))
	}()
	turnCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if n.hooks.turnStarting != nil {
		n.hooks.turnStarting(r.id)
	}
	n.mu.Lock()
	r.epoch = a.Epoch
	r.mint(a.Epoch)
	r.cancel = cancel
	r.turn, r.held = true, false
	r.phase, r.until = phaseInTurn, time.Time{}
	lost := r.lost
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		r.turn, r.notice = false, nil
		// a final turn asks next (host's nextTurn); any other is forgotten,
		// on its way out of the table (forget)
		r.phase = phaseLeaving
		if exit.Final {
			r.phase = phaseAsking
		}
		n.mu.Unlock()
	}()
	if lost {
		return ended(domain.TurnEndLeaseLost)
	}

	f := n.facets(a, a.Epoch, 0)
	t = &turnRun{n: n, res: r, root: ctx, ctx: turnCtx, agent: a, log: n.logger(f), act: newActivity(n.d.Clock), consumed: map[int64]bool{}, retryWakes: map[int64]bool{}, reports: map[int64]string{}}
	// The renewal reads the turn's activity (renewable): the lease follows it.
	n.mu.Lock()
	r.act = t.act
	n.mu.Unlock()
	// Deferred after cancel, so it runs first: once the turn has ended the
	// watchdog can no longer abort it (and mark an idle resident stalled).
	defer t.act.finish()
	// The boot turn sees only the boot (§3): anything else that is already
	// due (a binding's delivery too) waits for the next turn, which follows
	// at once.
	claimed := c.Due
	if a.Status == domain.AgentInitializing && hasKind(claimed, domain.KindBoot) {
		claimed = onlyKind(claimed, domain.KindBoot)
	}
	due := append([]domain.Message(nil), claimed...)
	// A participant's message woke the turn: its role is a facet of the turn.
	if f.ParticipantRole = speakerRole(due); f.ParticipantRole != "" {
		t.log = n.logger(f)
	}
	// The facets ride the context as baggage, so the layers below (the
	// loop, the model gateway) stamp the node and the app on what they
	// record without knowing either.
	turnCtx = telemetry.WithFacets(turnCtx, f)
	turnCtx, span := n.d.Tracer.Start(turnCtx, "arbor.turn",
		trace.WithAttributes(f.Attributes()...), trace.WithLinks(links(due)...))
	defer span.End()
	defer func() { span.SetAttributes(telemetry.KeyTurnExit.String(exit.String())) }()
	if n.d.Activity != nil {
		n.emit(domain.NodeEventTurnStart, agentFields(a.ID, a.SessionID, a.Epoch))
		defer func() {
			f := agentFields(a.ID, a.SessionID, a.Epoch)
			f[domain.NodeFieldSteps] = strconv.FormatInt(t.lastCommitted.Load(), 10)
			f[domain.NodeFieldExit] = exit.String()
			n.emit(domain.NodeEventTurnFinal, f)
		}()
	}
	ses, err := n.d.Coord.GetSession(turnCtx, a.SessionID)
	if err != nil {
		t.log.ErrorContext(turnCtx, "load session failed", slog.Any("error", err))
		return ended(domain.TurnEndCrash)
	}
	// The release and revision the session pinned are facets of the turn:
	// on its span and its steps', its log lines, its metrics, and the
	// baggage the layers below stamp from.
	t.release, t.revision = ses.Definition.Release, ses.Definition.Revision
	t.ingress = ses.Labels[ingressLabel]
	// so is its kind: the stats leave a replay's metrics out by it
	t.kind = string(ses.Kind.OrLive())
	if man, err := domain.ManifestOf(ses); err == nil {
		t.man, t.hasMan = man, true
	}
	f.BundleRelease, f.BundleRevision, f.Ingress, f.SessionKind = t.release, t.revision, t.ingress, t.kind
	t.log = n.logger(f)
	turnCtx = telemetry.WithFacets(turnCtx, f)
	span.SetAttributes(f.Attributes()...)
	// the claim's span, with the turn's whole facets (the session's kind
	// among them, read just above)
	n.claimSpan(turnCtx, r, f)
	t.log.InfoContext(turnCtx, "turn start", slog.Int("due", len(claimed)), slog.Int("resume", len(c.Resume)))
	n.recordWake(turnCtx, via, c, ses, claimed, began)
	// The first watchdog tick is armed here, once the turn's facets are
	// known and before the behavior runs, so it is registered with the
	// TimerSource by the time anything observes the turn; the goroutine
	// only re-arms after ticks.
	start := n.d.Clock.Now()
	tick := t.armWatchdog(start)
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		t.watchdog(turnCtx, r, cancel, start, tick)
	}()
	for k, v := range ses.Labels {
		span.SetAttributes(telemetry.LabelKey(k).String(v))
	}
	wake, err := domain.WakeOf(a)
	if err != nil {
		t.log.WarnContext(turnCtx, "malformed wake config; using default", slog.Any("error", err))
	}
	t.wake = wake
	life, err := domain.LifetimeOf(a)
	if err != nil {
		t.log.WarnContext(turnCtx, "malformed lifetime config; using default", slog.Any("error", err))
	}
	// the actor's activity before this turn, read once a residency, at its
	// start under the watchdog (each page read stamps the turn's progress, a
	// page that never returns does not), so a commit stamps its step's
	// activity without a read of its own (activity_note.go)
	if !domain.ActivityInline(t.manifest(), a) {
		if _, err := t.activityOf(turnCtx); err != nil {
			switch {
			case t.act.reason() != "":
				return t.timedOut(turnCtx, life, 1, nil, t.act.reason()) // before the first step: its marker is step 1, and nothing is consumed
			case turnCtx.Err() != nil:
				return t.cancelledEnd(turnCtx)
			}
			t.log.ErrorContext(turnCtx, "load the actor's activity failed", slog.Any("error", err))
			return ended(domain.TurnEndCrash)
		}
	}
	prior, priorOK := t.priorOf(turnCtx)
	t.meter = t.meterView(turnCtx, a, ses)
	t.budget = domain.BudgetOf(ses)
	t.speaker = turnSpeaker(ses, due)
	tc := domain.Activation{
		Session: ses, Agent: a, Identity: turnIdentity(ses, due), Meter: t.meter,
		Batch: due, Deltas: t.deltaSink(), Activity: t.act.stamp, Checkpoint: t.checkpoint,
		Ledger: domain.NewLedgerReader(n.d.Coord, a.SessionID, a.ID), StepNo: t.currentStep,
		Resume: c.Resume, ResumeGiven: true,
		Prior: prior, PriorGiven: priorOK,
		Drain: func(ctx context.Context) []domain.Message {
			if !wake.MergeMidTurn || t.closedToBehavior() {
				// a straggler of a step the turn left takes nothing more;
				// the runtime's own merge between steps calls t.drain
				return nil
			}
			// a straggler of an earlier step must not put what it took into a
			// later step's pending.processed: the step's generation is read
			// before the store is touched and checked again where the
			// messages are taken, in one critical section with the add
			t.mu.Lock()
			if t.done || t.sealed {
				t.mu.Unlock()
				return nil
			}
			gen := t.stepGen
			t.mu.Unlock()
			cand := t.collect(ctx)
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.done || t.sealed || t.stepGen != gen {
				return nil
			}
			taken := t.apply(cand)
			t.pending.processed = append(t.pending.processed, seqs(taken)...)
			return taken
		},
	}
	for _, m := range claimed {
		t.consumed[m.Seq] = true
		t.tookReport(m)
		if _, ok := domain.IsRetryWake(m); ok {
			t.retryWakes[m.Seq] = true
			t.retried = append(t.retried, m)
		}
	}
	t.resume = c.Resume
	t.heldKept = heldMessagesKept(a, c.Resume, claimed)
	// A wake module that escalates new messages (redirect, interrupt) has
	// the turn listen for them once its batch is marked consumed: the engine
	// decides what a signal does.
	if p := wake.NewMessage(); p == domain.OnNewMessageInterrupt || (p == domain.OnNewMessageRedirect && wake.MergeMidTurn) {
		tc.Interrupts = t.listen(turnCtx, r)
	}

	// An unpark (tasks 28c) is a turn of its own, as the boot is: a parked
	// agent comes back to running and nothing else happens; what else is
	// due follows in the next turn, which runs at once. A terminate in the
	// same batch wins (the close path below).
	// A turn a cap's stop cut is still open (the crossing commit was its
	// last), and the claim the unpark brought resumes it (c.Resume): the
	// behavior runs as in any resumed turn, over what else is due, and the
	// turn's first commit carries the unpark (withUnpark): consumed,
	// parked -> running and its ledger event.
	if a.Status == domain.AgentParked && hasKind(claimed, domain.KindUnpark) && !hasKind(claimed, domain.KindTerminate) {
		unparks := onlyKind(claimed, domain.KindUnpark)
		if len(c.Resume) == 0 {
			return t.unpark(turnCtx, unparks)
		}
		t.unparks = unparks
		t.xmu.Lock()
		t.agent.Status = domain.AgentRunning
		t.xmu.Unlock()
		tc.Agent.Status = domain.AgentRunning
	}
	// An unpark that finds the agent not parked has nothing to do: it is
	// consumed with the batch and never shown to the behavior.
	if hasKind(due, domain.KindUnpark) {
		var kept []domain.Message
		for _, m := range due {
			if m.Kind != domain.KindUnpark {
				kept = append(kept, m)
			}
		}
		due = kept
		tc.Batch = due
	}

	// Step 1 consumes the claim's batch; a checkpoint during Receive
	// already carries it.
	t.claimed = seqs(claimed)
	t.begin(1, t.claimed)
	defer t.end()
	// How the resumed epoch ended, as its last step recorded it (a marker's
	// turn_crashed event); nil when it ended without a word.
	end, endErr := t.endOf(turnCtx, c.Resume)
	markers, markersErr := t.crashMarkers(turnCtx, c.Resume)
	t.markers = markers
	// A crashed turn the node never saw end (killed, or its lease lost) left
	// no record; the turn that resumes it writes one with its first commit.
	// A turn a cap's stop cut (the agent is parked) did not crash: its
	// crossing commit is all there is to say.
	if ev, ok := silentCrash(c.Resume, end); ok && a.Status != domain.AgentParked {
		t.mu.Lock()
		t.pending.facts = append(t.pending.facts, ev)
		t.mu.Unlock()
	}

	// No retries left: this claim resumes a turn that has crashed
	// lifetime.maxRetries times since its last step that made progress
	// (domain.FailuresSince: the store's count of resumed claims, FailedTurns,
	// is the turn's total and is not read here). Park without asking the
	// behavior. ("Budget" is money, §10; never here.)
	// The store cannot tell an eviction, a shutdown or a fenced commit from
	// a dead node, so it counts every one of them the same as a crash; the
	// policy does not hold the resumed epoch's ending against the agent
	// unless countsAsFailure says it was really the agent's doing.
	if failures := t.failuresSince(c.Resume, a.FailedTurns, markersErr); len(c.Resume) > 0 && life.MaxRetries > 0 && countsAsFailure(end, endErr) && failures >= life.MaxRetries {
		span.SetStatus(codes.Error, reasonMaxRetries)
		t.crash = lastCrash(end)
		return t.park(turnCtx, life, 1, seqs(claimed), reasonMaxRetries, reasonTerminated,
			errors.New(maxRetriesWords(t.crash, failures, life.MaxRetries)), providerCrash(end))
	}

	// The behavior and its steps run as the turn's identity: what a tool,
	// a module's call or a use case it reaches reads (domain.IdentityFrom).
	// A context of its own: the watchdog's goroutine holds turnCtx.
	asCtx := domain.WithIdentity(turnCtx, tc.Identity)
	t.stepMark.Store(n.d.Clock.Now().UnixNano())
	turn, err := t.receive(asCtx, tc)
	t.seal()
	if err != nil {
		span.RecordError(err)
		step, processed, fatal := t.snapshot()
		switch {
		case fatal != nil:
			return t.commitFailed(turnCtx, life, step, processed, fatal)
		case t.capStopped.Load():
			return t.cut(turnCtx)
		case t.act.reason() != "":
			return t.timedOut(turnCtx, life, step, processed, t.act.reason())
		case turnCtx.Err() != nil:
			return t.cancelledEnd(turnCtx)
		}
		return t.crashed(turnCtx, life, step, processed, err)
	}
	if t.capStopped.Load() {
		// a checkpoint inside Receive reached a stop: the turn is cut there
		return t.cut(turnCtx)
	}

	for first := true; ; first = false {
		step := t.currentStep()
		if wake.MaxSteps > 0 && step > wake.MaxSteps {
			return t.forceFinal(turnCtx, step, wake.MaxSteps)
		}
		// Later steps also consume the mid-turn merge.
		var merged []domain.Message
		if !first && wake.MergeMidTurn {
			cand := t.collect(turnCtx)
			t.mu.Lock()
			merged = t.apply(cand)
			t.pending.processed = append(t.pending.processed, seqs(merged)...)
			t.mu.Unlock()
		}

		sf := t.facets(step)
		stepCtx, stepSpan := n.d.Tracer.Start(asCtx, "arbor.turn.step",
			trace.WithAttributes(sf.Attributes()...), trace.WithLinks(links(merged)...))
		t.unseal()
		out, err := t.stepOf(stepCtx, turn, merged)
		t.seal()
		// Checkpoints inside the step may have moved the counter and
		// committed part of what it consumed.
		step, processed, fatal := t.snapshot()
		if fatal != nil {
			stepSpan.RecordError(fatal)
			stepSpan.SetStatus(codes.Error, "checkpoint failed")
			stepSpan.End()
			return t.commitFailed(turnCtx, life, step, processed, fatal)
		}
		if reason := t.act.reason(); reason != "" {
			// The watchdog ended this turn; whatever the behavior returned
			// after the cancel is not committed.
			stepSpan.SetStatus(codes.Error, reason)
			stepSpan.End()
			return t.timedOut(turnCtx, life, step, processed, reason)
		}
		if t.capStopped.Load() {
			// a checkpoint reached a stop: what it committed stands, and
			// whatever the behavior returned after it (its error, or a step
			// it built anyway) is cut
			stepSpan.End()
			return t.cut(turnCtx)
		}
		if err != nil {
			stepSpan.RecordError(err)
			stepSpan.SetStatus(codes.Error, "step failed")
			stepSpan.End()
			if turnCtx.Err() != nil {
				t.log.InfoContext(turnCtx, "turn cancelled mid-step", slog.Int(string(telemetry.KeyTurnStep), step), slog.Any("error", err))
				return t.cancelledEnd(turnCtx)
			}
			return t.crashed(turnCtx, life, step, processed, err)
		}
		// The step finished. If the turn context is done meanwhile, commit
		// decides by why: lease lost, nothing is tried (errLeaseLost: the
		// turn ends lease_lost); shutdown, the step commits detached.
		commit := t.build(stepCtx, step, out, processed)
		err = t.commit(stepCtx, commit)
		stepSpan.End()
		if err != nil {
			return t.commitFailed(turnCtx, life, step, processed, err)
		}
		t.advance()
		if out.Done {
			t.log.InfoContext(turnCtx, "turn final", slog.Int(string(telemetry.KeyTurnStep), step))
			return exitFinal
		}
		if t.capStopped.Load() {
			return t.cut(turnCtx)
		}
		if t.stopped() == stopShutdown {
			// The finished step stands; no further step runs on a node that
			// is shutting down. The next claim resumes after it.
			t.log.InfoContext(turnCtx, "shutdown; turn ends after its committed step", slog.Int(string(telemetry.KeyTurnStep), step))
			return t.cancelledEnd(turnCtx)
		}
	}
}

// receive is the behavior's Receive, and stepOf one Step: a panic in the
// behavior (or in anything it runs on the turn's goroutine) is the turn's
// error, so it ends this turn as a crash (the crash row, the counted
// failure, the park after lifetime.max_retries) instead of killing the
// node and every other turn on it. The stack goes to the log.
func (t *turnRun) receive(ctx context.Context, tc domain.Activation) (turn domain.Turn, err error) {
	defer t.recovered(ctx, "receive", &err)
	return t.n.d.Behavior.Receive(ctx, tc)
}

func (t *turnRun) stepOf(ctx context.Context, turn domain.Turn, merged []domain.Message) (out domain.Step, err error) {
	defer t.recovered(ctx, "step", &err)
	return turn.Step(ctx, merged)
}

// recovered turns a panic into *err; it is deferred by receive and stepOf.
func (t *turnRun) recovered(ctx context.Context, in string, err *error) {
	p := recover()
	if p == nil {
		return
	}
	t.log.ErrorContext(ctx, "the behavior panicked; the turn ends as a crash", slog.String("in", in), slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
	*err = fmt.Errorf("the behavior panicked in %s: %v", in, p)
}

// checkpoint is Activation.Checkpoint: a non-final commit of the step in
// flight, gated by the commit policy. See domain.Activation.
func (t *turnRun) checkpoint(ctx context.Context, in domain.Step, opts ...domain.CheckpointOpts) error {
	if h := t.n.hooks.checkpointing; h != nil {
		h()
	}
	model, call := false, false
	for _, o := range opts {
		model = model || o.ModelResponse
		call = call || o.Call
	}
	// What the call staged forces a commit: a staged spawn (or a close's
	// terminate) lands with the row that journals the call that staged it
	// (model.md §7.2), never later. Published facts alone do not. A
	// recorded call always commits, and so does a change of the agent's
	// state (a module tool's key, which a resumed turn must find) or of
	// its projection.
	if !call && in.State == nil && in.Projection == nil && !t.n.cfg.CommitPolicy.commits(in.Staged(), model) {
		t.mu.Lock()
		// a turn sealed or ended takes nothing more from the behavior's side,
		// committed or staged: refused before it stamps or meters, under the
		// lock a seal takes, so a seal cannot land between the check and the
		// meter
		if t.done || t.sealed {
			t.mu.Unlock()
			return domain.Conflict(domain.CodeTurnFinal, "the turn has ended; nothing more can be committed")
		}
		t.act.stamp()
		t.meter.Add(in.Meter) // staged: the turn's next call sees it, committed now or with the next commit
		if t.capStopped.Load() {
			// a stop cut the turn: nothing after the crossing step rides
			// with anything
			t.mu.Unlock()
			return errCapStopped
		}
		if t.fatal == nil {
			t.pending.entries = appendEntries(t.pending.entries, in.Recorded)
			t.pending.meter = domain.MergeMeters(t.pending.meter, in.Meter)
			t.pending.facts = append(t.pending.facts, in.Send...)
			t.pending.notes = append(t.pending.notes, in.Notes...)
		}
		t.mu.Unlock()
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.sealed {
		return domain.Conflict(domain.CodeTurnFinal, "the turn has ended; nothing more can be committed")
	}
	t.act.stamp()
	t.meter.Add(in.Meter) // staged: the turn's next call sees it, committed now or with the next commit
	switch {
	case t.fatal != nil:
		return t.fatal
	case t.act.reason() != "":
		return domain.Conflict(domain.CodeTurnFinal, "the turn was aborted: "+t.act.reason())
	case t.capStopped.Load():
		return errCapStopped
	}
	tp := traceparent(ctx)
	sends := t.stampSends(append(append([]domain.Send(nil), t.pending.facts...), in.Send...), tp, false)
	c := domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: t.step, Node: t.n.cfg.NodeID,
		Out: domain.Step{
			Recorded: joinEntries(t.pending.entries, in.Recorded), Consumed: t.pending.processed,
			Notes: append(append([]domain.Note(nil), t.pending.notes...), in.Notes...),
			Send:  sends, Labels: in.Labels, Subscribe: in.Subscribe,
			Withdraw: in.Withdraw, // a withdrawal is staged: it is never declined (Step.Staged)
			Meter:    domain.MergeMeters(t.pending.meter, in.Meter), State: in.State, Projection: in.Projection,
		},
	}
	if err := t.commit(ctx, c); err != nil {
		t.fatal = err
		return err
	}
	t.step++
	t.pending = pending{}
	t.stepNo.Store(int64(t.step))
	if t.capStopped.Load() {
		// the commit stands; the behavior is cut here (a script host ends
		// its handler without a catchable error), and the runtime ends the
		// turn after this step (cut)
		return errCapStopped
	}
	return nil
}

// errCapStopped is what a checkpoint returns once a commit of the turn
// reached a stop threshold: the kernel held the agent and the turn is cut
// after that commit. A behavior does not recover from it: whatever it does
// afterwards is never committed (docs/model.md §2.7).
var errCapStopped = domain.Conflict(domain.CodeTurnFinal, "a cap's stop threshold was reached: the turn is cut and the agent is held").WithRetryable(false)

// meterView is the activation's view of the meter: the agent's row, its
// ancestors' (their subtree sums and caps) and the session's, as read at
// the claim. An ancestor that cannot be read is left out (its caps are
// still the kernel's at commit) and logged.
func (t *turnRun) meterView(ctx context.Context, a domain.Agent, ses domain.Session) *domain.MeterView {
	var anc []domain.Agent
	for _, id := range domain.AncestorIDs(a) {
		x, err := t.n.d.Coord.GetAgent(ctx, id)
		if err != nil {
			t.log.WarnContext(ctx, "meter view: read an ancestor", slog.String("ancestor", id), slog.Any("error", err))
			continue
		}
		anc = append(anc, x)
	}
	return domain.NewMeterView(a, anc, ses)
}

// childEvent is the child_event a child's abnormal end publishes (model.md
// §7.3a), in the same commit: its spawn binding delivers it to the parent.
// Nothing for a root.
func (t *turnRun) childEvent(event, exitReason, errText string) []domain.Send {
	if t.agent.ParentID == "" {
		return nil
	}
	return []domain.Send{domain.ChildEventSend(t.agent, domain.ChildEvent{Event: event, ExitReason: exitReason, Error: errText})}
}

// mergeField sets key to value in a JSON object. Empty or null input
// becomes {key: value}; anything that is not an object is returned as is.
func mergeField(raw json.RawMessage, key, value string) json.RawMessage {
	s := bytes.TrimSpace(raw)
	obj := map[string]json.RawMessage{}
	if len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		if s[0] != '{' || json.Unmarshal(s, &obj) != nil {
			return raw
		}
	}
	v, _ := json.Marshal(value)
	obj[key] = v
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// exitOf maps a commit failure to how the turn ends.
func exitOf(err error) turnExit {
	switch {
	case errors.Is(err, errLeaseLost):
		return ended(domain.TurnEndLeaseLost)
	case domain.HasCode(err, domain.CodeStaleEpoch):
		return ended(domain.TurnEndStale)
	case domain.HasCode(err, domain.CodeCapStopped):
		// the store says a stop's crossing commit parked the agent in this
		// epoch (domain.CheckNotCut): the turn was cut there, whether or not
		// it heard so, and nothing it tries after is written
		return ended(domain.TurnEndStopped)
	}
	return ended(domain.TurnEndCrash)
}

// commitFailed ends a turn whose step commit (or a checkpoint's) failed.
// A lost lease or a fenced epoch ends it as exitOf says, writing nothing:
// the fence would refuse it. Any other failure is a crash and is recorded as
// one, so the resumed epochs count toward lifetime.max_retries: without a
// marker the next claim would read the silence as lease_lost, which never
// counts, and an epoch that committed nothing would not even be resumed, so
// a store that keeps refusing the commit would have the behavior (its model
// calls included) re-run at every poll with no bound. Under onCrash: retry
// the turn writes its crash marker (on a context detached from the turn's);
// under park it parks. A refusal the store will repeat (a conflict or an
// invalid commit that is not retryable: the step itself is wrong for the
// store) parks at once whatever the policy. The marker and the park are
// commits too: when the store refuses them as well, nothing can be
// recorded, and the turn ends as a crash with no record.
func (t *turnRun) commitFailed(ctx context.Context, life domain.LifetimeConfig, step int, processed []int64, err error) turnExit {
	if exit := exitOf(err); exit != ended(domain.TurnEndCrash) {
		return exit
	}
	switch {
	case refusedForGood(err):
		return t.park(ctx, life, step, processed, reasonCommitRefused, reasonTerminated, err, false)
	case life.OnCrash == domain.CrashPark:
		return t.park(ctx, life, step, processed, "crash", reasonTerminated, err, false)
	}
	return t.crashMarker(ctx, life, step, err, false)
}

// refusedForGood says a commit failure is the store refusing the step for
// what it holds, which the same step meets again: a conflict or an invalid
// commit marked not retryable. A store that failed (internal, unavailable)
// or a conflict worth retrying is not.
func refusedForGood(err error) bool {
	if domain.IsRetryable(err) {
		return false
	}
	return domain.Category(err) == "conflict" || domain.HasCode(err, "req.invalid")
}

// cancelledEnd ends a turn whose context is done for a reason other than
// the watchdog's (read first, from act.reason()). A lost lease writes
// nothing: the fence would refuse it, and the turn that resumes records
// the end. Shutdown still holds the lease, so it records the end with a
// marker, when the epoch committed anything; an epoch that committed
// nothing leaves nothing to resume, and the next claim is a fresh turn.
func (t *turnRun) cancelledEnd(ctx context.Context) turnExit {
	if t.stopped() != stopShutdown {
		return ended(domain.TurnEndLeaseLost)
	}
	if t.lastCommitted.Load() > 0 {
		if err := t.marker(ctx, t.currentStep(), domain.TurnCrashedPayload{Reason: domain.TurnEndShutdown}, nil); err != nil {
			return exitOf(err)
		}
	}
	return ended(domain.TurnEndShutdown)
}

// stopped says why the turn's context is done, from its cancel cause.
func (t *turnRun) stopped() stopReason {
	if t.ctx == nil || t.ctx.Err() == nil {
		return stopNone
	}
	cause := context.Cause(t.ctx)
	switch {
	case errors.Is(cause, errLeaseLost):
		return stopLost
	case errors.Is(cause, errWatchdogAbort):
		return stopWatchdog
	case t.root != nil && t.root.Err() != nil:
		return stopShutdown
	}
	return stopLost // cancelled for no reason of ours we know: stand down
}

// commitCtx is the context a commit runs under, given why the turn's
// context is done (model.md §8). Live, or the watchdog's (park already
// detaches): ctx as is. Lease lost: no context; the commit is not tried
// and the error carries errLeaseLost. Shutdown: ctx detached from the
// cancellation and bounded by shutdownCommitTimeout, so a finished step
// still lands; the fence still rejects it if the lease went meanwhile.
func (t *turnRun) commitCtx(ctx context.Context) (context.Context, context.CancelFunc, error) {
	switch t.stopped() {
	case stopLost:
		return nil, nil, fmt.Errorf("commit not tried: %w", context.Cause(t.ctx))
	case stopShutdown:
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownCommitTimeout)
		return c, cancel, nil
	}
	return ctx, func() {}, nil
}

// drain returns the messages that became due since the claim and have
// not been handed to a step yet (a binding's deliveries among them, as
// any message). The wake policy sees them first: a batch it declines
// (child reports held by a join the turn committed) stays in the inbox for
// the policy to claim later.
//
// A terminate is never drained, nor anything that arrived after it
// (docs/model.md §2.3): it is the actor's last message, and the claim it
// brings once this turn has ended runs the close (the behavior's terminate
// handling over it and what followed it, then closed). A running turn that
// took it would consume it with a step that does not close the actor (the
// loop lets a terminate go: the host handles termination), leaving the
// actor closing with nothing due, which nothing ever claims again.
//
// An operator's write of the inbox control (domain.KindInbox), and the
// door's record of a refusal (domain.KindInboxRefused), is never drained
// either: the host applies it at a step's start, where a loop already
// running would hand it to the model instead. It stays due and
// starts the next turn; what arrived after it merges as any message.
func (t *turnRun) collect(ctx context.Context) []domain.Message {
	now := t.n.d.Clock.Now()
	inbox, err := t.n.inbox(ctx, t.agent.ID, now)
	if err != nil {
		t.log.WarnContext(ctx, "peek due failed; no merge this step", slog.Any("error", err))
		return nil
	}
	due := dueOf(inbox, now)
	var merged []domain.Message
	t.xmu.Lock()
	for _, m := range beforeTerminate(due) {
		if !t.consumed[m.Seq] && !domain.TakenAtStepStart(m) {
			merged = append(merged, m)
		}
	}
	t.xmu.Unlock()
	if len(merged) > 0 && !t.n.d.Policy.ShouldClaim(t.agent, t.wake, merged, inbox, now) {
		t.log.DebugContext(ctx, "mid-turn merge held by the wake policy", slog.Int("due", len(merged)))
		merged = nil
	}
	return merged
}

// apply takes the candidates collect found: it marks them consumed (and the
// reports and retry wakes among them), skipping any a concurrent drain took
// meanwhile, and returns what it took. Called with t.mu held, so the take and
// the add to the step's pending.processed are one critical section.
func (t *turnRun) apply(cand []domain.Message) []domain.Message {
	var taken []domain.Message
	t.xmu.Lock()
	defer t.xmu.Unlock()
	for _, m := range cand {
		if t.consumed[m.Seq] {
			continue
		}
		taken = append(taken, m)
		t.consumed[m.Seq] = true
		t.tookReport(m)
		if _, ok := domain.IsRetryWake(m); ok {
			t.retryWakes[m.Seq] = true
			t.retried = append(t.retried, m)
		}
	}
	return taken
}

// beforeTerminate is the due messages that arrived before the first
// terminate among them (by inbox sequence): what a running turn may merge.
func beforeTerminate(due []domain.Message) []domain.Message {
	var first int64
	for _, m := range due {
		if m.Kind == domain.KindTerminate && (first == 0 || m.Seq < first) {
			first = m.Seq
		}
	}
	if first == 0 {
		return due
	}
	var out []domain.Message
	for _, m := range due {
		if m.Seq < first {
			out = append(out, m)
		}
	}
	return out
}

// listen has the turn hear of new messages while it runs (the wake
// module's onNewMessage is redirect or interrupt, model.md §7.2a): every
// notice the node routes to the resident asks fresh, and a message it finds
// is signalled on the returned channel (one pending signal; a later one is
// dropped while it is unread). The listener ends with the turn's ctx.
func (t *turnRun) listen(ctx context.Context, r *resident) <-chan domain.Interrupt {
	out := make(chan domain.Interrupt, 1)
	kick := make(chan struct{}, 1)
	n := t.n
	n.mu.Lock()
	r.notice = func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	n.mu.Unlock()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-kick:
			}
			m, ok := t.fresh(ctx)
			if !ok {
				continue
			}
			t.log.DebugContext(ctx, "new message mid-turn", slog.Int64(string(telemetry.KeyMessageSeq), m.Seq), slog.String(string(telemetry.KeyMessageKind), string(m.Kind)))
			select {
			case out <- domain.Interrupt{Seq: m.Seq, Kind: m.Kind}:
			default:
			}
		}
	}()
	return out
}

// fresh is the oldest inbox message due now that no step of this turn was
// handed yet and that the wake policy would let in mid-turn: what a new
// message signal is about. A terminate never signals, nor anything after
// it (the drain never merges them: the close is the next claim's), nor
// an operator's write of the inbox control (the next turn's).
func (t *turnRun) fresh(ctx context.Context) (domain.Message, bool) {
	now := t.n.d.Clock.Now()
	inbox, err := t.n.inbox(ctx, t.agent.ID, now)
	if err != nil {
		if ctx.Err() == nil {
			t.log.WarnContext(ctx, "peek due failed; no new-message signal", slog.Any("error", err))
		}
		return domain.Message{}, false
	}
	due := dueOf(inbox, now)
	var news []domain.Message
	t.xmu.Lock()
	agent := t.agent
	for _, m := range beforeTerminate(due) {
		if !t.consumed[m.Seq] && !domain.TakenAtStepStart(m) {
			news = append(news, m)
		}
	}
	t.xmu.Unlock()
	if len(news) == 0 || !t.n.d.Policy.ShouldClaim(agent, t.wake, news, inbox, now) {
		return domain.Message{}, false
	}
	return news[0], true
}

// speakerRole is the role of the first user message in the batch that
// names its speaker (model.md §4 "Participants"; domain.Message.Speaker),
// or "".
func speakerRole(ms []domain.Message) string {
	for _, m := range ms {
		if m.Kind == domain.KindUserMsg && m.Speaker != nil && m.Speaker.Role != "" {
			return m.Speaker.Role
		}
	}
	return ""
}

func hasKind(ms []domain.Message, k domain.MessageKind) bool {
	for _, m := range ms {
		if m.Kind == k {
			return true
		}
	}
	return false
}

func onlyKind(ms []domain.Message, k domain.MessageKind) []domain.Message {
	var out []domain.Message
	for _, m := range ms {
		if m.Kind == k {
			out = append(out, m)
		}
	}
	return out
}

// build turns a behavior's Step into a StepCommit, stamping agent, epoch,
// node, and this step's trace context on everything it sends, after the
// published facts declined checkpoints left. processed is what the step
// consumed: inbox seqs.
func (t *turnRun) build(ctx context.Context, step int, out domain.Step, processed []int64) domain.StepCommit {
	a := t.agent
	tp := traceparent(ctx)
	state := out.State
	sends := t.stampSends(append(append([]domain.Send(nil), t.declinedFacts()...), out.Send...), tp, out.Done)
	t.meter.Add(out.Meter)
	return domain.StepCommit{
		AgentID: a.ID, Epoch: a.Epoch, Step: step, Node: t.n.cfg.NodeID,
		Out: domain.Step{
			Recorded: joinEntries(t.declined(), out.Recorded), Consumed: processed, Subscribe: out.Subscribe,
			Notes: t.withDeclinedNotes(out.Notes), Projection: out.Projection,
			State: state, Status: out.Status, Send: sends,
			Labels: out.Labels, Withdraw: out.Withdraw,
			Meter: domain.MergeMeters(t.declinedMeter(), out.Meter), Done: out.Done,
		},
	}
}

// isReport says s is a's report to its parent: emitted on its own outbox
// (its spawn binding delivers it), or, as before bindings, sent to the
// parent's address.
func isReport(a domain.Agent, s domain.Send) bool {
	if s.Type != string(domain.KindChildReport) {
		return false
	}
	return s.To == domain.ToOutside || s.To.OutsideActor(a.ID) == a.ID || string(s.To) == a.ParentID
}

// stampSends fills what a staged send left blank: its trace context, and
// its own outbox's address (ToOutside); on the final step a child's report
// to its parent gets the exit_reason. Every send to an actor or an outbox
// carries the turn's speaker (docs/model.md §4.1), replacing whatever the
// behavior set: a forwarded message, a spawn's boot, a report, a timer to
// itself, a message to a peer root; an outbox row keeps it off the wire,
// for a binding's delivery of the row to carry. A published fact (to no
// one) is no message and carries none. An entry of its own outbox commits
// with the audience its principal gives it (domain.ActorPrincipal.OutboxAudience).
func (t *turnRun) stampSends(in []domain.Send, tp string, final bool) []domain.Send {
	if len(in) == 0 {
		return nil
	}
	a := t.agent
	out := make([]domain.Send, len(in))
	for i, s := range in {
		if s.Trace == "" && s.To != domain.ToNoOne {
			s.Trace = tp
		}
		if s.To.IsOutside() && s.To.OutsideActor(a.ID) == a.ID {
			s.To = domain.ToOutside
		}
		// a bound actor speaks to its principal unless the entry names an
		// audience (docs/2026-11-10-design-connections.md §1)
		s.For = a.Principal.OutboxAudience(s)
		if final && a.ParentID != "" && isReport(a, s) {
			s.Body = mergeField(s.Body, "exit_reason", reasonCompleted)
		}
		s.Speaker = nil
		if s.To != domain.ToNoOne {
			s.Speaker = domain.CloneSpeaker(t.speaker)
		}
		if s.Type == string(domain.KindUserMsg) && !s.To.IsOutside() && s.To != domain.ToNoOne {
			// A forwarded user message's payload speaks as who woke this
			// turn too, never as whom the actor's code named: the copy a
			// behavior reads, from the same value as the field.
			s.Body = stampSpeaker(s.Body, t.speaker)
		}
		out[i] = s
	}
	return out
}

// commit applies a step and pumps its outbox. A failure ends the turn with
// exitOf(err).
func (t *turnRun) commit(ctx context.Context, c domain.StepCommit) error {
	log := t.log.With(slog.Int(string(telemetry.KeyTurnStep), c.Step))
	ctx, done, err := t.commitCtx(ctx)
	if err != nil {
		log.InfoContext(ctx, "lease lost; step not committed", slog.Any("reason", err))
		return err
	}
	defer done()
	c, unparked := t.withUnpark(c)
	kept := t.stateKept
	if len(c.Out.State) > 0 {
		// the fourth slot's record: what the state became and what it was,
		// as hashes a compare and the step's drawer read
		// (domain.StateNoteAfter), the document kept once per distinct hash
		// (keepState)
		before := t.stateBefore()
		kept = t.keepState(ctx, log, c.Out.State, before)
		c.Out.Notes = append(append([]domain.Note(nil), c.Out.Notes...), domain.StateNoteAfter(c.Out.State, before))
	}
	if bs := domain.BoundBy(t.agent, c.Out); len(bs) > 0 {
		// what the step bound, computed from its own writes: the bindings
		// a commit writes are all the step's (domain.BoundNote)
		c.Out.Notes = append(append([]domain.Note(nil), c.Out.Notes...), domain.BoundNote(bs))
	}
	if note, ok := t.retryNote(c.Out.Consumed); ok {
		// the retry wake this step consumes: a later claim of the turn reads
		// which attempt it is on (domain.RetryAttemptSince)
		c.Out.Notes = append(append([]domain.Note(nil), c.Out.Notes...), note)
	}
	// the step's own summary: one a step, the last its behavior wrote
	// (domain.OneSummary)
	c.Out.Notes = domain.OneSummary(c.Out.Notes)
	if len(c.Out.Labels) > 0 {
		// where the labels were set, on the ledger: the session row keeps
		// only their latest values (domain.LabelsNote)
		c.Out.Notes = append(append([]domain.Note(nil), c.Out.Notes...), domain.LabelsNote(c.Out.Labels))
	}
	// the step's activity, computed from the actor's before it and the
	// step's own facts (activity_note.go), kept on the resident once committed
	actNote, act, err := t.activityNote(ctx, c)
	if err != nil {
		return err
	}
	c.Out.Notes = append(append([]domain.Note(nil), c.Out.Notes...), actNote)
	began := t.n.d.Clock.Now()
	// the commit's own span, under the step's; the delivery after it stays
	// under the step (its ctx is not this one)
	_, span := t.n.d.Tracer.Start(ctx, "arbor.kernel.commit", trace.WithAttributes(t.facets(c.Step).Attributes()...))
	err = t.n.d.Coord.CommitStep(ctx, c, began)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "commit failed")
	}
	span.End()
	if t.res != nil {
		// a committed step's activity is the resident's; after a failure,
		// which may have applied (a reply lost), the next commit reads it
		// from the ledger again (activityOf) and fails if it cannot
		if err == nil {
			t.res.activity, t.res.activityStale = act, false
		} else {
			t.res.activityStale = true
		}
		// the steps of this epoch for the next turn's history (Prior), as
		// the store kept them; a failure, which may have applied, gives none
		t.res.prior.committed(c, began, err)
	}
	if err != nil {
		switch {
		case domain.HasCode(err, domain.CodeStaleEpoch):
			log.WarnContext(ctx, "stale epoch; turn ended as zombie", slog.Any("error", err))
			t.sharedNodeID(ctx, c.Step)
		case t.stopped() == stopLost:
			// The lease went while the call was in flight: the cancel
			// interrupted it. Whatever the store did, the turn stands down.
			log.InfoContext(ctx, "lease lost during commit", slog.Any("error", err))
			return fmt.Errorf("%w: %w", context.Cause(t.ctx), err)
		default:
			log.ErrorContext(ctx, "commit failed", slog.Any("error", err))
		}
		return err
	}
	end := t.n.d.Clock.Now()
	dims := t.dims()
	t.n.d.Metrics.Committed(ctx, dims, end.Sub(began))
	if mark := t.stepMark.Swap(end.UnixNano()); mark != 0 {
		t.n.d.Metrics.StepEnded(ctx, dims, end.Sub(time.Unix(0, mark)))
	}
	log.DebugContext(ctx, "step committed", slog.Int("processed", len(c.Out.Consumed)), slog.Int("sends", len(c.Out.Send)), slog.Bool("final", c.Out.Done))
	if unparked {
		t.unparks = nil
		log.InfoContext(ctx, "agent unparked; the turn a stop cut resumes")
	}
	t.metered(ctx, c)
	if len(c.Out.State) > 0 || c.Out.Status != "" {
		t.xmu.Lock()
		if len(c.Out.State) > 0 {
			t.agent.State = c.Out.State // the policy reads it on the next merge
			t.stateKept = kept
		}
		if c.Out.Status != "" && !domain.TerminateOvertakes(t.agent.Status, c.Out.Status) {
			t.agent.Status = c.Out.Status // what a later park transitions from
		}
		t.xmu.Unlock()
	}
	t.act.stamp()
	t.n.supervisorEvents(t.agent, domain.SentEvents(c.Out.Send))
	if int64(c.Step) > t.lastCommitted.Load() {
		t.lastCommitted.Store(int64(c.Step))
	}
	if streamBound(c) {
		t.n.pump(ctx, t.agent.SessionID, t.kind)
	}
	if c.Out.Status == domain.AgentClosed {
		t.n.sessionMayHaveClosed(ctx, t.agent.SessionID)
		// the pump and the session's close notice are done: the host has
		// nothing left to hold this actor for (host)
		t.n.mu.Lock()
		t.res.closed = true
		t.n.mu.Unlock()
	}
	return nil
}

// stateBefore is the hash of the actor's state before the step in hand
// ("" when it has none): the state the last commit left, or the claim's.
func (t *turnRun) stateBefore() string {
	t.xmu.Lock()
	defer t.xmu.Unlock()
	if len(t.agent.State) == 0 {
		return ""
	}
	if !bytes.Equal(t.stateOf, t.agent.State) {
		t.stateOf, t.stateSHA = t.agent.State, domain.StateHash(t.agent.State)
	}
	return t.stateSHA
}

// putState puts one state document into the session's home; a put that
// fails is logged and lost, never the step.
func (t *turnRun) putState(ctx context.Context, log *slog.Logger, doc json.RawMessage) bool {
	if _, err := t.n.d.States.Put(ctx, t.agent.SessionID, domain.StateMIME, domain.StateDocument(doc), domain.StateDocCreatedBy, t.n.d.Clock.Now()); err != nil {
		log.WarnContext(ctx, "state document not kept; the step commits with its hash alone", slog.Any("error", err))
		return false
	}
	return true
}

// keepState puts a step's state document into the session's home before
// the commit, so every hash a step notes has its document (a fork's state
// at a point reads it): one blob write per distinct state, none for a step
// that wrote the state it had once that state is known to be kept (a write
// back of a state not known kept, a fresh claim's, puts it); when the
// actor's state before it is not known to
// be kept (stateKept: a claim's, or one whose put failed) it is put too
// (the same bytes in a session are one blob: a no-op when it was). A put
// that fails is logged and the step commits without its document, as a
// model call's exchange record is lost and never the turn (the blob store
// down never fails a turn); the drawer then gives the hash alone. kept is
// whether the step's own document is. A commit lost after the put leaves a
// document no step names: harmless, and removed with the session's home.
func (t *turnRun) keepState(ctx context.Context, log *slog.Logger, state json.RawMessage, before string) (kept bool) {
	if t.n.d.States == nil {
		return false
	}
	if domain.StateHash(state) == before {
		if t.stateKept {
			return true
		}
		// the state written back as it was, not known to be kept (a fresh
		// claim's): the hash the step notes gets its document here, so every
		// noted hash has one (a fork's state at a point reads it)
		return t.putState(ctx, log, state)
	}
	put := func(doc json.RawMessage) bool { return t.putState(ctx, log, doc) }
	if !t.stateKept && before != "" {
		t.xmu.Lock()
		prev := t.agent.State
		t.xmu.Unlock()
		put(prev)
	}
	return put(state)
}

// metered follows a commit on the meter: the kernel's step joins the view,
// each counter the commit added is exported (telemetry reads the meter,
// never the reverse), and when a stop threshold could apply to what it
// added the row is read back: a kernel hold (parked, docs/2026-10-04-design-kernel.md
// §7) ends the turn after this step, and so does a read that fails (the
// commit's own answer does not say whether it held the agent). The store
// backs this: it refuses a later commit of the epoch on the agent a stop
// parked (domain.CheckNotCut), and exitOf ends a turn so refused as cut.
func (t *turnRun) metered(ctx context.Context, c domain.StepCommit) {
	added := c.Out.Committed()
	t.meter.Add(domain.Meter{domain.CounterSteps: 1})
	t.n.d.Metrics.Metered(ctx, t.dims(), added)
	if c.Out.Status == domain.AgentParked || !t.meter.MayStop(added) {
		return
	}
	a, err := t.n.d.Coord.GetAgent(ctx, t.agent.ID)
	if err != nil {
		// The turn cannot tell whether the kernel held the agent, and it
		// fails closed: it is cut here as a stop cuts it. Nothing more is
		// written, the node lets go, and the next claim (the unpark, when
		// the stop did hold it; else the poll, as for any unfinished turn)
		// resumes it after this commit. Carrying on would run the behavior
		// past a stop it may have reached.
		t.log.WarnContext(ctx, "meter: the agent could not be read after a commit that may have reached a stop; the turn ends after this step", slog.Int(string(telemetry.KeyTurnStep), c.Step), slog.Any("error", err))
		t.capStopped.Store(true)
		return
	}
	if a.Status == domain.AgentParked && a.Epoch == t.agent.Epoch {
		t.log.InfoContext(ctx, "a cap's stop threshold held the agent; the turn ends after this step", slog.Int(string(telemetry.KeyTurnStep), c.Step))
		t.xmu.Lock()
		t.agent.Status = domain.AgentParked
		t.xmu.Unlock()
		t.capStopped.Store(true)
	}
}

// cut ends a turn a cap stopped: the kernel held the agent in the crossing
// commit and told its parent (cap_reached). A stop is a cut (docs/model.md
// §2.7): the crossing commit is the turn's last, and nothing else is
// written. What the behavior did after it is not committed, the turn stays
// unfinished (its newest step is not final), the node lets go of the
// agent (forget releases the lease of a stopped turn), and the unpark that releases it
// is an ordinary claim that resumes the turn. Nothing a checkpoint declined
// is pending here: the crossing commit carried it, and after it every
// checkpoint is refused.
func (t *turnRun) cut(ctx context.Context) turnExit {
	t.log.InfoContext(ctx, "a cap's stop cut the turn", slog.Int64(string(telemetry.KeyTurnStep), t.lastCommitted.Load()))
	return ended(domain.TurnEndStopped)
}

// streamBound says a commit may have left entries for a stream: it
// emitted to an outbox, or closed the agent (the store may record the
// session's outcome).
func streamBound(c domain.StepCommit) bool {
	if c.Out.Status == domain.AgentClosed {
		return true
	}
	for _, s := range c.Out.Send {
		if s.To.IsOutside() && s.For != domain.ForNone {
			return true
		}
	}
	return false
}

// forceFinal ends a turn that exceeded MaxSteps with an empty final step:
// status unchanged, nothing processed. The limit is a per-turn cap on the
// kernel's steps counter: the step publishes cap_reached {counter: steps,
// scope: actor, turn: true} (to no member: a child's parent hears it
// through its spawn binding, a root's is on its record), and a child's
// parent also gets the child_event it acts on.
func (t *turnRun) forceFinal(ctx context.Context, step, max int) turnExit {
	t.log.WarnContext(ctx, "max steps exceeded; forcing final commit", slog.Int(string(telemetry.KeyTurnStep), step), slog.Int("max_steps", max))
	spent := t.meter.Spent(domain.CapActor, domain.CounterSteps)
	reached := domain.CapReachedSend(domain.CapReached{Counter: domain.CounterSteps, Scope: domain.CapActor, Actor: t.agent.ID,
		At: spent - int64(step-1) + int64(max), Spent: spent, Action: domain.CapStop, Turn: true})
	err := t.commit(ctx, domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: step, Node: t.n.cfg.NodeID,
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: append([]domain.Send{reached}, t.childEvent(domain.ChildEventMaxSteps, reasonMaxSteps, "")...), Done: true},
	})
	if err != nil {
		return exitOf(err)
	}
	return exitFinal
}

// crashed applies the lifetime crash policy to a behavior failure.
//
// A conflict.parked cause is a decision the behavior already made (it will
// not resume a call in flight whose tool says park): the agent parks whatever the policy says,
// otherwise a retry would reclaim it and park it again forever. So does a
// non-retryable internal.request_invalid: the provider rejected the request
// as malformed, and the same request fails the same way on every retry.
//
// Retry commits a non-final marker step (nothing consumed, its turn_crashed
// event the typed record of the crash) and ends the turn: the epoch is unfinished, so the next claim resumes from
// the last committed step with the batch re-delivered, and the store counts
// the resumed claim toward lifetime.maxRetries. Park commits a final step
// that consumes the failed step's messages and taps (so they are not
// retried), changes no state, and emits an "error" outbox event.
func (t *turnRun) crashed(ctx context.Context, life domain.LifetimeConfig, step int, processed []int64, cause error) turnExit {
	t.log.ErrorContext(ctx, "turn crashed", slog.Int(string(telemetry.KeyTurnStep), step), slog.String("policy", string(life.OnCrash)), slog.Any("error", cause))
	parked := domain.HasCode(cause, domain.CodeParked)
	// A typed reply that ran out of its retries (domain.CodeInvalidReply):
	// the loop already asked the model again as often as the declaration
	// allows, so a retried turn would spend every retry again for the same
	// answer. It parks at once, as a request the provider rejects does.
	badReply := domain.HasCode(cause, domain.CodeInvalidReply) && !domain.IsRetryable(cause)
	invalid := (domain.HasCode(cause, domain.CodeRequestInvalid) && !domain.IsRetryable(cause)) || badReply
	// A req.invalid error that is not retryable is the bundle's own fault
	// (an actor with no receive, a module it does not declare): the same
	// turn fails the same way on every run, so it parks at once too. A
	// plain throw (no code) and a retryable error keep their retries.
	refused := domain.HasCode(cause, "req.invalid") && !domain.IsRetryable(cause) && !invalid
	invalid = invalid || refused
	provider := providerFailure(cause) && !invalid
	if limit, ok := domain.ModelLimitOf(cause); ok && limit.Budget() && !parked && !invalid {
		// Every candidate tried refused for a spent budget (docs/model.md
		// §2.9): no retry would meet another answer, so none is staged and
		// nothing calls the endpoint again until something changes (a new
		// message unparks it, or an operator does).
		return t.parkLimit(ctx, life, step, processed, reasonBudgetSpent, reasonProviderError, cause, true, &limit)
	}
	if limit, ok := domain.ModelLimitOf(cause); ok && limit.Code == domain.CodeLimitRate && !parked && !invalid {
		// A rate limit that named its wait, which the gateway could not
		// wait out in the turn: a wait, not a failure. A wake after exactly
		// that wait, spending none of lifetime.retry_wakes, bounded by
		// domain.RateLimitWakes.
		return t.parkLimit(ctx, life, step, processed, reasonRateLimited, reasonProviderError, cause, true, &limit)
	}
	if _, _, ok := modelUnavailable(cause); ok && !parked && !invalid {
		// Rate limited or out of quota on every candidate (model.md §8): a
		// crash retried in a second would meet the same answer. End the
		// turn now with a retry wake far enough out; lifetime.max_retries
		// is not spent on it.
		return t.park(ctx, life, step, processed, reasonModelUnavailable, reasonProviderError, cause, true)
	}
	if life.OnCrash != domain.CrashPark && !parked && !invalid {
		if t.budget.ModeOf(t.meter) == domain.BudgetExhausted {
			// The session's pool is spent: a retry would be another run on
			// money the session no longer has (under on_exhausted: finish
			// the pool is only a notify threshold, so nothing else stops
			// it). The turn ends as the budget's, not retried, not parked.
			return t.budgetEnded(ctx, step, processed, cause)
		}
		return t.crashMarker(ctx, life, step, cause, provider)
	}
	// A child's exit_reason: the provider gave up, or the policy ended it.
	reason := reasonTerminated
	if provider {
		reason = reasonProviderError
	}
	why := "crash"
	switch {
	case parked:
		why = domain.ParkReasonResume
	case badReply:
		why = reasonInvalidReply
	case refused:
		why = reasonInvalid
	case invalid:
		why = reasonRequestInvalid
	}
	c := domain.CrashCauseOf(cause)
	t.crash = &c
	return t.park(ctx, life, step, processed, why, reason, cause, provider)
}

// providerFailure says whether a behavior error is the model being out of
// reach rather than a bundle bug: an "unavailable" domain error, or a
// provider error that calls itself retryable (the model package's transient
// and rate-limited classes, which the gateway's exhaustion unwraps to).
func providerFailure(err error) bool {
	if domain.HasCode(err, domain.CodeUnavailable) {
		return true
	}
	var r interface{ Retryable() bool }
	return errors.As(err, &r) && r.Retryable()
}

// modelUnavailable says a behavior error is the model holding calls off
// (the model package's rate-limit and budget errors, which the gateway's
// exhaustion unwraps to): the wait it asked for, and whether a budget is
// spent.
func modelUnavailable(err error) (wait time.Duration, budget, ok bool) {
	var u interface {
		Unavailable() (time.Duration, bool, bool)
	}
	if !errors.As(err, &u) {
		return 0, false, false
	}
	return u.Unavailable()
}

// endOf is how the resumed epoch ended, as its last committed step
// recorded it: the turn_crashed event a marker (TurnCrashedMarked) carries,
// read back from the agent's own ledger; nil when the last step is no
// marker (the epoch ended without a word), or when nothing is resumed.
func (t *turnRun) endOf(ctx context.Context, resume []domain.TurnStep) (*domain.TurnCrashedPayload, error) {
	if len(resume) == 0 {
		return nil, nil
	}
	last := resume[len(resume)-1]
	it := domain.NewLedgerReaderPaged(t.n.d.Coord, t.agent.SessionID, t.agent.ID, 16).Back(ctx, 0)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			t.log.WarnContext(ctx, "read how the resumed turn ended", slog.Any("error", err))
			return nil, err
		}
		if !ok || e.Epoch != last.Epoch || e.Step != last.Step {
			return nil, nil // the last step's rows are behind us
		}
		if e.Entry != domain.EntryEvent || e.Type != domain.LedgerEventTurnCrashed {
			continue
		}
		var p domain.TurnCrashedPayload
		if json.Unmarshal(e.Body, &p) == nil && p.Recorded == domain.TurnCrashedMarked {
			return &p, nil
		}
	}
}

// crashMarkers is the steps of the resumed turn that are crash markers (the
// turn_crashed events the ending nodes committed, domain.CrashMarkerOf),
// read back from the agent's own ledger down to the turn's first step: a
// marker is no progress by what it is.
func (t *turnRun) crashMarkers(ctx context.Context, resume []domain.TurnStep) (map[domain.StepRef]bool, error) {
	if len(resume) == 0 {
		return nil, nil
	}
	it := domain.NewLedgerReaderPaged(t.n.d.Coord, t.agent.SessionID, t.agent.ID, 64).Back(ctx, 0)
	markers := map[domain.StepRef]bool{}
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			t.log.WarnContext(ctx, "read the resumed turn's crash markers", slog.Any("error", err))
			return nil, err
		}
		if !ok || e.Pos < resume[0].Pos {
			return markers, nil
		}
		if ref, ok := domain.CrashMarkerOf(e); ok {
			markers[ref] = true
		}
	}
}

// failuresSince is the crashes of the resumed turn since its last progress
// (domain.FailuresSince); when the markers could not be read, the store's
// total, which cannot mask a real failure.
func (t *turnRun) failuresSince(resume []domain.TurnStep, failedTurns int, markersErr error) int {
	if markersErr != nil {
		return failedTurns
	}
	return domain.FailuresSince(resume, t.markers, failedTurns)
}

// providerCrash says the resumed epoch's crash marker recorded a provider
// failure.
func providerCrash(end *domain.TurnCrashedPayload) bool {
	return end != nil && end.Reason == domain.TurnEndCrash && end.Provider
}

// countsAsFailure says whether the way a resumed epoch ended (end, read by
// endOf) is really the agent's fault, for lifetime.max_retries. The store
// cannot tell an eviction, a shutdown or a fenced commit from a dead node,
// so it counts every resumed unfinished epoch the same way (any of them
// "crashed" as far as a.FailedTurns is concerned); the policy here does not
// hold three of those endings against the agent: lease_lost (evicted — the
// epoch that lost the lease never gets to say so itself, which is exactly
// why an unmarked last step reads the same way as one), shutdown, and
// stale (fenced; also never marked by the epoch it ended). A real crash
// always leaves its own marker (reason crash), and so does a watchdog abort
// under retry (reason watchdog) — a turn that stalls every time still
// parks.
func countsAsFailure(end *domain.TurnCrashedPayload, readErr error) bool {
	switch {
	case readErr != nil:
		return true // can't read it either way; do not let it mask a real failure
	case end == nil:
		// No marker at all: the lease went (or the commit was fenced)
		// without a word, the same silence silentCrash writes down as
		// lease_lost.
		return false
	}
	switch end.Reason {
	case domain.TurnEndLeaseLost, domain.TurnEndShutdown, domain.TurnEndStale:
		return false
	}
	return true
}

// turnCrashed is a turn_crashed ledger event, as a published fact.
func turnCrashed(p domain.TurnCrashedPayload) domain.Send {
	raw, _ := json.Marshal(p)
	return domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventTurnCrashed, Body: raw}
}

// silentCrash is the turn_crashed event a resumed epoch is owed: the claim
// resumes a turn that has no final step, and its last step is not a marker
// (end, which carries the event itself), so the turn ended without a word
// (a killed node, a lost or fenced lease, a refused marker). Step
// is the last step it committed; reason lease_lost: all the ledger knows is
// that the epoch's lease went without its holder saying why.
func silentCrash(resume []domain.TurnStep, end *domain.TurnCrashedPayload) (domain.Send, bool) {
	if len(resume) == 0 || end != nil {
		return domain.Send{}, false
	}
	last := resume[len(resume)-1]
	return turnCrashed(domain.TurnCrashedPayload{Epoch: last.Epoch, Step: last.Step, Reason: domain.TurnEndLeaseLost, Recorded: domain.CrashRecordedResume}), true
}

// crashMarker records a crash under the retry policy as a non-final step
// with a turn_crashed row {reason: crash, error, policy, provider_error?}.
// It is the ledger's record of the crash and what makes the store count it.
func (t *turnRun) crashMarker(ctx context.Context, life domain.LifetimeConfig, step int, cause error, provider bool) turnExit {
	p := domain.TurnCrashedPayload{Reason: domain.TurnEndCrash, Policy: string(life.OnCrash), Provider: provider}
	if err := t.marker(context.WithoutCancel(ctx), step, p, cause); err != nil {
		exit := exitOf(err)
		if exit == ended(domain.TurnEndCrash) && !refusedForGood(err) && t.res != nil {
			// the store failed (not refused: a closed actor's conflict is
			// final, and the host forgets it): nothing records this crash,
			// and the host waits its backoff (backOff)
			t.n.mu.Lock()
			t.res.markerLost = true
			t.n.mu.Unlock()
		}
		return exit
	}
	return ended(domain.TurnEndCrash)
}

// marker commits the non-final step that records why a turn ended without
// its final step (p.Reason, domain.TurnEnd*): entries [] (after any
// declined checkpoint's), nothing consumed, and one turn_crashed row {epoch,
// step, reason, error, ...p}: the typed crash history endOf reads back. A
// resumed epoch whose last step is a marker is owed no record
// (silentCrash). The store counts the resume of an epoch it ends toward
// lifetime.max_retries, as any unfinished epoch.
func (t *turnRun) marker(ctx context.Context, step int, p domain.TurnCrashedPayload, cause error) error {
	p.Epoch, p.Step, p.Recorded = t.agent.Epoch, step, domain.TurnCrashedMarked
	if len(t.claimed) > 0 {
		p.Batch, p.BatchMore = domain.CrashBatch(t.claimed)
	}
	if cause != nil {
		p.Error = cause.Error()
		c := domain.CrashCauseOf(cause)
		p.Crash = &c
	}
	return t.commit(ctx, domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: step, Node: t.n.cfg.NodeID,
		Out: domain.Step{Recorded: joinEntries(t.declined(), nil), Notes: t.declinedNotes(), Meter: t.declinedMeter(),
			Send: append(append([]domain.Send(nil), t.declinedFacts()...), turnCrashed(p))},
	})
}

// lastCrash is the crash a resumed epoch's marker recorded (its crash,
// written with the marker), as the max_retries park's crash; nil without
// a marker or a crash on it.
func lastCrash(end *domain.TurnCrashedPayload) *domain.CrashCause {
	if end == nil || end.Crash == nil {
		return nil
	}
	c := *end.Crash
	return &c
}

// budgetEnded ends a turn that crashed once the session's pool was spent
// (crashed): a final step that consumes the batch (but for what settles a
// held call, as a park keeps it), tells the outside as the loop does when
// a cap refuses its call (an "error" outbox entry {code: budget_exhausted,
// reason}) with the crash beside it, and notes why on the ledger
// (budget_denied {lever: retry}). No retry, no park: the status is
// unchanged, and the next message is the door's (on_exhausted).
func (t *turnRun) budgetEnded(ctx context.Context, step int, processed []int64, cause error) turnExit {
	ctx = context.WithoutCancel(ctx)
	crash := domain.CrashCauseOf(cause)
	t.log.WarnContext(ctx, "a turn crashed with the session's budget spent; ended, not retried", slog.Int(string(telemetry.KeyTurnStep), step), slog.Any("error", cause))
	out, _ := json.Marshal(map[string]any{"code": "budget_exhausted", "reason": "this session has spent its budget", "crash": crash})
	note, _ := json.Marshal(map[string]any{"event": "budget.denied", "lever": "retry", "mode": domain.BudgetExhausted, "crash": crash})
	processed = slices.DeleteFunc(slices.Clone(processed), func(seq int64) bool { return t.heldKept[seq] })
	sends := append([]domain.Send(nil), t.declinedFacts()...)
	sends = append(sends, domain.Send{To: domain.ToOutside, Type: "error", Body: out},
		domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventBudgetDenied, Body: note})
	commit := domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: step, Node: t.n.cfg.NodeID,
		Out: domain.Step{Recorded: joinEntries(t.declined(), nil), Notes: t.declinedNotes(), Meter: t.declinedMeter(), Consumed: processed,
			Send: t.stampSends(sends, traceparent(ctx), false), Done: true},
	}
	if err := t.commit(ctx, commit); err != nil {
		return exitOf(err)
	}
	return turnExit{Final: true, Reason: reasonBudgetExhausted}
}

// heldMessagesKept is the seqs of batch a park leaves unconsumed: each
// answer or timeout wake (domain.IsHeldCallMessage) of a call a's state
// holds that no step of the resumed epoch decided (domain.DecidedCalls:
// the answering turn's first commit). What settles nothing (a stale
// answer, one for a call decided before the crash) is consumed with the
// rest. A parked actor is not claimed for them (domain.ParkHolds): they
// are taken by the turn after the unpark.
//
// This is the one place the runtime reads the hold's record out of an
// actor's state (through domain.HeldOf; everything else of a hold is the
// behavior's). It must: a park commits the turn's batch as consumed, and
// only the record says which of its messages settle a call still waiting,
// so without it the park would lose an answer the door accepted, and the
// timeout wake that is the call's only other way to settle. It reads the
// calls' ids and nothing else of the record.
func heldMessagesKept(a domain.Agent, resumed []domain.TurnStep, batch []domain.Message) map[int64]bool {
	hs, ok := domain.HeldOf(a.State)
	if !ok || len(hs.Calls) == 0 {
		return nil
	}
	decided := domain.DecidedCalls(resumed)
	var kept map[int64]bool
	for _, m := range batch {
		if !domain.IsHeldCallMessage(m) {
			continue
		}
		for _, c := range hs.Calls {
			if domain.ResolvesCall(c.CallID, m) && !decided[c.CallID] {
				if kept == nil {
					kept = map[int64]bool{}
				}
				kept[m.Seq] = true
				break
			}
		}
	}
	return kept
}

// park commits the final step that ends a parked turn: the batch consumed,
// an "error" outbox event and a park ledger event, both {error, reason,
// step}, and the child_event to the parent.
//
// A park whose cause is the model being out of reach (provider) is not a
// bundle bug, so the agent is not parked dead: within lifetime.retry_wakes
// the commit also stages a self-addressed retry wake with a doubling backoff
// (model.md §7.2 retry_wake) and the agent stays running; the parent is not
// told, the child is between attempts. Past the bound, or for any other
// cause, the park is final and the commit sets the status to parked (a park
// on an agent already closing leaves it closing). The state is never
// touched: the park event carries the facts, the wake the attempt.
func (t *turnRun) park(ctx context.Context, life domain.LifetimeConfig, step int, processed []int64, reason, exit string, cause error, provider bool) turnExit {
	return t.parkLimit(ctx, life, step, processed, reason, exit, cause, provider, nil)
}

// parkLimit is park for a limit at the edge (limit, nil for any other
// park): a spent budget parks for good with no retry wake, its code on the
// park.
func (t *turnRun) parkLimit(ctx context.Context, life domain.LifetimeConfig, step int, processed []int64, reason, exit string, cause error, provider bool, limit *domain.ModelLimit) turnExit {
	ctx = context.WithoutCancel(ctx)
	t.log.WarnContext(ctx, "agent parked", slog.Int(string(telemetry.KeyTurnStep), step), slog.String("reason", reason), slog.Bool("provider_error", provider), slog.Any("error", cause))
	body := map[string]any{"error": cause.Error(), "reason": reason, "step": step}
	if t.crash != nil {
		body["crash"] = t.crash
	}
	var wake []domain.Send
	switch {
	case limit != nil && limit.Budget():
		// the person is told what it was: the plain words, the provider's
		// own after them, what lifts it; its details kept as details
		body["code"] = limit.Code
		body["message"] = domain.BudgetSpentMessage(limit.Message, limit.ResetsAt)
		if len(limit.Details) > 0 {
			body["details"] = limit.Details
		}
	case limit != nil && limit.Code == domain.CodeLimitRate:
		body["code"] = limit.Code
		wake = t.rateWake(ctx, reason, cause, *limit, body)
		body["message"] = domain.RateLimitedMessage
		if wake == nil {
			body["message"] = domain.RateLimitedPausedMessage
		}
	case provider:
		wake = t.retryWake(ctx, life, reason, cause, body)
		// The error event is the participants' signal too (tasks 25c):
		// "error" is the operator's detail, "message" the plain words.
		body["message"] = domain.ModelUnavailableMessage
		if wake == nil {
			body["message"] = domain.ModelUnavailablePausedMessage
		}
	}
	payload, _ := json.Marshal(body)
	event := domain.ChildEventParked
	switch reason {
	case reasonMaxRetries:
		event = domain.ChildEventCrashed
	case reasonStalled, reasonTurnDuration:
		event = domain.ChildEventStalled
	}
	msgs := wake
	if wake == nil {
		msgs = t.childEvent(event, exit, cause.Error())
		// Parked for good: the batch is consumed, but for what settles a
		// held call (heldMessagesKept). An accepted answer is not the
		// park's to lose, and a timeout wake is the one thing that settles
		// the call when nobody answers (docs/held-calls.md H8): both wait
		// with the call for the turn after the unpark.
		processed = slices.DeleteFunc(slices.Clone(processed), func(seq int64) bool { return t.heldKept[seq] })
	} else {
		// A retry re-runs the turn: the batch stays unprocessed (and the taps
		// unadvanced) so the wake re-delivers it; the model never saw it. The
		// retry wake that brought this attempt is spent, and is consumed.
		var spent []int64
		t.xmu.Lock()
		for _, seq := range processed {
			if t.retryWakes[seq] {
				spent = append(spent, seq)
			}
		}
		t.xmu.Unlock()
		processed = spent
	}
	tp := traceparent(ctx)
	sends := append([]domain.Send(nil), t.declinedFacts()...)
	sends = append(sends, domain.Send{To: domain.ToOutside, Type: "error", Body: payload})
	sends = append(sends, msgs...)
	sends = append(sends, domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventPark, Body: payload})
	commit := domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: step, Node: t.n.cfg.NodeID,
		Out: domain.Step{Recorded: joinEntries(t.declined(), nil), Notes: t.declinedNotes(), Consumed: processed,
			Send: t.stampSends(sends, tp, false), Done: true},
	}
	if wake == nil {
		// parked for good, not between retry attempts: the status says so,
		// in the same commit as the park event (§7.2). A closing agent stays
		// closing (the store leaves it so too): its terminate wins.
		if t.agent.Status != domain.AgentClosing {
			commit.Out.Status = domain.AgentParked
		}
	}
	if err := t.commit(ctx, commit); err != nil {
		return exitOf(err)
	}
	t.n.d.Metrics.Parked(ctx, t.dims(), reason)
	return exitParked
}

// retryWake decides the retry wake of a provider park: attempt n is one more
// than the retry wake this turn consumed (none: 1); within
// lifetime.retry_wakes it returns the wake, due after domain.RetryBackoff(n),
// its payload {kind: retry, attempt, reason, backoff, error}; past the bound
// it returns nothing. Either way it notes the decision on the park payload
// (retry_attempt, retry_at | retry_exhausted). Nothing goes in the state.
func (t *turnRun) retryWake(ctx context.Context, life domain.LifetimeConfig, reason string, cause error, body map[string]any) []domain.Send {
	attempt := domain.RetryAttemptSince(t.resume, t.markers, t.retriedNow())
	body["retry_attempt"] = attempt
	if attempt > life.RetryWakes {
		body["retry_exhausted"] = true
		body["note"] = "retry wakes exhausted"
		t.log.WarnContext(ctx, "retry wakes exhausted; parked for good", slog.Int("attempt", attempt), slog.Int("retry_wakes", life.RetryWakes))
		return nil
	}
	now := t.n.d.Clock.Now()
	// A provider that said when to come back, or whose budget is spent
	// (one candidate's, among others that failed otherwise), sets the first
	// wait; later attempts double from it.
	var first time.Duration
	if wait, budget, ok := modelUnavailable(cause); ok {
		first = wait
		if budget {
			first = max(first, domain.BudgetRetryBackoff)
		}
	}
	backoff := domain.RetryBackoffFrom(first, attempt)
	due := now.Add(backoff)
	body["retry_at"] = due
	t.log.InfoContext(ctx, "retry wake staged", slog.Int("attempt", attempt), slog.Int("retry_wakes", life.RetryWakes), slog.Time("due_at", due))
	payload, _ := json.Marshal(domain.RetryPayload{Kind: domain.WakeRetry, Attempt: attempt, Reason: reason, Backoff: domain.Duration(backoff), Error: cause.Error()})
	return []domain.Send{{
		ID: fmt.Sprintf("retry-wake-%s-%d", t.agent.ID, t.agent.Epoch), To: domain.Address(t.agent.ID),
		Type: string(domain.KindWake), Body: payload, At: due, Trace: traceparent(ctx),
	}}
}

// rateWake decides the wake of a rate-limit park: the n-th consecutive one
// (domain.NextRateWake) within domain.RateLimitWakes is due after exactly
// the endpoint's wait, floored at domain.RetryBackoffBase, its payload
// {kind: retry, attempt, rate: n, reason, backoff, error} with the attempt
// unchanged, so no lifetime.retry_wakes is spent; past the bound nothing,
// and the park is final (paused). It notes the decision on the park
// payload (rate_wake, retry_at | rate_exhausted).
func (t *turnRun) rateWake(ctx context.Context, reason string, cause error, limit domain.ModelLimit, body map[string]any) []domain.Send {
	n := domain.NextRateWake(t.retriedNow())
	body["rate_wake"] = n
	if n > domain.RateLimitWakes {
		body["rate_exhausted"] = true
		t.log.WarnContext(ctx, "rate-limit wakes exhausted; paused", slog.Int("rate_wake", n), slog.Int("rate_limit_wakes", domain.RateLimitWakes))
		return nil
	}
	now := t.n.d.Clock.Now()
	backoff := max(limit.Wait(now), domain.RetryBackoffBase)
	due := now.Add(backoff)
	body["retry_at"] = due
	attempt := domain.RetryAttemptSince(t.resume, t.markers, t.retriedNow()) - 1
	body["retry_attempt"] = attempt
	t.log.InfoContext(ctx, "rate-limit wake staged", slog.Int("rate_wake", n), slog.Time("due_at", due))
	payload, _ := json.Marshal(domain.RetryPayload{Kind: domain.WakeRetry, Attempt: attempt, Rate: n, Reason: reason, Backoff: domain.Duration(backoff), Error: cause.Error()})
	return []domain.Send{{
		ID: fmt.Sprintf("retry-wake-%s-%d", t.agent.ID, t.agent.Epoch), To: domain.Address(t.agent.ID),
		Type: string(domain.KindWake), Body: payload, At: due, Trace: traceparent(ctx),
	}}
}

// unpark commits the step that returns a parked agent to service: the
// turn's first and only, which consumes the unpark messages, moves the
// status from parked to running and records an unpark ledger event
// (unparkEvent). The behavior does not run and the state is untouched.
func (t *turnRun) unpark(ctx context.Context, msgs []domain.Message) turnExit {
	ev, p := unparkEvent(msgs)
	err := t.commit(context.WithoutCancel(ctx), domain.StepCommit{
		AgentID: t.agent.ID, Epoch: t.agent.Epoch, Step: 1, Node: t.n.cfg.NodeID,
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs(msgs), Status: domain.AgentRunning,
			Send: []domain.Send{ev}, Done: true},
	})
	if err != nil {
		return exitOf(err)
	}
	t.log.InfoContext(ctx, "agent unparked", slog.String("by", p.By), slog.String("park_reason", p.Reason))
	if p.By == domain.UnparkByOperator && t.n.d.Unparked != nil {
		// an operator's word that something changed (a budget raised): the
		// composition releases what it holds off for the actor's app
		app, _, _, _ := domain.ParseDefinitionURN(t.agent.DefinitionURN)
		t.n.d.Unparked(ctx, app)
	}
	return exitFinal
}

// unparkEvent is the unpark ledger event of msgs (domain.UnparkPayload,
// from the first message), and its payload.
func unparkEvent(msgs []domain.Message) (domain.Send, domain.UnparkPayload) {
	var p domain.UnparkPayload
	_ = json.Unmarshal(msgs[0].Payload, &p)
	payload, _ := json.Marshal(p)
	return domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventUnpark, Body: payload}, p
}

// withUnpark folds the unpark of a resumed turn a stop cut (t.unparks) into
// the turn's first commit, whatever it is: the commit consumes the unpark
// messages (a step or checkpoint already does, with the batch; a crash
// marker, which consumes nothing else, takes them too), moves the agent
// from parked to running (unless it sets a status of its own) and records
// the unpark ledger event ahead of what it sends. So a resumed turn that
// crashes leaves a running agent whose next claim counts the failure.
func (t *turnRun) withUnpark(c domain.StepCommit) (domain.StepCommit, bool) {
	if len(t.unparks) == 0 {
		return c, false
	}
	consumed := slices.Clone(c.Out.Consumed)
	for _, m := range t.unparks {
		if !slices.Contains(consumed, m.Seq) {
			consumed = append(consumed, m.Seq)
		}
	}
	c.Out.Consumed = consumed
	ev, _ := unparkEvent(t.unparks)
	if c.Out.Status == "" {
		c.Out.Status = domain.AgentRunning
	}
	c.Out.Send = append([]domain.Send{ev}, c.Out.Send...)
	return c, true
}

// timedOut ends a turn the watchdog cancelled (reason: stalled or
// max_turn_duration). Under retry it records the end with a marker
// {reason: watchdog, watchdog: <reason>} and the turn ends
// watchdog: nothing renews the lease any more, it expires by TTL, and the
// next claim resumes from the last committed step (the resume counts
// toward lifetime.max_retries, so a turn that stalls every time parks).
// Under park a final step lands with an "error" outbox event {reason,
// step} and a park event. Either commit runs detached from
// the cancelled turn, bounded, so the store still sees it.
func (t *turnRun) timedOut(ctx context.Context, life domain.LifetimeConfig, step int, processed []int64, reason string) turnExit {
	t.log.WarnContext(ctx, "turn timed out", slog.Int(string(telemetry.KeyTurnStep), step), slog.String("reason", reason), slog.String("policy", string(life.OnCrash)))
	if life.OnCrash != domain.CrashPark {
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownCommitTimeout)
		defer cancel()
		p := domain.TurnCrashedPayload{Reason: domain.TurnEndWatchdog, Watchdog: reason, Policy: string(life.OnCrash)}
		if err := t.marker(mctx, step, p, nil); err != nil {
			return exitOf(err)
		}
		return ended(domain.TurnEndWatchdog)
	}
	cause := errors.New("turn stalled: no activity within the stall timeout")
	if reason == reasonTurnDuration {
		cause = errors.New("turn ran past max_turn_duration")
	}
	return t.park(ctx, life, step, processed, reason, reason, cause, false)
}

// deltaSink streams tokens to the agent's delta stream; nil for a child
// that is not exposed (its words go to its parent, not a reader). Every
// root streams: whoever opened the session may be tailing its entry.
func (t *turnRun) deltaSink() domain.DeltaSink {
	if t.agent.ParentID != "" && !domain.IsExposed(t.agent) {
		return nil
	}
	return &deltaSink{n: t.n, act: t.act, key: domain.DeltaStreamKey(t.agent.SessionID, t.agent.ID), epoch: strconv.FormatInt(t.agent.Epoch, 10)}
}

type deltaSink struct {
	n     *Node
	act   *activity
	key   domain.Key
	epoch string // the turn's epoch, on every fragment
}

func (s *deltaSink) Delta(ctx context.Context, text string) {
	s.append(ctx, map[string]string{domain.StreamFieldText: text, domain.StreamFieldEpoch: s.epoch})
}

// ToolProgress writes a tool's progress frame on the same stream: a kind
// and a payload where a token fragment has text, so a reader of the
// stream's text skips it and the tail delivers it as its own event.
func (s *deltaSink) ToolProgress(ctx context.Context, p domain.ToolProgress) {
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	s.append(ctx, map[string]string{domain.StreamFieldKind: domain.StreamKindToolProgress, domain.StreamFieldPayload: string(raw), domain.StreamFieldEpoch: s.epoch})
}

// append writes one entry, best-effort; it counts as activity.
func (s *deltaSink) append(ctx context.Context, fields map[string]string) {
	s.act.stamp()
	opts := domain.AppendOpts{MaxLen: s.n.cfg.DeltaMaxLen, TTL: s.n.cfg.StreamTTL}
	if _, err := s.n.d.Streams.AppendStream(ctx, s.key, nil, fields, opts, s.n.d.Clock.Now()); err != nil {
		s.n.d.Logger.DebugContext(ctx, "delta dropped", slog.Any("error", err))
	}
}

// seqs lists the inbox seqs of ms. A message with no seq (none the store
// handed out) is never in Processed.
func seqs(ms []domain.Message) []int64 {
	var out []int64
	for _, m := range ms {
		if m.Seq != 0 {
			out = append(out, m.Seq)
		}
	}
	return out
}

// peekBatch is what a claim would hand the agent right now: its due
// messages (a binding's deliveries among them, as any message).
// While a retry wake is pending (domain.RetryHolds) nothing is: the batch
// the provider park left unprocessed waits for the wake to come due, unless
// a boot or a terminate is due. It reads the whole inbox once for both, and
// returns it for the wake policy (ShouldClaim's inbox).
func (n *Node) peekBatch(ctx context.Context, a domain.Agent) (due, inbox []domain.Message, err error) {
	now := n.d.Clock.Now()
	inbox, err = n.inbox(ctx, a.ID, now)
	if err != nil {
		return nil, nil, err
	}
	if domain.RetryHolds(inbox, now) {
		// a retry wake is pending: the batch it re-delivers waits for it
		return nil, inbox, nil
	}
	due, err = n.dueBatch(ctx, a, inbox, now)
	return due, inbox, err
}

// dueBatch is the one place that assembles what is due for an agent at
// now: the messages of inbox that are due. peekBatch hands it PeekDue's
// rows; idleFor
// hands it the whole inbox it already read, so the hold's batch cut sees
// exactly the batch the wake policy sees.
func (n *Node) dueBatch(ctx context.Context, a domain.Agent, inbox []domain.Message, now time.Time) ([]domain.Message, error) {
	return dueOf(inbox, now), nil
}

// dueOf is the messages of inbox due at now, in inbox order (what PeekDue
// at now returns).
func dueOf(inbox []domain.Message, now time.Time) []domain.Message {
	var out []domain.Message
	for _, m := range inbox {
		if m.Due(now) {
			out = append(out, m)
		}
	}
	return out
}

// links builds span links to each message's producer trace when its
// trace_context parses as a W3C traceparent.
func links(ms []domain.Message) []trace.Link {
	var out []trace.Link
	for _, m := range ms {
		if m.TraceContext == "" {
			continue
		}
		sc := trace.SpanContextFromContext(traceparentContext(context.Background(), m.TraceContext))
		if !sc.IsValid() {
			continue
		}
		out = append(out, trace.Link{SpanContext: sc, Attributes: []attribute.KeyValue{
			telemetry.KeyMessageSeq.Int64(m.Seq), telemetry.KeyMessageKind.String(string(m.Kind)),
		}})
	}
	return out
}

// traceparentContext returns ctx carrying the remote span context parsed
// from a W3C traceparent; an unparseable value leaves ctx unchanged.
func traceparentContext(ctx context.Context, tp string) context.Context {
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": tp})
}

// traceparent renders the active span as a W3C traceparent, or "".
func traceparent(ctx context.Context) string {
	c := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, c)
	return c["traceparent"]
}

// closedToBehavior is whether the turn takes nothing more from the
// behavior's side: it has returned from its last step (sealed) or ended.
func (t *turnRun) closedToBehavior() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done || t.sealed
}

// retriedNow is a copy of the retry wakes the turn took, read under xmu,
// which drain's writes take.
func (t *turnRun) retriedNow() []domain.Message {
	t.xmu.Lock()
	defer t.xmu.Unlock()
	return slices.Clone(t.retried)
}

// retryNote is the domain.NoteRetry note of the highest retry wake among
// consumed (the seqs a step consumes), when it consumes one.
func (t *turnRun) retryNote(consumed []int64) (domain.Note, bool) {
	attempt := 0
	for _, m := range t.retriedNow() {
		if !slices.Contains(consumed, m.Seq) {
			continue
		}
		if p, ok := domain.IsRetryWake(m); ok && p.Attempt > attempt {
			attempt = p.Attempt
		}
	}
	if attempt == 0 {
		return domain.Note{}, false
	}
	return domain.RetryNote(attempt), true
}

// maxRetriesWords is the reason of a park for crashes with none left: the
// count since the turn's last progress, and, for the one cause a person
// can read at once (the model answering nothing), what the crash was.
func maxRetriesWords(last *domain.CrashCause, failures, max int) string {
	words := fmt.Sprintf("crashed %d times; no retries left (lifetime.max_retries = %d)", failures, max)
	if last != nil && last.Code == domain.CodeModelEmpty {
		return "the model returned empty completions; " + words
	}
	return words
}

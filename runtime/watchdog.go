package runtime

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Reasons the runtime records when it ends a turn. The watchdog's two are
// abort reasons; all of them are exit_reason values on a child's final
// step (model.md §7.2), derived by the runtime and never by the child.
const (
	reasonStalled          = "stalled"           // no activity within StallTimeout
	reasonTurnDuration     = "max_turn_duration" // the turn ran past MaxTurnDuration
	reasonCompleted        = "completed"         // the behavior's final step
	reasonMaxSteps         = "max_steps"         // the wake policy's step ceiling
	reasonProviderError    = "provider_error"    // the behavior failed with an "unavailable" error
	reasonTerminated       = "terminated"        // the crash policy parked any other behavior error
	reasonModelUnavailable = "model_unavailable" // every candidate was rate limited, out of budget or down, not one story; the turn ended with a retry wake
	reasonBudgetSpent      = "budget_spent"      // every candidate tried refused for a spent budget; parked with no retry wake (park reason only)
	reasonRateLimited      = "rate_limited"      // the endpoint rate limited with a wait it named; a wake after that wait, or paused past domain.RateLimitWakes (park reason only)
	reasonMaxRetries       = "max_retries"       // lifetime.max_retries crashes already; the runtime parked without running the behavior
	reasonRequestInvalid   = "request_invalid"   // the provider rejected the request as malformed; parked at once (park reason only)
	reasonInvalidReply     = "invalid_reply"     // a typed reply broke its schema past the declaration's retries; parked at once (park reason only)
	reasonCommitRefused    = "commit_refused"    // the store refused the turn's commit for good (a conflict or invalid commit, not retryable); parked at once (park reason only)
	reasonInvalid          = "invalid"           // the behavior failed with a req.invalid error that is not retryable (the bundle's own fault: no receive, an undeclared module); parked at once (park reason only)
	reasonBudgetExhausted  = "budget_exhausted"  // a crash once the session's pool was spent: the turn ended, not retried, the actor not parked
)

// activity is a turn's progress record: a generation counter and the clock
// reading of the last stamp. The watchdog samples both; an abort is bound
// to the sampled generation so progress that lands between the sample and
// the abort makes the abort decline.
type activity struct {
	clock domain.Clock

	mu      sync.Mutex
	gen     uint64
	ts      time.Time
	aborted string // reason, once the watchdog has cancelled the turn
	over    bool   // the turn has ended: no abort may land on it any more
}

func newActivity(clock domain.Clock) *activity {
	return &activity{clock: clock, ts: clock.Now()}
}

// stamp records progress now.
func (a *activity) stamp() {
	a.mu.Lock()
	a.gen++
	a.ts = a.clock.Now()
	a.mu.Unlock()
}

// sample returns the current generation and the time of the last stamp.
func (a *activity) sample() (uint64, time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gen, a.ts
}

// finish marks the turn over. Every later abort is declined, so a watchdog
// tick that races the turn's end never marks an idle resident stalled. The
// turn calls it before cancelling its context.
func (a *activity) finish() {
	a.mu.Lock()
	a.over = true
	a.mu.Unlock()
}

// finished reports whether the turn has ended.
func (a *activity) finished() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.over
}

// abort records reason iff the generation is still gen and the turn has not
// ended. False means progress landed since the sample, or the turn is over,
// and the abort is declined.
func (a *activity) abort(gen uint64, reason string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.over || a.gen != gen || a.aborted != "" {
		return false
	}
	a.aborted = reason
	return true
}

// force records reason regardless of activity (an absolute budget is not an
// inference). False when the turn was already aborted or has ended.
func (a *activity) force(reason string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.over || a.aborted != "" {
		return false
	}
	a.aborted = reason
	return true
}

// reason is the abort reason, or "" while the turn is live.
func (a *activity) reason() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.aborted
}

// watchdog cancels a turn that stalls (no activity for StallTimeout) or
// outlives MaxTurnDuration. It runs until ctx ends. Timers come from the
// TimerSource; time from the Clock. A stall abort is bound to the sampled
// activity generation; the budget abort is unconditional. On abort the
// turn's activity record says so, which is what stops the renewal
// (renewable): the lease expires by TTL and another node reclaims the agent
// through the unfinished-turn rule.
//
// The caller arms the first timer with armWatchdog before starting the
// goroutine, so the timer exists by the time the behavior runs; every
// re-arm happens here after a tick. (A timer armed only once the goroutine
// gets scheduled would be invisible to a TimerSource fired before then.)
func (t *turnRun) watchdog(ctx context.Context, r *resident, cancel context.CancelCauseFunc, start time.Time, timer <-chan time.Time) {
	n := t.n
	stall, budget := n.turnLimits()
	// whatever the way out (the turn's end, an abort, a finished turn), the
	// timer this instance last armed will never start a pass
	defer func() { n.loopGone(loopWatchdog, timer) }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer:
		}
		fired := timer
		// Both cases can be ready at once (a tick coinciding with the
		// turn's end) and select picks at random: a tick never aborts a
		// turn that has already finished.
		if ctx.Err() != nil || t.act.finished() {
			n.pass(loopWatchdog, fired)
			return
		}
		now := n.d.Clock.Now()
		if budget > 0 && now.Sub(start) >= budget {
			if t.act.force(reasonTurnDuration) {
				t.abortTurn(ctx, r, cancel, reasonTurnDuration, slog.Duration("max_turn_duration", budget))
			}
			n.pass(loopWatchdog, fired)
			return
		}
		gen, ts := t.act.sample()
		if now.Sub(ts) < stall {
			timer = t.armWatchdog(start)
			n.pass(loopWatchdog, fired)
			continue
		}
		if n.hooks.stallSampled != nil {
			n.hooks.stallSampled(r.id)
		}
		if !t.act.abort(gen, reasonStalled) {
			if t.act.finished() {
				n.pass(loopWatchdog, fired)
				return // the turn ended after the sample
			}
			t.log.InfoContext(ctx, "stall abort declined; activity landed after the sample")
			timer = t.armWatchdog(start)
			n.pass(loopWatchdog, fired)
			continue
		}
		t.abortTurn(ctx, r, cancel, reasonStalled, slog.Duration("stall_timeout", stall), slog.Time("last_activity", ts))
		n.pass(loopWatchdog, fired)
		return
	}
}

// armWatchdog arms the next watchdog tick: at the stall deadline measured
// from the last activity, or at the turn budget measured from start,
// whichever is sooner.
func (t *turnRun) armWatchdog(start time.Time) <-chan time.Time {
	n := t.n
	stall, budget := n.turnLimits()
	now := n.d.Clock.Now()
	_, ts := t.act.sample()
	wait := stall - now.Sub(ts)
	if budget > 0 {
		if left := budget - now.Sub(start); left < wait {
			wait = left
		}
	}
	if wait <= 0 {
		wait = time.Nanosecond // never a hot loop; re-sample on the next tick
	}
	return n.loopTimer(loopWatchdog, wait)
}

// abortTurn cancels the turn context; the abort reason is already on the
// activity record (abort, force), so the renewal passes the lease over.
func (t *turnRun) abortTurn(ctx context.Context, _ *resident, cancel context.CancelCauseFunc, reason string, attrs ...slog.Attr) {
	args := []any{slog.String("reason", reason), slog.Int(string(telemetry.KeyTurnStep), t.currentStep())}
	for _, a := range attrs {
		args = append(args, a)
	}
	t.log.WarnContext(ctx, "turn aborted by the runtime; lease left to expire", args...)
	cancel(errWatchdogAbort)
}

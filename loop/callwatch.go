package loop

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// errCallTimeout is the cancel cause of a call that ran past
// model.strategy.call_timeout.
var errCallTimeout = errors.New("the model call ran past model.strategy.call_timeout")

// callLimit is the bound on one call as a whole: the policy's, or the
// default for a policy that states none.
func callLimit(policy domain.ModelPolicy) time.Duration {
	if d := policy.Strategy.CallTimeout; d > 0 {
		return d
	}
	return domain.DefaultCallTimeout
}

// watchCall is the gateway's start and end of one model call, which every
// caller of the model goes through (the loop's call, the typed reply, a
// compaction, a mock tool, ctx.llm.text): the call in flight is the turn's
// activity, and it has a deadline of its own.
//
//   - Activity: the turn is stamped when the call starts and ends and every
//     domain.ModelCallHeartbeat in between, on the engine's timers, so the
//     stall watchdog and the lease renewal both see a turn that waits on a
//     provider which says nothing until its whole answer is ready (a
//     non-streamed call). The turn's own end bounds it: a call that never
//     returns is cut by model.strategy.call_timeout, and the turn by its duration limit.
//   - Deadline: past model.strategy.call_timeout the returned context is cancelled
//     with errCallTimeout; callTimedOut turns what the call returns into
//     domain.CodeModelTimeout. Nothing is added to a provider: one deadline,
//     the gateway's, bounds them all.
//
// activity is the turn's (domain.Activation.MarkActive; nil when the caller
// is not a turn). timedOut says the deadline ended the call (the parent
// context's own end outranks it); end releases the watch, once.
func (e *Engine) watchCall(ctx context.Context, policy domain.ModelPolicy, activity func()) (wctx context.Context, timedOut func() bool, end func()) {
	if activity == nil {
		activity = func() {}
	}
	wctx, cancel := context.WithCancelCause(ctx)
	activity()
	limit := e.cfg.CallTimers.After(callLimit(policy))
	// the first beat is armed here, before the goroutine starts, and each
	// next one right after its stamp: so a beat is armed whenever the call is
	// in flight, and a TimerSource fired before the goroutine is scheduled
	// still holds it (the runtime's watchdog arms its first tick the same way)
	beat := e.cfg.CallTimers.After(domain.ModelCallHeartbeat)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-beat:
				activity()
				beat = e.cfg.CallTimers.After(domain.ModelCallHeartbeat)
			case <-limit:
				cancel(errCallTimeout)
				return
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	timedOut = func() bool { return errors.Is(context.Cause(wctx), errCallTimeout) && ctx.Err() == nil }
	var once sync.Once
	end = func() {
		once.Do(func() {
			close(stop)
			<-done
			cancel(nil)
			activity()
		})
	}
	return wctx, timedOut, end
}

// callTimedOut is the failure of a call the deadline ended: retryable and
// unavailable, the same path as a model that does not answer.
func callTimedOut(policy domain.ModelPolicy) error {
	return domain.New(domain.CodeModelTimeout, fmt.Sprintf("the model did not answer within model.strategy.call_timeout (%s); the turn will be tried again", callLimit(policy))).WithRetryable(true)
}

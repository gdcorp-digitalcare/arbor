package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// Retry on a tool (domain.ToolRetry, docs/2026-10-04-design-agent.md "Retry on a
// tool"): the attempts happen here, inside the one recorded call, before
// anything of it is journaled. A crash between attempts journals nothing
// of the call, so a re-run makes it again from its first attempt, as it
// would a call that had not finished. The agent's retry (a parked turn
// woken later, domain.RetryPayload) is a different thing: a new turn, not
// a call trying again within its own.

// invoked is what invoke came to: the handle of the attempt that is the
// call's (the last), what it returned, how long the call took in all, and
// its attempts when it made more than one.
type invoked struct {
	call     *callHandle
	raw      json.RawMessage
	err      error
	took     time.Duration
	attempts []domain.ToolAttempt
	// model is the response of the model call that answered a mock tool
	// (mock.go), its exchange's ref, and the mark on the result
	// (domain.ItemMeta.Intercepted); nil and empty for a handler's call.
	model    *model.Response
	exchange string
	answered string
}

// errToolDeadline is the cause a retry's deadline cancels its attempts
// with.
var errToolDeadline = errors.New("the tool's retry deadline passed")

// invoke makes the call: once, or, when the tool declares a retry, again
// after each failure that is a retryable domain.Error, waiting the backoff
// on the engine's timers, until an attempt succeeds, the attempts run out,
// or the next attempt would begin past the deadline. The deadline bounds
// every attempt together: it cancels the attempt in flight when it passes,
// and that attempt fails with domain.CodeToolDeadline. Each attempt has
// its own handle and staging: what a failed attempt recorded or staged is
// dropped, its changes to the agent's state and the journal's placeholder
// undone, and the code it was handed to told (domain.DroppableCall), before
// the next attempt runs; what it reported it cost carries over to the next.
// st is the call's own bucket, never nil (every runTool caller hands one),
// so a failed attempt's events and sends are always its own to drop.
func (r *run) invoke(ctx context.Context, st *effects, tool domain.LoopTool, c domain.Item, args json.RawMessage) invoked {
	progress := r.progress(ctx, c) // one coalescing for the whole call
	handle := func(stage *effects) *callHandle { return r.newHandle(c, stage, progress) }
	clock := r.e.cfg.Clock
	began := clock.Now()
	if tool.Retry == nil {
		h := handle(st)
		raw, err := tool.Call(ctx, h, args)
		return invoked{call: h, raw: raw, err: err, took: clock.Now().Sub(began)}
	}

	retry := tool.Retry.WithDefaults()
	deadline := began.Add(retry.Deadline.D())
	dctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	due := r.e.cfg.Timers.After(retry.Deadline.D()) // armed before the first attempt runs
	go func() {
		select {
		case <-due:
			cancel(errToolDeadline)
		case <-dctx.Done():
		}
	}()

	var attempts []domain.ToolAttempt
	var kept []domain.LedgerEventInput // the failed attempts' exchange events, marked
	jitter := r.random("tool", c.CallID, "backoff")
	var carried *domain.Cost
	var counted domain.Meter
	for n := 1; ; n++ {
		var fx effects
		h := handle(&fx)
		if carried != nil {
			h.ReportCost(*carried)
		}
		if len(counted) > 0 {
			h.Count(counted)
		}
		for _, e := range kept {
			_ = h.RecordEvent(e.Kind, e.Payload)
		}
		at := clock.Now()
		actx, span := r.e.cfg.Tracer.Start(dctx, telemetry.SpanToolAttempt, trace.WithAttributes(append(r.facets(),
			telemetry.KeyToolName.String(c.Name), telemetry.KeyToolCallID.String(c.CallID), telemetry.KeyToolAttempt.Int(n))...))
		raw, err := tool.Call(actx, h, args)
		took := clock.Now().Sub(at)
		r.req.Turn.MarkActive()
		_, held := domain.AsHold(err)
		if err != nil && !held && ctx.Err() == nil && errors.Is(context.Cause(dctx), errToolDeadline) {
			err = domain.New(domain.CodeToolDeadline, fmt.Sprintf("%s did not finish within its retry's deadline of %s", c.Name, retry.Deadline.D())).WithRetryable(true)
		}
		a := domain.ToolAttempt{N: n, At: at, DurationMS: took.Milliseconds()}
		if err != nil && !held {
			if de := domain.As(err); de != nil {
				a.Code, a.Reason, a.Retryable = de.Code, de.Reason, de.Retryable
			} else {
				a.Code, a.Reason = domain.CodeOf(err), err.Error()
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, a.Code)
			span.SetAttributes(telemetry.KeyErrorType.String(a.Code))
		}
		span.End()
		attempts = append(attempts, a)
		last := err == nil || held || ctx.Err() != nil || !a.Retryable || n >= retry.Attempts || dctx.Err() != nil
		wait := time.Duration(0)
		if !last {
			wait = jittered(retry.BackoffBefore(n+1), jitter)
		}
		if !last && !clock.Now().Add(wait).Before(deadline) {
			last = true // the next attempt would begin past the deadline
		}
		if !last && !r.backoff(dctx, wait) {
			last = true // the deadline passed while it waited, or the turn was cut
		}
		if !last {
			// another attempt follows: this one is dropped first, so the next
			// finds the run as this one did
			kept = append(kept, failedExchanges(h.Events(), n)...)
			h.drop()
		}
		if last {
			*st = fx
			if len(attempts) < 2 {
				attempts = nil
			}
			return invoked{call: h, raw: raw, err: err, took: clock.Now().Sub(began), attempts: attempts}
		}
		for _, e := range h.Rejected() {
			r.log.WarnContext(ctx, "tool event refused; it is not recorded", slog.String("tool", c.Name), slog.Any("error", e))
		}
		if cost, ok := h.Cost(); ok {
			carried = &cost
		}
		counted = h.Counted()
	}
}

// newHandle is a handle for call c: what the code it is handed to records,
// reports, draws and stages goes through it (an attempt of the handler, a
// hook around it). progress is the call's coalescing of its progress
// frames (r.progress); an approved call's handle carries its approval.
func (r *run) newHandle(c domain.Item, stage *effects, progress func(string)) *callHandle {
	h := &callHandle{ToolCallRecorder: domain.NewToolCallRecorder(c.CallID), stage: stage, run: r}
	h.Ref, h.Rand = domain.RefOf(r.agent), r.random("tool", c.CallID) // the session's seeded source when it carries a seed
	h.OnProgress, h.Approval = progress, r.approvalOf(c)
	return h
}

// backoff waits d on the engine's timers, in pieces of at most
// domain.ToolRetryHeartbeat, telling the stall watchdog after each that
// the turn is busy. False: ctx ended first.
func (r *run) backoff(ctx context.Context, d time.Duration) bool {
	for d > 0 {
		piece := min(d, domain.ToolRetryHeartbeat)
		select {
		case <-r.e.cfg.Timers.After(piece):
		case <-ctx.Done():
			return false
		}
		d -= piece
		r.req.Turn.MarkActive()
	}
	return true
}

// jittered is the backoff base with equal jitter: half of it and a uniform
// draw of the other half, so the wait lies in [base/2, base]. Equal rather
// than full jitter keeps a floor, so a tool that is rate limited or
// restarting is never hit again at once, while callers that failed together
// still spread. The draw is the injected randomness's: the same seed waits
// the same.
func jittered(base time.Duration, rnd domain.Random) time.Duration {
	half := base / 2
	if half <= 0 {
		return base
	}
	return half + time.Duration(rnd.Intn(int(base-half)+1))
}

// failedExchanges are the events of a failed attempt n that a module
// recorded as its exchange ("<module>.exchange"), each marked
// "failed_attempt": n so a reader does not take it for the successful
// attempt's. The attempt's other events go with it. One already marked is
// a failed attempt's carried into this one, and is not taken twice.
func failedExchanges(events []domain.LedgerEventInput, n int) []domain.LedgerEventInput {
	var out []domain.LedgerEventInput
	for _, e := range events {
		if !strings.HasSuffix(e.Kind, ".exchange") {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(e.Payload, &obj) != nil || obj == nil {
			continue
		}
		if _, carried := obj["failed_attempt"]; carried {
			continue
		}
		obj["failed_attempt"], _ = json.Marshal(n)
		marked, err := json.Marshal(obj)
		if err != nil {
			continue
		}
		out = append(out, domain.LedgerEventInput{Kind: e.Kind, Payload: marked})
	}
	return out
}

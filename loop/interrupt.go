package loop

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// Interrupt escalation (model.md §7.2a): what a message that becomes due
// while the turn runs does to it, by the wake module's onNewMessage.
//
//   - steer: nothing is cancelled; the message is merged at the next step
//     boundary (Activation.Drain before the next model call).
//   - redirect: the model call in flight is cancelled (nothing of it is
//     journaled), the message is drained and the call is made again with
//     it. A signal while tools run is left for the boundary (steer); past
//     the per-turn cap every signal is.
//   - interrupt: the model call or the running tools are cancelled and the
//     turn ends with exit interrupted; the message, never drained, starts
//     the next turn. While the agent has live children it is steer.
//
// The runtime signals through Activation.Interrupts; watch turns a signal
// into the cancellation of one phase (a model call, or one response's tool
// calls) with a cause the phase's caller reads back.

var (
	errRedirect  = errors.New("redirected: a new message arrived while the model call was in flight")
	errInterrupt = errors.New("interrupted: a new message arrived")
)

// escalation is the turn's new-message policy as the engine applies it.
type escalation struct {
	policy    domain.NewMessagePolicy
	cap       int
	signals   <-chan domain.Interrupt
	redirects int  // made this turn; the main goroutine's (watch hands over at stop)
	capped    bool // the cap was put on the record

	mu    sync.Mutex
	heard map[int64]bool // inbox seqs the loop consumed: a late signal for one is stale

	// hit is the signal that ended the turn (interrupt); carry is the cost
	// record of cancelled calls, committed with the next checkpoint.
	hit   *domain.Interrupt
	carry domain.Meter
}

// newEscalation reads the agent's wake module. Without a signal channel
// (steer, or a host that is not the runtime) nothing escalates.
func newEscalation(tc domain.Activation) *escalation {
	wake, _ := domain.WakeOf(tc.Agent)
	e := &escalation{policy: wake.NewMessage(), cap: wake.RedirectCap(), signals: tc.Interrupts, heard: map[int64]bool{}}
	if e.signals == nil {
		e.policy = domain.OnNewMessageSteer
	}
	return e
}

// hear records the inbox seqs the loop consumed.
func (e *escalation) hear(msgs []domain.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, m := range msgs {
		if m.Seq != 0 {
			e.heard[m.Seq] = true
		}
	}
}

func (e *escalation) wasHeard(seq int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.heard[seq]
}

// flush empties a pending signal, reporting whether there was one: at a
// step boundary there is nothing in flight to cancel, so what it is about
// is merged by the boundary's drain.
func (e *escalation) flush() bool {
	if e.signals == nil {
		return false
	}
	select {
	case <-e.signals:
		return true
	default:
		return false
	}
}

// takeCarry returns the cancelled calls' cost record and clears it.
func (e *escalation) takeCarry() domain.Meter {
	c := e.carry
	e.carry = nil
	return c
}

// watch runs one phase under a ctx a signal may cancel: a model call
// (tools false: redirect or interrupt) or one response's tool calls (tools
// true: interrupt only; a redirect never kills a tool). spawning says a call
// of the response may stage a spawn, which counts as a live child. stop ends
// the watch and returns the signal that cancelled the phase and the cause
// (errRedirect, errInterrupt), or nil, nil. Call stop exactly once.
func (r *run) watch(ctx context.Context, tools, spawning bool) (context.Context, func() (*domain.Interrupt, error)) {
	e := r.esc
	if e.policy == domain.OnNewMessageSteer || (tools && e.policy != domain.OnNewMessageInterrupt) {
		return ctx, func() (*domain.Interrupt, error) { return nil, nil }
	}
	cctx, cancel := context.WithCancelCause(ctx)
	done, finished := make(chan struct{}), make(chan struct{})
	var hit *domain.Interrupt
	var cause error
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case <-cctx.Done():
				return
			case in := <-e.signals:
				if c := r.escalate(cctx, in, tools, spawning); c != nil {
					hit, cause = &in, c
					cancel(c)
					return
				}
			}
		}
	}()
	return cctx, func() (*domain.Interrupt, error) {
		close(done)
		<-finished
		cancel(nil) // the phase is over; a cause set above stays
		return hit, cause
	}
}

// escalate decides one signal: the cause to cancel the phase with, or nil
// when the message waits for the boundary (steer).
func (r *run) escalate(ctx context.Context, in domain.Interrupt, tools, spawning bool) error {
	e := r.esc
	if e.wasHeard(in.Seq) {
		return nil // merged already: the signal is stale
	}
	switch e.policy {
	case domain.OnNewMessageRedirect:
		if tools {
			return nil
		}
		if e.redirects >= e.cap {
			if !e.capped {
				e.capped = true
				r.b.audit(map[string]any{"event": "redirect.capped", "seq": in.Seq, "max_redirects": e.cap})
				r.log.InfoContext(ctx, "redirect cap reached; new messages steer", slog.Int("max_redirects", e.cap))
			}
			return nil
		}
		return errRedirect
	case domain.OnNewMessageInterrupt:
		if live := r.liveChildren(ctx, spawning); live > 0 {
			r.b.audit(map[string]any{"event": "interrupt.degraded", "seq": in.Seq, "live_children": live})
			r.log.InfoContext(ctx, "interrupt degraded to steer: children are live", slog.Int("live_children", live))
			return nil
		}
		return errInterrupt
	}
	return nil
}

// liveChildren counts the agent's children that are live: spawned this
// turn (committed with their call's checkpoint, staged, or possibly being
// staged by a running call), or committed and not closed. Ending the turn while one runs would orphan its report,
// so an interrupt then degrades to steer. A store that cannot answer counts
// as one: degrading is the safe side.
func (r *run) liveChildren(ctx context.Context, spawning bool) int {
	r.b.mu.Lock()
	ids := map[string]bool{}
	for _, id := range r.kids.spawned { // this turn's: committed with their call, or staged
		ids[id] = true
	}
	r.b.mu.Unlock()
	extra := 0
	if spawning {
		extra++
	}
	if r.e.cfg.Agents == nil {
		return len(ids) + extra
	}
	agents, err := r.e.cfg.Agents.ListAgents(context.WithoutCancel(ctx), r.agent.SessionID)
	if err != nil {
		r.log.WarnContext(ctx, "list agents failed; children counted live", slog.Any("error", err))
		return len(ids) + extra + 1
	}
	for _, a := range agents {
		if a.ParentID == r.agent.ID && a.Status != domain.AgentClosed {
			ids[a.ID] = true
		}
	}
	return len(ids) + extra
}

// cut records a model call a signal cancelled: what streamed is retracted
// (reason redirected or interrupted), and the attempt is a cost record of
// its own, "<model> (redirected)" or "<model> (interrupted)", unpriced: the
// provider bills a cancelled stream, but it never says what for. The
// record rides the next checkpoint.
func (r *run) cut(ctx context.Context, cause error, served string, streamed string) {
	reason := "redirected"
	if errors.Is(cause, errInterrupt) {
		reason = "interrupted"
	}
	if streamed != "" {
		r.retract(ctx, &model.Retract{Text: streamed, Reason: reason}, streamed)
	}
	cost := domain.ModelMeter(domain.Usage{}, domain.Unpriced())
	r.log.InfoContext(ctx, "model call cut", slog.String("call", served+" ("+reason+")"), slog.String("exchange", r.gen.exchange),
		slog.String(string(telemetry.KeyModelProvider), r.gen.provider))
	r.b.res.Meter = r.b.res.Meter.Plus(cost)
	r.esc.carry = domain.MergeMeters(r.esc.carry, cost)
	// named on the step's calls beside the meter it adds to: a cost
	// record of its own, the loop's note (domain.StepCallsOf)
	r.b.stageEvent(domain.LedgerEventCostCall, domain.CostCall{Kind: domain.CostKindLLM, Name: served + " (" + reason + ")", Cost: domain.Unpriced(), Exchange: r.gen.exchange})
}

// redirect follows a cancelled call: the new messages are drained and
// consumed, and the redirect is on the record (a ledger event that commits
// with the call made again, and the audit).
func (r *run) redirect(ctx context.Context, in *domain.Interrupt, call int) {
	r.esc.redirects++
	var msgs []domain.Message
	if r.req.Turn.Drain != nil {
		r.esc.flush()
		msgs = r.dropStaleJoinWakes(r.req.Turn.Drain(ctx))
	}
	r.consume(ctx, msgs)
	r.b.stageEvent(domain.LedgerEventRedirect, map[string]any{"seq": in.Seq, "call": call})
	r.b.audit(map[string]any{"event": "model.redirected", "seq": in.Seq, "call": call, "merged": len(msgs), "redirects": r.esc.redirects})
	r.log.InfoContext(ctx, "model call redirected by a new message", slog.Int64("seq", in.Seq), slog.Int("call", call), slog.Int("redirects", r.esc.redirects))
}

// interrupted ends a turn a new message interrupted: what it consumed and
// did not journal yet (the user items of a cancelled call) is journaled
// with the cancelled call's cost record, the interrupt is on the record,
// and the turn's final step commits exit interrupted with no reply. The
// message itself was never drained: it starts the next turn.
func (r *run) interrupted(ctx context.Context) (domain.LoopResult, error) {
	in := r.esc.hit
	r.b.stageEvent(domain.LedgerEventInterrupt, map[string]any{"seq": in.Seq})
	r.b.audit(map[string]any{"event": "turn.interrupted", "seq": in.Seq, "kind": in.Kind})
	r.log.InfoContext(ctx, "turn interrupted by a new message", slog.Int64("seq", in.Seq), slog.String("kind", string(in.Kind)))
	if carry := r.esc.takeCarry(); len(r.conv.pending) > 0 || carry != nil {
		if err := r.checkpointCost(ctx, r.conv.pending, false, carry); err != nil {
			return domain.LoopResult{}, err
		}
		r.conv.pending = nil
	}
	return r.finish(domain.ExitInterrupted, ""), nil
}

// cutCall is the error of a model call a signal cancelled: the signal, the
// cause (errRedirect, errInterrupt), the candidate it was with, and what
// had streamed of it.
type cutCall struct {
	in       *domain.Interrupt
	cause    error
	served   string
	streamed string
}

func (c *cutCall) Error() string { return c.cause.Error() }
func (c *cutCall) Unwrap() error { return c.cause }

// interruptedOutcome is the result of a tool call an interrupt cancelled:
// an error the model sees next turn, so the journal stays call/result
// paired. It is not a failure of the tool (the repeat guard ignores it), and
// what the call staged is dropped with it.
func interruptedOutcome(name string) outcome {
	cost := domain.Unpriced()
	return outcome{raw: mustJSON(map[string]string{"error": domain.InterruptedResult}), cost: &cost, meter: domain.ToolMeter(cost)}
}

// modelDrain merges what arrived at the step boundary (a before-model
// stage). A new message's signal pending at a boundary is stale: nothing is
// in flight, so the drain merges what it was about. Before the first call
// only a pending signal drains (the batch is the rest).
func modelDrain(ctx context.Context, r *run, call int) decision {
	if pending := r.esc.flush(); (call > 1 || pending) && r.req.Turn.Drain != nil {
		r.consume(ctx, r.dropStaleJoinWakes(r.req.Turn.Drain(ctx)))
	}
	return decision{}
}

// replyInterrupted ends a turn whose model call a new message interrupted
// (an after-reply stage).
func replyInterrupted(ctx context.Context, r *run, rep *reply) decision {
	if errors.Is(rep.err, errInterrupt) {
		return endedWith(r.interrupted(ctx))
	}
	return decision{}
}

// replyToolsInterrupted ends a turn whose tool calls a new message
// cancelled (an after-reply stage).
func replyToolsInterrupted(ctx context.Context, r *run, _ *reply) decision {
	if r.esc.hit != nil {
		return endedWith(r.interrupted(ctx))
	}
	return decision{}
}

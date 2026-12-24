package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Held calls (model.md §7.3c, domain/held.go). A call ends in a status:
// completed, failed, or held, waiting on approval, the client, or external
// work. How a call comes to be held:
//
//   - approval, declared (the tool's NeedsApproval, a guardrail's approve):
//     the call does not run. The calls before it run as usual; it and every
//     call after it wait, journaled (with the response) and unanswered. Two
//     such calls in one response are asked one at a time.
//   - client (LoopTool.RunsOnClient): the call never runs here; it is held
//     beside the calls that do run, like a tool that runs elsewhere.
//   - asked at run time: the tool ran and returned a domain.Hold
//     (ToolCall.NeedsApproval: approval; ToolCall.Pending: external). Its
//     siblings ran beside it; their results are journaled, it is not.
//
// Every held call of the response is asked at once. The step is the turn's
// final one and commits the holds: the record under state.held, one
// call_waiting outbox signal per call, a ledger event per call
// (approval_requested, or call_requested {reason}), and a timeout wake per
// call, with the results of the calls that ran (model.md §7.2 "The step is
// the only unit"). A lost final step leaves the calls unanswered, and the
// resume rule holds a declared one again.
//
// Waiting is the loop's (docs/2026-10-04-design-agent.md decision 1): the kernel wakes
// the agent for whatever arrives, and every batch that does not complete
// the record (domain.HoldState.Completes: every held call answered or timed
// out, by this batch or an answer an earlier pass recorded) passes: the
// answers it brought are recorded in the state (HoldState.Answers), the
// messages it brought wait as items (HoldState.Items), and the turn ends
// without a model call. What a turn needs, then, is every call of the
// record, as before: an answer to one call of two resumes nothing.
//
// The answering turn (the batch completes the record) applies every answer
// before the model runs: the answers that are results
// (a denial, a timeout, a client's result, an external completion or
// failure) are journaled together in one commit, which also commits the
// decisions; an approved call then runs (again, for a tool that asked: its
// handle's Approved() is true) with the calls that waited after it. A later
// call that needs approval in turn holds the replay there and asks.

// holdTurn is the turn's held calls: the record as of now (under the
// builder's mu), whether this turn changed it, and how the calls answered
// this turn were decided.
type holdTurn struct {
	held    *domain.HoldState
	changed bool
	decided map[string]callDecision
	// resumed: the answering turn crashed after its decisions committed,
	// and this turn resumes the calls they left in flight; an answer or a
	// timeout wake in its batch is stale (answerHeld)
	resumed bool
}

// callDecision is how a held call was answered.
type callDecision struct {
	// run: approved, the call runs (approval carries who said so).
	run      bool
	approval *domain.CallApproval
	// result is the result the model reads when it does not run; failed
	// says it is an error (a denial, a timeout, a failure), not an answer
	// in the handler's place.
	result json.RawMessage
	failed bool
	// metric is the refusal outcome to count (telemetry.ToolDenied), or "".
	metric string
	// reconnected: a connection's hold answered (the callback): the call
	// runs again, with no approval on its handle.
	reconnected bool
	// rerun: an interrupted call approved to run again (HeldCall.Interrupted):
	// it runs under its call id. Its handle carries the approval (approval)
	// only when an operator or a service said yes (CallAnswer.ByPrivileged):
	// else a handler that gates on ctx.needsApproval asks for its own audience.
	rerun bool
	// asIs: the result is the loop's, not an answer in the handler's place:
	// the tool's hooks and output schema do not shape it.
	asIs bool
	// interrupted: the decision of an interrupted call's approval (the
	// resume rule's ask), whatever it was
	interrupted bool
}

// approvalTimeout is the engine's, or the default.
func (e *Engine) approvalTimeout() time.Duration {
	if e.cfg.ApprovalTimeout > 0 {
		return e.cfg.ApprovalTimeout
	}
	return domain.DefaultApprovalTimeout
}

// journaledRun reports whether journal holds run, in order and adjacent
// (each item as it is journaled: JSON-equal). An empty run is never
// journaled.
func journaledRun(journal, run []domain.Item) bool {
	if len(run) == 0 || len(run) > len(journal) {
		return false
	}
	want := make([]string, len(run))
	for i, it := range run {
		want[i] = string(mustJSON(it))
	}
	for at := 0; at+len(run) <= len(journal); at++ {
		k := 0
		for k < len(run) && string(mustJSON(journal[at+k])) == want[k] {
			k++
		}
		if k == len(run) {
			return true
		}
	}
	return false
}

// answerHeld settles the held calls from the batch before anything else of
// the turn runs. resolved: the batch answered them and the waiting calls
// were replayed (stop: one of them ended the turn, a further hold among
// them). waiting: the batch does not complete the record (it answers some
// of the calls, or none): what it answered is recorded and the turn passes.
// Neither: no call was held, or a crash consumed the answers after
// the decisions committed, in which case the record is cleared and the
// ordinary resume rule answers the calls left in flight.
func (r *run) answerHeld(ctx context.Context, batch []domain.Message) (resolved, waiting, stop bool, err error) {
	hs, ok := domain.HeldOf(r.b.state)
	if !ok {
		return false, false, false, nil
	}
	// the steps since the calls were held: the resumed epoch's, and any
	// final step after the decision that left the record as it was (a
	// park, H26); the resumed epoch's alone without a ledger to read
	since := r.conv.resumeSteps
	if reader := r.ledger(); reader != nil {
		if since, err = domain.StepsSinceHeld(ctx, reader, r.agent.ID, hs); err != nil {
			return false, false, false, fmt.Errorf("loop: read the steps since the calls were held: %w", err)
		}
	}
	decidedBefore := false
	journaled := domain.DecidedCalls(since)
	for _, c := range hs.Calls {
		decidedBefore = decidedBefore || journaled[c.CallID]
	}
	if decidedBefore {
		// The answering turn crashed after its decisions committed (the
		// answers are processed), or the turn that resumed it parked: what
		// it left unanswered is in flight. Every answer that is a result
		// committed with the decisions, so a call of the record still
		// unanswered was approved: resume runs it under the resume rule,
		// never asks again. The journal since the hold says so (its
		// decision notes, domain.DecidedCalls), and only it: a resumed
		// epoch with no decision journaled (a pass that crashed, H25)
		// decided nothing, whatever its batch holds. The journal wins over
		// the batch: an answer the door accepted while the decision was
		// committed and the final step was not (H6) decides nothing again.
		// It is consumed with the batch and dropped as stale.
		for _, m := range batch {
			if isHeldMessage(m) {
				r.b.audit(map[string]any{"event": "approval.stale", "seq": m.Seq})
			}
		}
		r.hold.resumed = true
		r.hold.held = &domain.HoldState{Items: hs.Items}
		r.log.WarnContext(ctx, "held calls: the answering turn crashed; the waiting calls resume as in flight", slog.Int("calls", len(hs.Calls)))
		r.hold.decided = map[string]callDecision{}
		for _, c := range hs.Calls {
			r.b.withdraw(c.Wake) // the record is gone: its timeouts could only arrive stale
			r.b.audit(map[string]any{"event": "approval.resumed", "call_id": c.CallID})
			if c.Reason == domain.HoldApproval {
				r.hold.decided[c.CallID] = callDecision{run: true}
			}
		}
		// the messages that waited with the record, unless the answering
		// turn journaled them before it crashed (they commit together, in
		// one checkpoint: all of them or none)
		if !journaledRun(journalItems(since), hs.Items) {
			r.conv.pending = append(r.conv.pending, hs.Items...)
		}
		r.clearHeld()
		return false, false, false, nil
	}
	if !hs.Completes(batch) {
		// The batch does not complete the record: the turn passes. What it
		// answered is recorded; what else it brought waits with the record
		// (heldState); the model is not called.
		held := hs
		held.Answers = append([]domain.HeldAnswer(nil), hs.Answers...)
		for _, m := range batch {
			if !domain.IsHeldCallMessage(m) {
				continue
			}
			for _, c := range hs.Calls {
				if domain.ResolvesCall(c.CallID, m) {
					held.Answers = append(held.Answers, domain.AnswerOf(m))
					r.b.withdraw(c.Wake) // answered: its timeout could only arrive stale
					r.b.audit(map[string]any{"event": "held.recorded", "call_id": c.CallID, "seq": m.Seq})
					break
				}
			}
		}
		r.log.InfoContext(ctx, "held calls: the batch does not answer every call; the turn passes", slog.Int("calls", len(hs.Calls)), slog.Int("answers", len(held.Answers)))
		r.b.mu.Lock()
		r.hold.held, r.hold.changed = &held, len(held.Answers) != len(hs.Answers)
		r.b.mu.Unlock()
		return false, true, false, nil
	}
	r.hold.held = &domain.HoldState{Items: hs.Items}
	// the answers an earlier pass recorded come first: they arrived first
	answers := make([]domain.Message, 0, len(hs.Answers)+len(batch))
	for _, a := range hs.Answers {
		answers = append(answers, a.Message())
	}
	answers = append(answers, batch...)
	decided := map[string]callDecision{}
	var remaining []domain.HeldCall
	var settles []domain.Send // the calls settled, committed with the decisions
	var stale []string        // their timeout wakes, withdrawn with the decisions
	for _, c := range hs.Calls {
		d, event, payload, ok := r.decide(c, answers)
		if !ok {
			remaining = append(remaining, c)
			continue
		}
		decided[c.CallID] = d
		if c.Wake != "" {
			stale = append(stale, c.Wake)
		}
		r.b.stageEvent(event, payload)
		// call_waiting's counterpart on the outbox: the call is settled, a
		// fact a client reads, whoever answered it
		settled := map[string]any{"call_id": c.CallID, "tool": c.Tool, "reason": string(c.Reason), "agent_id": r.agent.ID, "settled": domain.CallSettlement(event)}
		if by, _ := payload["by"].(string); by != "" && domain.CallSettlement(event) != domain.CallSettledTimedOut {
			// who answered, as the decision journals it (a reader who does
			// not read the ledger is not told: domain.Caller.OutboxPayload)
			settled["by"] = by
		}
		if c.To != nil {
			settled["to"] = c.To
		}
		settles = append(settles, domain.Send{To: domain.ToOutside, Type: domain.OutboxCallSettled, Body: mustJSON(settled)})
		r.log.InfoContext(ctx, "held call answered", slog.String("call", c.CallID), slog.String("tool", c.Tool), slog.String("reason", string(c.Reason)), slog.String("decision", event))
	}
	r.b.mu.Lock()
	r.hold.held.Calls, r.hold.changed = remaining, true
	if len(remaining) == 0 {
		// What waited with the record reaches the model after every call is
		// answered (r.conv.pending follows the journal in every request).
		r.conv.pending = append(r.conv.pending, r.hold.held.Items...)
		r.hold.held = nil
	}
	r.b.mu.Unlock()
	r.hold.decided = decided

	// The answers that are results commit together, with the decisions:
	// a crash after this commit leaves only approved calls unanswered.
	// An answer in a handler's place (a client's result, an external
	// completion) is held to the tool's output schema and shaped by its
	// hooks as the handler's result would be (runTool); what they record
	// and cost commits with the rest.
	calls := unanswered(r.conv.history)
	var items []domain.Item
	var rest []domain.Item
	var shaped record
	approved := false
	for _, c := range calls {
		d, ok := decided[c.CallID]
		switch {
		case ok && !d.run:
			item := resultItem(c.CallID, c.Name, d.result)
			if tool, has := r.tools.get(c.Name); has && tool.Shaped() && !d.failed && !d.asIs {
				out, err := r.shapeAnswer(ctx, tool, c, d.result, &shaped)
				if err != nil {
					return false, false, false, err
				}
				item = resultItem(c.CallID, c.Name, out.raw)
				item.Arbor = resultMeta(out, r.actedFor())
			}
			items = append(items, item)
			if d.metric != "" {
				r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, d.metric)
			}
		default:
			approved = approved || (ok && d.run)
			rest = append(rest, c)
		}
	}
	if len(items) > 0 || approved {
		shaped.items = items
		shaped.fx.sends = append(shaped.fx.sends, settles...)
		shaped.fx.withdraw = append(shaped.fx.withdraw, stale...)
		r.conv.journal = append(r.conv.journal, items...)
		r.b.res.Meter = r.b.res.Meter.Plus(shaped.cost)
		if err := r.b.commit(ctx, shaped); err != nil {
			return false, false, false, err
		}
	} else if len(settles) > 0 || len(stale) > 0 {
		r.b.mu.Lock()
		r.b.res.Send = append(r.b.res.Send, settles...)
		r.b.withdrawLocked(stale...)
		r.b.mu.Unlock()
	}
	stop, err = r.execute(ctx, rest)
	return true, false, stop, err
}

// shapeAnswer runs a held call's answer through its tool's hooks and
// output schema (runTool, the answer in the handler's place) and adds what
// they recorded, cost and staged to rec, which commits with the answers.
func (r *run) shapeAnswer(ctx context.Context, tool domain.LoopTool, c domain.Item, answer json.RawMessage, rec *record) (outcome, error) {
	var fx effects
	out := r.runTool(ctx, &fx, tool, c, &outcome{raw: answer})
	if out.err != nil {
		return out, out.err
	}
	rec.events = append(append(rec.events, fx.events...), out.events...)
	fx.events = nil
	rest := fx.takeEffects()
	rec.fx.merge(&rest)
	r.b.mu.Lock()
	r.b.staged.merge(&fx)
	r.b.mu.Unlock()
	rec.cost = rec.cost.Plus(out.meter)
	return out, nil
}

// decide reads c's answer (or timeout wake) from the batch: the decision,
// its ledger event and payload; ok is false when the batch has neither.
func (r *run) decide(c domain.HeldCall, batch []domain.Message) (d callDecision, event string, payload map[string]any, ok bool) {
	payload = map[string]any{"call_id": c.CallID}
	approval := c.Reason == domain.HoldApproval
	if !approval {
		payload["tool"], payload["reason"] = c.Tool, string(c.Reason)
	}
	if c.To != nil {
		// whom it waited on: a participant's read keeps the answer or the
		// timeout only for its addressee (model.md §4 "What a participant
		// reads")
		payload["to"] = c.To
	}
	for _, m := range batch {
		if a, isAns := domain.IsCallAnswer(m); isAns && a.CallID == c.CallID {
			payload["by"] = a.By
			if a.PostedBy != "" {
				payload["posted_by"] = a.PostedBy
			}
			if a.Note != "" {
				payload["note"] = a.Note
			}
			if approval && c.Interrupted {
				return interruptedDecision(c, a, payload)
			}
			if approval {
				if a.Approved() {
					return callDecision{run: true, approval: &domain.CallApproval{By: a.By, Note: a.Note}}, domain.LedgerEventApprovalGranted, payload, true
				}
				// who denied, in the model's words: the privileged class
				// (an operator or a service, stamped by the door) or the
				// participant the approval was asked of
				refusal := "denied by the participant"
				if a.ByPrivileged {
					refusal = "denied by the operator"
				}
				if a.Note != "" {
					refusal += ": " + a.Note
				}
				return callDecision{result: errorResult(refusal), failed: true, metric: telemetry.ToolDenied}, domain.LedgerEventApprovalDenied, payload, true
			}
			payload["kind"] = string(a.Kind)
			if c.Connection != "" && a.Kind == domain.AnswerResult {
				// the holder connected it: the call runs again, the
				// credential there now (docs/2026-11-10-design-connections.md §6)
				return callDecision{run: true, reconnected: true}, domain.LedgerEventCallAnswered, payload, true
			}
			switch a.Kind {
			case domain.AnswerResult, domain.AnswerComplete:
				res := a.Result
				if len(res) == 0 {
					res = json.RawMessage(`null`)
				}
				return callDecision{result: res}, domain.LedgerEventCallAnswered, payload, true
			default: // fail, or a kind that does not fit the reason
				note := a.Note
				if note == "" {
					note = "failed"
				}
				return callDecision{result: errorResult(note), failed: true}, domain.LedgerEventCallAnswered, payload, true
			}
		}
		if id, isOut := domain.IsCallTimeout(m); isOut && id == c.CallID {
			if approval {
				payload["by"] = "timeout"
				refusal := errorResult("approval timed out")
				if c.Interrupted {
					// as a denial: not run again, its outcome unknown
					refusal = interruptedResult(heldItem(c), InterruptedTimedOut)
				}
				return callDecision{result: refusal, failed: true, metric: telemetry.ToolDenied, interrupted: c.Interrupted}, domain.LedgerEventApprovalTimedOut, payload, true
			}
			text := "timed out: the client did not answer in time"
			switch {
			case c.Connection != "":
				text = domain.ConnectionTimedOut(c.Connection)
			case c.Reason == domain.HoldExternal:
				text = "timed out: the external work did not complete in time"
			}
			return callDecision{result: errorResult(text), failed: true}, domain.LedgerEventCallTimedOut, payload, true
		}
	}
	return callDecision{}, "", nil, false
}

// interruptedDecision is the decision of a's answer to c, an interrupted
// call held for approval (the resume rule's ask): approved, it runs again
// (rerun); denied, the model reads its outcome unknown; a result says it
// had already completed: the result in its handler's place, or, with none
// given (null), the loop's word that it completed.
func interruptedDecision(c domain.HeldCall, a domain.CallAnswer, payload map[string]any) (callDecision, string, map[string]any, bool) {
	switch {
	case a.Approved():
		d := callDecision{run: true, rerun: true, interrupted: true}
		if a.ByPrivileged {
			// an operator or a service may answer any hold, so its yes grants
			// the handler's own hold nothing it could not: it carries. Another
			// answerer (the ask's role, a participant) was judged for the ask's
			// audience only: a handler that gates on ctx.needsApproval, perhaps
			// for another audience, asks again
			d.approval = &domain.CallApproval{By: a.By, Note: a.Note}
		}
		return d, domain.LedgerEventApprovalGranted, payload, true
	case a.Kind == domain.AnswerResult:
		payload["tool"], payload["reason"], payload["kind"] = c.Tool, string(c.Reason), string(a.Kind)
		if len(a.Result) == 0 || string(a.Result) == "null" {
			done := mustJSON(map[string]string{"status": "completed", "note": InterruptedCompleted})
			return callDecision{result: done, asIs: true, interrupted: true}, domain.LedgerEventCallAnswered, payload, true
		}
		return callDecision{result: a.Result, interrupted: true}, domain.LedgerEventCallAnswered, payload, true
	}
	note := InterruptedDeclined
	if a.Note != "" {
		note += " Their note: " + a.Note
	}
	return callDecision{result: interruptedResult(heldItem(c), note), failed: true, metric: telemetry.ToolDenied, interrupted: true}, domain.LedgerEventApprovalDenied, payload, true
}

// heldItem is a held call as the call item it holds.
func heldItem(c domain.HeldCall) domain.Item {
	return domain.FunctionCall(c.CallID, c.Tool, string(c.Arguments))
}

func errorResult(text string) json.RawMessage { return mustJSON(map[string]string{"error": text}) }

// awaitsApproval reports whether call c waits for approval before it runs:
// needs says the tool's annotations (or a guardrail's approve verdict) ask
// for one, and the call was not approved this turn already.
func (r *run) awaitsApproval(c domain.Item, needs bool) bool {
	if !needs {
		return false
	}
	d, ok := r.hold.decided[c.CallID]
	return !ok || !d.run
}

// approvalOf is the approval call c carries this turn, or nil.
func (r *run) approvalOf(c domain.Item) *domain.CallApproval {
	if d, ok := r.hold.decided[c.CallID]; ok && d.run && !d.reconnected && (!d.rerun || d.approval != nil) {
		if d.approval == nil {
			return &domain.CallApproval{}
		}
		return d.approval
	}
	return nil
}

// stillHeld reports whether c is a held call this turn's batch did not
// answer (a claim that resolved only some of them): it stays held.
func (r *run) stillHeld(c domain.Item) bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.hold.held == nil {
		return false
	}
	_, ok := r.hold.held.Find(c.CallID)
	return ok
}

// clearHeld drops the record; finish writes the state.
func (r *run) clearHeld() {
	r.b.mu.Lock()
	r.hold.held, r.hold.changed = nil, true
	r.b.mu.Unlock()
}

// heldReq is one call to hold: why, and what the tool said.
type heldReq struct {
	call   domain.Item
	reason domain.HoldReason
	// prompt is a run-time approval's reason; correlation, token and
	// timeout an external call's; dynamic says the tool asked at run time.
	prompt      string
	correlation string
	token       string
	timeout     time.Duration
	dynamic     bool
	to          *domain.CallAddressee
	params      json.RawMessage // a client tool's schema
	// connection and url are a connection's hold: the connection its
	// holder authorizes, and where (docs/2026-11-10-design-connections.md §6)
	connection, url string
	// interrupted: the call was in flight when its node restarted and asks
	// before it runs again (HeldCall.Interrupted)
	interrupted bool
	// parent is the run call whose program made this call (program.go),
	// "" for a call of a response: the holds are ordered by it.
	parent string
}

// clientByArg is how the loop runs a client tool whose addressee is per
// call (ClientToolTo.Arg, model.md §7.3c): not as a tool that never runs,
// but as one that holds itself for the client when it runs, so the
// addressee is resolved from the call's own arguments then (heldOutcome)
// and a name that resolves to nobody fails the call with an error the
// model reads, like any tool error. It is idempotent: a resumed call is
// held again, as a client tool's is. Any other tool is returned as is.
func clientByArg(tool domain.LoopTool) domain.LoopTool {
	if !tool.RunsOnClient || tool.Client.To.Arg == "" {
		return tool
	}
	timeout := time.Duration(tool.Client.Timeout)
	tool.RunsOnClient = false
	tool.Annotations.Idempotent = true
	tool.Call = func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
		return nil, &domain.Hold{Reason: domain.HoldClient, Timeout: timeout}
	}
	return tool
}

// clientHoldByArg is the hold of call c of a client tool addressed per call:
// the argument the tool names (to: {arg}) carries a participant id or display
// name, resolved against the session's present participants
// (domain.ResolveParticipant); the call waits on that participant. An
// error is the text the call fails with.
func (r *run) clientHoldByArg(c domain.Item, tool domain.LoopTool) (heldReq, error) {
	arg := tool.Client.To.Arg
	var args map[string]any
	_ = json.Unmarshal([]byte(c.Arguments), &args)
	ref, _ := args[arg].(string)
	p, err := domain.ResolveParticipant(r.req.Turn.Session, ref)
	if err != nil {
		reason := err.Error()
		if de := domain.As(err); de != nil {
			reason = de.Reason
		}
		return heldReq{}, fmt.Errorf("%s: %s names who answers: %s", c.Name, arg, reason)
	}
	return heldReq{call: c, reason: domain.HoldClient, timeout: time.Duration(tool.Client.Timeout), params: tool.Parameters,
		to: &domain.CallAddressee{Participant: p.ID}}, nil
}

// clientHold is the hold of a client tool's call c (a tool addressed at
// declaration; one addressed per call is clientByArg's).
func (r *run) clientHold(c domain.Item, tool domain.LoopTool) heldReq {
	h := heldReq{call: c, reason: domain.HoldClient, timeout: time.Duration(tool.Client.Timeout), params: tool.Parameters}
	switch to := tool.Client.To; {
	case to.Participant != "":
		h.to = &domain.CallAddressee{Participant: to.Participant}
	case to.Role != "":
		h.to = &domain.CallAddressee{Role: to.Role}
	default:
		// the speaker who woke the turn; anyone on the surface without one
		if sp := r.speaker(); sp != nil {
			h.to = &domain.CallAddressee{Participant: sp.Participant}
		}
	}
	return h
}

// speaker is the participant whose message woke the turn: the last user
// message of the batch with a speaker, or nil.
func (r *run) speaker() *domain.Speaker {
	batch := r.req.Messages
	if batch == nil {
		batch = r.req.Turn.Batch
	}
	for i := len(batch) - 1; i >= 0; i-- {
		if sp := speakerOf(batch[i]); sp != nil {
			return sp
		}
	}
	return nil
}

// approvalHold is the hold of call c, declared as needing approval (the
// tool's annotation or a guardrail's approve rule), with the addressee the
// declaration names.
func (r *run) approvalHold(c domain.Item) heldReq {
	h := heldReq{call: c, reason: domain.HoldApproval}
	if tool, ok := r.tools.get(c.Name); ok {
		h.to = r.tools.approvalTo(c, tool)
	}
	return h
}

// toolHold is the hold a tool's returned domain.Hold asks for.
func toolHold(c domain.Item, h *domain.Hold, token string) heldReq {
	out := heldReq{call: c, reason: h.Reason, prompt: h.Prompt, correlation: h.Correlation, timeout: h.Timeout, dynamic: true}
	if h.Reason == domain.HoldApproval {
		out.to = h.To
	}
	if h.Connection != nil {
		to := h.Connection.To
		out.to, out.connection, out.url, out.dynamic = &to, h.Connection.Connection, h.Connection.URL, false
		out.prompt = "connect " + h.Connection.Connection
	}
	if h.Reason == domain.HoldExternal {
		out.token = token
	}
	return out
}

// requestHolds stages each call of hs as held: the record, its timeout
// wake, the outbox signal and the ledger event.
func (r *run) requestHolds(ctx context.Context, hs []heldReq) {
	if len(hs) == 0 {
		return
	}
	now := r.e.cfg.Clock.Now()
	self := r.agent
	r.b.mu.Lock()
	if r.hold.held == nil {
		r.hold.held = &domain.HoldState{}
	}
	r.hold.changed = true
	r.b.mu.Unlock()
	for _, h := range hs {
		c := h.call
		if h.reason == domain.HoldApproval && h.to == nil {
			// an approval that names no addressee: the request's default
			// (the operators in an app that declares participants)
			h.to = r.req.ApprovalTo
		}
		args := json.RawMessage(strings.TrimSpace(c.Arguments))
		switch {
		case len(args) == 0:
			args = json.RawMessage(`{}`)
		case !json.Valid(args):
			args = mustJSON(c.Arguments)
		}
		timeout := h.timeout
		if h.reason == domain.HoldApproval {
			timeout = r.e.approvalTimeout()
		} else if timeout <= 0 {
			timeout = domain.DefaultHeldTimeout
		}
		held := domain.HeldCall{CallID: c.CallID, Tool: c.Name, Reason: h.reason, Arguments: args, Prompt: h.prompt, To: h.to, Params: h.params,
			Correlation: h.correlation, Dynamic: h.dynamic, Interrupted: h.interrupted, Connection: h.connection, URL: h.url, RequestedAt: now, ExpiresAt: domain.Micro(now.Add(timeout))}
		if h.token != "" {
			held.TokenHash = domain.HashCallToken(h.token)
		}
		kind, text := domain.WakeCallTimeout, "nobody answered "+c.Name+" in time"
		if h.connection != "" {
			text = "nobody connected " + h.connection + " in time"
		}
		if h.reason == domain.HoldApproval {
			kind, text = domain.WakeApprovalTimeout, "nobody answered the approval of "+c.Name+" in time"
		}
		wake := domain.Message{
			ID: r.e.cfg.IDs.NewID(), SessionID: self.SessionID, ToAgent: self.ID, FromAgent: self.ID, Kind: domain.KindWake,
			Payload:   mustJSON(map[string]any{"kind": kind, "call_id": c.CallID, "text": text}),
			DeliverAt: held.ExpiresAt, CreatedAt: now,
		}
		held.Wake = wake.ID // withdrawn by the step that takes the answer
		r.b.mu.Lock()
		r.hold.held.Calls = append(r.hold.held.Calls, held)
		r.b.staged.sends = append(r.b.staged.sends, domain.MessageSend(wake))
		if told := heldChildEvent(self, held); told != nil {
			// the parent a hold waits on is told in this step; its spawn
			// binding delivers the fact (a root has no parent: its hold
			// waits for the operators)
			r.b.staged.sends = append(r.b.staged.sends, *told)
		}
		r.b.mu.Unlock()

		signal := map[string]any{"call_id": c.CallID, "tool": c.Name, "reason": string(h.reason), "agent_id": self.ID, "expires_at": held.ExpiresAt}
		if h.reason != domain.HoldExternal {
			signal["arguments"] = args
		}
		if h.prompt != "" {
			signal["prompt"] = h.prompt
		}
		if h.interrupted {
			signal["interrupted"] = true
		}
		if h.to != nil {
			signal["to"] = h.to
		}
		if len(h.params) > 0 {
			signal["params"] = h.params
		}
		if h.correlation != "" {
			signal["correlation"] = h.correlation
		}
		if h.connection != "" {
			// the holder's link: who may not answer never reads it
			// (domain.Caller.OutboxPayload)
			signal["connection"], signal["url"] = h.connection, h.url
		}
		r.b.emit(domain.OutboxCallWaiting, signal)
		if h.reason == domain.HoldApproval {
			ev := map[string]any{"call_id": c.CallID, "tool": c.Name}
			if h.prompt != "" {
				ev["prompt"] = h.prompt
			}
			if h.interrupted {
				ev["interrupted"] = true
			}
			if h.to != nil {
				ev["to"] = h.to
			}
			r.b.stageEvent(domain.LedgerEventApprovalRequested, ev)
		} else {
			ev := map[string]any{"call_id": c.CallID, "tool": c.Name, "reason": string(h.reason), "expires_at": held.ExpiresAt}
			if h.to != nil {
				ev["to"] = h.to
			}
			if h.correlation != "" {
				ev["correlation"] = h.correlation
			}
			if h.connection != "" {
				ev["connection"] = h.connection // never the URL: the ledger outlives its state
			}
			r.b.stageEvent(domain.LedgerEventCallRequested, ev)
		}
		r.log.InfoContext(ctx, "tool call held", slog.String("tool", c.Name), slog.String("call", c.CallID), slog.String("reason", string(h.reason)))
	}
}

// heldState is the agent's state with this turn's change to the held
// calls, and whether there was one. A record left pending takes the items
// the model has not seen yet: they wait with it.
func (r *run) heldState() bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.hold.held != nil && len(r.hold.held.Calls) > 0 && len(r.conv.pending) > 0 {
		r.hold.held.Items = append(r.hold.held.Items, r.conv.pending...)
		r.conv.pending, r.hold.changed = nil, true
	}
	if !r.hold.changed {
		return false
	}
	r.b.state = domain.WithHeld(r.b.state, r.hold.held)
	return true
}

// isHeldMessage reports whether m answers a held call or is its timeout
// wake: the turn reads them (answerHeld), the model never does.
func isHeldMessage(m domain.Message) bool { return domain.IsHeldCallMessage(m) }

// holding reports whether calls are held as of now.
func (r *run) holding() bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	return r.hold.held != nil && len(r.hold.held.Calls) > 0
}

// heldOutcome is the holds a call's outcome asks for (the tool returned a
// domain.Hold: one, or for the run tool the inner calls its program held,
// program.go), or ok false when the outcome is not held after all: a tool
// that asks for approval again once approved is a failed call (out is
// rewritten to say so), and a hold of no known reason is one too.
func (r *run) heldOutcome(ctx context.Context, c domain.Item, out *outcome) ([]heldReq, bool) {
	h := out.hold
	out.hold = nil
	fail := func(text string) ([]heldReq, bool) {
		r.log.WarnContext(ctx, "tool call hold refused", slog.String("tool", c.Name), slog.String("call", c.CallID), slog.String("why", text))
		out.raw, out.failed = errorResult(text), true
		return nil, false
	}
	switch h.Reason {
	case holdProgram:
		return r.prog.takeHolds(c.CallID), true
	case domain.HoldApproval:
		if r.approvalOf(c) != nil {
			return fail(c.Name + " asked for approval again after it was approved")
		}
	case domain.HoldExternal:
	case domain.HoldClient:
		if h.Connection != nil {
			// a connection's hold (the credential seam's): addressed to
			// the holder, answered by the callback
			return []heldReq{toolHold(c, h, out.token)}, true
		}
		// a client tool addressed per call (clientByArg): the addressee
		// is resolved now, from the call's arguments
		tool, ok := r.tools.get(c.Name)
		if !ok || tool.Client.To.Arg == "" {
			return fail(c.Name + " returned a client hold but is no client tool addressed per call")
		}
		hr, err := r.clientHoldByArg(c, tool)
		if err != nil {
			return fail(err.Error())
		}
		return []heldReq{hr}, true
	default:
		return fail(c.Name + " returned a hold of unknown reason " + string(h.Reason))
	}
	hr := toolHold(c, h, out.token)
	if tool, ok := r.tools.get(c.Name); ok && h.Reason == domain.HoldApproval && hr.to == nil {
		// an approval the tool asks for itself, naming no one: the rule
		// that allows it, or the tool's declaration, says whom it waits on
		hr.to = r.tools.approvalTo(c, tool)
	}
	return []heldReq{hr}, true
}

// sortHolds orders holds as their calls are ordered (an inner call of a
// program by its run call, then as its program made them).
func sortHolds(calls []domain.Item, holds []heldReq) []heldReq {
	at := map[string]int{}
	for i, c := range calls {
		at[c.CallID] = i
	}
	pos := func(h heldReq) int {
		if h.parent != "" {
			return at[h.parent]
		}
		return at[h.call.CallID]
	}
	sort.SliceStable(holds, func(i, j int) bool { return pos(holds[i]) < pos(holds[j]) })
	return holds
}

// intakeHeld settles the held calls from the batch before anything else of
// the turn runs (an intake stage): their answers replay the calls that
// waited, before anything else is heard.
func intakeHeld(ctx context.Context, r *run, in *intake) decision {
	answered, waiting, stop, err := r.answerHeld(ctx, in.batch)
	if err != nil {
		return failed(err)
	}
	in.answered, in.waiting, in.stop = answered, waiting, stop
	in.resuming = !answered && !waiting
	if r.hold.resumed {
		// the stale answers (audited by answerHeld) are no news: the turn
		// goes on as it would without them
		var kept []domain.Message
		for _, m := range in.batch {
			if !isHeldMessage(m) {
				kept = append(kept, m)
			}
		}
		in.batch = kept
	}
	return decision{}
}

// intakeWaiting ends a turn still waiting for a held call (it passes), or
// one a call ended (another approval, a join): an intake stage. What was
// consumed waits with the record (heldState); with every call answered it
// is journaled now, with this final step, for the model's next turn.
func intakeWaiting(ctx context.Context, r *run, in *intake) decision {
	if !in.waiting && !in.stop {
		return decision{}
	}
	if !r.holding() && len(r.conv.pending) > 0 {
		if err := r.checkpoint(ctx, r.conv.pending, false); err != nil {
			return failed(err)
		}
		r.conv.pending = nil
	}
	if in.waiting {
		return ended(r.passed())
	}
	return ended(r.finish(domain.ExitCompleted, ""))
}

// intakeSettled ends a turn a hook answered in the loop's place once the
// batch settled the held calls (LoopRequest.Settle, defect pass P2): an
// intake stage. What the batch brought and what waited with the record is
// journaled with this final step, so the next model call reads the calls
// with their results; the hook's answer is the reply, not the loop's.
func intakeSettled(ctx context.Context, r *run, _ *intake) decision {
	if !r.req.Settle {
		return decision{}
	}
	if !r.holding() && len(r.conv.pending) > 0 {
		if err := r.checkpoint(ctx, r.conv.pending, false); err != nil {
			return failed(err)
		}
		r.conv.pending = nil
	}
	return ended(r.finish(domain.ExitCompleted, ""))
}

// callStillHeld keeps held a call whose answer has not arrived (a
// before-call stage).
func callStillHeld(_ context.Context, r *run, p *callPlan) verdict {
	if r.stillHeld(p.c) {
		return holdCall
	}
	return goOn
}

// callDecided answers a held call that was answered without running
// (a before-call stage; answerHeld journals these first, so here only for
// a caller that did not).
func callDecided(_ context.Context, r *run, p *callPlan) verdict {
	if d, ok := r.hold.decided[p.c.CallID]; ok && !d.run {
		p.result = resultItem(p.c.CallID, p.c.Name, d.result)
		return answerCall
	}
	return goOn
}

// callApproval holds a call that waits for approval before it runs (a
// before-call stage): the calls before it run, it and every call after it
// wait, unanswered.
func callApproval(_ context.Context, r *run, p *callPlan) verdict {
	if r.awaitsApproval(p.c, p.tool.Annotations.NeedsApproval || p.verdict.action == domain.GuardApprove) {
		p.holdsRest = true
		return holdCall
	}
	return goOn
}

// callClient holds a client tool's call: never run here, held for the
// client's answer (a before-call stage).
func callClient(_ context.Context, r *run, p *callPlan) verdict {
	if p.tool.RunsOnClient {
		p.holds = []heldReq{r.clientHold(p.c, p.tool)}
		return holdCall
	}
	return goOn
}

// heldChildEvent is the child_event "held" a hold addressed to the parent
// publishes, nil for any other hold or for an actor with no parent.
func heldChildEvent(self domain.Agent, held domain.HeldCall) *domain.Send {
	if self.ParentID == "" || held.To == nil || !held.To.Parent || held.Reason != domain.HoldApproval {
		return nil
	}
	send := domain.ChildEventSend(self, domain.ChildEvent{Event: domain.ChildEventHeld, Hold: &domain.ChildHold{
		CallID: held.CallID, Tool: held.Tool, ExpiresAt: held.ExpiresAt,
	}})
	return &send
}

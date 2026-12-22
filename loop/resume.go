package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// resume answers the calls a crashed epoch journaled without a result,
// before the model is involved (no API accepts a history with an unanswered
// call): a fork's mode answers or refuses first; a call that needs approval
// (it never ran: the hold died with the step that asked) waits for one
// again, with every call after it. Every other call was in flight, and
// follows its tool's interrupted setting (LoopTool.OnInterrupt, docs/model.md
// §3.1 "Resume"): replay runs it again under the same call id and
// idempotency key (a client tool's call is held for the client again, a
// call that held itself at run time may hold again); unknown hands the
// model a result saying the call was interrupted and its outcome is
// unknown; ask holds it as an approval to run it again (interruptedHold);
// park ends the turn with conflict.parked (the runtime's parked_resume),
// before anything else runs, unless the actor was parked for it since
// and an operator unparked it, which reads unknown. The calls run first
// and are journaled after, in order, so that when one of them ends the
// turn (a join) or one is held, this is the turn's final step (r.b.ending,
// stop), as it is for execute. That is the whole resume rule: the behavior
// continues from the last committed step, and nothing of the crashed
// epoch is replayed, because nothing it did was deferred past the step
// that did it.
func (r *run) resume(ctx context.Context) (stop bool, err error) {
	r.recoverSpawns(ctx)
	calls := unanswered(r.conv.history)
	outs := make([]*outcome, len(calls))                 // nil: "outcome unknown"
	held := make([]bool, len(calls))                     // held again, not journaled
	policy := make([]domain.InterruptPolicy, len(calls)) // "": no tool, or answered by a fork's mode
	notes := make([]string, len(calls))                  // the unknown result's note
	hold := len(calls)
	for i, c := range calls {
		tool, ok := r.tools.get(c.Name)
		if !ok {
			continue
		}
		// the session's intercepts answer or refuse first (intercept.go):
		// nothing parks on, or waits for approval of, a call that would not
		// run; an answer runTool makes (generate, fuzz, fault) is made here
		switch v, out := r.interceptDecide(ctx, c, tool); v {
		case forkAnswer:
			if out.by != nil {
				var st effects
				answered := out
				out = r.runTool(ctx, &st, tool, c, &answered)
				if out.err != nil {
					return false, out.err
				}
				out.events = append(st.events, out.events...)
				st.events = nil
				out.fx = st.takeEffects()
			}
			outs[i] = &out
			continue
		case forkRefuse:
			outs[i] = &out
			continue
		}
		if !tool.RunsOnClient && r.awaitsApproval(c, r.tools.needsApproval(c, tool)) {
			hold = i
			break
		}
		policy[i] = tool.OnInterrupt()
	}
	// park first: nothing runs on a turn that parks
	var parks []string
	for i, c := range calls[:hold] {
		if policy[i] != domain.InterruptPark {
			continue
		}
		unparked, err := domain.ParkedOnResume(ctx, r.ledger(), c.CallID)
		if err != nil {
			return false, fmt.Errorf("loop: read the actor's parks: %w", err)
		}
		if unparked {
			// the operator's word that they have looked: the call reads
			// unknown, and the turn goes on
			policy[i], notes[i] = domain.InterruptUnknown, InterruptedUnparked
			continue
		}
		parks = append(parks, fmt.Sprintf("%s (%s)", c.CallID, c.Name))
	}
	if len(parks) > 0 {
		return false, domain.Conflict(domain.CodeParked, fmt.Sprintf("tool call %s was in flight when the node restarted, and its tool says park: an operator looks, then unparks the actor",
			strings.Join(parks, ", "))).WithRetryable(false)
	}
	var holds []heldReq
	for i, c := range calls[:hold] {
		tool, ok := r.tools.get(c.Name)
		if !ok || outs[i] != nil {
			continue
		}
		switch {
		case policy[i] == domain.InterruptAsk:
			r.log.InfoContext(ctx, "resume: an interrupted call asks before it runs again", slog.String("tool", c.Name), slog.String("call", c.CallID))
			holds = append(holds, r.interruptedHold(c, tool))
			held[i] = true
			continue
		case policy[i] != domain.InterruptReplay:
			continue
		case tool.RunsOnClient:
			holds = append(holds, r.clientHold(c, tool)) // run again: held for the client
			held[i] = true
			continue
		}
		r.log.InfoContext(ctx, "resume: re-executing tool call", slog.String("tool", c.Name), slog.String("call", c.CallID))
		var st effects
		out := r.runTool(ctx, &st, tool, c, nil)
		if out.err != nil {
			return false, out.err
		}
		if out.hold != nil {
			// asked again on the re-execution: held; a pending hold keeps
			// what it staged, as settle does, the others drop it
			pending := out.hold.Reason == domain.HoldExternal
			if hs, ok := r.heldOutcome(ctx, c, &out); ok {
				holds = append(holds, hs...)
				held[i] = true // not journaled
				if pending {
					r.keepHeldStaging(&st, &out)
				}
				continue
			}
		}
		out.events = append(st.events, out.events...)
		st.events = nil
		out.fx = st.takeEffects()
		r.b.mu.Lock()
		r.b.staged.merge(&st)
		r.b.mu.Unlock()
		outs[i] = &out
		if !out.failed && tool.Annotations.EndsTurn && !out.fx.continues {
			stop = true
		}
	}
	stop = stop || hold < len(calls) || len(holds) > 0
	r.b.ending = r.b.ending || stop
	for i, c := range calls[:hold] {
		if held[i] {
			continue
		}
		if outs[i] != nil {
			if err := r.journalTool(ctx, c, *outs[i]); err != nil {
				return false, err
			}
			continue
		}
		r.log.WarnContext(ctx, "resume: tool call outcome unknown", slog.String("tool", c.Name), slog.String("call", c.CallID))
		result := domain.FunctionResult(c.CallID, c.Name, string(interruptedResult(c, notes[i])))
		if err := r.checkpoint(ctx, []domain.Item{result}, false); err != nil {
			return false, err
		}
	}
	if hold < len(calls) {
		r.log.InfoContext(ctx, "resume: a call waits for approval again", slog.String("tool", calls[hold].Name), slog.String("call", calls[hold].CallID))
		holds = append(holds, r.approvalHold(calls[hold]))
	}
	r.requestHolds(ctx, sortHolds(calls, holds))
	return stop, nil
}

// interruptedHold is the hold of call c, in flight when its node restarted,
// whose tool's interrupted setting is ask: an ordinary approval (the
// addressee the tool's own approval would have, the approval's timeout),
// marked interrupted, its reason saying why (domain.InterruptedPrompt).
// Approved runs it again under the same call id; denied or timed out reads
// unknown; a result says it had completed (decide).
func (r *run) interruptedHold(c domain.Item, tool domain.LoopTool) heldReq {
	return heldReq{call: c, reason: domain.HoldApproval, to: r.tools.approvalTo(c, tool), prompt: domain.InterruptedPrompt(c.Name), interrupted: true}
}

// journaledReply is the final reply the resumed epoch journaled when its
// journal ends with one: the model answered, the response was committed,
// and the step after it, the turn's final one (the reply's row: the
// outbox, a child's report), was lost. The resume rule re-emits it without
// a model call.
func (r *run) journaledReply() (string, bool) {
	if len(r.conv.resumeSteps) == 0 || len(r.conv.journal) > 0 {
		return "", false
	}
	items := journalItems(r.conv.resumeSteps)
	for len(items) > 0 && items[len(items)-1].Kind() == domain.ItemReasoning {
		items = items[:len(items)-1]
	}
	if len(items) == 0 {
		return "", false
	}
	last := items[len(items)-1]
	if last.Kind() != domain.ItemMessage || last.Role != domain.RoleAssistant {
		return "", false
	}
	return last.Text(), true
}

// OutcomeUnknown begins the result of a call that was in flight when the
// runtime restarted and is not run again (its tool's interrupted setting
// unknown, an ask denied or timed out, a park an operator unparked):
// interruptedResult says the rest.
const OutcomeUnknown = "outcome unknown: the runtime restarted while this call was in flight"

// The notes an unknown result carries: why the call was not run again.
const (
	InterruptedDeclined = "A person was asked whether to run it again and declined."
	InterruptedTimedOut = "A person was asked whether to run it again, and nobody answered in time."
	InterruptedUnparked = "The actor was parked on this call, and an operator unparked it."
	// InterruptedCompleted is what the model reads of an interrupted call
	// a person said had completed, its result not given.
	InterruptedCompleted = "A person said this call completed before the node restarted; its result was not given."
)

// maxInterruptedArgs bounds the arguments an unknown result repeats.
const maxInterruptedArgs = 200

// interruptedResult is the result the model reads for call c, interrupted
// and not run again: what was called, with its arguments in short, that it
// may or may not have taken effect, and to check before repeating it; note
// says why it was not run again, when there is more to say.
func interruptedResult(c domain.Item, note string) json.RawMessage {
	args := strings.TrimSpace(c.Arguments)
	if args == "" {
		args = "{}"
	}
	if len(args) > maxInterruptedArgs {
		cut := maxInterruptedArgs
		for cut > 0 && !utf8.RuneStart(args[cut]) {
			cut--
		}
		args = args[:cut] + "…"
	}
	text := fmt.Sprintf("%s: %s was called with %s. It may or may not have taken effect. Check whether it did before you call it again.", OutcomeUnknown, c.Name, args)
	if note != "" {
		text += " " + note
	}
	return errorResult(text)
}

// intakeResume applies the resume rule when no held call was answered or
// waits (an intake stage): the calls the crashed epoch left unanswered are
// answered; one that ends the turn makes this step the final one.
func intakeResume(ctx context.Context, r *run, in *intake) decision {
	if !in.resuming {
		return decision{}
	}
	stop, err := r.resume(ctx)
	in.stop = stop
	if err != nil {
		return failed(err)
	}
	return decision{}
}

// intakeResumedReply is the resume rule's other half (an intake stage): the
// crashed epoch's journal ends with the model's final reply, whose own
// final step was lost. It is re-emitted, without a model call, and the turn
// ends. (With new messages to hear, the loop goes on: the model reads its
// reply and them.)
func intakeResumedReply(ctx context.Context, r *run, in *intake) decision {
	if !in.resuming || in.stop || len(r.conv.pending) != 0 {
		return decision{}
	}
	if reply, ok := r.journaledReply(); ok {
		r.b.audit(map[string]any{"event": "resume.reply"})
		if r.typed() {
			// held to the schema as a live reply is: one that breaks it is
			// asked again, with the note, within the retries
			text, value, verdict, err := r.checkTyped(ctx, reply, false)
			switch verdict {
			case replyRetry:
				return decision{}
			case replyExhaust:
				return failed(err)
			}
			return ended(r.finishTyped(domain.ExitCompleted, text, value))
		}
		reply, _ = r.screenReply(ctx, reply, false)
		return ended(r.finish(domain.ExitCompleted, reply))
	}
	return decision{}
}

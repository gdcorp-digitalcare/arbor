package loop

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// endSessionTools is end_session (model.md §7.5), offered to a root whose
// definition declares that it ends its own session (domain.Agent.EndsSession)
// and to no one else. Its result commits with the call (the step is the
// unit): the session's outcome, a terminate to every other live root and to
// each of the agent's live children (the kernel closes each with its
// subtree, domain.MayTerminate), and a terminate to the agent itself, which
// closes it once this turn is over. The session closes in the write that
// ends its last actor, as any close does.
func (r *run) endSessionTools() []domain.LoopTool {
	if !r.agent.EndsSession() {
		return nil
	}
	props := map[string]any{
		"summary": map[string]any{"type": "string", "description": "One or two sentences on how the session ended."},
		"status":  map[string]any{"type": "string", "enum": []string{domain.OutcomeSucceeded, domain.OutcomeFailed, domain.OutcomeCancelled}, "description": "How it ended; succeeded unless the task failed or was given up."},
	}
	description := "Ends this whole session for everyone once its work is done: every other participant's conversation and every helper closes, " +
		"and the session's outcome is recorded with your summary. Say your goodbye in your reply; nothing more can happen in this session after this turn. " +
		"Use it only when the task is finished (or cannot go on), never to pause."
	if domain.SuccessorAllowed(r.req.Turn.Session) == nil {
		// continue-as-new (model.md §2.1 "The successor"): not under once
		props["successor"] = map[string]any{"type": "object",
			"description": "To go on in a new session once this one has closed (when this one has grown long, or a chapter ends): {} for the same defaults, or {\"params\": {...}} for its inputs. " +
				"The next session remembers only what was saved to memory: save what it needs first.",
			"properties": map[string]any{"params": map[string]any{"type": "object", "description": "the next session's inputs"}}}
		description += " With successor, the conversation goes on in a new session that opens in this one's place."
	}
	return []domain.LoopTool{{
		Name:        "end_session",
		Description: description,
		Parameters:  schema(props),
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Summary   string                `json:"summary,omitempty"`
				Status    string                `json:"status,omitempty"`
				Successor *domain.SuccessorSpec `json:"successor,omitempty"`
			}
			_ = json.Unmarshal(args, &in)
			o, err := domain.EndSessionOutcome(mustJSON(in))
			if err != nil {
				return nil, toolErr(err)
			}
			if o.Successor != nil {
				if err := domain.SuccessorAllowed(r.req.Turn.Session); err != nil {
					return nil, toolErr(err)
				}
			}
			others, err := r.liveOthers(ctx)
			if err != nil {
				return nil, err
			}
			outcome := domain.Send{To: domain.ToOutside, Type: domain.KindOutcome, Body: mustJSON(o)}
			self := domain.Send{To: domain.Address(r.agent.ID), Type: string(domain.KindTerminate), Body: mustJSON(map[string]string{"reason": o.EndReason})}
			r.b.stageWith(call, func(s *effects) {
				s.sends = append(s.sends, outcome)
				// the commit decides the targets over the rows as it finds
				// them (domain.EndSessionSend); others is what this call
				// read, for the result
				s.sends = append(s.sends, domain.EndSessionSend(""))
				s.sends = append(s.sends, self)
			})
			r.b.audit(map[string]any{"event": "session.ended", "terminated": emptyIfNil(others)})
			return mustJSON(map[string]any{"ended": true, "status": o.Status, "closing": emptyIfNil(others), "continues": o.Successor != nil}), nil
		},
	}}
}

// liveOthers is what a root ending its session will terminate
// (domain.EndSessionTargets), over the session's rows as read now: what the
// call's result names; the commit decides again over its own rows. An
// engine without an Agents reader (Config.Agents nil: only in tests) cannot
// list them: an internal error, not an end of this agent alone.
func (r *run) liveOthers(ctx context.Context) ([]string, error) {
	if r.e.cfg.Agents == nil {
		return nil, domain.Internal("end_session: this engine reads no agent rows (loop.Config.Agents), so it cannot end the session", nil)
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		return nil, fmt.Errorf("end_session: list the session's actors: %w", err)
	}
	return domain.EndSessionTargets(r.agent, rows), nil
}

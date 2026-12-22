package loop

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// statusTools is set_status (model.md §7.3a), offered to every agent with a
// parent: a line saying what it is doing now, for its parent's children
// block and anyone watching the forest. The status is the agent's own state
// (domain.AgentState.Status), its projection built from that state (which a
// read shows through domain.Shown) and an emitted `status` entry
// (domain.StatusSend); all commit with the call's result.
func (r *run) statusTools() []domain.LoopTool {
	if r.agent.ParentID == "" {
		return nil
	}
	return []domain.LoopTool{{
		Name: "set_status",
		Description: "Says in one short line (at most 120 characters) what you are doing now, e.g. 'reading RFC 2308' or 'drafting the answer'. " +
			"Your parent and anyone watching see it beside your name. Use it on long tasks when what you are doing changes; it is not your report.",
		Parameters:  schema(map[string]any{"text": map[string]any{"type": "string", "maxLength": domain.MaxTaskLine}}, "text"),
		Annotations: domain.ToolAnnotations{Idempotent: true},
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(args, &in)
			st, err := domain.NewTaskStatus(in.Text, domain.TaskStatusByAgent, r.e.cfg.Clock.Now())
			if err != nil {
				return nil, err
			}
			r.b.mu.Lock()
			r.b.status = &st
			r.b.mu.Unlock()
			entry := domain.StatusSend(r.agent.ID, st)
			r.b.stageWith(call, func(s *effects) {
				s.events = append(s.events, domain.LedgerEventInput{Kind: entry.Type, Payload: entry.Body})
				s.stateChanged = true
			})
			return mustJSON(map[string]any{"status": st.Text, "staged": true}), nil
		},
	}}
}

// statusState puts the status a set_status of this turn set in the agent's
// state; false when none did (an end-of-turn stage).
func (r *run) statusState() bool {
	r.b.mu.Lock()
	st := r.b.status
	r.b.mu.Unlock()
	if st == nil {
		return false
	}
	r.b.state = domain.UpdateAgentState(r.b.state, func(s *domain.AgentState) { s.Status = st })
	return true
}

// unfinished is the turn the previous claim left without its final step: the
// claim's own when the runtime handed it over (Activation.Resume, even when
// it holds none), else read from the agent's own ledger
// (domain.UnfinishedTurn): the reader the runtime binds, or one over the
// journal store when it can read an agent's ledger. A host with neither
// resumes nothing.
func (r *run) unfinished(ctx context.Context) ([]domain.TurnStep, error) {
	if t := r.req.Turn; t.ResumeGiven {
		return t.Resume, nil
	}
	return domain.UnfinishedTurn(ctx, r.ledger(), r.agent.ID, r.agent.Epoch)
}

// ledger is the agent's own ledger reader: the bound one, or one over the
// engine's ActorLedgers; nil when there is neither.
func (r *run) ledger() domain.LedgerReader {
	if reader := r.req.Turn.Ledger; reader != nil {
		return reader
	}
	if al := r.e.cfg.ActorLedgers; al != nil {
		return domain.NewLedgerReader(al, r.agent.SessionID, r.agent.ID)
	}
	return nil
}

// notes are the loop's notes of kind the agent's own ledger records
// (docs/2026-10-04-design-agent.md decision 3: the loop's notes are recorded entries),
// oldest first: what its recorded entries carry (TurnStep.Notes).
func (r *run) notes(ctx context.Context, kind string) ([]domain.Note, error) {
	reader := r.ledger()
	if reader == nil {
		return nil, nil
	}
	var out []domain.Note
	it := reader.From(ctx, 1)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return out, nil
		}
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			out = append(out, domain.NotesOf(*e.Recorded, domain.LoopNoteType(kind))...)
		}
	}
}

// prepareUnfinished reads the turn the previous claim left unfinished
// (a prepare stage).
func prepareUnfinished(ctx context.Context, r *run, _ *domain.ModelPolicy) error {
	var err error
	if r.conv.resumeSteps, err = r.unfinished(ctx); err != nil {
		return fmt.Errorf("loop: read the unfinished turn: %w", err)
	}
	return nil
}

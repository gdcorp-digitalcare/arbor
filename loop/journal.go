package loop

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// What the turn journals: each checkpoint's items join what the model sees
// next (the conversation's journal) and commit through the step builder.

// checkpoint journals items: through the runtime's Checkpoint when there is
// one, into the result otherwise. The items join what the model sees next.
func (r *run) checkpoint(ctx context.Context, items []domain.Item, modelResponse bool) error {
	return r.checkpointCost(ctx, items, modelResponse, nil)
}

// checkpointCost is checkpoint with the cost record of the calls the items
// journal.
func (r *run) checkpointCost(ctx context.Context, items []domain.Item, modelResponse bool, cost domain.Meter) error {
	r.conv.journal = append(r.conv.journal, items...)
	return r.b.commit(ctx, record{items: items, model: modelResponse, cost: cost})
}

// checkpointModel journals a model response with its cost and the digest of
// what the model saw.
func (r *run) checkpointModel(ctx context.Context, items []domain.Item, cost domain.Meter, digest *domain.StepDigest, fx effects) error {
	items = withDigest(items, digest)
	r.conv.journal = append(r.conv.journal, items...)
	return r.b.commit(ctx, record{items: items, model: true, cost: cost, fx: fx})
}

// journalModel is checkpointModel for items that are not part of this
// turn's conversation (a compaction record heads the history instead).
func (r *run) journalModel(ctx context.Context, items []domain.Item, cost domain.Meter, digest *domain.StepDigest) error {
	return r.b.commit(ctx, record{items: withDigest(items, digest), model: true, cost: cost})
}

// withDigest is items with the digest of what the model saw on the item
// that carries the response's accounting (the first that names what served
// it): how a step's digest is recorded and read back (domain.DigestOf). The
// items are copied, never changed in place.
func withDigest(items []domain.Item, digest *domain.StepDigest) []domain.Item {
	if digest == nil {
		return items
	}
	for i, it := range items {
		if it.Arbor == nil || it.Arbor.Served == nil {
			continue
		}
		out := append([]domain.Item(nil), items...)
		meta := *it.Arbor
		meta.Digest = digest
		out[i].Arbor = &meta
		return out
	}
	return items
}

// journalTool journals one call's outcome as one checkpoint: the result (a
// placeholder when it is large, §9) with its cost record, its ledger events
// and the effects it staged. A checkpoint is a commit, so this runs on the
// turn's goroutine, in call order. The call's metering is here, between
// what the model reads and the commit: the breach it tells the client of
// (overBudget) is staged before the commit's own sends.
func (r *run) journalTool(ctx context.Context, c domain.Item, out outcome) error {
	text := resultText(out.raw)
	journal, placeholder := r.resultOutput(ctx, c, text)
	result := domain.FunctionResult(c.CallID, c.Name, journal)
	if parts, ok := domain.ToolResultParts(out.raw); ok {
		// parts are small (an image is its handle): journaled as they are
		result, placeholder = domain.FunctionResultParts(c.CallID, c.Name, parts), false
	}
	result.Arbor = resultMeta(out, r.actedFor())
	r.b.res.Meter = r.b.res.Meter.Plus(out.meter)
	if placeholder {
		// The model reads the whole result this turn; the journal keeps
		// the placeholder.
		whole := domain.FunctionResult(c.CallID, c.Name, text)
		whole.Arbor = result.Arbor
		r.conv.journal = append(r.conv.journal, whole)
	} else {
		r.conv.journal = append(r.conv.journal, result)
	}
	r.overBudget(ctx, out.meter)
	return r.b.commit(ctx, record{items: []domain.Item{result}, cost: out.meter, events: out.events, fx: out.fx})
}

// resultMeta is what rides on a call's result item: its cost, its
// duration (DurationMS) and its
// attempts (domain.CallsOf), who answered in its handler's place and the
// model call's exchange when a model did, and the handler's result when the
// tool's after hook changed it (the unit a replay answers with). Nil when
// there is none of it.
// actedFor is the subject of the participant the agent acts for, its
// calls' acted_for ("" for the app).
func resultMeta(out outcome, actedFor string) *domain.ItemMeta {
	ms := out.took.Milliseconds()
	if out.cost == nil && len(out.attempts) == 0 && out.answered == "" && len(out.handled) == 0 && actedFor == "" && ms <= 0 {
		return nil
	}
	return &domain.ItemMeta{Cost: out.cost, Attempts: out.attempts, Intercepted: out.answered, Exchange: out.exchange, Handled: out.handled, ActedFor: actedFor, DurationMS: max(ms, 0)}
}

// actedFor is the subject of the participant the agent acts for (its
// principal), what its calls' results carry as acted_for; "" for the app.
func (r *run) actedFor() string { return r.req.Turn.Session.PrincipalSubject(r.agent.Principal) }

// passed is the result of a turn that passed (domain.LoopResult.Passed):
// what it consumed and recorded commits with the final step; no reply.
func (r *run) passed() domain.LoopResult {
	res := r.finish(domain.ExitCompleted, "")
	res.Passed = true
	return res
}

// finish ends the turn: the end-of-turn stages settle the state the final
// step commits (pipeline.endState, in order), and the builder drains what is
// still staged into the result: the run's own effects (a join's or an
// approval's wake, a checkup's next wake, a spawn recovered on resume), the
// final step's calls' when the turn ended on its calls, and, without a
// Checkpoint, every call's. With checkpoints every other call's effects
// already committed with its result.
func (r *run) finish(exit, reply string) domain.LoopResult {
	var state json.RawMessage
	for _, s := range pipeline.endState {
		if s.fn(r) {
			state = r.b.state
		}
	}
	return r.b.result(exit, reply, r.gen.streamed, state)
}

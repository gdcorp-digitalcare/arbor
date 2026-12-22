package loop

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Compaction (model.md §9) is non-destructive and provenance-linked: what
// leaves the window is folded into a summary, never dropped. The summary is
// one user item at the head of the history, journaled as a model response in
// the epoch that made it, carrying the epochs it covers, the covered span as
// an artifact, the recall table as of then, and how many items the fold kept
// (they were journaled before it); a later activation walks the journal back
// to it and through what it kept, no further (domain.RebuildHistory), and
// recall can deep-dive to the originals. It runs inline, before the turn's first call, on the context
// module's maintenance model when it names one, and only once the slack
// beyond the window has filled, so it is rare and its latency bounded. The
// kept span is untouched (append-only for providers that bind reasoning to
// the turns it was made in).

const (
	compactInstructions = "You are condensing the earlier part of a conversation so it can be carried forward compactly. " +
		"Write a faithful summary of the items that follow: what the user asked and said, what was answered or decided, " +
		"identifiers, preferences, commitments, open threads, and any tool results that still matter. Keep every identifier, " +
		"number, code, time, name and quoted value exactly as written; summarize only the prose around them. Drop pleasantries. " +
		"Write in the third person, as plain prose or short bullets, under 300 words. Reply with the summary only."
	compactAsk = "Summarize the conversation above."
)

// compactAfter is the slack beyond the window before compaction: the
// module's, or half the window; halved again under budget pressure (§10.2,
// lever 2: compact earlier and harder).
func (r *run) compactAfter() int {
	n := r.contextConfig().CompactAfter
	if n <= 0 {
		n = r.e.cfg.Window / 2
	}
	if r.budgetMode() != domain.BudgetNormal {
		n /= 2
	}
	return max(n, 1)
}

// foldMaxTokens is the output budget of a fold's request: the summary is
// under 300 words, and the rest is room for a model that thinks first (a
// reasoning model's thinking is spent from the same output limit, and one that
// spends it all returns no text).
const foldMaxTokens = 4096

// foldEffort is the reasoning level of a fold's request where the candidate
// reasons at all: the lowest every provider takes (chat and responses pass it
// on, Anthropic sets its effort or its thinking budget; "none" is not taken by
// every reasoning model, and a fold with no reasoning configured sends none).
const foldEffort = "low"

// foldPolicy is policy with an output budget and the lowest reasoning effort
// on every candidate (the gateway sends the candidate's, never the
// request's), so a fold is not cut short or spent on thinking by the agent's
// own settings. A candidate that names no reasoning keeps none: a level sent
// to a model without reasoning is refused by some providers.
func foldPolicy(policy domain.ModelPolicy) domain.ModelPolicy {
	cs := append([]domain.ModelConfig(nil), policy.Candidates...)
	for i := range cs {
		cs[i].MaxTokens = foldMaxTokens
		if cs[i].Reasoning != "" && cs[i].Reasoning != "none" {
			cs[i].Reasoning = foldEffort
		}
	}
	policy.Candidates = cs
	return policy
}

// emptyCause says why a fold's response holds no summary, from what the
// response carries: the provider's stop reason (a content filter, which
// is also Anthropic's refusal; a length cut), a tool call, thinking with no
// text, or a completion that is simply empty.
func emptyCause(resp *model.Response) string {
	switch {
	case resp.Finish == model.FinishContentFilter:
		return "content_filter"
	case resp.Finish == model.FinishLength:
		return "length"
	case len(resp.Calls()) > 0:
		return "tool_call"
	}
	for _, it := range resp.Output {
		if it.Kind() == domain.ItemReasoning {
			return "reasoning_only"
		}
	}
	return "empty"
}

// maintenancePolicy is the policy summaries run on: the module's
// maintenance model where it names one (the matching candidate, or the
// primary's endpoint with that model), else the agent's own.
func (r *run) maintenancePolicy(policy domain.ModelPolicy) domain.ModelPolicy {
	name := r.contextConfig().Maintenance
	if name == "" || len(policy.Candidates) == 0 {
		return policy
	}
	for _, c := range policy.Candidates {
		if c.Model == name {
			return domain.ModelPolicy{Candidates: []domain.ModelConfig{c}, Strategy: policy.Strategy}
		}
	}
	c := policy.Candidates[0]
	c.Model = name
	return domain.ModelPolicy{Candidates: []domain.ModelConfig{c}, Strategy: policy.Strategy}
}

// settleHistory brings the loaded history to size: folded into a summary
// when the context strategy says so (by default: the window outgrew its
// items by the slack, or the estimate its token budget) and the module
// allows, windowed otherwise.
//
// The window (model.md §9) follows two rules. The pin rule: the newest
// summary heads the history until the next fold; it is never trimmed and
// does not count toward the window (the estimate's Items leave it out), so
// when the items after it outgrow the window and its slack that is a fold,
// whose summary carries this one (its user turns included). The
// trim-in-steps rule: between folds nothing slides; a window that is not
// folded (compaction off for the agent's budget, a strategy that declined,
// an empty summary) keeps up to window + slack items and, past that, cuts
// back to the window in one step, so consecutive requests share their
// prefix (the provider's prompt cache) until the slack is used up again.
func (r *run) settleHistory(ctx context.Context, policy domain.ModelPolicy) error {
	all, epochs := r.conv.history, r.conv.epochs
	keep, slack := r.e.cfg.Window, 0
	compacting := !r.contextConfig().NoCompaction
	if compacting {
		// with compaction off the walk is bounded by the window and its head
		// moves every turn: there is no stable prefix to step from
		slack = r.compactAfter()
	}
	// an exhausted pool runs no maintenance (§10.2: hard caps bite maintenance activations, never the turn)
	if compacting && r.budgetMode() != domain.BudgetExhausted && len(all) > 0 && !r.foldBackedOff(all) {
		lim, est, strat := r.contextLimits(), r.estimate(all), r.strategy(ctx)
		if strat.ShouldFold(lim, est) {
			// never split a call from its result
			n := cleanCut(all, min(max(strat.Fold(lim, est, all), 0), len(all)))
			if n > 0 && n < len(all) {
				summary, err := r.compact(ctx, policy, all[:n], epochs[:n], foldOf{trigger: foldTrigger(lim, est), est: est, kept: len(all) - n})
				if err != nil {
					return err
				}
				if summary != nil {
					r.conv.history = append([]domain.Item{*summary}, all[n:]...)
					r.conv.epochs = append([]int64{r.agent.Epoch}, epochs[n:]...)
					r.conv.withheld = 0
					return nil
				}
			}
		}
	}
	kept := windowKeep(all, keep, slack)
	r.conv.withheld = len(all) - len(kept)
	r.conv.history = make([]domain.Item, 0, len(kept))
	r.conv.epochs = make([]int64, 0, len(kept))
	for _, i := range kept {
		r.conv.history = append(r.conv.history, all[i])
		r.conv.epochs = append(r.conv.epochs, epochs[i])
	}
	return nil
}

// countItems is how many of items count toward the window: a summary does
// not (the pin rule).
func countItems(items []domain.Item) int {
	n := 0
	for _, it := range items {
		if !domain.IsCompaction(it) {
			n++
		}
	}
	return n
}

// modelFreeAfter is how many folds in a row may return no summary before the
// next is made without the model (foldWithoutModel).
const modelFreeAfter = 3

// foldBackedOff says a fold that returned no summary is not asked again
// yet: the history, the items a fold would cover and keep, has not grown by
// another slack (compactAfter) since that fold was asked, the slack doubled
// for each failure in a row past the first (domain.FoldFailure.FoldWait). Until it has the
// history is windowed as it was, so a model that cannot fold costs a call
// per slack of history and not one per turn.
func (r *run) foldBackedOff(history []domain.Item) bool {
	f := r.conv.foldFailed
	return f != nil && countItems(history)-f.Items < f.FoldWait(r.compactAfter())
}

// foldOf is why a fold runs: what triggered it and the estimate it saw.
type foldOf struct {
	trigger string
	est     domain.ContextEstimate
	kept    int // the items after the cut: journaled before the summary, and not covered by it
}

// coveredSpan is the epochs a fold's summary stands for. An item counts at
// its epoch, except a covered summary: it is stamped with the epoch that
// folded it (settleHistory), ahead of the items that fold kept, but stands
// for its own span. So the span starts where the oldest covered summary's
// did and runs through the newest epoch any covered item stands for (found
// by the soak rerun: taking the first and last item's epoch keyed the
// second fold "span:e20-e19").
func coveredSpan(covered []domain.Item, epochs []int64) (from, through int64) {
	for i, it := range covered {
		lo, hi := epochs[i], epochs[i]
		if it.Arbor != nil && it.Arbor.Compaction != nil {
			lo, hi = it.Arbor.Compaction.FromEpoch, it.Arbor.Compaction.ThroughEpoch
		}
		if i == 0 {
			from, through = lo, hi
			continue
		}
		from, through = min(from, lo), max(through, hi)
	}
	return from, through
}

// compact summarizes the covered items and journals the compaction item.
// nil, nil when the model had nothing to say: the items are windowed this
// time and folded on a later activation. The user's own turns are never
// left to the summary alone (§14): each is recallable by its position in
// the stored span, or, with nothing to store it, carried verbatim.
func (r *run) compact(ctx context.Context, policy domain.ModelPolicy, covered []domain.Item, epochs []int64, why foldOf) (*domain.Item, error) {
	from, through := coveredSpan(covered, epochs)
	items := append(forModel(covered, r.cfg.voices), domain.UserText(compactAsk))
	mp := foldPolicy(r.maintenancePolicy(policy))
	req := model.Request{Instructions: compactInstructions, Items: items}
	digest := r.digestOf(req, mp, domain.DigestItems{History: len(covered), Total: len(items)}, false, 0)
	resp, err := r.call(ctx, "arbor.loop.compact", mp, req,
		attribute.Int("context.covered", len(covered)), attribute.Int64("context.from_epoch", from), attribute.Int64("context.through_epoch", through))
	if err != nil {
		return nil, fmt.Errorf("loop: compaction: %w", err)
	}
	cost := r.llmCost(resp)
	r.b.res.Meter = r.b.res.Meter.Plus(cost)
	summary := strings.TrimSpace(resp.Text())
	if summary == "" {
		cause := emptyCause(resp)
		r.log.WarnContext(ctx, "compaction: the model returned no summary; the window stands", slog.String("model", resp.Served.Model),
			slog.String("cause", cause), slog.String("finish", string(resp.Finish)), slog.String("finish_detail", resp.FinishDetail))
		// the fold waits for another slack of history (foldBackedOff); the
		// note says so, in the step of the call that answered
		items := countItems(covered) + why.kept
		failures := 1
		if f := r.conv.foldFailed; f != nil {
			failures = f.Failures + 1
		}
		r.conv.foldFailed = &domain.FoldFailure{Items: items, Failures: failures}
		r.b.stageEvent(domain.LedgerEventFoldFailed, domain.FoldFailedPayload{AgentID: r.agent.ID, Cause: cause, Finish: string(resp.Finish), FinishDetail: resp.FinishDetail, Model: resp.Served.Model, Items: items, Covered: len(covered), Failures: failures})
		if err := r.journalModel(ctx, nil, cost, digest); err != nil {
			return nil, err
		}
		if failures >= modelFreeAfter {
			return r.foldWithoutModel(ctx, covered, epochs, why, cause)
		}
		return nil, nil
	}
	comp := r.foldSpan(ctx, covered, epochs, why, from, through)
	item := domain.UserText(summary)
	item.Arbor = &domain.ItemMeta{Kind: domain.ItemKindCompaction, Served: &resp.Served, Usage: &resp.Usage, Cost: &resp.Cost, Exchange: r.gen.exchange, Compaction: comp}
	fold := map[string]any{"model": resp.Served.Model}
	if resp.Finish == model.FinishLength {
		// a summary the output limit cut: kept, and the operator told it may be truncated
		fold["finish"] = string(resp.Finish)
	}
	if err := r.journalFold(ctx, item, covered, why, fold, cost, digest); err != nil {
		return nil, err
	}
	return &item, nil
}

// foldSpan is the compaction record of a fold over covered: the cover rule's
// input (domain.RebuildHistory: the summary is journaled after the items the
// fold kept, and a later walk must not take them for covered), the covered
// span stored as an artifact and indexed, and the user's turns recallable by
// position in it (or carried verbatim when nothing stores it: Ref is then
// empty).
func (r *run) foldSpan(ctx context.Context, covered []domain.Item, epochs []int64, why foldOf, from, through int64) *domain.Compaction {
	comp := &domain.Compaction{FromEpoch: from, ThroughEpoch: through, Items: len(covered), Kept: why.kept}
	if r.e.cfg.Artifacts != nil {
		art, err := r.e.cfg.Artifacts.Put(ctx, r.agent.SessionID, "application/json", mustJSON(covered), r.agent.ID, r.e.cfg.Clock.Now())
		if err != nil {
			r.log.WarnContext(ctx, "compaction: the covered span was not stored; the summary stands alone", slog.Any("error", err))
		} else {
			comp.Ref, comp.Key = art.Ref, fmt.Sprintf("span:e%d-e%d", from, through)
			comp.UserTurns = foldedTurns(covered, epochs, comp.Key, r.cfg.voices)
			desc := fmt.Sprintf("transcript of turns %d–%d (%d items), summarized above", from, through, len(covered))
			if keys := turnKeys(comp.UserTurns, comp.Key); keys != "" {
				desc += "; the user's own words, verbatim: " + keys
			}
			span := domain.MemoryEntry{Key: comp.Key, Ref: comp.Ref, Description: desc}
			r.b.mu.Lock()
			r.memory.add(span)
			r.b.mu.Unlock()
		}
	}
	if comp.Ref == "" {
		comp.UserTurns = foldedTurns(covered, epochs, "", r.cfg.voices)
	}
	comp.Memory = r.memoryEntries()
	return comp
}

// journalFold records a fold: its audit row and its context_compacted note
// (fold holds what is the fold's own: the model, and the finish of a cut
// summary), the log line, and the compaction item as a model step.
func (r *run) journalFold(ctx context.Context, item domain.Item, covered []domain.Item, why foldOf, fold map[string]any, cost domain.Meter, digest *domain.StepDigest) error {
	comp := item.Arbor.Compaction
	fold["from_epoch"], fold["through_epoch"], fold["items"], fold["ref"] = comp.FromEpoch, comp.ThroughEpoch, len(covered), comp.Ref
	fold["trigger"], fold["est_tokens"], fold["last_input_tokens"], fold["ratio"], fold["user_turns"] = why.trigger, why.est.EstTokens, why.est.LastInputTokens, why.est.Ratio(), len(comp.UserTurns)
	audit := map[string]any{"event": "context.compacted"}
	for k, v := range fold {
		audit[k] = v
	}
	r.b.audit(audit)
	r.conv.foldFailed = nil
	// the loop's note, committed with the compaction's own checkpoint
	fold["agent_id"] = r.agent.ID
	r.b.stageEvent(domain.LedgerEventCompacted, fold)
	r.log.InfoContext(ctx, "context compacted", slog.Int64("from_epoch", comp.FromEpoch), slog.Int64("through_epoch", comp.ThroughEpoch), slog.Int("items", len(covered)), slog.Any("model", fold["model"]))
	return r.journalModel(ctx, []domain.Item{item}, cost, digest)
}

// foldWithoutModel folds covered with no model call, after the model has
// returned no summary modelFreeAfter times in a row: nothing is lost (§9: the
// span is stored whole, the user's turns are recallable by key) and the
// history is bounded again. The summary item is a fixed text that names the
// span, its epochs and the user's turns. It costs nothing, so it records no
// usage and no cost, and its note says model none and the last failure's
// cause. nil, nil when nothing stores the span: the window stands, as with
// any failed fold.
func (r *run) foldWithoutModel(ctx context.Context, covered []domain.Item, epochs []int64, why foldOf, cause string) (*domain.Item, error) {
	from, through := coveredSpan(covered, epochs)
	comp := r.foldSpan(ctx, covered, epochs, why, from, through)
	if comp.Ref == "" {
		return nil, nil
	}
	text := fmt.Sprintf("No summary was written for turns %d–%d (%d items): the model returned none %d times in a row. "+
		"The transcript is stored as %s; recall it by that key.", from, through, len(covered), modelFreeAfter, comp.Key)
	if keys := turnKeys(comp.UserTurns, comp.Key); keys != "" {
		text += " The user's own words, verbatim: " + keys + "."
	}
	item := domain.UserText(text)
	item.Arbor = &domain.ItemMeta{Kind: domain.ItemKindCompaction, Compaction: comp}
	if err := r.journalFold(ctx, item, covered, why, map[string]any{"model": "none", "cause": cause}, domain.Meter{}, nil); err != nil {
		return nil, err
	}
	return &item, nil
}

// modelFoldInTurn folds what the turn has so far before a model call whose
// estimate crosses the token budget (a before-model stage): a long
// tool-heavy exchange grows within the turn, where the fold before it
// cannot help. It folds as settleHistory does, over the history and the
// turn's journal so far (the newest kept, a call never split from its
// result): the summary call, the compaction item journaled in the turn
// with its note, and the summary heading the history, the kept items after
// it. The turn's first call is the prepare stage's; a turn without a
// budget, with compaction off, or with an exhausted pool folds nothing
// here.
func modelFoldInTurn(ctx context.Context, r *run, call int) decision {
	if call == 1 || r.contextConfig().NoCompaction || r.budgetMode() == domain.BudgetExhausted {
		return decision{verdict: goOn}
	}
	lim := r.contextLimits()
	if lim.MaxInputTokens <= 0 {
		return decision{verdict: goOn}
	}
	journal := r.conv.journal[r.conv.journalFrom:]
	all := make([]domain.Item, 0, len(r.conv.history)+len(journal)+len(r.conv.pending))
	all = append(append(append(all, r.conv.history...), journal...), r.conv.pending...)
	epochs := append([]int64(nil), r.conv.epochs...)
	for range len(journal) + len(r.conv.pending) {
		epochs = append(epochs, r.agent.Epoch)
	}
	est := r.estimate(all)
	if !overBudget(lim, est) {
		return decision{verdict: goOn}
	}
	// what is pending (not journaled yet) is never covered: only what the
	// journal holds can be recalled from the record
	folds := len(r.conv.history) + len(journal)
	if r.foldBackedOff(all[:folds]) {
		return decision{verdict: goOn}
	}
	n := cleanCut(all, min(max(r.strategy(ctx).Fold(lim, est, all), 0), folds))
	if n <= 0 || n >= folds {
		return decision{verdict: goOn}
	}
	summary, err := r.compact(ctx, r.conv.policy, all[:n], epochs[:n], foldOf{trigger: foldTrigger(lim, est), est: est, kept: folds - n})
	if err != nil {
		return decision{verdict: endTurn, err: err}
	}
	if summary == nil {
		return decision{verdict: goOn}
	}
	r.conv.history = append([]domain.Item{*summary}, all[n:folds]...)
	r.conv.epochs = append([]int64{r.agent.Epoch}, epochs[n:folds]...)
	r.conv.journalFrom = len(r.conv.journal)
	return decision{verdict: goOn}
}

// prepareFold folds or windows the history to size (a prepare stage).
func prepareFold(ctx context.Context, r *run, policy *domain.ModelPolicy) error {
	return r.settleHistory(ctx, *policy)
}

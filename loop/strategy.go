package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The context strategy (model.md §9 "Context strategy"): the loop composes
// each request from the window, the journal, pending, the dynamic tail and
// the tools; a domain.ContextStrategy decides when the window folds, how
// much of it, and how a child's report is admitted. The loop measures
// (domain.Estimate, anchored on the provider's reported usage) and does
// what the decisions call for (the summary call, the artifacts, the recall
// entries). The tail's shape and the tool list are not the strategy's.

// DefaultStrategy is the default context strategy: fold when the window
// outgrows its items by the slack, or the estimate its token budget; fold
// the oldest items down to the window, and, on a token trigger, down to
// FoldTo of the budget; admit a report whole up to the cap.
type DefaultStrategy struct{}

var _ domain.ContextStrategy = DefaultStrategy{}

// ShouldFold implements domain.ContextStrategy.
func (DefaultStrategy) ShouldFold(lim domain.ContextLimits, est domain.ContextEstimate) bool {
	return est.Items > lim.Window+lim.Slack || overBudget(lim, est)
}

// Fold implements domain.ContextStrategy: at least what leaves the window;
// over the budget, what it takes for the newest items and the overhead to
// fit FoldTo of it. The overhead is what the estimate holds beyond the
// items at the ratio (the instructions, the tools, the tail, the batch, and
// whatever the anchor measured that chars do not), never less than the
// instructions, tools and batch at the ratio: it stays whatever folds. The
// newest item stays.
func (DefaultStrategy) Fold(lim domain.ContextLimits, est domain.ContextEstimate, items []domain.Item) int {
	if len(items) == 0 {
		return 0
	}
	cut := max(len(items)-lim.Window, 0)
	if overBudget(lim, est) {
		overhead := max(est.EstTokens-est.Tokens(est.Chars), est.Tokens(est.FixedChars+est.IncomingChars))
		target := int64(float64(lim.MaxInputTokens)*lim.FoldTo) - overhead
		var sum int64
		kept := 0
		for i := len(items) - 1; i >= 0; i-- {
			sum += est.Tokens(domain.ItemChars(items[i]))
			if sum > target {
				break
			}
			kept++
		}
		cut = max(cut, len(items)-kept)
	}
	return min(cut, len(items)-1)
}

// AdmitReport implements domain.ContextStrategy.
func (DefaultStrategy) AdmitReport(lim domain.ContextLimits, report domain.Item) (domain.Item, bool) {
	return report, lim.ChildReportMaxChars > 0 && len(report.Text()) > lim.ChildReportMaxChars
}

func overBudget(lim domain.ContextLimits, est domain.ContextEstimate) bool {
	return lim.MaxInputTokens > 0 && est.EstTokens > lim.MaxInputTokens
}

// foldTrigger names what made a fold: the token budget, the item count, or
// the strategy alone.
func foldTrigger(lim domain.ContextLimits, est domain.ContextEstimate) string {
	switch {
	case overBudget(lim, est):
		return "tokens"
	case est.Items > lim.Window+lim.Slack:
		return "items"
	}
	return "strategy"
}

// strategy is the agent's context strategy: the one its context module
// names among the engine's (Config.Strategies), the default otherwise. An
// unknown name is audited once and runs the default: the strategy shapes
// cost, never correctness.
func (r *run) strategy(ctx context.Context) domain.ContextStrategy {
	if r.conv.strat != nil {
		return r.conv.strat
	}
	name := r.contextConfig().Strategy
	if name == "" {
		name = domain.DefaultContextStrategy
	}
	s, ok := r.e.cfg.Strategies[name]
	switch {
	case ok && s != nil:
	case name == domain.DefaultContextStrategy:
		s = DefaultStrategy{}
	default:
		r.b.audit(map[string]any{"event": "context.strategy_unknown", "strategy": name})
		r.log.WarnContext(ctx, "unknown context strategy; the default runs", slog.String("strategy", name))
		s = DefaultStrategy{}
	}
	r.conv.strat = s
	return s
}

// contextLimits are the bounds of this activation (domain.ContextLimits).
func (r *run) contextLimits() domain.ContextLimits {
	cfg := r.contextConfig()
	lim := domain.ContextLimits{Window: r.e.cfg.Window, Slack: r.compactAfter(), MaxInputTokens: max(cfg.MaxInputTokens, 0),
		FoldTo: cfg.FoldTo, ChildReportMaxChars: cfg.ChildReportMaxChars}
	if lim.MaxInputTokens == 0 && len(r.conv.policy.Candidates) > 0 {
		// unset: the model's window, less its reply's room
		c := r.conv.policy.Candidates[0]
		lim.MaxInputTokens = domain.DefaultInputBudget(c.ContextWindow, c.MaxTokens)
	}
	if lim.FoldTo <= 0 || lim.FoldTo >= 1 {
		lim.FoldTo = domain.DefaultFoldTo
	}
	switch {
	case lim.ChildReportMaxChars == 0:
		lim.ChildReportMaxChars = domain.DefaultChildReportMaxChars
	case lim.ChildReportMaxChars < 0:
		lim.ChildReportMaxChars = 0
	}
	return lim
}

// estimate measures the loaded history (domain.Estimate): the fixed part is
// the instructions and the offered tools, the incoming part the batch.
func (r *run) estimate(items []domain.Item) domain.ContextEstimate {
	fixed := len(r.req.Instructions)
	for _, t := range r.tools.offered() {
		fixed += toolChars(t.Name, t.Description, t.Parameters)
	}
	batch := r.req.Messages
	if batch == nil {
		batch = r.req.Turn.Batch
	}
	incoming := 0
	for _, m := range batch {
		incoming += len(payloadText(m.Payload))
	}
	return domain.Estimate(items, fixed, incoming, r.conv.ratio)
}

func toolChars(name, description string, params json.RawMessage) int {
	return len(name) + len(description) + len(params)
}

// observedRatio is tokens per character as the newest of steps measured
// it: a step whose digest counted chars and whose items carry the call's
// usage (a summary's counts too: its digest counted the span it read). 0
// when none did.
func observedRatio(steps []domain.TurnStep) float64 {
	for i := len(steps) - 1; i >= 0; i-- {
		d := domain.DigestOf(steps[i].Entries)
		if d == nil || d.Chars <= 0 {
			continue
		}
		items := journalItems(steps[i : i+1])
		for j := len(items) - 1; j >= 0; j-- {
			if m := items[j].Arbor; m != nil && m.Usage != nil && m.Usage.Prompt() > 0 {
				return float64(m.Usage.Prompt()) / float64(d.Chars)
			}
		}
	}
	return 0
}

// ---- child reports ---------------------------------------------------------------

// reportPlaceholder is the placeholder kind of a child report stored past
// the cap.
const reportPlaceholder = "child_report"

// admitReports puts every pending child report through the strategy before
// the model reads it: one past the cap is stored as an artifact and
// admitted as a placeholder with a report:<child>:<seq> entry (its
// transcript index has it, derived from the placeholder), so a fan-out
// cannot fill the window. Without an artifact store a report is admitted
// whole: nothing could bring it back.
func (r *run) admitReports(ctx context.Context) {
	var lim *domain.ContextLimits
	for i, it := range r.conv.pending {
		if it.Arbor == nil || domain.MessageKind(it.Arbor.Kind) != domain.KindChildReport {
			continue
		}
		if _, ok := reportPlaceholderOf(it); ok {
			continue // admitted already
		}
		if lim == nil {
			l := r.contextLimits()
			lim = &l
		}
		admitted, placeholder := r.strategy(ctx).AdmitReport(*lim, it)
		if !placeholder || r.e.cfg.Artifacts == nil {
			r.conv.pending[i] = admitted
			continue
		}
		text := admitted.Text()
		art, err := r.e.cfg.Artifacts.Put(ctx, r.agent.SessionID, "text/plain", []byte(text), r.agent.ID, r.e.cfg.Clock.Now())
		if err != nil {
			r.log.WarnContext(ctx, "child report not stored as an artifact; admitted whole", slog.String("child", it.Arbor.From), slog.Any("error", err))
			r.conv.pending[i] = admitted
			continue
		}
		ph := placeholderFor(text)
		ph.Kind, ph.Ref, ph.Key = reportPlaceholder, art.Ref, fmt.Sprintf("%s:%s:%d", domain.MemoryKindReport, it.Arbor.From, it.Arbor.Seq)
		item := domain.UserText(string(mustJSON(ph)))
		meta := *it.Arbor
		item.Arbor = &meta
		r.conv.pending[i] = item
		e := reportEntryOf(meta.From, ph)
		r.b.mu.Lock()
		r.memory.add(e)
		r.b.mu.Unlock()
		r.b.audit(map[string]any{"event": "context.report_stored", "child": meta.From, "seq": meta.Seq, "chars": len(text), "key": ph.Key, "ref": art.Ref})
	}
}

// reportPlaceholderOf is the placeholder a report item was admitted as.
func reportPlaceholderOf(it domain.Item) (Placeholder, bool) {
	if it.Arbor == nil || domain.MessageKind(it.Arbor.Kind) != domain.KindChildReport {
		return Placeholder{}, false
	}
	text := strings.TrimSpace(it.Text())
	if !strings.HasPrefix(text, "{") {
		return Placeholder{}, false
	}
	var ph Placeholder
	if json.Unmarshal([]byte(text), &ph) != nil || ph.Kind != reportPlaceholder || ph.Key == "" {
		return Placeholder{}, false
	}
	return ph, true
}

// reportEntry is the working-memory entry a stored report's item stands
// for (entryFromItem), so a rebuild from the journal reproduces it.
func reportEntry(it domain.Item) (domain.MemoryEntry, bool) {
	ph, ok := reportPlaceholderOf(it)
	if !ok || ph.Ref == "" {
		return domain.MemoryEntry{}, false
	}
	return reportEntryOf(it.Arbor.From, ph), true
}

func reportEntryOf(child string, ph Placeholder) domain.MemoryEntry {
	preview := strings.Join(strings.Fields(ph.Preview), " ")
	if len(preview) > memoryPreview {
		preview = preview[:memoryPreview] + "…"
	}
	return domain.MemoryEntry{Key: ph.Key, Description: fmt.Sprintf("report from %s, %d chars: %s", child, ph.Bytes, preview), Ref: ph.Ref}
}

// renderReport is what the model reads of a stored report.
func renderReport(from string, ph Placeholder) string {
	return fmt.Sprintf("[report from %s] (a long report, %d chars, stored as %s: recall it for the whole) %s…", from, ph.Bytes, ph.Key, ph.Preview)
}

// ---- user turns: verbatim or recallable (§14) --------------------------------------

// foldedTurns are the user's own turns among the covered items, by
// position, and those an earlier summary in the span carried: with a
// stored span each is recallable by key, without one it rides verbatim
// (with its speaker under voices).
func foldedTurns(covered []domain.Item, epochs []int64, spanKey string, v *voices) []domain.FoldedTurn {
	var out []domain.FoldedTurn
	for i, it := range covered {
		if it.Arbor != nil && it.Arbor.Compaction != nil {
			out = append(out, it.Arbor.Compaction.UserTurns...)
			continue
		}
		if !domain.IsUserTurn(it) {
			continue
		}
		ft := domain.FoldedTurn{Pos: i, Epoch: epochs[i]}
		if it.Arbor != nil {
			ft.Seq = it.Arbor.Seq
		}
		if spanKey != "" {
			ft.Key = fmt.Sprintf("%s#%d", spanKey, i)
		} else {
			ft.Text = spoken(it, v)
		}
		out = append(out, ft)
	}
	return out
}

// turnKeys lists the keys of turns stored in spanKey compactly
// ("span:e4-e6#0, #2, #4"), or "".
func turnKeys(turns []domain.FoldedTurn, spanKey string) string {
	var parts []string
	for _, t := range turns {
		base, pos, ok := domain.PositionKey(t.Key)
		if !ok || base != spanKey {
			continue
		}
		if len(parts) == 0 {
			parts = append(parts, t.Key)
			continue
		}
		parts = append(parts, fmt.Sprintf("#%d", pos))
	}
	return strings.Join(parts, ", ")
}

// verbatimTurns is the user item that carries a summary's verbatim turns
// (those no stored span holds) after it, or false.
func verbatimTurns(c *domain.Compaction) (domain.Item, bool) {
	var sb strings.Builder
	for _, t := range c.UserTurns {
		if t.Key != "" || t.Text == "" {
			continue
		}
		if sb.Len() == 0 {
			sb.WriteString("[the user's own words in the summarized part, verbatim]")
		}
		sb.WriteString("\n- ")
		sb.WriteString(t.Text)
	}
	if sb.Len() == 0 {
		return domain.Item{}, false
	}
	return domain.UserText(sb.String()), true
}

// recallAt brings back one item of a stored span by its position
// (span:e4-e6#2): a message's text verbatim (a user message with its
// speaker under voices), any other item as journaled.
func (r *run) recallAt(ctx context.Context, base string, pos int) (json.RawMessage, error) {
	var e domain.MemoryEntry
	found := false
	for _, cur := range r.memoryEntries() {
		if cur.Key == base {
			e, found = cur, true
			break
		}
	}
	switch {
	case !found:
		return nil, fmt.Errorf("no entry %q in working memory", base)
	case e.Ref == "":
		return nil, fmt.Errorf("entry %q holds no transcript to recall a position from", base)
	case r.e.cfg.Artifacts == nil:
		return nil, fmt.Errorf("entry %q is an artifact and this node has no artifact store", base)
	}
	data, err := r.readArtifact(ctx, e.Ref) // the session's own home (fork.go)
	if err != nil {
		return nil, fmt.Errorf("read artifact %s: %w", e.Ref, err)
	}
	var items []domain.Item
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("entry %q is not a transcript", base)
	}
	if pos < 0 || pos >= len(items) {
		return nil, fmt.Errorf("%s holds positions 0–%d; there is no #%d", base, len(items)-1, pos)
	}
	if it := items[pos]; it.Kind() == domain.ItemMessage {
		return mustJSON(spoken(it, r.cfg.voices)), nil
	}
	return mustJSON(items[pos]), nil
}

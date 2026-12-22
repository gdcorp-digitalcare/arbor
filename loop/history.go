package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
)

// loadHistory is the journal from the last compaction on (model.md §9, the
// cover rule: the summary, the items its fold kept, which were journaled
// before it, and everything after it), or, when there is none, the prior
// epochs newest first (bounded by the window once compaction is off),
// followed by every item of the resumed epoch. It fills r.conv.history and
// r.conv.epochs (one epoch per item); settleHistory folds or windows them.
func (r *run) loadHistory(ctx context.Context) error {
	a := r.agent
	var resumeEpoch int64 = -1
	if len(r.conv.resumeSteps) > 0 {
		resumeEpoch = r.conv.resumeSteps[0].Epoch
	}
	// The context cache (model.md §9): the history through an earlier epoch,
	// written by a previous activation once those epochs were complete. It is
	// never authoritative: what it covers is skipped, what it does not is
	// read from the journal, and a missing or stale entry costs a full walk.
	var prior []domain.Item
	var priorEpochs []int64
	var from int64 = 1
	c, hit := r.readContextCache(ctx)
	hit = hit && c.ThroughEpoch < a.Epoch && len(c.Epochs) == len(c.Items)
	if hit {
		prior, priorEpochs, from = c.Items, c.Epochs, c.ThroughEpoch+1
		r.memory.entries = append([]domain.MemoryEntry(nil), c.Memory...)
		if len(c.Tools) > 0 {
			r.tools.prev, r.tools.prevKnown = c.Tools, true
		}
	}
	var lastDigest *domain.StepDigest // the newest walked model call that was offered tools
	r.conv.ratio = observedRatio(r.conv.resumeSteps)
	compacting := !r.contextConfig().NoCompaction
	var newer []domain.Item
	var newerEpochs []int64
	var newerSteps []domain.TurnStep // oldest first, for the failed folds' notes
	// more says whether the walk reads the epoch next: past the newest
	// summary, only while the items it kept reach back that far (the cover
	// rule, domain.RebuildHistory: the summary is journaled after the items
	// its fold kept); before one, while compacting (the walk ends at a
	// summary), or a cache carries the rest, or the window is not full.
	more := func(epoch int64) bool {
		if k := compactionIndex(newer); k >= 0 {
			back := 0
			for _, it := range newer[:k] {
				if !domain.IsCompaction(it) {
					back++
				}
			}
			return newer[k].Arbor.Compaction.Keeps(back+1, epoch)
		}
		return compacting || len(prior) > 0 || len(newer) < r.e.cfg.Window
	}
	// The walk reads prior epochs newest first, down to the cache, the
	// epoch bound (MaxEpochs epochs back) and the cover rule (more), from
	// the agent's own ledger (journal_walk.go).
	walk := r.historySource(ctx, max(from, a.Epoch-int64(r.e.cfg.MaxEpochs)))
	for {
		epoch, ok, err := walk.next(ctx)
		if err != nil {
			return fmt.Errorf("loop: read the journal: %w", err)
		}
		if !ok || !more(epoch) {
			break
		}
		if resumeEpoch >= 0 && epoch >= resumeEpoch { // carried by Resume (a turn may span epochs)
			if err := walk.skip(ctx, epoch); err != nil {
				return fmt.Errorf("loop: read the journal: %w", err)
			}
			continue
		}
		steps, err := walk.steps(ctx, epoch)
		if err != nil {
			return fmt.Errorf("loop: load steps for epoch %d: %w", epoch, err)
		}
		if lastDigest == nil {
			lastDigest = lastToolDigest(steps)
		}
		if r.conv.ratio == 0 {
			r.conv.ratio = observedRatio(steps)
		}
		newerSteps = append(append([]domain.TurnStep(nil), steps...), newerSteps...)
		items := journalItems(steps)
		epochs := make([]int64, len(items))
		for i := range epochs {
			epochs[i] = epoch
		}
		newer = append(items, newer...)
		newerEpochs = append(epochs, newerEpochs...)
	}
	// The history is the cached one, then the walked journal, rebuilt by the
	// cover rule: the newest summary, the items its fold kept, and
	// everything after it (what lies before is covered: in the summary, and
	// a recall away in its span).
	all, epochs := rebuild(append(append([]domain.Item(nil), prior...), newer...), append(append([]int64(nil), priorEpochs...), newerEpochs...))
	// The transcript index (§9) is derived from every walked item, windowed
	// or not, on top of what the cache carried (the table as of its items,
	// trimmed, so they are not scanned again): what leaves the window stays
	// one recall away.
	r.memory.scan(newer)
	r.trimMemory()
	var foldFailed *domain.FoldFailure
	if hit {
		foldFailed = c.FoldFailed
	}
	foldFailed = foldFailedAfter(foldFailed, newerSteps)
	if lastDigest != nil {
		r.tools.prev, r.tools.prevKnown = lastDigest.ToolRefs()
	}
	// Every epoch before this one is complete now (the resumed one is
	// carried by Resume, not the cache), so the history is cacheable through
	// the last of them, with the recall table and the tool set as of then.
	if resumeEpoch < 0 && a.Epoch > 1 {
		snap := domain.ContextSnapshot{ThroughEpoch: a.Epoch - 1, Items: all, Epochs: epochs, Memory: r.memory.snapshot(), FoldFailed: foldFailed}
		if r.tools.prevKnown {
			snap.Tools = r.tools.prev
		}
		r.writeContextCache(ctx, snap)
	}
	if d := lastToolDigest(r.conv.resumeSteps); d != nil {
		r.tools.prev, r.tools.prevKnown = d.ToolRefs()
	}
	r.conv.foldFailed = foldFailedAfter(foldFailed, r.conv.resumeSteps)
	resumed := journalItems(r.conv.resumeSteps)
	r.memory.scan(resumed)
	r.trimMemory()
	// a fold journaled before the crash heads the history too (rebuild
	// returned fresh slices, so appending does not touch the snapshot);
	// each resumed item keeps its own epoch (a turn may span epochs)
	for _, st := range r.conv.resumeSteps {
		for range journalItems([]domain.TurnStep{st}) {
			epochs = append(epochs, st.Epoch)
		}
	}
	r.conv.history, r.conv.epochs = rebuild(append(all, resumed...), epochs)
	return nil
}

// rebuild is items (and their epochs) in the order domain.RebuildHistory
// gives: the newest summary, what its fold kept, what came after.
func rebuild(items []domain.Item, epochs []int64) ([]domain.Item, []int64) {
	idx := domain.RebuildHistory(items, epochs)
	outItems, outEpochs := make([]domain.Item, 0, len(idx)), make([]int64, 0, len(idx))
	for _, i := range idx {
		outItems = append(outItems, items[i])
		outEpochs = append(outEpochs, epochs[i])
	}
	return outItems, outEpochs
}

// foldFailedAfter is the failed fold the steps leave standing, given the one
// before them: a context_fold_failed note sets it, a summary clears it, in
// the steps' order (a step's note, then its items, as the loop commits them:
// a fold that failed journals no item).
func foldFailedAfter(failed *domain.FoldFailure, steps []domain.TurnStep) *domain.FoldFailure {
	for _, st := range steps {
		for _, n := range st.Notes {
			if kind, ok := domain.LoopNoteKind(n.Type); ok && kind == domain.LedgerEventFoldFailed {
				var p domain.FoldFailedPayload
				if json.Unmarshal(n.Body, &p) == nil {
					failed = &domain.FoldFailure{Items: p.Items, Failures: max(p.Failures, 1)}
				}
			}
		}
		if compactionIndex(journalItems([]domain.TurnStep{st})) >= 0 {
			failed = nil
		}
	}
	return failed
}

// compactionIndex is the position of the last compaction item, or -1.
func compactionIndex(items []domain.Item) int {
	for i := len(items) - 1; i >= 0; i-- {
		if domain.IsCompaction(items[i]) {
			return i
		}
	}
	return -1
}

// contextConfig is the agent's context module config, zero without one or
// when it does not parse (buildTools reported that already).
func (r *run) contextConfig() domain.ContextConfig {
	cfg, _ := domain.ContextOf(r.agent)
	return cfg
}

// maxMemory is the recall table's bound: the context module's, or the
// engine's.
func (r *run) maxMemory() int {
	if cfg, err := domain.ContextOf(r.agent); err == nil && cfg.MaxMemory > 0 {
		return cfg.MaxMemory
	}
	return r.e.cfg.MaxMemory
}

// lastToolDigest is the digest of the last of steps whose model call was
// offered tools (a compaction's is not), or nil.
func lastToolDigest(steps []domain.TurnStep) *domain.StepDigest {
	for i := len(steps) - 1; i >= 0; i-- {
		if d := domain.DigestOf(steps[i].Entries); d != nil && len(d.Tools) > 0 {
			return d
		}
	}
	return nil
}

// readContextCache reads the cached history (domain.ContextSnapshot): the
// items of every epoch through ThroughEpoch since the last compaction (not
// windowed: what the window drops is what the next compaction folds), their
// epochs, the recall table and the tool set as of then.
func (r *run) readContextCache(ctx context.Context) (domain.ContextSnapshot, bool) {
	if r.e.cfg.ContextCache == nil {
		return domain.ContextSnapshot{}, false
	}
	raw, ok, err := r.e.cfg.ContextCache.Get(ctx, domain.ContextKey(r.agent.SessionID, r.agent.ID), r.e.cfg.Clock.Now())
	if err != nil || !ok {
		return domain.ContextSnapshot{}, false
	}
	var c domain.ContextSnapshot
	if json.Unmarshal(raw, &c) != nil || c.ThroughEpoch <= 0 {
		return domain.ContextSnapshot{}, false
	}
	return c, true
}

// writeContextCache is best effort: a cache that cannot be written costs a
// walk next time, nothing more. Its TTL is the agent's remaining lifetime.
func (r *run) writeContextCache(ctx context.Context, c domain.ContextSnapshot) {
	if r.e.cfg.ContextCache == nil {
		return
	}
	if c.Items == nil {
		c.Items = []domain.Item{}
	}
	ttl := time.Duration(0)
	if now := r.e.cfg.Clock.Now(); !r.agent.MaxLifetimeAt.IsZero() && r.agent.MaxLifetimeAt.After(now) {
		ttl = r.agent.MaxLifetimeAt.Sub(now)
	}
	if err := r.e.cfg.ContextCache.Set(ctx, domain.ContextKey(r.agent.SessionID, r.agent.ID), mustJSON(c), ttl, r.e.cfg.Clock.Now()); err != nil {
		r.log.DebugContext(ctx, "context cache not written", slog.Any("error", err))
	}
}

// prepareHistory loads the history: prior epochs since the last compaction,
// then the resumed epoch's rows (a prepare stage).
func prepareHistory(ctx context.Context, r *run, _ *domain.ModelPolicy) error {
	if r.needsJournal() {
		// read whole once, for the intercepts' stage, and walked by the
		// history from what was read (fork.go)
		if err := r.walkJournal(ctx); err != nil {
			return err
		}
	}
	return r.loadHistory(ctx)
}

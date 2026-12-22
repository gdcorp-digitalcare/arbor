package domain

// The transcript index and compaction (model.md §9).

// MemoryEntry is one row of an agent's transcript index: a key the model
// can pass to recall, and what it will get back. Keys are `{type}:{key}`:
// `tr:<tool>:<call>` for a tool result stored as an artifact,
// `report:<child>:<seq>` for a child's report, `span:e<from>-e<through>` for
// a compacted span. (What an agent remembers on purpose is a note of the
// memory module, not an entry here.)
type MemoryEntry struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Ref         string `json:"ref,omitempty"`   // artifact-backed: recall reads the artifact
	Value       string `json:"value,omitempty"` // an entry recorded before facts were notes carried its value
}

// ItemKindCompaction is the ItemMeta.Kind of a compaction item: a user
// message holding the summary of the items before it.
const ItemKindCompaction = "compaction"

// Compaction is the provenance of a summary item (§9: non-destructive,
// provenance-linked): the epochs it covers, the covered span as an artifact
// so recall can deep-dive to the originals, and the recall table as of the
// compaction, so entries derived from the covered items survive it.
//
// A fold summarizes the oldest items of the history and keeps the rest, and
// the compaction item is journaled when the fold runs: after the items it
// kept. What it covers is therefore not "everything journaled before it"
// but the cover rule (RebuildHistory): the history is the summary, then the
// Kept items journaled right before it, then everything journaled after it.
type Compaction struct {
	FromEpoch    int64         `json:"from_epoch"`
	ThroughEpoch int64         `json:"through_epoch"`
	Items        int           `json:"items"`
	Ref          string        `json:"ref,omitempty"`
	Key          string        `json:"key,omitempty"`
	Memory       []MemoryEntry `json:"memory,omitempty"`
	// UserTurns are the user's own turns the fold covered (§14: verbatim or
	// recallable, never paraphrased), by position; see FoldedTurn.
	UserTurns []FoldedTurn `json:"user_turns,omitempty"`
	// Kept is how many items the fold left uncovered: the newest Kept items
	// journaled before the compaction item, an older summary among them not
	// counted (this one covers it). A fold always keeps at least one item.
	Kept int `json:"kept,omitempty"`
}

// Keeps says whether an item journaled before the compaction item is in the
// history after it: back is its distance from the compaction item (1 = the
// item right before it, summaries not counted), epoch the epoch it was
// journaled in: the newest Kept items are.
func (c *Compaction) Keeps(back int, _ int64) bool {
	if c == nil || back < 1 {
		return false
	}
	return back <= c.Kept
}

// IsCompaction says whether an item is a summary (a compaction item).
func IsCompaction(it Item) bool {
	return it.Arbor != nil && it.Arbor.Kind == ItemKindCompaction
}

// RebuildHistory applies the cover rule to items in journal order (oldest
// first; epochs parallel, the epoch each was journaled in): the history is
// the newest compaction item, then the items it kept (Keeps) in journal
// order, then every item journaled after it. It returns indexes into items
// in history order, the compaction item first; with no compaction item,
// every index. An older summary before the newest is never kept (the newer
// one covers it, its user turns included), so items may also be a history
// already rebuilt (an older summary at its head) followed by newer journal
// items; a rebuilt history rebuilds to itself. A compaction item without
// provenance keeps nothing before it.
func RebuildHistory(items []Item, epochs []int64) []int {
	k := -1
	for i := len(items) - 1; i >= 0; i-- {
		if IsCompaction(items[i]) {
			k = i
			break
		}
	}
	if k < 0 {
		out := make([]int, len(items))
		for i := range out {
			out[i] = i
		}
		return out
	}
	c := items[k].Arbor.Compaction
	from, back := k, 0
	for i := k - 1; i >= 0; i-- {
		if IsCompaction(items[i]) {
			continue
		}
		back++
		var e int64
		if i < len(epochs) {
			e = epochs[i]
		}
		if !c.Keeps(back, e) {
			break
		}
		from = i
	}
	out := []int{k}
	for i := from; i < len(items); i++ {
		if i != k && !IsCompaction(items[i]) {
			out = append(out, i)
		}
	}
	return out
}

// FoldFailure is the folds that failed in a row: the items the history held
// when the newest was asked and how many have failed since a summary (the
// loop's context_fold_failed notes). The next fold waits for the history to
// grow by a slack doubled for each failure past the first, to MaxFoldBackoff
// slacks at most.
type FoldFailure struct {
	Items    int `json:"items"`
	Failures int `json:"failures"`
}

// MaxFoldBackoff is the most slacks of history a failing fold waits for.
const MaxFoldBackoff = 64

// FoldWait is how many items the history must grow by before the fold is
// asked again: slack × 2^(Failures-1), at most MaxFoldBackoff slacks.
func (f FoldFailure) FoldWait(slack int) int {
	return slack * min(1<<min(max(f.Failures-1, 0), 6), MaxFoldBackoff)
}

// ContextSnapshot is what the context cache holds under ContextKey (§9):
// the history through ThroughEpoch from the last compaction on, rebuilt by
// the cover rule (RebuildHistory; not windowed),
// the epoch of each item, the recall table as of then, and the tool set the
// agent's last committed model call was offered. It is derived from
// committed rows and never authoritative: a missing or stale snapshot costs
// a journal walk, which rebuilds the transcript index.
type ContextSnapshot struct {
	ThroughEpoch int64         `json:"through_epoch"`
	Items        []Item        `json:"items"`
	Epochs       []int64       `json:"epochs"`
	Memory       []MemoryEntry `json:"memory,omitempty"`
	Tools        []ToolRef     `json:"tools,omitempty"`
	// FoldFailed is the items the history held when the newest fold that
	// returned no summary was asked (the loop's context_fold_failed note),
	// nil when the newest fold folded or none failed.
	FoldFailed *FoldFailure `json:"fold_failed,omitempty"`
}

package domain

import (
	"math"
	"strings"
)

// The context strategy (model.md §9 "Context strategy"). The loop composes
// every request from the window, the journal, pending, the dynamic tail and
// the tools; a ContextStrategy decides, per activation, when the window
// folds, how much of it, and how a child's report is admitted. The loop
// implements the default (loop.DefaultStrategy) and does the work the
// decisions call for (the summary call, the artifact, the recall entry); a
// strategy only decides, so it is pure and needs nothing but this package.

// DefaultContextStrategy names the strategy an agent gets when its context
// module names none.
const DefaultContextStrategy = "default"

// Context defaults.
const (
	// DefaultFoldTo is the share of the token budget a token-triggered fold
	// aims to leave.
	DefaultFoldTo = 0.6
	// DefaultChildReportMaxChars is the largest child report admitted whole.
	DefaultChildReportMaxChars = 4000
	// DefaultTokensPerChar is the estimate before any usage was observed.
	DefaultTokensPerChar = 0.25
	// DefaultInputShare is the share of a model's context window a request
	// may fill when the model states no output bound (DefaultInputBudget).
	DefaultInputShare = 0.8
)

// DefaultInputBudget is the token budget of one request on a model of
// window tokens whose replies are bounded at maxOutput (0: unstated): the
// window less the output's room, or DefaultInputShare of the window when
// the output is unbounded or would take most of it; 0 when the window is
// unstated.
func DefaultInputBudget(window, maxOutput int) int64 {
	if window <= 0 {
		return 0
	}
	if maxOutput > 0 && maxOutput < window/2 {
		return int64(window - maxOutput)
	}
	return int64(float64(window) * DefaultInputShare)
}

// MemoryKindReport is the `{type}` of a child report stored past the cap:
// `report:<child>:<seq>`.
const MemoryKindReport = "report"

// ContextStrategy decides what the window keeps. Implementations are pure:
// no I/O, no clock. The loop consults it once per activation, before the
// first model call (ShouldFold, Fold), and once per child report it admits
// (AdmitReport).
type ContextStrategy interface {
	// ShouldFold says whether the window folds this activation.
	ShouldFold(lim ContextLimits, est ContextEstimate) bool
	// Fold is how many of the oldest items leave the window: summarized
	// with provenance, never dropped. The loop moves the cut forward so a
	// call and its result are never split; 0 folds nothing.
	Fold(lim ContextLimits, est ContextEstimate, items []Item) (cut int)
	// AdmitReport is the report item the model reads, and whether it is
	// admitted as a placeholder (the loop stores the item's text as an
	// artifact and lists a report: entry in working memory) instead of
	// whole.
	AdmitReport(lim ContextLimits, report Item) (Item, bool)
}

// ContextLimits are the bounds an activation runs under, resolved by the
// loop from the engine's settings, the agent's context module and budget
// pressure (§10.2: under pressure the slack halves).
type ContextLimits struct {
	Window              int     // items of prior turns the model sees
	Slack               int     // items beyond the window before an item-count fold
	MaxInputTokens      int64   // the request's token budget; 0 = item counts only
	FoldTo              float64 // the share of MaxInputTokens a token fold aims to leave
	ChildReportMaxChars int     // the largest report admitted whole; 0 = no cap
}

// ContextEstimate is the window as the loop measured it before folding.
// The provider's last reported prompt tokens anchor it: the anchor call's
// request held everything before the anchor item (its response), so the
// next request is that, plus what came after, at the observed tokens per
// character.
type ContextEstimate struct {
	// Items are the items in the window, the summary pinned at its head
	// aside: the summary is never trimmed and does not count toward the
	// window (§9, the pin rule).
	Items      int
	Chars      int // their characters (ItemChars)
	FixedChars int // the instructions and the tool definitions
	// IncomingChars is what the activation adds that no earlier request
	// held: the batch it was woken with.
	IncomingChars int
	EstTokens     int64 // the next request's input tokens, estimated
	// LastInputTokens is the prompt tokens (Usage.Prompt) of the anchor:
	// the newest response in the window that reported usage; 0 = none.
	LastInputTokens int64
	// Anchor is the anchor item's index in the window; -1 = none.
	Anchor int
	// LastRatio is tokens per character as last observed (a step's
	// prompt tokens over its digest's chars); 0 = never observed.
	LastRatio float64
}

// Ratio is the tokens per character the estimate runs on.
func (e ContextEstimate) Ratio() float64 {
	if e.LastRatio > 0 {
		return e.LastRatio
	}
	return DefaultTokensPerChar
}

// Tokens is chars at the estimate's ratio, rounded up.
func (e ContextEstimate) Tokens(chars int) int64 {
	return int64(math.Ceil(float64(chars) * e.Ratio()))
}

// Estimate measures items against an anchor. ratio is the last observed
// tokens per character (0 = unknown); fixed is the characters of what every
// request carries besides the items (instructions, tool definitions);
// incoming the characters of the batch about to join them. The
// anchor is the newest response in items that reported usage (a summary's
// usage measures the span it read, not the window, so a compaction item is
// never one).
func Estimate(items []Item, fixed, incoming int, ratio float64) ContextEstimate {
	est := ContextEstimate{Items: len(items), FixedChars: fixed, IncomingChars: incoming, Anchor: -1, LastRatio: ratio}
	if len(items) > 0 && IsCompaction(items[0]) {
		est.Items-- // the pinned summary (§9)
	}
	for i := len(items) - 1; i >= 0 && est.Anchor < 0; i-- {
		m := items[i].Arbor
		if m == nil || m.Usage == nil || m.Kind == ItemKindCompaction || m.Usage.Prompt() <= 0 {
			continue
		}
		est.Anchor, est.LastInputTokens = i, m.Usage.Prompt()
	}
	after := 0
	for i, it := range items {
		n := ItemChars(it)
		est.Chars += n
		if est.Anchor >= 0 && i >= est.Anchor {
			after += n
		}
	}
	if est.Anchor >= 0 {
		est.EstTokens = est.LastInputTokens + est.Tokens(after+incoming)
	} else {
		est.EstTokens = est.Tokens(est.Chars + fixed + incoming)
	}
	return est
}

// ItemChars is what of an item a model reads, in characters: its text, a
// call's name and arguments, a result's output.
func ItemChars(it Item) int {
	n := len(it.Text())
	switch it.Kind() {
	case ItemFunctionCall:
		n += len(it.Name) + len(it.Arguments)
	case ItemFunctionCallResult:
		n += len(it.OutputText())
	}
	return n
}

// Prompt is every input token of the call: the uncached, the cache reads
// and the cache writes (Input excludes both).
func (u Usage) Prompt() int64 { return u.Input + u.CacheRead + u.CacheWrite }

// FoldedTurn is one of the user's own turns a fold covered (§14: user turns
// are kept verbatim or recallable, never paraphrased). Pos is its position
// in the covered span; Key, when the span was stored, recalls it verbatim
// (`span:e<from>-e<through>#<pos>`); Text carries it verbatim when nothing
// stored the span, and the model reads it after the summary.
type FoldedTurn struct {
	Pos   int    `json:"pos"`
	Epoch int64  `json:"epoch"`
	Seq   int64  `json:"seq,omitempty"`
	Key   string `json:"key,omitempty"`
	Text  string `json:"text,omitempty"`
}

// IsUserTurn says whether an item is one of the user's own turns: a user
// message from the client edge or a boot's task, as opposed to a report,
// an event, a wake, a note, or a summary.
func IsUserTurn(it Item) bool {
	if it.Kind() != ItemMessage || it.Role != RoleUser {
		return false
	}
	if it.Arbor == nil {
		return true
	}
	switch it.Arbor.Kind {
	case "", string(KindUserMsg), string(KindBoot):
		return true
	}
	return false
}

// PositionKey splits a positional recall key (`span:e4-e5#2`) into the
// entry's key and the position; ok is false for any other key.
func PositionKey(key string) (base string, pos int, ok bool) {
	base, p, found := strings.Cut(key, "#")
	if !found || base == "" || p == "" {
		return key, 0, false
	}
	pos = 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return key, 0, false
		}
		pos = pos*10 + int(c-'0')
		if pos > 1<<20 {
			return key, 0, false
		}
	}
	return base, pos, true
}

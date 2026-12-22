package quality

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The shared shapes of the offline work (docs/2026-11-08-design-eval-v2.md §3): how a
// replay starts (Origin), what it is fed past its point (Feed), how far it
// goes (Until), how a run runs (Policy), and the checks every entity's
// writer applies. Each entity is stored whole as its JSON (the wire form
// the routes read and write), beside the columns a store lists and finds
// it by.

// Origin is where a case's replay starts: a prefix (the content digest of
// an archive file in the module's home; "" for a fresh start), the session
// and position the prefix was captured from (what it was cut from, never
// read again: the file is the origin), and the partition: a fresh
// start's is the one its replay opens in; a case cut from a session
// records the session's (set by the capture, never by a client), "" for an
// app with no partition: what the partition's erase finds the case by
// (Module.DeletePartition).
type Origin struct {
	Prefix  string `json:"prefix,omitempty"`
	Session string `json:"session,omitempty"`
	At      int64  `json:"at,omitempty"`
	// App and Partition are where the session's ledger first came from
	// (domain.ImportOriginOf): the session's own app and partition, or the
	// origin of the import or restore it is; what the partition's erase finds
	// the case by, whichever app the case lives in. A fresh start (no prefix,
	// no session) has no App: its Partition is where its replays open, and
	// the case holds none of that partition's content.
	App       string `json:"app,omitempty"`
	Partition string `json:"partition,omitempty"`
}

// Fresh says the case opens a fresh session rather than forking a prefix.
func (o Origin) Fresh() bool { return o.Prefix == "" && o.Session == "" }

// Feed kinds: what the replay is given past its point.
const (
	FeedRecorded  = "recorded"  // the origin's next inputs, replayed (usecase.FeedReplay)
	FeedGiven     = "given"     // Items, posted in order when the replay is at rest
	FeedSimulated = "simulated" // Items first, then the quality app's user in the participant's seat (simulate.go)
)

// Feed is what a replay is fed past its point: its kind; the items of a
// given feed (a simulated feed's are posted before the conversation); and
// a simulated feed's user: the persona it plays, the goal it pursues, the
// limit of its messages (Turns, DefaultTurns when 0) and the participant
// its messages are posted as ("": the service, to the entry root).
type Feed struct {
	Kind        string            `json:"kind"`
	Items       []json.RawMessage `json:"items,omitempty"`
	Persona     string            `json:"persona,omitempty"`
	Goal        string            `json:"goal,omitempty"`
	Turns       int               `json:"turns,omitempty"`
	Participant string            `json:"participant,omitempty"`
}

// Until kinds (docs/2026-10-21-design-eval.md §5.4): the replay stops when ...
const (
	UntilSteps = "steps" // Steps steps past the point have committed (the cap)
	UntilReply = "reply" // the subject's next model response is recorded
	UntilTurn  = "turn"  // the subject's turn ends
	UntilRest  = "rest"  // the session is at rest
	UntilClose = "close" // the session closes
	UntilNone  = "none"  // never
)

// Until is how far past its point a case's replay goes: a kind, and Steps
// (the count for steps; for reply and turn an optional backstop cap; none
// otherwise).
type Until struct {
	Kind  string `json:"kind"`
	Steps int64  `json:"steps,omitempty"`
}

// Base names a revision of an app: a revision or a label (at most one;
// neither is the app's latest). An experiment's base and a probe's are
// resolved to a revision when they are written.
type Base struct {
	Revision int    `json:"revision,omitempty"`
	Label    string `json:"label,omitempty"`
}

// QualityApp is the app Arbor ships for the module (apps/quality): the
// grader an eval's judge is by default (Grader) and the simulated user's
// root (UserRoot).
const QualityApp = "arbor-quality"

// JudgeTool is the tool a judge answers through: its arguments are the
// answer, read from the judge's session's ledger.
const JudgeTool = "score"

// Policy is how a run runs: how many replays at once (0: DefaultParallel),
// whether it keeps its replays (archived, never purged), whether the first
// replay that cannot start fails it, the step cap behind a reply or a turn
// until whose case names none (0: DefaultBackstop), how many times each
// cell runs (Repeat, 0 or 1: once; at most MaxRepeat): each repeat a replay
// of its own under its own seed, the cell's grades all of theirs; and how
// long a replay may take to reach its end (CellTimeout, 0:
// DefaultCellTimeout): past it the cell fails "timeout".
type Policy struct {
	Parallel    int             `json:"parallel,omitempty"`
	Keep        bool            `json:"keep,omitempty"`
	FailFast    bool            `json:"fail_fast,omitempty"`
	Backstop    int64           `json:"backstop,omitempty"`
	Repeat      int             `json:"repeat,omitempty"`
	CellTimeout domain.Duration `json:"cell_timeout,omitempty"`
}

// The policy's defaults and bounds.
const (
	DefaultParallel = 4
	DefaultBackstop = 8
	MaxRepeat       = 20
	// DefaultCellTimeout is a cell's deadline when the policy names none.
	DefaultCellTimeout = 5 * time.Minute
)

// Timeout is the policy's cell deadline (DefaultCellTimeout for none).
func (p Policy) Timeout() time.Duration {
	if p.CellTimeout > 0 {
		return p.CellTimeout.D()
	}
	return DefaultCellTimeout
}

// Repeats is how many times the policy runs each cell (1 at least).
func (p Policy) Repeats() int { return max(p.Repeat, 1) }

// details checks the policy as written.
func (p Policy) details() []domain.Detail {
	var ds []domain.Detail
	add := func(field, code, msg string) { ds = append(ds, domain.FieldDetail(field, code, msg)) }
	if p.Parallel < 0 {
		add("policy.parallel", "range.min", "0 (the default) or more")
	}
	if p.Backstop < 0 {
		add("policy.backstop", "range.min", "0 (the default) or more steps")
	}
	if p.CellTimeout < 0 {
		add("policy.cell_timeout", "range.min", "a duration, 0 (the default, "+DefaultCellTimeout.String()+") or more")
	}
	if p.Repeat < 0 || p.Repeat > MaxRepeat {
		add("policy.repeat", "range", fmt.Sprintf("each cell's replays: 0 or 1 (once, the default) to %d", MaxRepeat))
	}
	return ds
}

// Simulated is a cell's simulated user (simulate.go): its session (while it
// runs, or kept), the messages it posted to the cell's replay (Turns), how
// the conversation ended (Outcome, "" while it runs) and why, and what its
// session cost.
type Simulated struct {
	Session    string `json:"session,omitempty"`
	Turns      int    `json:"turns"`
	Outcome    string `json:"outcome,omitempty"`
	Reason     string `json:"reason,omitempty"`
	CostMicros int64  `json:"cost_micros"`
}

// How a simulated user's conversation ended.
const (
	OutcomeMet     = "met"      // the user called done: its goal met
	OutcomeGivenUp = "given_up" // the user called done: its goal cannot be met
	OutcomeLimit   = "limit"    // the case's turn limit
	OutcomeUntil   = "until"    // the case's until stopped the cell first
	OutcomeError   = "error"    // the user's session broke or answered nothing
)

// How a replay's until ended.
const (
	UntilReached = "reached" // the step cap stopped it
	UntilMet     = "met"     // the run saw its until met
	UntilClosed  = "closed"  // the session closed first
	UntilNever   = "none"    // no until
)

// Why a replay ended, when no error did.
const (
	EndUntil     = "until"     // the run saw its until (met, or the cap reached)
	EndClosed    = "closed"    // the session closed on its own
	EndAtRest    = "at_rest"   // at rest with nothing left to feed, its until not met
	EndParked    = "parked"    // an actor parked for another reason than the cap ("parked: <reason>: <error>")
	EndCancelled = "cancelled" // the run was cancelled
	EndTimeout   = "timeout"   // the replay did not reach its end within the policy's cell timeout ("timeout: <why>")
	EndReplay    = "replay"    // a recorded feed could not match the origin's next input ("replay: <why>")
)

// ---- validation -------------------------------------------------------------------------------

// Limits.
const (
	MaxNameBytes     = 200
	MaxNoteBytes     = 16 << 10
	MaxScenarioBytes = 16 << 10
	MaxRubricBytes   = 16 << 10
	MaxChecks        = 256
	MaxFeedItems     = 256
	MaxPersonaBytes  = 4 << 10
	MaxGoalBytes     = 4 << 10
	MaxTurns         = 20
	DefaultTurns     = 6
	MaxCandidates    = 1000
)

// handleRE is a benchmark's or an eval's name: what a path and a CLI flag
// carry.
var handleRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// ValidHandle says name is a benchmark's or an eval's name.
func ValidHandle(name string) bool { return handleRE.MatchString(name) }

const handleRule = "letters, digits, _ . -, starting with a letter or a digit, at most 64 bytes"

func compact(raw json.RawMessage) (json.RawMessage, bool) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// overlayDetails checks an overlay as written (its shape: the keys a
// candidate may patch), its details under field, and compacts its values.
func overlayDetails(field string, o domain.Overlay) []domain.Detail {
	var ds []domain.Detail
	for _, d := range o.ShapeDetails() {
		d.Field = field + "." + d.Field
		ds = append(ds, d)
	}
	for k, raw := range o {
		if cv, ok := compact(raw); ok {
			o[k] = cv
		}
	}
	return ds
}

// spaceDetail is why key cannot be in a run's space ("" when it can): a
// key or a key prefix a candidate may patch, under domain.OverlayPrefixes.
func spaceDetail(key string) string {
	path, err := domain.SplitKey(key)
	switch {
	case err != nil:
		return err.Error()
	case !slices.Contains(domain.OverlayPrefixes(), path[0]):
		return "a space names keys under " + strings.Join(domain.OverlayPrefixes(), "., ") + ". only: what a candidate may patch"
	}
	return ""
}

// ResolutionKey is an arm's resolution of a prompt in Run.Resolutions:
// "<arm>.prompt.<id>".
func ResolutionKey(arm, prompt string) string {
	return domain.JoinKey(arm, domain.KeyPrefixPrompt, prompt)
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func errText(err error) string {
	if de := domain.As(err); de != nil {
		return de.Code + ": " + de.Reason
	}
	return err.Error()
}

func utcp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// Page is a page of a listing on the wire: the items, and next, the
// cursor of the page after it (none: the last).
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next,omitempty"`
}

// page cuts items (in the listing's order) to the ones after the item
// whose key is after ("" from the start), at most limit (0: all), with the
// next page's cursor when more are left. An after naming no item is
// req.invalid.
func page[T any](items []T, key func(T) string, limit int, after string) (Page[T], error) {
	start := 0
	if after != "" {
		start = -1
		for i, it := range items {
			if key(it) == after {
				start = i + 1
				break
			}
		}
		if start < 0 {
			return Page[T]{}, domain.Invalid("after names no item of the listing", domain.FieldDetail("after", "unknown", "a next of a page before"))
		}
	}
	out := Page[T]{Items: items[start:]}
	if limit > 0 && len(out.Items) > limit {
		out.Items = out.Items[:limit]
		out.Next = key(out.Items[limit-1])
	}
	if out.Items == nil {
		out.Items = []T{}
	}
	return out, nil
}

func isNotFound(err error) bool { return domain.HasCode(err, "not_found") }

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

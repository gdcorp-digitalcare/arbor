package domain

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"time"
)

// A tool's retry (docs/2026-10-04-design-agent.md "Retry on a tool", tasks item 9):
// attempts, backoff and a deadline declared beside the tool (the SDK's
// ToolDef.retry, recorded on the agent's definition as AgentDef.ToolRetry).
// The attempts happen inside the one recorded call, before the step
// commits: the loop runs the tool again when an attempt fails with a
// domain.Error whose Retryable is true, waits the backoff on the engine's
// timers between attempts, and stops at the deadline, which bounds every
// attempt together. The call's result carries the attempts
// (ItemMeta.Attempts), never an event per attempt.
//
// It is not the agent's retry (lifetime.retry_wakes, retry.go): that one
// parks a turn whose model could not answer and wakes it later, a new turn;
// this one is a single tool call trying again within its turn.

// ToolRetry is one tool's retry. Absent, a tool is called once.
type ToolRetry struct {
	// Attempts is how many times the tool may run in all, the first
	// included: 2 to MaxToolAttempts.
	Attempts int         `json:"attempts"`
	Backoff  ToolBackoff `json:"backoff,omitzero"`
	// Deadline bounds every attempt together, the waits between them
	// included (0: DefaultToolRetryDeadline; at most MaxToolRetryDeadline).
	Deadline Duration `json:"deadline,omitempty"`
}

// ToolBackoff is the wait before each attempt after the first: Initial
// before the second, each later one Factor times the one before, never
// beyond Max.
type ToolBackoff struct {
	Initial Duration `json:"initial,omitempty"` // 0: DefaultToolBackoffInitial
	Max     Duration `json:"max,omitempty"`     // 0: DefaultToolBackoffMax (or Initial, when that is longer)
	Factor  float64  `json:"factor,omitempty"`  // 0: DefaultToolBackoffFactor; 1 waits the same each time
}

// The retry's bounds and defaults.
const (
	MaxToolAttempts           = 10
	DefaultToolBackoffInitial = time.Second
	DefaultToolBackoffMax     = 30 * time.Second
	MaxToolBackoff            = 5 * time.Minute
	DefaultToolBackoffFactor  = 2.0
	MaxToolBackoffFactor      = 10.0
	DefaultToolRetryDeadline  = 2 * time.Minute
	// MaxToolRetryDeadline stays under the turn's own budget (the runtime's
	// MaxTurnDuration, 15 minutes by default).
	MaxToolRetryDeadline = 10 * time.Minute
	// ToolRetryHeartbeat is the longest the loop waits between attempts
	// without telling the stall watchdog the turn is busy: a long backoff
	// is waited in pieces.
	ToolRetryHeartbeat = 10 * time.Second
	// ModelCallHeartbeat is how often a model call in flight tells the
	// stall watchdog and the lease the turn is busy: the same interval as
	// ToolRetryHeartbeat, the renewal's LeaseTTL/3 at the defaults, so
	// every renewal sees an activity within one beat, and far under
	// StallTimeout (2 minutes), which a call may otherwise be silent past.
	ModelCallHeartbeat = ToolRetryHeartbeat
)

// CodeToolDeadline is the error of a call whose retry's deadline passed
// while an attempt ran.
const CodeToolDeadline = "unavailable.tool_deadline"

// CodeToolFailed is the code of a script tool's ToolError (the SDK's) that
// names none of its own.
const CodeToolFailed = "tool.failed"

// toolErrorCodeRE is a code a ToolError may name: dot-separated lower
// snake case.
var toolErrorCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// ToolFailure is a tool's own failure as a script tool throws it (the
// SDK's ToolError): code (CodeToolFailed when it names none, or one that is
// not a code), reason, and whether the same call may succeed later, which
// is what a declared retry reads.
func ToolFailure(code, reason string, retryable bool) *Error {
	if !toolErrorCodeRE.MatchString(code) {
		code = CodeToolFailed
	}
	return New(code, reason).WithRetryable(retryable)
}

// WithDefaults is r with every unset field at its default.
func (r ToolRetry) WithDefaults() ToolRetry {
	if r.Backoff.Initial <= 0 {
		r.Backoff.Initial = Duration(DefaultToolBackoffInitial)
	}
	if r.Backoff.Max <= 0 {
		r.Backoff.Max = max(Duration(DefaultToolBackoffMax), r.Backoff.Initial)
	}
	if r.Backoff.Factor == 0 {
		r.Backoff.Factor = DefaultToolBackoffFactor
	}
	if r.Deadline <= 0 {
		r.Deadline = Duration(DefaultToolRetryDeadline)
	}
	return r
}

// BackoffBefore is the wait before attempt n (from 1): none before the
// first, Initial before the second, each later one Factor times longer, at
// most Max. Read it on a retry WithDefaults.
func (r ToolRetry) BackoffBefore(n int) time.Duration {
	if n <= 1 {
		return 0
	}
	d := float64(r.Backoff.Initial.D()) * math.Pow(r.Backoff.Factor, float64(n-2))
	if ceiling := float64(r.Backoff.Max.D()); d > ceiling {
		d = ceiling
	}
	return time.Duration(d)
}

// ToolAttempt is one attempt of a call that made more than one: when it
// began, how long it ran, and how it failed (no code: it succeeded, and
// its result is the call's).
type ToolAttempt struct {
	N          int       `json:"n"` // from 1
	At         time.Time `json:"at"`
	DurationMS int64     `json:"duration_ms"`
	Code       string    `json:"code,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Retryable  bool      `json:"retryable,omitempty"`
}

// toolNameRE is a tool's name as the SDK accepts it.
var toolNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// toolRetryDetails checks a definition's tool retries.
func toolRetryDetails(field string, retries map[string]ToolRetry) []Detail {
	names := make([]string, 0, len(retries))
	for n := range retries {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Detail
	for _, name := range names {
		f := field + "." + name
		if !toolNameRE.MatchString(name) {
			out = append(out, FieldDetail(f, "format.tool_name", fmt.Sprintf("%q is not a tool name (1-64 of letters, digits, '_', '-')", name)))
			continue
		}
		r := retries[name]
		if r.Attempts < 2 || r.Attempts > MaxToolAttempts {
			out = append(out, FieldDetail(f+".attempts", "range", fmt.Sprintf("attempts is how many times the tool may run in all: 2 to %d", MaxToolAttempts)))
		}
		b := r.Backoff
		if b.Initial < 0 || b.Initial.D() > MaxToolBackoff {
			out = append(out, FieldDetail(f+".backoff.initial", "range", fmt.Sprintf("backoff.initial is a positive duration of at most %s", MaxToolBackoff)))
		}
		switch {
		case b.Max < 0 || b.Max.D() > MaxToolBackoff:
			out = append(out, FieldDetail(f+".backoff.max", "range", fmt.Sprintf("backoff.max is a positive duration of at most %s", MaxToolBackoff)))
		case b.Max > 0 && b.Initial > b.Max:
			out = append(out, FieldDetail(f+".backoff.max", "range", "backoff.max is at least backoff.initial"))
		}
		if b.Factor != 0 && (b.Factor < 1 || b.Factor > MaxToolBackoffFactor) {
			out = append(out, FieldDetail(f+".backoff.factor", "range", fmt.Sprintf("backoff.factor is from 1 to %g", MaxToolBackoffFactor)))
		}
		if r.Deadline < 0 || r.Deadline.D() > MaxToolRetryDeadline {
			out = append(out, FieldDetail(f+".deadline", "range", fmt.Sprintf("deadline is a positive duration of at most %s", MaxToolRetryDeadline)))
		}
	}
	return out
}

// ToolAnnotationDetails checks the annotations a definition's tools declare
// (AgentDef.ToolAnnotations), by tool name: a tool name each, never
// read-only and destructive together, interrupted one of its four values
// (InterruptPolicy), and none of the annotations a turn
// sets from another surface (EndsTurn, a platform tool's; NeedsApproval and
// ApprovalTo, the tool's needsApproval).
func ToolAnnotationDetails(field string, annotations map[string]ToolAnnotations) []Detail {
	names := make([]string, 0, len(annotations))
	for n := range annotations {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Detail
	for _, name := range names {
		f := field + "." + name
		a := annotations[name]
		switch {
		case !toolNameRE.MatchString(name):
			out = append(out, FieldDetail(f, "format.tool_name", fmt.Sprintf("%q is not a tool name (1-64 of letters, digits, '_', '-')", name)))
		case a.EndsTurn || a.NeedsApproval || a.ApprovalTo != nil:
			out = append(out, FieldDetail(f, "not_declarable", "a tool declares readOnly, idempotent, destructive or interrupted; needsApproval is the tool's own field, and ending the turn is a platform tool's"))
		case a.ReadOnly && a.Destructive:
			out = append(out, FieldDetail(f, "conflict", "a tool cannot be both readOnly and destructive"))
		case a.Interrupted != "" && !a.Interrupted.Valid():
			out = append(out, FieldDetail(f, "enum", fmt.Sprintf("interrupted is replay, unknown, ask or park, not %q", a.Interrupted)))
		}
	}
	return out
}

// CodeModelEmpty is the turn's failure when the model returned an empty
// completion (a plain stop with no text, no call and no refusal) past the
// loop's re-asks. The turn's messages stay pending and the runtime tries
// the turn again under its failure policy.
const CodeModelEmpty = "unavailable.model_empty"

// CodeModelTimeout is the failure of a model call that ran past
// model.strategy.call_timeout (ModelPolicy's Strategy.CallTimeout): the model did not
// answer in time, every attempt and fallback of it included. Retryable, and
// taken as an unreachable model is (unavailable, 503): the turn is tried
// again under its failure policy.
const CodeModelTimeout = "unavailable.model_timeout"

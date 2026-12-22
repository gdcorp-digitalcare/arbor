package quality

import (
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// The live reading's records (docs/2026-11-08-design-eval-v2.md §6 "Monitors"): a
// follow per live session the module reads, a match per moment a
// monitor's eval found in one (graded, or due, or not graded and why), and
// each monitor's counters by the hour.

// Follow is the module's cursor over one live session its monitors
// admitted at the open: the session's app, revision, partition and
// ingress, its labels as read so far (at the open, then as its steps set
// them), the monitors that admitted it, the position read through and the
// time of that row (the quiet trigger's clock), whether the session has
// closed (the module was told) and whether the follow is done (closed and
// read through), and the lease of the node reading it.
type Follow struct {
	Session    string            `json:"session"`
	App        string            `json:"app"`
	Revision   int               `json:"revision,omitempty"`
	Partition  string            `json:"partition,omitempty"`
	Ingress    string            `json:"ingress,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Monitors   []string          `json:"monitors"`
	Position   int64             `json:"position"`
	LastAt     time.Time         `json:"last_at"`
	Closed     bool              `json:"closed,omitempty"`
	Done       bool              `json:"done,omitempty"`
	Owner      string            `json:"owner,omitempty"`
	LeaseUntil time.Time         `json:"lease_until"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// UTC is the follow with its times in UTC.
func (f Follow) UTC() Follow {
	f.LastAt, f.LeaseUntil, f.CreatedAt, f.UpdatedAt = f.LastAt.UTC(), f.LeaseUntil.UTC(), f.CreatedAt.UTC(), f.UpdatedAt.UTC()
	return f
}

// A match's statuses: due (waiting to be graded: on the match, after a
// delay, when quiet, at close), and what grading time decided: graded,
// sampled out (the rate), clipped (the hourly ceiling), failed (the grade
// could not be taken), dropped (its monitor is gone or off).
const (
	MatchDue        = "due"
	MatchGraded     = "graded"
	MatchSampledOut = "sampled_out"
	MatchClipped    = "clipped"
	MatchFailed     = "failed"
	MatchDropped    = "dropped"
)

// Match is one moment a monitor's eval found in a live session: the
// monitor, the eval and its version, the session (its revision and
// ingress) and the slice, when its window ended (MatchedAt), the trigger
// it was found under; then its status: due at DueAt (nil: at the
// session's close) for Reason, or decided at DecidedAt, with the grade's
// value and cost when it was graded (the grade itself is the eval's, its
// source the monitor) or why it could not be (Error); the attempts a
// failure took, and the lease of the node grading it.
type Match struct {
	App        string      `json:"app"`
	Monitor    string      `json:"monitor"`
	Eval       string      `json:"eval"`
	Version    int         `json:"version"`
	Session    string      `json:"session"`
	Partition  string      `json:"partition,omitempty"`
	Revision   int         `json:"revision,omitempty"`
	Ingress    string      `json:"ingress,omitempty"`
	Slice      match.Slice `json:"slice"`
	MatchedAt  time.Time   `json:"matched_at"`
	Trigger    Trigger     `json:"trigger"`
	Status     string      `json:"status"`
	DueAt      *time.Time  `json:"due_at,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	DecidedAt  *time.Time  `json:"decided_at,omitempty"`
	Value      *float64    `json:"value,omitempty"`
	CostMicros int64       `json:"cost_micros"`
	Error      string      `json:"error,omitempty"`
	Attempts   int         `json:"attempts,omitempty"`
	Owner      string      `json:"owner,omitempty"`
	LeaseUntil time.Time   `json:"lease_until"`
}

// Key is the match's key under its app: one per monitor, eval, session and
// slice start. Its byte order is the listing's tiebreak.
func (m Match) Key() string {
	return fmt.Sprintf("%s/%s/%s/%020d", m.Monitor, m.Eval, m.Session, m.Slice.From)
}

// UTC is the match with its times in UTC.
func (m Match) UTC() Match {
	m.MatchedAt, m.LeaseUntil = m.MatchedAt.UTC(), m.LeaseUntil.UTC()
	m.DueAt, m.DecidedAt = utcp(m.DueAt), utcp(m.DecidedAt)
	return m
}

// MatchFilter narrows ListMatches: one monitor's, one session's, one
// eval's, one status's ("" any), the moments that ended at or after Since
// and before Until (zero: no bound), at most Limit (0: all).
type MatchFilter struct {
	Monitor string
	Session string
	Eval    string
	Status  string
	Since   time.Time
	Until   time.Time
	Limit   int
}

// Matches says the filter holds x, but for its limit (what every store
// applies).
func (f MatchFilter) Matches(x Match) bool {
	switch {
	case f.Monitor != "" && x.Monitor != f.Monitor,
		f.Session != "" && x.Session != f.Session,
		f.Eval != "" && x.Eval != f.Eval,
		f.Status != "" && x.Status != f.Status,
		!f.Since.IsZero() && x.MatchedAt.Before(f.Since),
		!f.Until.IsZero() && !x.MatchedAt.Before(f.Until):
		return false
	}
	return true
}

// Counts are a monitor's counters over a span: what its grades cannot
// say (a grade says what was graded and what it cost, its source the
// monitor): the matches found, those sampled out by the rate, clipped by
// the ceiling, and made due by a delayed trigger.
type Counts struct {
	Matched    int64 `json:"matched"`
	Clipped    int64 `json:"clipped"`
	SampledOut int64 `json:"sampled_out"`
	Due        int64 `json:"due"`
}

// Add is c and o summed.
func (c Counts) Add(o Counts) Counts {
	return Counts{Matched: c.Matched + o.Matched, Clipped: c.Clipped + o.Clipped, SampledOut: c.SampledOut + o.SampledOut, Due: c.Due + o.Due}
}

// HourCounts are one monitor's counters in one hour (its start, UTC): the
// counters are kept by the hour, the ceiling's unit, and read by the day.
type HourCounts struct {
	App     string    `json:"app"`
	Monitor string    `json:"monitor"`
	Hour    time.Time `json:"hour"`
	Counts
}

// CodeLeaseLost refuses a write of a record another node's lease holds.
const CodeLeaseLost = "conflict.quality_lease"

// LeaseLost is that error.
func LeaseLost(what string) error {
	return domain.Conflict(CodeLeaseLost, what+" is another node's now")
}

// CodeFollowNotFound and CodeMatchNotFound are the store's answers for a
// follow or a match it does not have.
const (
	CodeFollowNotFound = "not_found.quality_follow"
	CodeMatchNotFound  = "not_found.quality_match"
)

// FollowNotFound and MatchNotFound are those errors.
func FollowNotFound(session string) error { return domain.NotFound("quality_follow", session) }
func MatchNotFound(key string) error      { return domain.NotFound("quality_match", key) }

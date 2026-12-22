package telemetry

import (
	"fmt"
	"strconv"
	"strings"
)

// Log sources: the KeyLogSource value of a session's lines, by the layer
// that wrote them. LogSourceStdlog is the standard library route.
const (
	LogSourceScript  = "script"  // ctx.log from a bundle
	LogSourceLoop    = "loop"    // the model loop
	LogSourceRuntime = "runtime" // the node: claims, turns, commits
)

// Log levels as QueryLogs reports and filters them, lowest first.
var logLevels = []string{"debug", "info", "warn", "error"}

// NormalizeLevel maps a record's severity text (DEBUG, INFO, WARN, ERROR,
// with slog's +n/-n offsets) to debug|info|warn|error; "" when unknown.
func NormalizeLevel(severity string) string {
	s := strings.ToLower(severity)
	if i := strings.IndexAny(s, "+-"); i > 0 {
		s = s[:i]
	}
	switch s {
	case "debug", "trace":
		return "debug"
	case "info":
		return "info"
	case "warn", "warning":
		return "warn"
	case "error", "fatal":
		return "error"
	}
	return ""
}

func levelRank(level string) int {
	for i, l := range logLevels {
		if l == level {
			return i
		}
	}
	return -1
}

// LogCursor locates a record by its export-time arrival sequence (Log.Seq,
// Store.Export assigns it): monotonic across the store's lifetime, so a
// follower polling after one cursor never misses a line stamped earlier but
// exported later than one it already saw (docs/tasks.md §2 "the in-memory
// log store keeps no arrival sequence").
type LogCursor struct {
	Seq int64
}

// IsZero reports the empty cursor: from the start.
func (c LogCursor) IsZero() bool { return c.Seq == 0 }

// Before orders cursors by arrival.
func (c LogCursor) Before(o LogCursor) bool { return c.Seq < o.Seq }

// String is the cursor's wire form: the bare sequence number.
func (c LogCursor) String() string { return strconv.FormatInt(c.Seq, 10) }

// ParseLogCursor reads LogCursor.String's form (a bare sequence number).
func ParseLogCursor(s string) (LogCursor, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return LogCursor{}, fmt.Errorf("log cursor %q: want a sequence number", s)
	}
	return LogCursor{Seq: n}, nil
}

// LogQuery selects one session's log records. SessionID is required (an
// empty one matches nothing).
type LogQuery struct {
	SessionID string
	AgentID   string    // optional: one agent's lines
	MinLevel  string    // optional: debug|info|warn|error and above
	After     LogCursor // optional: only records after this one
	// Limit bounds the result (0 = DefaultLogLimit, capped at MaxLogLimit).
	// With no cursor the newest Limit records are returned; after one, the
	// oldest Limit past it, so a reader pages forward.
	Limit int
}

// Limits of QueryLogs.
const (
	DefaultLogLimit = 200
	MaxLogLimit     = 1000
)

// LogRecord is a stored log record with its cursor and normalized level.
type LogRecord struct {
	Log
	Cursor LogCursor
	Level  string // debug|info|warn|error ("" when the severity is unknown)
}

// QueryLogs returns q's records, newest last, ordered and cursored by
// arrival (Log.Seq) rather than by Time: a record stamped earlier than one
// already returned, but exported after it (two goroutines racing between
// stamping and export), still sorts after it and is still seen by a
// follower polling with the earlier record's cursor. The store has no
// blocking read: a follower polls with the last cursor it saw.
func (s *Store) QueryLogs(q LogQuery) []LogRecord {
	if q.SessionID == "" {
		return nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLogLimit
	}
	if limit > MaxLogLimit {
		limit = MaxLogLimit
	}
	min := levelRank(q.MinLevel)
	s.mu.RLock()
	out := make([]LogRecord, 0)
	var held []Log
	if b := s.mem.sessions[q.SessionID]; b != nil {
		held = b.appendLogs(nil)
		sortLogs(held)
	}
	for _, l := range held {
		if l.Attributes[KeySessionID] != q.SessionID {
			continue
		}
		if q.AgentID != "" && l.Attributes[KeyAgentID] != q.AgentID {
			continue
		}
		r := LogRecord{Log: l, Cursor: LogCursor{Seq: l.Seq}, Level: NormalizeLevel(l.Severity)}
		if min > 0 && levelRank(r.Level) < min {
			continue
		}
		if !q.After.IsZero() && !q.After.Before(r.Cursor) {
			continue
		}
		out = append(out, r)
	}
	s.mu.RUnlock()
	// s.logs is already in arrival order (Export appends under the lock,
	// assigning Seq in the same order), so no sort is needed here.
	if len(out) > limit {
		if q.After.IsZero() {
			out = out[len(out)-limit:]
		} else {
			out = out[:limit]
		}
	}
	return out
}

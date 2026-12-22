package domain

import (
	"context"
	"time"
)

// Session logs (the read side of ctx.log and the node's own lines). Logs
// are telemetry, not the ledger: a bounded, per-node, in-memory window the
// operator reads to see what a session's code said. Nothing is rebuilt from
// them; state transitions are ledger events (ToolCall.RecordEvent, ctx.event).

// Log levels, lowest first.
const (
	LogDebug = "debug"
	LogInfo  = "info"
	LogWarn  = "warn"
	LogError = "error"
)

// ValidLogLevel reports whether level is one of debug|info|warn|error.
func ValidLogLevel(level string) bool {
	switch level {
	case LogDebug, LogInfo, LogWarn, LogError:
		return true
	}
	return false
}

// MaxLogLimit bounds one read of a session's logs.
const MaxLogLimit = 1000

// LogQuery selects one session's log lines. After is the opaque cursor of
// the last line a reader saw (a LogLine's ID); MinLevel and AgentID are
// optional filters; Limit 0 is the reader's default. With no cursor the
// newest Limit lines come back, after one the oldest Limit past it.
type LogQuery struct {
	SessionID string
	AgentID   string
	MinLevel  string
	After     string
	Limit     int
}

// LogLine is one log record of a session, newest last in a result. Source
// names the layer that wrote it: script (ctx.log), loop, runtime, ...
type LogLine struct {
	ID      string // the cursor of this line
	At      time.Time
	Level   string
	Msg     string
	AgentID string
	Epoch   int64
	Step    int64
	TraceID string
	SpanID  string
	Source  string
	Attrs   map[string]string // every other attribute of the record
}

// LogReader reads session logs; the composition root adapts the telemetry
// store to it. A malformed cursor is req.invalid.
type LogReader interface {
	QueryLogs(ctx context.Context, q LogQuery) ([]LogLine, error)
}

package usecase

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// ReadLogs is a session's log lines (ctx.log, and the loop's and runtime's
// lines for the session): the journal, a ledger reader's. Logs are this node's
// in-memory telemetry window, not the ledger: a line another node wrote, or
// one the window has dropped, is not there.
type ReadLogs struct {
	Logs domain.LogReader // nil when the node keeps no in-memory telemetry
}

// ReadLogsResult is a page of lines, newest last, and the cursor to read
// on from: the last line's, or the one asked with when nothing is newer.
type ReadLogsResult struct {
	Logs []domain.LogLine
	Next string
}

// Do runs the query for the caller, resolved against the session (the
// query's session is the caller's).
func (u ReadLogs) Do(ctx context.Context, c domain.Caller, q domain.LogQuery) (ReadLogsResult, error) {
	var details []domain.Detail
	if q.MinLevel != "" && !domain.ValidLogLevel(q.MinLevel) {
		details = append(details, domain.FieldDetail("level", "enum", "must be one of: debug, info, warn, error"))
	}
	if q.Limit < 0 || q.Limit > domain.MaxLogLimit {
		details = append(details, domain.FieldDetail("limit", "range", fmt.Sprintf("between 1 and %d (0 or absent for the default)", domain.MaxLogLimit)))
	}
	if len(details) > 0 {
		return ReadLogsResult{}, domain.Invalid("invalid log query", details...)
	}
	session, err := callerSession(c)
	if err != nil {
		return ReadLogsResult{}, err
	}
	q.SessionID = session.ID
	// The agents' log lines are their working (tools, errors, decisions):
	// a ledger reader's (docs/2026-10-04-design-access.md §4 "Decided" 1).
	if !c.ReadsLedger() {
		return ReadLogsResult{}, c.Refuse("a session's logs are an operator's read, or a role's granted ledger.read")
	}
	if u.Logs == nil {
		return ReadLogsResult{}, domain.Unavailable("this node keeps no in-memory logs", nil).WithRetryable(false)
	}
	lines, err := u.Logs.QueryLogs(ctx, q)
	if err != nil {
		return ReadLogsResult{}, err
	}
	res := ReadLogsResult{Logs: lines, Next: q.After}
	if len(lines) > 0 {
		res.Next = lines[len(lines)-1].ID
	}
	if res.Logs == nil {
		res.Logs = []domain.LogLine{}
	}
	return res, nil
}

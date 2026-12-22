package postgres

import (
	"context"
	"time"

	"github.com/loaapp/arbor/module/coding"
)

// The statements of the consistency checker's reads (the plan tests name them).
const (
	WorkspaceSessionsQuery = `SELECT session, count(*) FROM coding_workspace WHERE session > $1 GROUP BY session ORDER BY session LIMIT $2`
	ApprovalSessionsQuery  = `SELECT session, count(*) FROM coding_approval WHERE session > $1 GROUP BY session ORDER BY session LIMIT $2`
	WaitSessionsQuery      = `SELECT session, count(*) FROM coding_wait WHERE session > $1 GROUP BY session ORDER BY session LIMIT $2`
	WorkspaceRowsQuery     = `SELECT app, opened_at FROM coding_workspace WHERE session = $1`
	ApprovalRowsQuery      = `SELECT approved_at FROM coding_approval WHERE session = $1`
	WaitRowsQuery          = `SELECT session FROM coding_wait WHERE session = $1`
)

// SessionsAfter implements coding.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]coding.SessionCount, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	query := WorkspaceSessionsQuery
	switch source {
	case coding.ApprovalSessions:
		query = ApprovalSessionsQuery
	case coding.WaitSessions:
		query = WaitSessionsQuery
	}
	rows, err := s.pool.Query(ctx, query, after, limit)
	if err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	defer rows.Close()
	var out []coding.SessionCount
	for rows.Next() {
		var c coding.SessionCount
		if err := rows.Scan(&c.Session, &c.Rows); err != nil {
			return nil, fail(ctx, "sessions_after", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	return out, nil
}

// SessionRows implements coding.Store.
func (s *Store) SessionRows(ctx context.Context, session string) ([]coding.SessionRow, error) {
	if err := done(ctx, "session_rows"); err != nil {
		return nil, err
	}
	var out []coding.SessionRow
	for _, c := range []struct{ kind, query string }{
		{coding.WorkspaceSessions, WorkspaceRowsQuery}, {coding.ApprovalSessions, ApprovalRowsQuery}, {coding.WaitSessions, WaitRowsQuery}} {
		rows, err := s.pool.Query(ctx, c.query, session)
		if err != nil {
			return nil, fail(ctx, "session_rows", err)
		}
		for rows.Next() {
			r := coding.SessionRow{Kind: c.kind}
			var at *time.Time
			var err error
			switch c.kind {
			case coding.WorkspaceSessions:
				err = rows.Scan(&r.App, &at)
			case coding.ApprovalSessions:
				err = rows.Scan(&at)
			default:
				var id string
				err = rows.Scan(&id)
			}
			if err != nil {
				rows.Close()
				return nil, fail(ctx, "session_rows", err)
			}
			if at != nil {
				r.At = at.UTC()
			}
			out = append(out, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fail(ctx, "session_rows", err)
		}
	}
	return out, nil
}

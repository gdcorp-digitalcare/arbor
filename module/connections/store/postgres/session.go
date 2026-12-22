package postgres

import (
	"context"

	"github.com/loaapp/arbor/module/connections"
)

// DeleteSession implements connections.Store.
func (s *Store) DeleteSession(ctx context.Context, session string) (int, error) {
	if err := done(ctx, "delete session"); err != nil {
		return 0, err
	}
	if session == "" {
		return 0, nil
	}
	n := 0
	for _, table := range []string{"connections_state", "connections_wait"} {
		res, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE session = $1`, session)
		if err != nil {
			return n, fail(ctx, "delete session", err)
		}
		n += int(res.RowsAffected())
	}
	return n, nil
}

// The statements of the consistency checker's reads (the plan tests name them).
const (
	StateSessionsQuery = `SELECT session, count(*) FROM connections_state WHERE session > $1 GROUP BY session ORDER BY session LIMIT $2`
	WaitSessionsQuery  = `SELECT session, count(*) FROM connections_wait WHERE session > $1 GROUP BY session ORDER BY session LIMIT $2`
	StateRowsQuery     = `SELECT app, created_at FROM connections_state WHERE session = $1`
	WaitRowsQuery      = `SELECT app, created_at FROM connections_wait WHERE session = $1`
)

// SessionsAfter implements connections.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]connections.SessionCount, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	query := StateSessionsQuery
	if source == connections.WaitSessions {
		query = WaitSessionsQuery
	}
	rows, err := s.pool.Query(ctx, query, after, limit)
	if err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	defer rows.Close()
	var out []connections.SessionCount
	for rows.Next() {
		var c connections.SessionCount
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

// SessionRows implements connections.Store.
func (s *Store) SessionRows(ctx context.Context, session string) ([]connections.SessionRow, error) {
	if err := done(ctx, "session_rows"); err != nil {
		return nil, err
	}
	if session == "" {
		return nil, nil
	}
	var out []connections.SessionRow
	for _, c := range []struct{ kind, query string }{{connections.StateSessions, StateRowsQuery}, {connections.WaitSessions, WaitRowsQuery}} {
		rows, err := s.pool.Query(ctx, c.query, session)
		if err != nil {
			return nil, fail(ctx, "session_rows", err)
		}
		for rows.Next() {
			r := connections.SessionRow{Kind: c.kind}
			if err := rows.Scan(&r.App, &r.CreatedAt); err != nil {
				rows.Close()
				return nil, fail(ctx, "session_rows", err)
			}
			r.CreatedAt = r.CreatedAt.UTC()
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

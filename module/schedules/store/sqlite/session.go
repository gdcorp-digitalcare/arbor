package sqlite

import (
	"context"
	"database/sql"

	"github.com/loaapp/arbor/module/schedules"
)

// ClearSession implements schedules.Store.
func (s *Store) ClearSession(ctx context.Context, session string) (int, error) {
	if session == "" {
		return 0, nil
	}
	var n int64
	err := s.inTx(ctx, "clear session", func(tx *sql.Tx) error {
		for _, q := range []string{
			`UPDATE schedules_firing SET session = '', error = '' WHERE session = ?`,
			`UPDATE schedules_run SET last_session = '', last_error = '' WHERE last_session = ?`,
		} {
			res, err := tx.ExecContext(ctx, q, session)
			if err != nil {
				return err
			}
			k, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += k
		}
		return nil
	})
	return int(n), err
}

// The statements of the consistency checker's reads (the plan tests name them).
const (
	FiringSessionsQuery = `SELECT DISTINCT session FROM schedules_firing WHERE session > ? ORDER BY session LIMIT ?`
	RunSessionsQuery    = `SELECT DISTINCT last_session FROM schedules_run WHERE last_session > ? ORDER BY last_session LIMIT ?`
	SessionRowsQuery    = `SELECT (SELECT count(*) FROM schedules_firing WHERE session = ?) + (SELECT count(*) FROM schedules_run WHERE last_session = ?)`
)

// SessionsAfter implements schedules.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]string, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	query := FiringSessionsQuery
	if source == schedules.RunSessions {
		query = RunSessionsQuery
	}
	rows, err := s.db.QueryContext(ctx, query, after, limit)
	if err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fail(ctx, "sessions_after", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	return out, nil
}

// SessionRows implements schedules.Store.
func (s *Store) SessionRows(ctx context.Context, session string) (int, error) {
	if err := done(ctx, "session_rows"); err != nil {
		return 0, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, SessionRowsQuery, session, session).Scan(&n); err != nil {
		return 0, fail(ctx, "session_rows", err)
	}
	return n, nil
}

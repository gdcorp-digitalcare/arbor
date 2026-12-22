package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/module/schedules"
)

// ClearSession implements schedules.Store.
func (s *Store) ClearSession(ctx context.Context, session string) (int, error) {
	if session == "" {
		return 0, nil
	}
	n := 0
	err := s.inTx(ctx, "clear session", func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE schedules_firing SET session = '', error = '' WHERE session = $1`,
			`UPDATE schedules_run SET last_session = '', last_error = '' WHERE last_session = $1`,
		} {
			tag, err := tx.Exec(ctx, q, session)
			if err != nil {
				return err
			}
			n += int(tag.RowsAffected())
		}
		return nil
	})
	return n, err
}

// The statements of the consistency checker's reads (the plan tests name them).
const (
	FiringSessionsQuery = `SELECT DISTINCT session FROM schedules_firing WHERE session > $1 ORDER BY session LIMIT $2`
	RunSessionsQuery    = `SELECT DISTINCT last_session FROM schedules_run WHERE last_session > $1 ORDER BY last_session LIMIT $2`
	SessionRowsQuery    = `SELECT (SELECT count(*) FROM schedules_firing WHERE session = $1) + (SELECT count(*) FROM schedules_run WHERE last_session = $1)`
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
	rows, err := s.pool.Query(ctx, query, after, limit)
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
	if err := s.pool.QueryRow(ctx, SessionRowsQuery, session).Scan(&n); err != nil {
		return 0, fail(ctx, "session_rows", err)
	}
	return n, nil
}

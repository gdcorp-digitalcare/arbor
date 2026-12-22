package sqlite

import (
	"context"

	mem "github.com/loaapp/arbor/module/memory"
)

// The statements of the consistency checker's reads (the plan tests name
// them): the sweep by (app, session) from memory_note_session, and the
// counts of one session by the indexes that lead with (app, session).
const (
	SessionsAfterQuery = `SELECT app, session_id, count(*) FROM memory_note WHERE session_id <> '' AND (app, session_id) > (?, ?) GROUP BY app, session_id ORDER BY app, session_id LIMIT ?`
	NoteRowsQuery      = `SELECT count(*), COALESCE(max(updated_at), 0) FROM memory_note WHERE app = ? AND session_id = ?`
	RevisionRowsQuery  = `SELECT count(*) FROM memory_note_revision WHERE app = ? AND session_id = ?`
	CallRowsQuery      = `SELECT count(*) FROM memory_call WHERE app = ? AND session_id = ?`
)

// SessionsAfter implements mem.Store.
func (s *Store) SessionsAfter(ctx context.Context, after mem.SessionKey, limit int) ([]mem.SessionKey, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, SessionsAfterQuery, after.App, after.Session, limit)
	if err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	defer rows.Close()
	var out []mem.SessionKey
	for rows.Next() {
		var k mem.SessionKey
		if err := rows.Scan(&k.App, &k.Session, &k.Rows); err != nil {
			return nil, fail(ctx, "sessions_after", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "sessions_after", err)
	}
	return out, nil
}

// SessionRows implements mem.Store.
func (s *Store) SessionRows(ctx context.Context, app, session string) (mem.SessionRows, error) {
	if err := done(ctx, "session_rows"); err != nil {
		return mem.SessionRows{}, err
	}
	var out mem.SessionRows
	if session == "" {
		return out, nil
	}
	var newest int64
	if err := s.db.QueryRowContext(ctx, NoteRowsQuery, app, session).Scan(&out.Notes, &newest); err != nil {
		return mem.SessionRows{}, fail(ctx, "session_rows", err)
	}
	if out.Notes > 0 {
		out.Newest = fromMicros(newest)
	}
	if err := s.db.QueryRowContext(ctx, RevisionRowsQuery, app, session).Scan(&out.Revisions); err != nil {
		return mem.SessionRows{}, fail(ctx, "session_rows", err)
	}
	if err := s.db.QueryRowContext(ctx, CallRowsQuery, app, session).Scan(&out.Calls); err != nil {
		return mem.SessionRows{}, fail(ctx, "session_rows", err)
	}
	return out, nil
}

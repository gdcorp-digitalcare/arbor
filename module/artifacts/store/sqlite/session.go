package sqlite

import (
	"context"
	"database/sql"

	"github.com/loaapp/arbor/module/artifacts"
)

// The statements of the consistency checker's reads (the plan tests name
// them): the sweep of the session scopes of one app, bounded to the session
// range as an index condition (app = ? AND scope > ? AND scope < 'session;'),
// with how many versions each holds, the app after another, and
// the count of one session's tree by the same index: the range from the
// session's scope up to "session:<id>0" (the character after the slash),
// which the scopes of other sessions that share the prefix ("session:s1-2")
// also fall in, cut by the exact test of the scope or the prefix "session:<id>/".
const (
	SessionScopesAfterQuery = `SELECT scope, count(*) FROM artifacts_version WHERE app = ? AND scope > ? AND scope < 'session;' GROUP BY scope ORDER BY scope LIMIT ?`
	NextAppQuery            = `SELECT min(app) FROM artifacts_version WHERE app > ?`
	SessionRowsQuery        = `SELECT count(*), COALESCE(max(created_at), 0) FROM artifacts_version WHERE app = ? AND scope >= ? AND scope < ? AND (scope = ? OR substr(scope, 1, length(?)) = ?)`
)

// SessionScopesAfter implements artifacts.Store, one app at a time
// (artifacts.SweepSessionScopes).
func (s *Store) SessionScopesAfter(ctx context.Context, after artifacts.ScopeKey, limit int) ([]artifacts.ScopeKey, error) {
	if err := done(ctx, "session scopes after"); err != nil {
		return nil, err
	}
	return artifacts.SweepSessionScopes(ctx, after, limit,
		func(ctx context.Context, app, afterScope string, n int) ([]artifacts.ScopeKey, error) {
			rows, err := s.db.QueryContext(ctx, SessionScopesAfterQuery, app, afterScope, n)
			if err != nil {
				return nil, fail(ctx, "session scopes after", err)
			}
			defer rows.Close()
			var out []artifacts.ScopeKey
			for rows.Next() {
				k := artifacts.ScopeKey{App: app}
				if err := rows.Scan(&k.Scope, &k.Rows); err != nil {
					return nil, fail(ctx, "session scopes after", err)
				}
				out = append(out, k)
			}
			if err := rows.Err(); err != nil {
				return nil, fail(ctx, "session scopes after", err)
			}
			return out, nil
		},
		func(ctx context.Context, after string) (string, bool, error) {
			var next sql.NullString
			if err := s.db.QueryRowContext(ctx, NextAppQuery, after).Scan(&next); err != nil {
				return "", false, fail(ctx, "session scopes after", err)
			}
			return next.String, next.Valid, nil
		})
}

// SessionRows implements artifacts.Store.
func (s *Store) SessionRows(ctx context.Context, app, session string) (artifacts.SessionRows, error) {
	if err := done(ctx, "session rows"); err != nil {
		return artifacts.SessionRows{}, err
	}
	base := artifacts.SessionScope(session)
	var out artifacts.SessionRows
	var newest int64
	if err := s.db.QueryRowContext(ctx, SessionRowsQuery, app, base, base+"0", base, base+"/", base+"/").Scan(&out.Versions, &newest); err != nil {
		return artifacts.SessionRows{}, fail(ctx, "session rows", err)
	}
	if out.Versions > 0 {
		out.Newest = fromNanos(newest)
	}
	return out, nil
}

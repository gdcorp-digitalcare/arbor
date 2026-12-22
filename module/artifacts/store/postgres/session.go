package postgres

import (
	"context"
	"time"

	"github.com/loaapp/arbor/module/artifacts"
)

// The statements of the consistency checker's reads (the plan tests name
// them): the sweep of the session scopes of one app, bounded to the session
// range as an index condition of artifacts_version_scope (text_pattern_ops:
// the operators ~>~ and ~<~ compare bytewise, whatever the database's
// collation, as a Go string does; the plain operators would not, and the
// range "session:" to "session;" holds nothing under a collation that
// ignores punctuation), in the order of that index (ORDER BY ... USING ~<~),
// with how many versions each holds; the app after another; and the count
// of one session's tree (its scope and the scopes under it).
const (
	SessionScopesAfterQuery = `SELECT scope, count(*) FROM artifacts_version WHERE app = $1 AND scope ~>~ $2 AND scope ~<~ 'session;' GROUP BY scope ORDER BY scope USING ~<~ LIMIT $3`
	NextAppQuery            = `SELECT min(app) FROM artifacts_version WHERE app > $1`
	SessionRowsQuery        = `SELECT count(*), max(created_at) FROM artifacts_version WHERE app = $1 AND (scope = $2 OR scope LIKE $3)`
)

// SessionScopesAfter implements artifacts.Store, one app at a time
// (artifacts.SweepSessionScopes).
func (s *Store) SessionScopesAfter(ctx context.Context, after artifacts.ScopeKey, limit int) ([]artifacts.ScopeKey, error) {
	if err := done(ctx, "session scopes after"); err != nil {
		return nil, err
	}
	return artifacts.SweepSessionScopes(ctx, after, limit,
		func(ctx context.Context, app, afterScope string, n int) ([]artifacts.ScopeKey, error) {
			rows, err := s.pool.Query(ctx, SessionScopesAfterQuery, app, afterScope, n)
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
			var next *string
			if err := s.pool.QueryRow(ctx, NextAppQuery, after).Scan(&next); err != nil {
				return "", false, fail(ctx, "session scopes after", err)
			}
			if next == nil {
				return "", false, nil
			}
			return *next, true, nil
		})
}

// SessionRows implements artifacts.Store.
func (s *Store) SessionRows(ctx context.Context, app, session string) (artifacts.SessionRows, error) {
	if err := done(ctx, "session rows"); err != nil {
		return artifacts.SessionRows{}, err
	}
	base := artifacts.SessionScope(session)
	var out artifacts.SessionRows
	var newest *time.Time
	if err := s.pool.QueryRow(ctx, SessionRowsQuery, app, base, likeEscape(base+"/")+"%").Scan(&out.Versions, &newest); err != nil {
		return artifacts.SessionRows{}, fail(ctx, "session rows", err)
	}
	if newest != nil {
		out.Newest = newest.UTC()
	}
	return out, nil
}

// Package postgres is the artifacts module's Store on Postgres: its own table
// (artifacts_version) beside the kernel's in the node's database, on the
// node's pool.
//
// A write is one transaction that first takes a transaction-scoped advisory
// lock keyed by the instance (app, scope, kind, name). Under the lock the
// call id is looked up, the latest version read, if_version checked and
// latest+1 inserted, so two writers of one instance are serialized (the
// second sees the first's committed row) and never share a number, and
// concurrent repeats of one call id find the first one's row. Writers of
// other instances do not wait. The primary key and the call-id unique index
// are the backstop.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// migrateLock is the advisory lock key the migration holds.
const migrateLock = "arbor.module.artifacts.migrate"

// Store is the Postgres artifacts store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ artifacts.Store = (*Store)(nil)

// New applies the module's schema to the pool's database (idempotent) and
// returns the store.
func New(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	s := &Store{pool: pool}
	err := s.inTx(ctx, "migrate", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, migrateLock); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// fail maps a driver error through the shared classifier (pgerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed pool, a lost connection, a done context), which callers retry;
// Postgres's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := pgerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("artifacts postgres: "+op, err)
	}
	return domain.Internal("artifacts postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifacts postgres: "+op, err)
	}
	return nil
}

// inTx runs fn in one transaction, committing when it returns nil. A domain
// error from fn (a stale if_version, not found) passes through.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx pgx.Tx) error) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(ctx, op, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		if domain.As(err) != nil {
			return err
		}
		return fail(ctx, op, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(ctx, op, err)
	}
	return nil
}

const cols = `app, scope, kind, name, version, ref, bytes, mime, owner, created_by, posted_by, by_subject, by_role, session_id, patch, call_id, created_at, deleted`

func scan(row pgx.Row) (artifacts.Version, error) {
	var (
		v     artifacts.Version
		patch []byte
	)
	if err := row.Scan(&v.App, &v.Scope, &v.Kind, &v.Name, &v.Version, &v.Ref, &v.Bytes, &v.Mime, &v.Owner, &v.CreatedBy, &v.PostedBy,
		&v.BySubject, &v.ByRole, &v.SessionID, &patch, &v.CallID, &v.CreatedAt, &v.Deleted); err != nil {
		return artifacts.Version{}, err
	}
	if len(patch) > 0 {
		v.Patch = json.RawMessage(patch)
	}
	v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
	return v, nil
}

const instWhere = `app = $1 AND scope = $2 AND kind = $3 AND name = $4`

func instArgs(id artifacts.ID) []any { return []any{id.App, id.Scope, id.Kind, id.Name} }

// write is Put and Delete: tombstone says which.
func (s *Store) write(ctx context.Context, op string, v artifacts.Version, ifVersion *int, tombstone bool) (artifacts.Version, bool, error) {
	var (
		out    artifacts.Version
		stored bool
	)
	err := s.inTx(ctx, op, func(tx pgx.Tx) error {
		// serialize the instance's writers; the lock ends with the transaction
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || '/' || $2 || '/' || $3 || '/' || $4, 0))`, instArgs(v.ID)...); err != nil {
			return err
		}
		if v.CallID != "" {
			got, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` AND call_id = $5`, append(instArgs(v.ID), v.CallID)...))
			if err == nil {
				out = got
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		last, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version DESC LIMIT 1`, instArgs(v.ID)...))
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if tombstone {
			if !exists || last.Deleted {
				return artifacts.NotFound(v.ID, 0)
			}
			v = artifacts.Tombstone(v)
		} else {
			v.Deleted = false
		}
		if err := artifacts.CheckIfVersion(v.ID, ifVersion, last.Version); err != nil {
			return err
		}
		if exists && !last.Deleted {
			v.Owner = last.Owner // the live instance's owner; a revival takes v's
		}
		if !tombstone && exists && !last.Deleted && last.Ref == v.Ref && last.Mime == v.Mime && last.Owner == v.Owner {
			out = last // the same content: nothing to store (artifacts.Store)
			return nil
		}
		v.Version = last.Version + 1
		v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
		var patch any // NULL when no patch made the version
		if len(v.Patch) > 0 {
			patch = string(v.Patch)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO artifacts_version (`+cols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb, $16, $17, $18)`,
			v.App, v.Scope, v.Kind, v.Name, v.Version, v.Ref, v.Bytes, v.Mime, v.Owner, v.CreatedBy, v.PostedBy, v.BySubject, v.ByRole, v.SessionID,
			patch, v.CallID, v.CreatedAt, v.Deleted); err != nil {
			return err
		}
		stored = true
		out = v
		if len(v.Patch) > 0 {
			out.Patch = append(json.RawMessage(nil), v.Patch...)
		}
		return nil
	})
	if err != nil {
		return artifacts.Version{}, false, err
	}
	return out, stored, nil
}

// Put implements artifacts.Store.
func (s *Store) Put(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	return s.write(ctx, "put", v, ifVersion, false)
}

// Delete implements artifacts.Store.
func (s *Store) Delete(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	return s.write(ctx, "delete", v, ifVersion, true)
}

// Get implements artifacts.Store.
func (s *Store) Get(ctx context.Context, id artifacts.ID, version int) (artifacts.Version, error) {
	if err := done(ctx, "get"); err != nil {
		return artifacts.Version{}, err
	}
	var row pgx.Row
	if version == 0 {
		row = s.pool.QueryRow(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version DESC LIMIT 1`, instArgs(id)...)
	} else {
		row = s.pool.QueryRow(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` AND version = $5`, append(instArgs(id), version)...)
	}
	v, err := scan(row)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && version == 0 && v.Deleted {
		return artifacts.Version{}, artifacts.NotFound(id, version)
	}
	if err != nil {
		return artifacts.Version{}, fail(ctx, "get", err)
	}
	return v, nil
}

// likeEscape escapes a LIKE pattern's wildcards (escape character \).
func likeEscape(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == '\\' || c == '%' || c == '_' {
			out = append(out, '\\')
		}
		out = append(out, s[i])
	}
	return string(out)
}

// List implements artifacts.Store.
func (s *Store) List(ctx context.Context, f artifacts.Filter) ([]artifacts.Version, error) {
	if err := done(ctx, "list"); err != nil {
		return nil, err
	}
	var scopes []string // NULL: every scope
	if len(f.Scopes) > 0 || f.SessionTree != "" {
		scopes = append([]string{}, f.Scopes...)
	}
	tree, treeLike := "", ""
	if f.SessionTree != "" {
		tree = artifacts.SessionScope(f.SessionTree)
		treeLike = likeEscape(tree+"/") + "%"
	}
	// the latest version of every instance the filter's keys admit, then the
	// live ones the owner filter admits; ordered bytewise, as the contract
	// (artifacts.SortVersions) says, whatever the database's collation
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM (
			SELECT DISTINCT ON (kind, name, scope) `+cols+` FROM artifacts_version
			 WHERE app = $1
			   AND ($2 = '' OR kind = $2)
			   AND ($3 = '' OR starts_with(name, $3))
			   AND ($4::text[] IS NULL OR scope = ANY($4::text[]) OR ($5 <> '' AND (scope = $5 OR scope LIKE $6)))
			 ORDER BY kind, name, scope, version DESC) latest
		 WHERE (NOT deleted OR $8) AND ($7 = '' OR owner = $7)
		 ORDER BY kind COLLATE "C", name COLLATE "C", scope COLLATE "C"`,
		f.App, f.Kind, f.Prefix, scopes, tree, treeLike, f.Owner, f.Tombstoned)
	if err != nil {
		return nil, fail(ctx, "list", err)
	}
	defer rows.Close()
	out := []artifacts.Version{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fail(ctx, "list", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "list", err)
	}
	return out, nil
}

// Versions implements artifacts.Store.
func (s *Store) Versions(ctx context.Context, id artifacts.ID) ([]artifacts.Version, error) {
	if err := done(ctx, "versions"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version`, instArgs(id)...)
	if err != nil {
		return nil, fail(ctx, "versions", err)
	}
	defer rows.Close()
	var out []artifacts.Version
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fail(ctx, "versions", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "versions", err)
	}
	if len(out) == 0 {
		return nil, artifacts.NotFound(id, 0)
	}
	return out, nil
}

// deleteWhere deletes the rows of app that where (over $2...) admits, in one
// statement, and returns how many instances they made.
func (s *Store) deleteWhere(ctx context.Context, op, app, where string, args ...any) (int, error) {
	if err := done(ctx, op); err != nil {
		return 0, err
	}
	var n int
	err := s.pool.QueryRow(ctx, `WITH gone AS (DELETE FROM artifacts_version WHERE app = $1 AND `+where+` RETURNING kind, name, scope)
		SELECT count(*) FROM (SELECT DISTINCT kind, name, scope FROM gone) g`, append([]any{app}, args...)...).Scan(&n)
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	return n, nil
}

// DeleteSession implements artifacts.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) (int, error) {
	base := artifacts.SessionScope(session)
	return s.deleteWhere(ctx, "delete session", app, `(scope = $2 OR scope LIKE $3)`, base, likeEscape(base+"/")+"%")
}

// DeleteScope implements artifacts.Store.
func (s *Store) DeleteScope(ctx context.Context, app, scope string) (int, error) {
	return s.deleteWhere(ctx, "delete scope", app, `scope = $2`, scope)
}

// CopySession implements artifacts.Store.
func (s *Store) CopySession(ctx context.Context, app, from, to string, asOf time.Time) error {
	if err := done(ctx, "copy session"); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO artifacts_version (`+cols+`)
		SELECT app, $3, kind, name, version, ref, bytes, mime, owner, created_by, posted_by, by_subject, by_role, session_id, patch, call_id, created_at, deleted
		  FROM artifacts_version WHERE app = $1 AND scope = $2 AND ($4::timestamptz IS NULL OR created_at <= $4)
		ON CONFLICT DO NOTHING`, app, artifacts.SessionScope(from), artifacts.SessionScope(to), cutoff(asOf))
	if err != nil {
		return fail(ctx, "copy session", err)
	}
	return nil
}

// cutoff is a fork's as-of time as a query argument: nil (no cutoff) when
// zero.
func cutoff(asOf time.Time) *time.Time {
	if asOf.IsZero() {
		return nil
	}
	t := asOf.UTC().Truncate(time.Microsecond)
	return &t
}

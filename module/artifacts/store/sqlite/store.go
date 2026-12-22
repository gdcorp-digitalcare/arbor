// Package sqlite is the artifacts module's Store on SQLite: its own table
// (artifacts_version) beside the kernel's in the node's file, on the node's
// handle. Every write is one transaction: the call id is looked up, the
// if_version checked, the next version inserted.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
// Prefix tests use substr, never LIKE (LIKE is case-insensitive and has
// wildcards).
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite artifacts store. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ artifacts.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("artifacts sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("artifacts sqlite: "+op, err)
	}
	return domain.Internal("artifacts sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifacts sqlite: "+op, err)
	}
	return nil
}

func nanos(t time.Time) int64 { return t.UTC().Truncate(time.Microsecond).UnixNano() }

func fromNanos(ns int64) time.Time { return time.Unix(0, ns).UTC() }

// inTx runs fn in one transaction, committing when it returns nil. A domain
// error from fn (a stale if_version, not found) passes through.
func (s *Store) inTx(ctx context.Context, op string, fn func(tx *sql.Tx) error) error {
	if err := done(ctx, op); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, op, err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		if domain.As(err) != nil {
			return err
		}
		return fail(ctx, op, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(ctx, op, err)
	}
	return nil
}

const cols = `app, scope, kind, name, version, ref, bytes, mime, owner, created_by, posted_by, by_subject, by_role, session_id, patch, call_id, created_at, deleted`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (artifacts.Version, error) {
	var (
		v       artifacts.Version
		patch   string
		at      int64
		deleted int
	)
	if err := row.Scan(&v.App, &v.Scope, &v.Kind, &v.Name, &v.Version, &v.Ref, &v.Bytes, &v.Mime, &v.Owner, &v.CreatedBy, &v.PostedBy,
		&v.BySubject, &v.ByRole, &v.SessionID, &patch, &v.CallID, &at, &deleted); err != nil {
		return artifacts.Version{}, err
	}
	if patch != "" {
		v.Patch = json.RawMessage(patch)
	}
	v.CreatedAt, v.Deleted = fromNanos(at), deleted != 0
	return v, nil
}

const instWhere = `app = ? AND scope = ? AND kind = ? AND name = ?`

func instArgs(id artifacts.ID) []any { return []any{id.App, id.Scope, id.Kind, id.Name} }

// byCallQuery reads the version of an instance a call wrote, by
// artifacts_version_call, a partial index (the call id not empty): the statement says
// the index's condition itself, since a bound call_id does not imply it to
// the planner and the read would walk the instance's versions by its key.
// byCall asks only for a non-empty call.
const byCallQuery = `SELECT ` + cols + ` FROM artifacts_version WHERE ` + instWhere + ` AND call_id = ? AND call_id <> ''`

// byCall is the version of id that call wrote.
func byCall(ctx context.Context, tx *sql.Tx, id artifacts.ID, call string) (artifacts.Version, bool, error) {
	if call == "" {
		return artifacts.Version{}, false, nil
	}
	v, err := scan(tx.QueryRowContext(ctx, byCallQuery, append(instArgs(id), call)...))
	if errors.Is(err, sql.ErrNoRows) {
		return artifacts.Version{}, false, nil
	}
	return v, err == nil, err
}

// latest is the instance's latest version (tombstones included).
func latest(ctx context.Context, tx *sql.Tx, id artifacts.ID) (artifacts.Version, bool, error) {
	v, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version DESC LIMIT 1`, instArgs(id)...))
	if errors.Is(err, sql.ErrNoRows) {
		return artifacts.Version{}, false, nil
	}
	return v, err == nil, err
}

// write is Put and Delete: tombstone says which.
func (s *Store) write(ctx context.Context, op string, v artifacts.Version, ifVersion *int, tombstone bool) (artifacts.Version, bool, error) {
	var (
		out    artifacts.Version
		stored bool
	)
	err := s.inTx(ctx, op, func(tx *sql.Tx) error {
		if got, ok, err := byCall(ctx, tx, v.ID, v.CallID); err != nil || ok {
			out = got
			return err
		}
		last, ok, err := latest(ctx, tx, v.ID)
		if err != nil {
			return err
		}
		if tombstone {
			if !ok || last.Deleted {
				return artifacts.NotFound(v.ID, 0)
			}
			v = artifacts.Tombstone(v)
		} else {
			v.Deleted = false
		}
		if err := artifacts.CheckIfVersion(v.ID, ifVersion, last.Version); err != nil {
			return err
		}
		if ok && !last.Deleted {
			v.Owner = last.Owner // the live instance's owner; a revival takes v's
		}
		if !tombstone && ok && !last.Deleted && last.Ref == v.Ref && last.Mime == v.Mime && last.Owner == v.Owner {
			out = last // the same content: nothing to store (artifacts.Store)
			return nil
		}
		v.Version = last.Version + 1
		v.CreatedAt = v.CreatedAt.UTC()
		deleted := 0
		if v.Deleted {
			deleted = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts_version (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			v.App, v.Scope, v.Kind, v.Name, v.Version, v.Ref, v.Bytes, v.Mime, v.Owner, v.CreatedBy, v.PostedBy, v.BySubject, v.ByRole, v.SessionID,
			string(v.Patch), v.CallID, nanos(v.CreatedAt), deleted); err != nil {
			return err
		}
		out, stored = v, true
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
	var row scanner
	if version == 0 {
		row = s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version DESC LIMIT 1`, instArgs(id)...)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` AND version = ?`, append(instArgs(id), version)...)
	}
	v, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) || err == nil && version == 0 && v.Deleted {
		return artifacts.Version{}, artifacts.NotFound(id, version)
	}
	if err != nil {
		return artifacts.Version{}, fail(ctx, "get", err)
	}
	return v, nil
}

// hasPrefix is a case-sensitive, literal prefix test of column col.
func hasPrefix(col string) string { return `substr(` + col + `, 1, length(?)) = ?` }

// List implements artifacts.Store.
func (s *Store) List(ctx context.Context, f artifacts.Filter) ([]artifacts.Version, error) {
	if err := done(ctx, "list"); err != nil {
		return nil, err
	}
	q := `SELECT ` + cols + ` FROM artifacts_version a WHERE app = ? AND (deleted = 0 OR ?)
		AND version = (SELECT max(b.version) FROM artifacts_version b WHERE b.app = a.app AND b.scope = a.scope AND b.kind = a.kind AND b.name = a.name)`
	args := []any{f.App, f.Tombstoned}
	if f.Kind != "" {
		q += ` AND kind = ?`
		args = append(args, f.Kind)
	}
	if f.Owner != "" {
		q += ` AND owner = ?`
		args = append(args, f.Owner)
	}
	if f.Prefix != "" {
		q += ` AND ` + hasPrefix("name")
		args = append(args, f.Prefix, f.Prefix)
	}
	if len(f.Scopes) > 0 || f.SessionTree != "" {
		var alts []string
		for _, sc := range f.Scopes {
			alts = append(alts, `scope = ?`)
			args = append(args, sc)
		}
		if f.SessionTree != "" {
			base := artifacts.SessionScope(f.SessionTree)
			alts = append(alts, `scope = ?`, hasPrefix("scope"))
			args = append(args, base, base+"/", base+"/")
		}
		q += ` AND (` + strings.Join(alts, " OR ") + `)`
	}
	q += ` ORDER BY kind, name, scope`
	rows, err := s.db.QueryContext(ctx, q, args...)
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM artifacts_version WHERE `+instWhere+` ORDER BY version`, instArgs(id)...)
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

// deleteWhere deletes the rows of app matching where (with its args) and
// returns how many instances they made.
func (s *Store) deleteWhere(ctx context.Context, op, app, where string, args ...any) (int, error) {
	n := 0
	err := s.inTx(ctx, op, func(tx *sql.Tx) error {
		args := append([]any{app}, args...)
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT DISTINCT kind, name, scope FROM artifacts_version WHERE app = ? AND `+where+`)`, args...).Scan(&n); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM artifacts_version WHERE app = ? AND `+where, args...)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// DeleteSession implements artifacts.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) (int, error) {
	base := artifacts.SessionScope(session)
	return s.deleteWhere(ctx, "delete session", app, `(scope = ? OR `+hasPrefix("scope")+`)`, base, base+"/", base+"/")
}

// DeleteScope implements artifacts.Store.
func (s *Store) DeleteScope(ctx context.Context, app, scope string) (int, error) {
	return s.deleteWhere(ctx, "delete scope", app, `scope = ?`, scope)
}

// CopySession implements artifacts.Store.
func (s *Store) CopySession(ctx context.Context, app, from, to string, asOf time.Time) error {
	if err := done(ctx, "copy session"); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	return s.inTx(ctx, "copy session", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO artifacts_version (`+cols+`)
			SELECT app, ?, kind, name, version, ref, bytes, mime, owner, created_by, posted_by, by_subject, by_role, session_id, patch, call_id, created_at, deleted
			  FROM artifacts_version WHERE app = ? AND scope = ? AND (? = 0 OR created_at <= ?)
			ON CONFLICT DO NOTHING`, artifacts.SessionScope(to), app, artifacts.SessionScope(from), cut(asOf), cut(asOf))
		return err
	})
}

// cut is a fork's as-of time as nanoseconds; 0 (no cutoff) when zero.
func cut(asOf time.Time) int64 {
	if asOf.IsZero() {
		return 0
	}
	return nanos(asOf)
}

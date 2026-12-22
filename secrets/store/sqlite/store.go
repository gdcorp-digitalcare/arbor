// Package sqlite is the secret plane's Store on SQLite: its own table
// (secret_record) beside the kernel's in the node's file, on the node's
// handle. Every method is one transaction.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite secret plane. Safe for concurrent use.
type Store struct{ db *sql.DB }

var _ secrets.Store = (*Store)(nil)

// New applies the schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("secrets sqlite: schema", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) run(ctx context.Context, op string, f func(tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("secrets sqlite: "+op+": the caller's context is done", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, op, err)
	}
	if err := f(tx); err != nil {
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

// fail maps a driver error by storeerr's rule: unavailable (retryable) only
// when the store could not be reached or the call could not be carried (a
// closed database, a done context, an I/O error underneath); SQLite's own
// answer (a result code) and anything else, a Scan or argument bug among
// them, is internal and never retried.
func fail(ctx context.Context, op string, err error) error {
	class, _ := sqliteerr.Classify(ctx, err)
	if class == storeerr.Unavailable {
		return domain.Unavailable("secrets sqlite: "+op, err)
	}
	return domain.Internal("secrets sqlite: "+op, err)
}

const cols = `scope, kind, name, key_id, key_version, ciphertext, version,
	prev_key_id, prev_key_version, prev_ciphertext, prev_version, prev_until,
	created_at, created_by, rotated_at, rotated_by`

func ns(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Truncate(time.Microsecond).UnixNano()
}

func fromNS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

type scanner interface{ Scan(dest ...any) error }

func scan(r scanner) (secrets.Record, error) {
	var rec secrets.Record
	var scope, kind string
	var data []byte
	var pKeyID sql.NullString
	var pKeyVersion, pVersion, pUntil sql.NullInt64
	var pData []byte
	var created, rotated int64
	if err := r.Scan(&scope, &kind, &rec.Name, &rec.Envelope.KeyID, &rec.Envelope.Version, &data, &rec.Version,
		&pKeyID, &pKeyVersion, &pData, &pVersion, &pUntil, &created, &rec.CreatedBy, &rotated, &rec.RotatedBy); err != nil {
		return secrets.Record{}, err
	}
	rec.Scope, rec.Kind = domain.ScopeKey(scope), secrets.Kind(kind)
	rec.Envelope.Data = data
	if rec.Envelope.Data == nil {
		rec.Envelope.Data = []byte{}
	}
	rec.CreatedAt, rec.RotatedAt = fromNS(created), fromNS(rotated)
	if pKeyID.Valid {
		if pData == nil {
			pData = []byte{}
		}
		rec.Previous = &secrets.Prior{Envelope: domain.Envelope{KeyID: pKeyID.String, Version: int(pKeyVersion.Int64), Data: pData},
			Version: int(pVersion.Int64), Until: fromNS(pUntil.Int64)}
	}
	return rec, nil
}

// Get implements secrets.Store.
func (s *Store) Get(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (secrets.Record, error) {
	var out secrets.Record
	err := s.run(ctx, "get", func(tx *sql.Tx) error {
		r, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM secret_record WHERE scope = ? AND kind = ? AND name = ?`, string(scope), string(kind), name))
		if errors.Is(err, sql.ErrNoRows) {
			return secrets.NotFound(scope, kind, name)
		}
		out = r
		return err
	})
	return out, err
}

// List implements secrets.Store.
func (s *Store) List(ctx context.Context, f secrets.Filter) ([]secrets.Record, error) {
	out := []secrets.Record{}
	err := s.run(ctx, "list", func(tx *sql.Tx) error {
		q := `SELECT ` + cols + ` FROM secret_record WHERE kind = ?`
		args := []any{string(f.Kind)}
		switch {
		case f.Under && f.Scope == domain.EnvScope():
		case f.Under && f.Scope.Kind() == domain.ScopeApp:
			q += ` AND app = ?`
			args = append(args, f.Scope.App())
		default:
			q += ` AND scope = ?`
			args = append(args, string(f.Scope))
		}
		rows, err := tx.QueryContext(ctx, q+` ORDER BY app, scope, name`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func prevArgs(p *secrets.Prior) []any {
	if p == nil {
		return []any{nil, nil, nil, nil, nil}
	}
	data := p.Envelope.Data
	if data == nil {
		data = []byte{}
	}
	return []any{p.Envelope.KeyID, p.Envelope.Version, data, p.Version, ns(p.Until)}
}

// Write implements secrets.Store.
func (s *Store) Write(ctx context.Context, r secrets.Record, prev int) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("secrets sqlite: write: the caller's context is done", err)
	}
	if err := secrets.CheckWrite(r, prev); err != nil {
		return err
	}
	return s.run(ctx, "write", func(tx *sql.Tx) error {
		var cur int
		err := tx.QueryRowContext(ctx, `SELECT version FROM secret_record WHERE scope = ? AND kind = ? AND name = ?`, string(r.Scope), string(r.Kind), r.Name).Scan(&cur)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if prev != 0 {
				return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
			}
		case err != nil:
			return err
		case cur != prev:
			return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
		}
		data := r.Envelope.Data
		if data == nil {
			data = []byte{}
		}
		args := []any{string(r.Scope), string(r.Kind), r.Name, r.Scope.App(), string(r.Scope.Kind()), r.Scope.Holder(),
			r.Envelope.KeyID, r.Envelope.Version, data, r.Version}
		args = append(args, prevArgs(r.Previous)...)
		args = append(args, ns(r.CreatedAt), r.CreatedBy, ns(r.RotatedAt), r.RotatedBy)
		_, err = tx.ExecContext(ctx, `INSERT INTO secret_record (scope, kind, name, app, scope_kind, scope_key,
			key_id, key_version, ciphertext, version, prev_key_id, prev_key_version, prev_ciphertext, prev_version, prev_until,
			created_at, created_by, rotated_at, rotated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (scope, kind, name) DO UPDATE SET key_id = excluded.key_id, key_version = excluded.key_version,
				ciphertext = excluded.ciphertext, version = excluded.version, prev_key_id = excluded.prev_key_id,
				prev_key_version = excluded.prev_key_version, prev_ciphertext = excluded.prev_ciphertext,
				prev_version = excluded.prev_version, prev_until = excluded.prev_until, created_at = excluded.created_at,
				created_by = excluded.created_by, rotated_at = excluded.rotated_at, rotated_by = excluded.rotated_by`, args...)
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
		}
		return err
	})
}

// Delete implements secrets.Store.
func (s *Store) Delete(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (bool, error) {
	var n int64
	err := s.run(ctx, "delete", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM secret_record WHERE scope = ? AND kind = ? AND name = ?`, string(scope), string(kind), name)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n > 0, err
}

// DeleteUnder implements secrets.Store.
func (s *Store) DeleteUnder(ctx context.Context, scope domain.ScopeKey) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, domain.Unavailable("secrets sqlite: delete under: the caller's context is done", err)
	}
	if err := scope.Check("scope"); err != nil {
		return 0, err
	}
	var n int64
	err := s.run(ctx, "delete under", func(tx *sql.Tx) error {
		q, args := `DELETE FROM secret_record`, []any{}
		switch scope.Kind() {
		case domain.ScopeEnv:
		case domain.ScopeApp:
			q, args = q+` WHERE app = ?`, append(args, scope.App())
		default:
			q, args = q+` WHERE scope = ?`, append(args, string(scope))
		}
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}

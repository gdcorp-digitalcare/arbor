// Package sqlite is the connections module's Store on SQLite: its own
// tables (connections_state, connections_status) beside the kernel's in the
// node's file, on the node's handle. A change that reads first (a take, a
// claim, a finish) is one transaction.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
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
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite connections store. Safe for concurrent use
// (database/sql serializes on the handle).
type Store struct{ db *sql.DB }

var _ connections.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("connections sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("connections sqlite: "+op, err)
	}
	return domain.Internal("connections sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("connections sqlite: "+op, err)
	}
	return nil
}

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().Truncate(time.Microsecond).UnixNano()
}

func fromNanos(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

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

type scanner interface{ Scan(dest ...any) error }

const stateCols = `id, app, holder, holder_key, name, provider, session, scopes, verifier, redirect_uri, return_to, created_at, expires_at`

func scanState(row scanner) (connections.State, error) {
	var (
		st               connections.State
		kind             string
		scopes, verifier string
		created, expires int64
	)
	if err := row.Scan(&st.ID, &st.Holder.App, &kind, &st.Holder.Key, &st.Name, &st.Provider, &st.Session, &scopes, &verifier, &st.RedirectURI, &st.ReturnTo, &created, &expires); err != nil {
		return connections.State{}, err
	}
	st.Holder.Kind = domain.ConnectionHolder(kind)
	if err := json.Unmarshal([]byte(scopes), &st.Scopes); err != nil {
		return connections.State{}, err
	}
	if err := json.Unmarshal([]byte(verifier), &st.Verifier); err != nil {
		return connections.State{}, err
	}
	st.CreatedAt, st.ExpiresAt = fromNanos(created), fromNanos(expires)
	return st, nil
}

// PutState implements connections.Store.
func (s *Store) PutState(ctx context.Context, st connections.State) error {
	scopes, err := json.Marshal(st.Scopes)
	if err != nil {
		return domain.Internal("connections sqlite: encode scopes", err)
	}
	verifier, err := json.Marshal(st.Verifier)
	if err != nil {
		return domain.Internal("connections sqlite: encode verifier", err)
	}
	return s.inTx(ctx, "put state", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO connections_state (`+stateCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			st.ID, st.Holder.App, string(st.Holder.Kind), st.Holder.Key, st.Name, st.Provider, st.Session, string(scopes), string(verifier), st.RedirectURI, st.ReturnTo,
			nanos(st.CreatedAt), nanos(st.ExpiresAt))
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return domain.Conflict(connections.CodeStateTaken, "a state of that id is in progress")
		}
		return err
	})
}

// TakeState implements connections.Store.
func (s *Store) TakeState(ctx context.Context, id string, now time.Time) (connections.State, error) {
	now = now.Truncate(time.Microsecond)
	var out connections.State
	err := s.inTx(ctx, "take state", func(tx *sql.Tx) error {
		st, err := scanState(tx.QueryRowContext(ctx, `SELECT `+stateCols+` FROM connections_state WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return connections.StateNotFound()
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM connections_state WHERE id = ?`, id); err != nil {
			return err
		}
		if !now.Before(st.ExpiresAt) {
			out = connections.State{}
			return nil
		}
		out = st
		return nil
	})
	if err != nil {
		return connections.State{}, err
	}
	if out.ID == "" {
		return connections.State{}, connections.StateNotFound()
	}
	return out, nil
}

// SweepStates implements connections.Store.
func (s *Store) SweepStates(ctx context.Context, now time.Time) (int, error) {
	var n int64
	err := s.inTx(ctx, "sweep states", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM connections_state WHERE expires_at <= ?`, nanos(now))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}

const statusCols = `app, holder, holder_key, name, provider, scopes, obtained_at, expires_at, expired, refreshable, owner, lease_until, updated_at`

func scanStatus(row scanner) (connections.Status, error) {
	var (
		st                            connections.Status
		kind, scopes                  string
		obtained, expires, lease, upd int64
		expired, refreshable          int
	)
	if err := row.Scan(&st.Holder.App, &kind, &st.Holder.Key, &st.Name, &st.Provider, &scopes, &obtained, &expires, &expired, &refreshable, &st.Owner, &lease, &upd); err != nil {
		return connections.Status{}, err
	}
	st.Holder.Kind = domain.ConnectionHolder(kind)
	if err := json.Unmarshal([]byte(scopes), &st.Scopes); err != nil {
		return connections.Status{}, err
	}
	st.ObtainedAt, st.ExpiresAt, st.LeaseUntil, st.UpdatedAt = fromNanos(obtained), fromNanos(expires), fromNanos(lease), fromNanos(upd)
	st.Expired, st.Refreshable = expired != 0, refreshable != 0
	return st, nil
}

func putStatus(ctx context.Context, tx *sql.Tx, st connections.Status) error {
	scopes, err := json.Marshal(st.Scopes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO connections_status (`+statusCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, ?)
		ON CONFLICT (app, holder, holder_key, name) DO UPDATE SET provider = excluded.provider, scopes = excluded.scopes, obtained_at = excluded.obtained_at,
		expires_at = excluded.expires_at, expired = excluded.expired, refreshable = excluded.refreshable, owner = '', lease_until = 0,
		updated_at = excluded.updated_at`,
		st.Holder.App, string(st.Holder.Kind), st.Holder.Key, st.Name, st.Provider, string(scopes), nanos(st.ObtainedAt), nanos(st.ExpiresAt),
		bit(st.Expired), bit(st.Refreshable), nanos(st.UpdatedAt))
	return err
}

const whereHolder = `app = ? AND holder = ? AND holder_key = ?`

func holderArgs(h connections.Holder, more ...any) []any {
	return append([]any{h.App, string(h.Kind), h.Key}, more...)
}

// PutStatus implements connections.Store.
func (s *Store) PutStatus(ctx context.Context, st connections.Status) error {
	return s.inTx(ctx, "put status", func(tx *sql.Tx) error { return putStatus(ctx, tx, st) })
}

// GetStatus implements connections.Store.
func (s *Store) GetStatus(ctx context.Context, h connections.Holder, name string) (connections.Status, error) {
	var out connections.Status
	err := s.inTx(ctx, "get status", func(tx *sql.Tx) error {
		st, err := scanStatus(tx.QueryRowContext(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` AND name = ?`, holderArgs(h, name)...))
		if errors.Is(err, sql.ErrNoRows) {
			return connections.StatusNotFound(name)
		}
		out = st
		return err
	})
	return out, err
}

// ListStatus implements connections.Store.
func (s *Store) ListStatus(ctx context.Context, h connections.Holder) ([]connections.Status, error) {
	out := []connections.Status{}
	err := s.inTx(ctx, "list status", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` ORDER BY name`, holderArgs(h)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			st, err := scanStatus(rows)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteStatus implements connections.Store.
func (s *Store) DeleteStatus(ctx context.Context, h connections.Holder, name string) (bool, error) {
	var n int64
	err := s.inTx(ctx, "delete status", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM connections_status WHERE `+whereHolder+` AND name = ?`, holderArgs(h, name)...)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n > 0, err
}

// DeleteHolder implements connections.Store.
func (s *Store) DeleteHolder(ctx context.Context, h connections.Holder) (int, error) {
	var n int64
	err := s.inTx(ctx, "delete holder", func(tx *sql.Tx) error {
		for _, table := range []string{"connections_status", "connections_state", "connections_wait"} {
			res, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+whereHolder, holderArgs(h)...)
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

// ClaimRefresh implements connections.Store.
func (s *Store) ClaimRefresh(ctx context.Context, h connections.Holder, name, node string, until, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	var won bool
	err := s.inTx(ctx, "claim refresh", func(tx *sql.Tx) error {
		st, err := scanStatus(tx.QueryRowContext(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` AND name = ?`, holderArgs(h, name)...))
		if errors.Is(err, sql.ErrNoRows) {
			return connections.StatusNotFound(name)
		}
		if err != nil {
			return err
		}
		if st.Owner != "" && st.Owner != node && st.LeaseUntil.After(now) {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE connections_status SET owner = ?, lease_until = ?, updated_at = ? WHERE `+whereHolder+` AND name = ?`,
			append([]any{node, nanos(until), nanos(now)}, holderArgs(h, name)...)...)
		won = err == nil
		return err
	})
	return won, err
}

// FinishRefresh implements connections.Store.
func (s *Store) FinishRefresh(ctx context.Context, st connections.Status, node string) (bool, error) {
	var wrote bool
	err := s.inTx(ctx, "finish refresh", func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT owner FROM connections_status WHERE `+whereHolder+` AND name = ?`, holderArgs(st.Holder, st.Name)...).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || err == nil && owner != node {
			return nil
		}
		if err != nil {
			return err
		}
		wrote = true
		return putStatus(ctx, tx, st)
	})
	return wrote, err
}

const waitCols = `session, agent, call_id, app, holder, holder_key, name, created_at, expires_at`

// PutWait implements connections.Store.
func (s *Store) PutWait(ctx context.Context, w connections.Wait) error {
	return s.inTx(ctx, "put wait", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO connections_wait (`+waitCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (session, agent, call_id) DO UPDATE SET app = excluded.app, holder = excluded.holder, holder_key = excluded.holder_key,
			name = excluded.name, created_at = excluded.created_at, expires_at = excluded.expires_at`,
			w.Session, w.Agent, w.CallID, w.Holder.App, string(w.Holder.Kind), w.Holder.Key, w.Name, nanos(w.CreatedAt), nanos(w.ExpiresAt))
		return err
	})
}

// TakeWaits implements connections.Store.
func (s *Store) TakeWaits(ctx context.Context, h connections.Holder, name string, now time.Time) ([]connections.Wait, error) {
	now = now.Truncate(time.Microsecond)
	out := []connections.Wait{}
	err := s.inTx(ctx, "take waits", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+waitCols+` FROM connections_wait WHERE `+whereHolder+` AND name = ? ORDER BY created_at, call_id`, holderArgs(h, name)...)
		if err != nil {
			return err
		}
		var all []connections.Wait
		for rows.Next() {
			var (
				w                connections.Wait
				kind             string
				created, expires int64
			)
			if err := rows.Scan(&w.Session, &w.Agent, &w.CallID, &w.Holder.App, &kind, &w.Holder.Key, &w.Name, &created, &expires); err != nil {
				rows.Close()
				return err
			}
			w.Holder.Kind = domain.ConnectionHolder(kind)
			w.CreatedAt, w.ExpiresAt = fromNanos(created), fromNanos(expires)
			all = append(all, w)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM connections_wait WHERE `+whereHolder+` AND name = ?`, holderArgs(h, name)...); err != nil {
			return err
		}
		for _, w := range all {
			if now.Before(w.ExpiresAt) {
				out = append(out, w)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SweepWaits implements connections.Store.
func (s *Store) SweepWaits(ctx context.Context, now time.Time) (int, error) {
	var n int64
	err := s.inTx(ctx, "sweep waits", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM connections_wait WHERE expires_at <= ?`, nanos(now))
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}

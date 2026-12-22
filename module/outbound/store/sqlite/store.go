// Package sqlite is the outbound module's Store on SQLite: its own tables
// (outbound_cursor, outbound_attempt) beside the kernel's in the node's file,
// on the node's handle. Every change of a cursor is one transaction: the row
// is read, changed as the memory store changes it, and written back.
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
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite outbound store. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ outbound.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("outbound sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("outbound sqlite: "+op, err)
	}
	return domain.Internal("outbound sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("outbound sqlite: "+op, err)
	}
	return nil
}

// nanos is t as unix nanoseconds; the zero time is 0.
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

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// inTx runs fn in one transaction, committing when it returns nil. A domain
// error from fn (not found) passes through.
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

const cols = `session_id, ingress, app, agent, actor, target, position, attempts, last_error, last_attempt_at, next_at,
 delivered, dead_letters, closing, done, owner, lease_until, created_at, updated_at, runtime, format`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (outbound.Cursor, error) {
	var (
		c                                      outbound.Cursor
		target                                 string
		lastAttempt, next, lease, created, upd int64
		closing, finished, runtime             int
	)
	if err := row.Scan(&c.Session, &c.Ingress, &c.App, &c.Agent, &c.Actor, &target, &c.Position, &c.Attempts, &c.LastError,
		&lastAttempt, &next, &c.Delivered, &c.DeadLetters, &closing, &finished, &c.Owner, &lease, &created, &upd, &runtime, &c.Format); err != nil {
		return outbound.Cursor{}, err
	}
	var t domain.OutboundTarget
	if err := json.Unmarshal([]byte(target), &t); err != nil {
		return outbound.Cursor{}, err
	}
	c.Target = t
	c.LastAttemptAt, c.NextAt, c.LeaseUntil = fromNanos(lastAttempt), fromNanos(next), fromNanos(lease)
	c.CreatedAt, c.UpdatedAt = fromNanos(created), fromNanos(upd)
	c.Closing, c.Done, c.Runtime = closing != 0, finished != 0, runtime != 0
	return c, nil
}

func (s *Store) Open(ctx context.Context, c outbound.Cursor) error {
	if err := done(ctx, "open"); err != nil {
		return err
	}
	target, err := json.Marshal(c.Target)
	if err != nil {
		return domain.Internal("outbound sqlite: open", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO outbound_cursor (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (session_id, ingress) DO NOTHING`,
		c.Session, c.Ingress, c.App, c.Agent, c.Actor, string(target), c.Position, c.Attempts, c.LastError,
		nanos(c.LastAttemptAt), nanos(c.NextAt), c.Delivered, c.DeadLetters, b2i(c.Closing), b2i(c.Done), c.Owner,
		nanos(c.LeaseUntil), nanos(c.CreatedAt), nanos(c.UpdatedAt), b2i(c.Runtime), c.Format)
	if err != nil {
		return fail(ctx, "open", err)
	}
	return nil
}

func (s *Store) Cursors(ctx context.Context, q outbound.CursorQuery) ([]outbound.Cursor, error) {
	if err := done(ctx, "cursors"); err != nil {
		return nil, err
	}
	query, args := `SELECT `+cols+` FROM outbound_cursor WHERE done = 0 ORDER BY session_id, ingress`, []any(nil)
	if q.Session != "" {
		query, args = `SELECT `+cols+` FROM outbound_cursor WHERE session_id = ? ORDER BY session_id, ingress`, []any{q.Session}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "cursors", err)
	}
	defer rows.Close()
	var out []outbound.Cursor
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, fail(ctx, "cursors", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "cursors", err)
	}
	return out, nil
}

// update reads the cursor (session, ingress) in one transaction, applies fn
// and writes it back. fn may run extra statements on tx.
func (s *Store) update(ctx context.Context, op, session, ingress string, fn func(tx *sql.Tx, c *outbound.Cursor) error) error {
	return s.inTx(ctx, op, func(tx *sql.Tx) error {
		c, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM outbound_cursor WHERE session_id = ? AND ingress = ?`, session, ingress))
		if errors.Is(err, sql.ErrNoRows) {
			return outbound.CursorNotFound(session, ingress)
		}
		if err != nil {
			return err
		}
		if err := fn(tx, &c); err != nil {
			return err
		}
		return put(ctx, tx, c)
	})
}

// put writes the cursor's mutable columns.
func put(ctx context.Context, tx *sql.Tx, c outbound.Cursor) error {
	_, err := tx.ExecContext(ctx, `UPDATE outbound_cursor SET position = ?, attempts = ?, last_error = ?, last_attempt_at = ?, next_at = ?,
		delivered = ?, dead_letters = ?, closing = ?, done = ?, owner = ?, lease_until = ?, updated_at = ?
		WHERE session_id = ? AND ingress = ?`,
		c.Position, c.Attempts, c.LastError, nanos(c.LastAttemptAt), nanos(c.NextAt), c.Delivered, c.DeadLetters,
		b2i(c.Closing), b2i(c.Done), c.Owner, nanos(c.LeaseUntil), nanos(c.UpdatedAt), c.Session, c.Ingress)
	return err
}

func (s *Store) Claim(ctx context.Context, session, ingress, node string, until, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	var ok bool
	err := s.update(ctx, "claim", session, ingress, func(_ *sql.Tx, c *outbound.Cursor) error {
		if c.Owner == "" || c.Owner == node || !c.LeaseUntil.After(now) {
			c.Owner, c.LeaseUntil, ok = node, until, true
		}
		return nil
	})
	return ok && err == nil, err
}

func (s *Store) Advance(ctx context.Context, session, ingress string, pos, delivered int64, at time.Time) error {
	return s.update(ctx, "advance", session, ingress, func(_ *sql.Tx, c *outbound.Cursor) error {
		if pos <= c.Position {
			return nil
		}
		c.Position, c.Delivered = pos, c.Delivered+delivered
		c.Attempts, c.LastError, c.NextAt, c.UpdatedAt = 0, "", time.Time{}, at
		return nil
	})
}

func (s *Store) Fail(ctx context.Context, a outbound.Attempt, next time.Time) error {
	return s.update(ctx, "fail", a.Session, a.Ingress, func(tx *sql.Tx, c *outbound.Cursor) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbound_attempt (session_id, ingress, pos, at, status, error, dead) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			a.Session, a.Ingress, a.Pos, nanos(a.At), a.Status, a.Error, b2i(a.Dead)); err != nil {
			return err
		}
		if a.Pos <= c.Position {
			return nil
		}
		c.LastError, c.LastAttemptAt, c.UpdatedAt = a.Error, a.At, a.At
		if a.Dead {
			c.Position, c.Attempts, c.DeadLetters, c.NextAt = a.Pos, 0, c.DeadLetters+1, time.Time{}
			return nil
		}
		c.Attempts, c.NextAt = c.Attempts+1, next
		return nil
	})
}

func (s *Store) Close(ctx context.Context, session string, at time.Time) error {
	return s.inTx(ctx, "close", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE outbound_cursor SET closing = 1, updated_at = ? WHERE session_id = ? AND closing = 0`, nanos(at), session)
		return err
	})
}

func (s *Store) Finish(ctx context.Context, session, ingress string, at time.Time) error {
	return s.update(ctx, "finish", session, ingress, func(_ *sql.Tx, c *outbound.Cursor) error {
		if !c.Done {
			c.Done, c.UpdatedAt = true, at
		}
		return nil
	})
}

func (s *Store) Attempts(ctx context.Context, session string, limit int) ([]outbound.Attempt, error) {
	if err := done(ctx, "attempts"); err != nil {
		return nil, err
	}
	query, args := `SELECT session_id, ingress, pos, at, status, error, dead FROM outbound_attempt WHERE session_id = ? ORDER BY id`, []any{session}
	if limit > 0 {
		query = `SELECT session_id, ingress, pos, at, status, error, dead FROM
			(SELECT id, session_id, ingress, pos, at, status, error, dead FROM outbound_attempt WHERE session_id = ? ORDER BY id DESC LIMIT ?) ORDER BY id`
		args = []any{session, limit}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "attempts", err)
	}
	defer rows.Close()
	var out []outbound.Attempt
	for rows.Next() {
		var (
			a    outbound.Attempt
			at   int64
			dead int
		)
		if err := rows.Scan(&a.Session, &a.Ingress, &a.Pos, &at, &a.Status, &a.Error, &dead); err != nil {
			return nil, fail(ctx, "attempts", err)
		}
		a.At, a.Dead = fromNanos(at), dead != 0
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "attempts", err)
	}
	return out, nil
}

func (s *Store) Remove(ctx context.Context, session, ingress string) (bool, error) {
	var removed bool
	err := s.inTx(ctx, "remove", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM outbound_cursor WHERE session_id = ? AND ingress = ?`, session, ingress)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		removed = n > 0
		_, err = tx.ExecContext(ctx, `DELETE FROM outbound_attempt WHERE session_id = ? AND ingress = ?`, session, ingress)
		return err
	})
	return removed, err
}

func (s *Store) DeleteSession(ctx context.Context, session string) error {
	return s.inTx(ctx, "delete_session", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM outbound_cursor WHERE session_id = ?`, session); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM outbound_attempt WHERE session_id = ?`, session)
		return err
	})
}

// DeadLetters implements outbound.Store: the dead attempts since since
// (zero: all), grouped by the cursor's app and the ingress, the last one
// of each group read by its id.
func (s *Store) DeadLetters(ctx context.Context, since time.Time) ([]outbound.DeadLetterGroup, error) {
	if err := done(ctx, "dead_letters"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		WITH dead AS (
			SELECT c.app, a.ingress, a.session_id, a.at, a.error, a.status, a.id
			FROM outbound_attempt a JOIN outbound_cursor c ON c.session_id = a.session_id AND c.ingress = a.ingress
			WHERE a.dead = 1 AND a.at >= ?)
		SELECT g.app, g.ingress, g.n, g.sessions, g.first_at, g.last_at, l.error, l.status
		FROM (SELECT app, ingress, COUNT(*) AS n, COUNT(DISTINCT session_id) AS sessions, MIN(at) AS first_at, MAX(at) AS last_at, MAX(id) AS last_id
		      FROM dead GROUP BY app, ingress) g
		JOIN dead l ON l.id = g.last_id
		ORDER BY g.app, g.ingress`, nanos(since))
	if err != nil {
		return nil, fail(ctx, "dead_letters", err)
	}
	defer rows.Close()
	out := []outbound.DeadLetterGroup{}
	for rows.Next() {
		var (
			g           outbound.DeadLetterGroup
			first, last int64
		)
		if err := rows.Scan(&g.App, &g.Ingress, &g.Count, &g.Sessions, &first, &last, &g.LastError, &g.LastStatus); err != nil {
			return nil, fail(ctx, "dead_letters", err)
		}
		g.FirstAt, g.LastAt = fromNanos(first), fromNanos(last)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "dead_letters", err)
	}
	return out, nil
}

// SessionsAfterQuery is the statement SessionsAfter runs (the plan test names it).
const SessionsAfterQuery = `SELECT DISTINCT session_id FROM outbound_cursor WHERE session_id > ? ORDER BY session_id LIMIT ?`

// SessionsAfter implements outbound.Store.
func (s *Store) SessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, SessionsAfterQuery, after, limit)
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

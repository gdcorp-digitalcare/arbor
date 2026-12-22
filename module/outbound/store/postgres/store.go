// Package postgres is the outbound module's Store on Postgres: its own tables
// (outbound_cursor, outbound_attempt) beside the kernel's in the node's
// database, on the node's pool.
//
// A change of a cursor is one transaction that reads the row FOR UPDATE,
// changes it as the memory store changes it and writes it back, so two
// callers of one cursor are serialized (the second sees the first's
// committed row).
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
	"github.com/loaapp/arbor/module/outbound"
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
const migrateLock = "arbor.module.outbound.migrate"

// Store is the Postgres outbound store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ outbound.Store = (*Store)(nil)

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
		return domain.Unavailable("outbound postgres: "+op, err)
	}
	return domain.Internal("outbound postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("outbound postgres: "+op, err)
	}
	return nil
}

// inTx runs fn in one transaction, committing when it returns nil. A domain
// error from fn (not found) passes through.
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

// ts is t as a nullable timestamp: the zero time is NULL.
func ts(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}

func unts(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

const cols = `session_id, ingress, app, agent, actor, target, position, attempts, last_error, last_attempt_at, next_at,
 delivered, dead_letters, closing, done, owner, lease_until, created_at, updated_at, runtime, format`

func scan(row pgx.Row) (outbound.Cursor, error) {
	var (
		c                                      outbound.Cursor
		target                                 []byte
		lastAttempt, next, lease, created, upd *time.Time
	)
	if err := row.Scan(&c.Session, &c.Ingress, &c.App, &c.Agent, &c.Actor, &target, &c.Position, &c.Attempts, &c.LastError,
		&lastAttempt, &next, &c.Delivered, &c.DeadLetters, &c.Closing, &c.Done, &c.Owner, &lease, &created, &upd, &c.Runtime, &c.Format); err != nil {
		return outbound.Cursor{}, err
	}
	var t domain.OutboundTarget
	if err := json.Unmarshal(target, &t); err != nil {
		return outbound.Cursor{}, err
	}
	c.Target = t
	c.LastAttemptAt, c.NextAt, c.LeaseUntil = unts(lastAttempt), unts(next), unts(lease)
	c.CreatedAt, c.UpdatedAt = unts(created), unts(upd)
	return c, nil
}

func (s *Store) Open(ctx context.Context, c outbound.Cursor) error {
	if err := done(ctx, "open"); err != nil {
		return err
	}
	target, err := json.Marshal(c.Target)
	if err != nil {
		return domain.Internal("outbound postgres: open", err)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO outbound_cursor (`+cols+`)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		ON CONFLICT (session_id, ingress) DO NOTHING`,
		c.Session, c.Ingress, c.App, c.Agent, c.Actor, string(target), c.Position, c.Attempts, c.LastError,
		ts(c.LastAttemptAt), ts(c.NextAt), c.Delivered, c.DeadLetters, c.Closing, c.Done, c.Owner,
		ts(c.LeaseUntil), ts(c.CreatedAt), ts(c.UpdatedAt), c.Runtime, c.Format)
	if err != nil {
		return fail(ctx, "open", err)
	}
	return nil
}

func (s *Store) Cursors(ctx context.Context, q outbound.CursorQuery) ([]outbound.Cursor, error) {
	if err := done(ctx, "cursors"); err != nil {
		return nil, err
	}
	query, args := `SELECT `+cols+` FROM outbound_cursor WHERE NOT done ORDER BY session_id, ingress`, []any(nil)
	if q.Session != "" {
		query, args = `SELECT `+cols+` FROM outbound_cursor WHERE session_id = $1 ORDER BY session_id, ingress`, []any{q.Session}
	}
	rows, err := s.pool.Query(ctx, query, args...)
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

// update locks the cursor (session, ingress) in one transaction, applies fn
// and writes it back. fn may run extra statements on tx.
func (s *Store) update(ctx context.Context, op, session, ingress string, fn func(tx pgx.Tx, c *outbound.Cursor) error) error {
	return s.inTx(ctx, op, func(tx pgx.Tx) error {
		c, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM outbound_cursor WHERE session_id = $1 AND ingress = $2 FOR UPDATE`, session, ingress))
		if errors.Is(err, pgx.ErrNoRows) {
			return outbound.CursorNotFound(session, ingress)
		}
		if err != nil {
			return err
		}
		if err := fn(tx, &c); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE outbound_cursor SET position = $3, attempts = $4, last_error = $5, last_attempt_at = $6, next_at = $7,
			delivered = $8, dead_letters = $9, closing = $10, done = $11, owner = $12, lease_until = $13, updated_at = $14
			WHERE session_id = $1 AND ingress = $2`,
			c.Session, c.Ingress, c.Position, c.Attempts, c.LastError, ts(c.LastAttemptAt), ts(c.NextAt), c.Delivered, c.DeadLetters,
			c.Closing, c.Done, c.Owner, ts(c.LeaseUntil), ts(c.UpdatedAt))
		return err
	})
}

func (s *Store) Claim(ctx context.Context, session, ingress, node string, until, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	var ok bool
	err := s.update(ctx, "claim", session, ingress, func(_ pgx.Tx, c *outbound.Cursor) error {
		if c.Owner == "" || c.Owner == node || !c.LeaseUntil.After(now) {
			c.Owner, c.LeaseUntil, ok = node, until, true
		}
		return nil
	})
	return ok && err == nil, err
}

func (s *Store) Advance(ctx context.Context, session, ingress string, pos, delivered int64, at time.Time) error {
	return s.update(ctx, "advance", session, ingress, func(_ pgx.Tx, c *outbound.Cursor) error {
		if pos <= c.Position {
			return nil
		}
		c.Position, c.Delivered = pos, c.Delivered+delivered
		c.Attempts, c.LastError, c.NextAt, c.UpdatedAt = 0, "", time.Time{}, at
		return nil
	})
}

func (s *Store) Fail(ctx context.Context, a outbound.Attempt, next time.Time) error {
	return s.update(ctx, "fail", a.Session, a.Ingress, func(tx pgx.Tx, c *outbound.Cursor) error {
		if _, err := tx.Exec(ctx, `INSERT INTO outbound_attempt (session_id, ingress, pos, at, status, error, dead) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			a.Session, a.Ingress, a.Pos, ts(a.At), a.Status, a.Error, a.Dead); err != nil {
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
	return s.inTx(ctx, "close", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE outbound_cursor SET closing = TRUE, updated_at = $2 WHERE session_id = $1 AND NOT closing`, session, ts(at))
		return err
	})
}

func (s *Store) Finish(ctx context.Context, session, ingress string, at time.Time) error {
	return s.update(ctx, "finish", session, ingress, func(_ pgx.Tx, c *outbound.Cursor) error {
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
	query, args := `SELECT session_id, ingress, pos, at, status, error, dead FROM outbound_attempt WHERE session_id = $1 ORDER BY id`, []any{session}
	if limit > 0 {
		query = `SELECT session_id, ingress, pos, at, status, error, dead FROM
			(SELECT id, session_id, ingress, pos, at, status, error, dead FROM outbound_attempt WHERE session_id = $1 ORDER BY id DESC LIMIT $2) t ORDER BY id`
		args = []any{session, limit}
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "attempts", err)
	}
	defer rows.Close()
	var out []outbound.Attempt
	for rows.Next() {
		var (
			a  outbound.Attempt
			at *time.Time
		)
		if err := rows.Scan(&a.Session, &a.Ingress, &a.Pos, &at, &a.Status, &a.Error, &a.Dead); err != nil {
			return nil, fail(ctx, "attempts", err)
		}
		a.At = unts(at)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "attempts", err)
	}
	return out, nil
}

func (s *Store) Remove(ctx context.Context, session, ingress string) (bool, error) {
	var removed bool
	err := s.inTx(ctx, "remove", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM outbound_cursor WHERE session_id = $1 AND ingress = $2`, session, ingress)
		if err != nil {
			return err
		}
		removed = tag.RowsAffected() > 0
		_, err = tx.Exec(ctx, `DELETE FROM outbound_attempt WHERE session_id = $1 AND ingress = $2`, session, ingress)
		return err
	})
	return removed, err
}

func (s *Store) DeleteSession(ctx context.Context, session string) error {
	return s.inTx(ctx, "delete_session", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM outbound_cursor WHERE session_id = $1`, session); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM outbound_attempt WHERE session_id = $1`, session)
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
	rows, err := s.pool.Query(ctx, `
		WITH dead AS (
			SELECT c.app, a.ingress, a.session_id, a.at, a.error, a.status, a.id
			FROM outbound_attempt a JOIN outbound_cursor c ON c.session_id = a.session_id AND c.ingress = a.ingress
			WHERE a.dead AND ($1::timestamptz IS NULL OR a.at >= $1))
		SELECT g.app, g.ingress, g.n, g.sessions, g.first_at, g.last_at, l.error, l.status
		FROM (SELECT app, ingress, COUNT(*) AS n, COUNT(DISTINCT session_id) AS sessions, MIN(at) AS first_at, MAX(at) AS last_at, MAX(id) AS last_id
		      FROM dead GROUP BY app, ingress) g
		JOIN dead l ON l.id = g.last_id
		ORDER BY g.app, g.ingress`, ts(since))
	if err != nil {
		return nil, fail(ctx, "dead_letters", err)
	}
	defer rows.Close()
	out := []outbound.DeadLetterGroup{}
	for rows.Next() {
		var (
			g           outbound.DeadLetterGroup
			first, last *time.Time
		)
		if err := rows.Scan(&g.App, &g.Ingress, &g.Count, &g.Sessions, &first, &last, &g.LastError, &g.LastStatus); err != nil {
			return nil, fail(ctx, "dead_letters", err)
		}
		g.FirstAt, g.LastAt = unts(first), unts(last)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "dead_letters", err)
	}
	return out, nil
}

// SessionsAfterQuery is the statement SessionsAfter runs (the plan test names it).
const SessionsAfterQuery = `SELECT DISTINCT session_id FROM outbound_cursor WHERE session_id > $1 ORDER BY session_id LIMIT $2`

// SessionsAfter implements outbound.Store.
func (s *Store) SessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	if err := done(ctx, "sessions_after"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, SessionsAfterQuery, after, limit)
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

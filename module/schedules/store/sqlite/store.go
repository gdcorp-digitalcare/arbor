// Package sqlite is the schedules module's Store on SQLite: its own tables
// (schedules_run, schedules_firing) beside the kernel's in the node's file,
// on the node's handle. Every change of a run is one transaction: the row is
// read, changed as the memory store changes it, and written back.
//
// The node's handle has one connection, so nothing here queries the handle
// while it holds a transaction: inside one, only the transaction is used.
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite schedules store. Safe for concurrent use
// (database/sql serializes on the handle).
type Store struct{ db *sql.DB }

var _ schedules.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("schedules sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("schedules sqlite: "+op, err)
	}
	return domain.Internal("schedules sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("schedules sqlite: "+op, err)
	}
	return nil
}

// us is t in UTC at the microsecond: a tick is compared and written at it, as
// written or as read (nanos keeps the same cut).
func us(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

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

const cols = `app, name, spec, next_at, attempts, retry_at, last_tick, last_at, last_outcome, last_session, last_error,
 owner, lease_until, paused_reason, created_at, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (schedules.Run, error) {
	var (
		r                                                  schedules.Run
		next, retry, lastTick, lastAt, lease, created, upd int64
	)
	if err := row.Scan(&r.App, &r.Name, &r.Spec, &next, &r.Attempts, &retry, &lastTick, &lastAt, &r.LastOutcome, &r.LastSession, &r.LastError,
		&r.Owner, &lease, &r.PausedReason, &created, &upd); err != nil {
		return schedules.Run{}, err
	}
	r.NextAt, r.RetryAt, r.LastTick, r.LastAt = fromNanos(next), fromNanos(retry), fromNanos(lastTick), fromNanos(lastAt)
	r.LeaseUntil, r.CreatedAt, r.UpdatedAt = fromNanos(lease), fromNanos(created), fromNanos(upd)
	return r, nil
}

// get reads (app, name) in tx; found is false when there is none.
func get(ctx context.Context, tx *sql.Tx, app, name string) (schedules.Run, bool, error) {
	r, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM schedules_run WHERE app = ? AND name = ?`, app, name))
	if errors.Is(err, sql.ErrNoRows) {
		return schedules.Run{}, false, nil
	}
	return r, err == nil, err
}

// put writes the run whole (an insert or a replace).
func put(ctx context.Context, tx *sql.Tx, r schedules.Run) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO schedules_run (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (app, name) DO UPDATE SET spec = excluded.spec, next_at = excluded.next_at, attempts = excluded.attempts,
		retry_at = excluded.retry_at, last_tick = excluded.last_tick, last_at = excluded.last_at, last_outcome = excluded.last_outcome,
		last_session = excluded.last_session, last_error = excluded.last_error, owner = excluded.owner, lease_until = excluded.lease_until,
		paused_reason = excluded.paused_reason, updated_at = excluded.updated_at`,
		r.App, r.Name, r.Spec, nanos(r.NextAt), r.Attempts, nanos(r.RetryAt), nanos(r.LastTick), nanos(r.LastAt), r.LastOutcome, r.LastSession, r.LastError,
		r.Owner, nanos(r.LeaseUntil), r.PausedReason, nanos(r.CreatedAt), nanos(r.UpdatedAt))
	return err
}

// update reads (app, name) in one transaction, applies fn and writes it
// back when fn says so. not_found.schedule_run when there is none.
func (s *Store) update(ctx context.Context, op, app, name string, fn func(r *schedules.Run) bool) error {
	return s.inTx(ctx, op, func(tx *sql.Tx) error {
		r, ok, err := get(ctx, tx, app, name)
		if err != nil {
			return err
		}
		if !ok {
			return schedules.RunNotFound(app, name)
		}
		if !fn(&r) {
			return nil
		}
		return put(ctx, tx, r)
	})
}

// Arm implements schedules.Store.
func (s *Store) Arm(ctx context.Context, app, name, spec string, next, now time.Time) (schedules.Run, error) {
	var out schedules.Run
	err := s.inTx(ctx, "arm", func(tx *sql.Tx) error {
		r, ok, err := get(ctx, tx, app, name)
		if err != nil {
			return err
		}
		switch {
		case !ok && spec == "":
			return nil
		case !ok:
			r = schedules.Run{App: app, Name: name, Spec: spec, NextAt: us(next), CreatedAt: us(now), UpdatedAt: us(now)}
		case r.Spec == spec:
			out = r
			return nil
		default:
			r.Spec, r.Attempts, r.RetryAt, r.UpdatedAt, r.NextAt = spec, 0, time.Time{}, us(now), us(next)
			if spec == "" {
				r.NextAt = time.Time{}
			}
		}
		if err := put(ctx, tx, r); err != nil {
			return err
		}
		out = r
		return nil
	})
	if err != nil {
		return schedules.Run{}, err
	}
	return out, nil
}

// Runs implements schedules.Store.
func (s *Store) Runs(ctx context.Context, app string) ([]schedules.Run, error) {
	if err := done(ctx, "runs"); err != nil {
		return nil, err
	}
	query, args := `SELECT `+cols+` FROM schedules_run ORDER BY app, name`, []any(nil)
	if app != "" {
		query, args = `SELECT `+cols+` FROM schedules_run WHERE app = ? ORDER BY app, name`, []any{app}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "runs", err)
	}
	defer rows.Close()
	out := []schedules.Run{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, fail(ctx, "runs", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "runs", err)
	}
	return out, nil
}

// Claim implements schedules.Store.
func (s *Store) Claim(ctx context.Context, app, name string, tick time.Time, node string, until, now time.Time) (bool, error) {
	var ok bool
	err := s.update(ctx, "claim", app, name, func(r *schedules.Run) bool {
		if r.PausedReason != "" || !r.NextAt.Equal(us(tick)) || (r.Owner != "" && r.Owner != node && r.LeaseUntil.After(us(now))) {
			return false
		}
		r.Owner, r.LeaseUntil, ok = node, us(until), true
		return true
	})
	return ok && err == nil, err
}

// Record implements schedules.Store.
func (s *Store) Record(ctx context.Context, node string, f schedules.Firing, next, retry time.Time, keep int) error {
	return s.inTx(ctx, "record", func(tx *sql.Tx) error {
		opened := 0
		if f.Opened {
			opened = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schedules_firing (app, name, tick, at, outcome, session, opened, error) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			f.App, f.Name, nanos(f.Tick), nanos(f.At), f.Outcome, f.Session, opened, f.Error); err != nil {
			return err
		}
		if keep > 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM schedules_firing WHERE app = ? AND name = ? AND id NOT IN
				(SELECT id FROM schedules_firing WHERE app = ? AND name = ? ORDER BY id DESC LIMIT ?)`, f.App, f.Name, f.App, f.Name, keep); err != nil {
				return err
			}
		}
		r, ok, err := get(ctx, tx, f.App, f.Name)
		if err != nil || !ok || r.Owner != node || !r.NextAt.Equal(us(f.Tick)) {
			return err
		}
		if next.IsZero() {
			r.Attempts, r.RetryAt = r.Attempts+1, us(retry)
		} else {
			r.NextAt, r.Attempts, r.RetryAt = us(next), 0, time.Time{}
		}
		r.Owner, r.LeaseUntil = "", time.Time{}
		r.LastTick, r.LastAt, r.LastOutcome, r.LastSession, r.LastError = us(f.Tick), us(f.At), f.Outcome, f.Session, f.Error
		r.UpdatedAt = us(f.At)
		return put(ctx, tx, r)
	})
}

// Advance implements schedules.Store.
func (s *Store) Advance(ctx context.Context, app, name string, tick, next, now time.Time) error {
	return s.update(ctx, "advance", app, name, func(r *schedules.Run) bool {
		if !r.NextAt.Equal(us(tick)) {
			return false
		}
		r.NextAt, r.Attempts, r.RetryAt, r.UpdatedAt = us(next), 0, time.Time{}, us(now)
		return true
	})
}

// Firings implements schedules.Store.
func (s *Store) Firings(ctx context.Context, app, name string, limit int) ([]schedules.Firing, error) {
	if err := done(ctx, "firings"); err != nil {
		return nil, err
	}
	query, args := `SELECT app, name, tick, at, outcome, session, opened, error FROM schedules_firing WHERE app = ? AND name = ? ORDER BY id DESC`, []any{app, name}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "firings", err)
	}
	defer rows.Close()
	out := []schedules.Firing{}
	for rows.Next() {
		var (
			f        schedules.Firing
			tick, at int64
			opened   int
		)
		if err := rows.Scan(&f.App, &f.Name, &tick, &at, &f.Outcome, &f.Session, &opened, &f.Error); err != nil {
			return nil, fail(ctx, "firings", err)
		}
		f.Tick, f.At, f.Opened = fromNanos(tick), fromNanos(at), opened != 0
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "firings", err)
	}
	return out, nil
}

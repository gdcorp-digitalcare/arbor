// Package postgres is the schedules module's Store on Postgres: its own
// tables (schedules_run, schedules_firing) beside the kernel's in the node's
// database, on the node's pool.
//
// A change of a run is one transaction that reads the row FOR UPDATE,
// changes it as the memory store changes it and writes it back, so two
// nodes claiming one tick are serialized (the second sees the first's
// committed owner).
package postgres

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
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
const migrateLock = "arbor.module.schedules.migrate"

// Store is the Postgres schedules store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ schedules.Store = (*Store)(nil)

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
		return domain.Unavailable("schedules postgres: "+op, err)
	}
	return domain.Internal("schedules postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("schedules postgres: "+op, err)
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

// us is t in UTC at the microsecond, the finest time Postgres keeps: a tick is
// compared and written at it, as written or as read.
func us(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// ts is t as a nullable timestamp: the zero time is NULL.
func ts(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := us(t)
	return &u
}

func unts(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

const cols = `app, name, spec, next_at, attempts, retry_at, last_tick, last_at, last_outcome, last_session, last_error,
 owner, lease_until, paused_reason, created_at, updated_at`

func scan(row pgx.Row) (schedules.Run, error) {
	var (
		r                                                  schedules.Run
		next, retry, lastTick, lastAt, lease, created, upd *time.Time
	)
	if err := row.Scan(&r.App, &r.Name, &r.Spec, &next, &r.Attempts, &retry, &lastTick, &lastAt, &r.LastOutcome, &r.LastSession, &r.LastError,
		&r.Owner, &lease, &r.PausedReason, &created, &upd); err != nil {
		return schedules.Run{}, err
	}
	r.NextAt, r.RetryAt, r.LastTick, r.LastAt = unts(next), unts(retry), unts(lastTick), unts(lastAt)
	r.LeaseUntil, r.CreatedAt, r.UpdatedAt = unts(lease), unts(created), unts(upd)
	return r, nil
}

// locked reads (app, name) FOR UPDATE in tx; found is false when there is
// none.
func locked(ctx context.Context, tx pgx.Tx, app, name string) (schedules.Run, bool, error) {
	r, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM schedules_run WHERE app = $1 AND name = $2 FOR UPDATE`, app, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return schedules.Run{}, false, nil
	}
	return r, err == nil, err
}

// put writes the run's mutable columns.
func put(ctx context.Context, tx pgx.Tx, r schedules.Run) error {
	_, err := tx.Exec(ctx, `UPDATE schedules_run SET spec = $3, next_at = $4, attempts = $5, retry_at = $6, last_tick = $7, last_at = $8,
		last_outcome = $9, last_session = $10, last_error = $11, owner = $12, lease_until = $13, paused_reason = $15, updated_at = $14
		WHERE app = $1 AND name = $2`,
		r.App, r.Name, r.Spec, ts(r.NextAt), r.Attempts, ts(r.RetryAt), ts(r.LastTick), ts(r.LastAt), r.LastOutcome, r.LastSession, r.LastError,
		r.Owner, ts(r.LeaseUntil), ts(r.UpdatedAt), r.PausedReason)
	return err
}

// update locks (app, name) in one transaction, applies fn and writes it
// back when fn says so. not_found.schedule_run when there is none.
func (s *Store) update(ctx context.Context, op, app, name string, fn func(r *schedules.Run) bool) error {
	return s.inTx(ctx, op, func(tx pgx.Tx) error {
		r, ok, err := locked(ctx, tx, app, name)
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
	err := s.inTx(ctx, "arm", func(tx pgx.Tx) error {
		if spec != "" {
			// a run nobody armed yet is created here; two nodes arming at
			// once create one, and the second reads it
			if _, err := tx.Exec(ctx, `INSERT INTO schedules_run (app, name, spec, next_at, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)
				ON CONFLICT (app, name) DO NOTHING`, app, name, spec, ts(next), ts(now)); err != nil {
				return err
			}
		}
		r, ok, err := locked(ctx, tx, app, name)
		if err != nil || !ok {
			return err
		}
		if r.Spec != spec {
			r.Spec, r.Attempts, r.RetryAt, r.UpdatedAt, r.NextAt = spec, 0, time.Time{}, us(now), us(next)
			if spec == "" {
				r.NextAt = time.Time{}
			}
			if err := put(ctx, tx, r); err != nil {
				return err
			}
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
		query, args = `SELECT `+cols+` FROM schedules_run WHERE app = $1 ORDER BY app, name`, []any{app}
	}
	rows, err := s.pool.Query(ctx, query, args...)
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
	return s.inTx(ctx, "record", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO schedules_firing (app, name, tick, at, outcome, session, opened, error) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			f.App, f.Name, ts(f.Tick), ts(f.At), f.Outcome, f.Session, f.Opened, f.Error); err != nil {
			return err
		}
		if keep > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM schedules_firing WHERE app = $1 AND name = $2 AND id NOT IN
				(SELECT id FROM schedules_firing WHERE app = $1 AND name = $2 ORDER BY id DESC LIMIT $3)`, f.App, f.Name, keep); err != nil {
				return err
			}
		}
		r, ok, err := locked(ctx, tx, f.App, f.Name)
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
	query, args := `SELECT app, name, tick, at, outcome, session, opened, error FROM schedules_firing WHERE app = $1 AND name = $2 ORDER BY id DESC`, []any{app, name}
	if limit > 0 {
		query += ` LIMIT $3`
		args = append(args, limit)
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, "firings", err)
	}
	defer rows.Close()
	out := []schedules.Firing{}
	for rows.Next() {
		var (
			f        schedules.Firing
			tick, at *time.Time
		)
		if err := rows.Scan(&f.App, &f.Name, &tick, &at, &f.Outcome, &f.Session, &f.Opened, &f.Error); err != nil {
			return nil, fail(ctx, "firings", err)
		}
		f.Tick, f.At = unts(tick), unts(at)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "firings", err)
	}
	return out, nil
}

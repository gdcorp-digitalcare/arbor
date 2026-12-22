package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Pause implements schedules.Store.
func (s *Store) Pause(ctx context.Context, app, name, reason string, now time.Time) (bool, error) {
	var did bool
	err := s.inTx(ctx, "pause", func(tx pgx.Tx) error {
		// a run nobody armed yet is created here; two nodes pausing at
		// once create one, and the second reads it
		if _, err := tx.Exec(ctx, `INSERT INTO schedules_run (app, name, created_at, updated_at) VALUES ($1, $2, $3, $3)
			ON CONFLICT (app, name) DO NOTHING`, app, name, ts(now)); err != nil {
			return err
		}
		r, ok, err := locked(ctx, tx, app, name)
		if err != nil || !ok || r.PausedReason != "" {
			return err
		}
		r.PausedReason, r.UpdatedAt = reason, us(now)
		did = true
		return put(ctx, tx, r)
	})
	return did && err == nil, err
}

// Resume implements schedules.Store.
func (s *Store) Resume(ctx context.Context, app, name string, now time.Time) (bool, error) {
	var did bool
	err := s.inTx(ctx, "resume", func(tx pgx.Tx) error {
		r, ok, err := locked(ctx, tx, app, name)
		if err != nil || !ok || r.PausedReason == "" {
			return err
		}
		r.PausedReason, r.UpdatedAt = "", us(now)
		did = true
		return put(ctx, tx, r)
	})
	return did && err == nil, err
}

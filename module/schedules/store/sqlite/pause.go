package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/loaapp/arbor/module/schedules"
)

// Pause implements schedules.Store.
func (s *Store) Pause(ctx context.Context, app, name, reason string, now time.Time) (bool, error) {
	var did bool
	err := s.inTx(ctx, "pause", func(tx *sql.Tx) error {
		r, ok, err := get(ctx, tx, app, name)
		if err != nil {
			return err
		}
		if !ok {
			r = schedules.Run{App: app, Name: name, CreatedAt: us(now)}
		}
		if r.PausedReason != "" {
			return nil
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
	err := s.inTx(ctx, "resume", func(tx *sql.Tx) error {
		r, ok, err := get(ctx, tx, app, name)
		if err != nil || !ok || r.PausedReason == "" {
			return err
		}
		r.PausedReason, r.UpdatedAt = "", us(now)
		did = true
		return put(ctx, tx, r)
	})
	return did && err == nil, err
}

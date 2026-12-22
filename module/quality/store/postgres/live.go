package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/module/quality"
)

// nz is a time as unix nanoseconds, 0 for the zero time (whose UnixNano is
// undefined).
func nz(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return nanos(t)
}

// txDocs reads docs inside a transaction, closing the cursor before it returns.
func txDocs[T any](ctx context.Context, tx pgx.Tx, q string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		v, err := dec[T](doc)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// limitOf is a LIMIT argument: NULL (none) for a limit of 0 or less.
func limitOf(n int) any {
	if n > 0 {
		return n
	}
	return nil
}

// ---- monitors -------------------------------------------------------------------------------

// PutMonitor implements quality.Store.
func (s *Store) PutMonitor(ctx context.Context, m quality.Monitor) error {
	m = quality.Micro(m)
	doc, err := enc(m.UTC())
	if err != nil {
		return err
	}
	return s.exec(ctx, "put monitor", nil, `INSERT INTO quality_monitor (app, id, doc) VALUES ($1, $2, $3)
		ON CONFLICT (app, id) DO UPDATE SET doc = excluded.doc`, m.App, m.ID, doc)
}

// GetMonitor implements quality.Store.
func (s *Store) GetMonitor(ctx context.Context, app, id string) (quality.Monitor, error) {
	return one[quality.Monitor](ctx, s, "get monitor", quality.MonitorNotFound(id), `SELECT doc FROM quality_monitor WHERE app = $1 AND id = $2`, app, id)
}

// ListMonitors implements quality.Store.
func (s *Store) ListMonitors(ctx context.Context, app string) ([]quality.Monitor, error) {
	return many[quality.Monitor](ctx, s, "list monitors", `SELECT doc FROM quality_monitor WHERE app = $1 ORDER BY id`, app)
}

// DeleteMonitor implements quality.Store.
func (s *Store) DeleteMonitor(ctx context.Context, app, id string) error {
	return s.exec(ctx, "delete monitor", quality.MonitorNotFound(id), `DELETE FROM quality_monitor WHERE app = $1 AND id = $2`, app, id)
}

// ---- follows --------------------------------------------------------------------------------

// OpenFollow implements quality.Store.
func (s *Store) OpenFollow(ctx context.Context, f quality.Follow) error {
	f = quality.Micro(f)
	f = f.UTC()
	doc, err := enc(f)
	if err != nil {
		return err
	}
	return s.exec(ctx, "open follow", nil, `INSERT INTO quality_follow (session, app, done, owner, lease_until, created_at, doc, partition) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (session) DO NOTHING`, f.Session, f.App, f.Done, f.Owner, nz(f.LeaseUntil), nz(f.CreatedAt), doc, f.Partition)
}

// GetFollow implements quality.Store.
func (s *Store) GetFollow(ctx context.Context, session string) (quality.Follow, error) {
	return one[quality.Follow](ctx, s, "get follow", quality.FollowNotFound(session), `SELECT doc FROM quality_follow WHERE session = $1`, session)
}

// ClaimFollows implements quality.Store.
func (s *Store) ClaimFollows(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Follow, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	out := []quality.Follow{}
	err := s.inTx(ctx, "claim follows", func(tx pgx.Tx) error {
		free, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow
			WHERE NOT done AND (owner = $1 OR owner = '' OR lease_until <= $2)
			ORDER BY created_at, session LIMIT $3 FOR UPDATE SKIP LOCKED`, node, nz(now), limitOf(limit))
		if err != nil {
			return err
		}
		for _, f := range free {
			f.Owner, f.LeaseUntil = node, until.UTC()
			f = f.UTC()
			doc, err := enc(f)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE quality_follow SET owner = $1, lease_until = $2, doc = $3 WHERE session = $4`, node, nz(f.LeaseUntil), doc, f.Session); err != nil {
				return err
			}
			out = append(out, f)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SaveFollow implements quality.Store.
func (s *Store) SaveFollow(ctx context.Context, node string, f quality.Follow) error {
	f = quality.Micro(f)
	return s.inTx(ctx, "save follow", func(tx pgx.Tx) error {
		cur, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow WHERE session = $1 FOR UPDATE`, f.Session)
		if err != nil {
			return err
		}
		if len(cur) == 0 {
			return quality.FollowNotFound(f.Session)
		}
		c := cur[0]
		if c.Owner != node {
			return quality.LeaseLost("the follow of " + f.Session)
		}
		c.Position, c.LastAt, c.Labels, c.Done, c.UpdatedAt = f.Position, f.LastAt, f.Labels, f.Done, f.UpdatedAt
		doc, err := enc(c.UTC())
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE quality_follow SET done = $1, doc = $2 WHERE session = $3`, c.Done, doc, f.Session)
		return err
	})
}

// CloseFollow implements quality.Store.
func (s *Store) CloseFollow(ctx context.Context, session string, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	found := false
	err := s.inTx(ctx, "close follow", func(tx pgx.Tx) error {
		cur, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow WHERE session = $1 FOR UPDATE`, session)
		if err != nil || len(cur) == 0 {
			return err
		}
		f := cur[0]
		f.Closed, f.UpdatedAt = true, now
		doc, err := enc(f.UTC())
		if err != nil {
			return err
		}
		found = true
		_, err = tx.Exec(ctx, `UPDATE quality_follow SET doc = $1 WHERE session = $2`, doc, session)
		return err
	})
	return found, err
}

// DeleteFollow implements quality.Store.
func (s *Store) DeleteFollow(ctx context.Context, session string) error {
	return s.exec(ctx, "delete follow", nil, `DELETE FROM quality_follow WHERE session = $1`, session)
}

// ---- matches --------------------------------------------------------------------------------

func dueArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return nanos(*t)
}

// AddMatch implements quality.Store.
func (s *Store) AddMatch(ctx context.Context, m quality.Match) (bool, error) {
	m = quality.Micro(m)
	m = m.UTC()
	doc, err := enc(m)
	if err != nil {
		return false, err
	}
	if err := done(ctx, "add match"); err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO quality_match (app, mkey, monitor, eval, session, status, matched_at, due_at, owner, lease_until, doc, partition)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT (app, mkey) DO NOTHING`,
		m.App, m.Key(), m.Monitor, m.Eval, m.Session, m.Status, nz(m.MatchedAt), dueArg(m.DueAt), m.Owner, nz(m.LeaseUntil), doc, m.Partition)
	if err != nil {
		return false, fail(ctx, "add match", err)
	}
	return tag.RowsAffected() > 0, nil
}

// UpdateMatch implements quality.Store.
func (s *Store) UpdateMatch(ctx context.Context, m quality.Match) error {
	m = quality.Micro(m)
	m = m.UTC()
	doc, err := enc(m)
	if err != nil {
		return err
	}
	return s.exec(ctx, "update match", quality.MatchNotFound(m.Key()), `UPDATE quality_match SET monitor = $1, eval = $2, session = $3, status = $4, matched_at = $5, due_at = $6, owner = $7, lease_until = $8, doc = $9
		WHERE app = $10 AND mkey = $11`,
		m.Monitor, m.Eval, m.Session, m.Status, nz(m.MatchedAt), dueArg(m.DueAt), m.Owner, nz(m.LeaseUntil), doc, m.App, m.Key())
}

// ListMatches implements quality.Store.
func (s *Store) ListMatches(ctx context.Context, app string, f quality.MatchFilter) ([]quality.Match, error) {
	f = f.AtMicro()
	q := `SELECT doc FROM quality_match WHERE app = $1`
	args := []any{app}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Monitor != "" {
		q += ` AND monitor = ` + arg(f.Monitor)
	}
	if f.Session != "" {
		q += ` AND session = ` + arg(f.Session)
	}
	if f.Eval != "" {
		q += ` AND eval = ` + arg(f.Eval)
	}
	if f.Status != "" {
		q += ` AND status = ` + arg(f.Status)
	}
	if !f.Since.IsZero() {
		q += ` AND matched_at >= ` + arg(nanos(f.Since))
	}
	if !f.Until.IsZero() {
		q += ` AND matched_at < ` + arg(nanos(f.Until))
	}
	q += ` ORDER BY matched_at DESC, mkey DESC`
	if f.Limit > 0 {
		q += ` LIMIT ` + arg(f.Limit)
	}
	return many[quality.Match](ctx, s, "list matches", q, args...)
}

// ClaimDue implements quality.Store.
func (s *Store) ClaimDue(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Match, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	out := []quality.Match{}
	err := s.inTx(ctx, "claim due", func(tx pgx.Tx) error {
		due, err := txDocs[quality.Match](ctx, tx, `SELECT doc FROM quality_match
			WHERE status = $1 AND due_at IS NOT NULL AND due_at <= $2 AND (owner = $3 OR owner = '' OR lease_until <= $4)
			ORDER BY due_at, app, mkey LIMIT $5 FOR UPDATE SKIP LOCKED`, quality.MatchDue, nanos(now), node, nz(now), limitOf(limit))
		if err != nil {
			return err
		}
		for _, m := range due {
			m.Owner, m.LeaseUntil = node, until.UTC()
			m = m.UTC()
			doc, err := enc(m)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE quality_match SET owner = $1, lease_until = $2, doc = $3 WHERE app = $4 AND mkey = $5`, node, nz(m.LeaseUntil), doc, m.App, m.Key()); err != nil {
				return err
			}
			out = append(out, m)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---- counters -------------------------------------------------------------------------------

// AddCounts implements quality.Store.
func (s *Store) AddCounts(ctx context.Context, app, monitor string, hour time.Time, c quality.Counts) error {
	hour = hour.Truncate(time.Microsecond)
	return s.exec(ctx, "add counts", nil, `INSERT INTO quality_counts (app, monitor, hour, matched, clipped, sampled_out, due)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (app, monitor, hour) DO UPDATE SET matched = quality_counts.matched + excluded.matched,
		  clipped = quality_counts.clipped + excluded.clipped, sampled_out = quality_counts.sampled_out + excluded.sampled_out, due = quality_counts.due + excluded.due`,
		app, monitor, nanos(hour.UTC().Truncate(time.Hour)), c.Matched, c.Clipped, c.SampledOut, c.Due)
}

// ListCounts implements quality.Store.
func (s *Store) ListCounts(ctx context.Context, app, monitor string, since, until time.Time) ([]quality.HourCounts, error) {
	since, until = since.Truncate(time.Microsecond), quality.MicroUntil(until)
	if err := done(ctx, "list counts"); err != nil {
		return nil, err
	}
	q := `SELECT monitor, hour, matched, clipped, sampled_out, due FROM quality_counts WHERE app = $1`
	args := []any{app}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if monitor != "" {
		q += ` AND monitor = ` + arg(monitor)
	}
	if !since.IsZero() {
		q += ` AND hour >= ` + arg(nanos(since))
	}
	if !until.IsZero() {
		q += ` AND hour < ` + arg(nanos(until))
	}
	q += ` ORDER BY monitor, hour`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, "list counts", err)
	}
	defer rows.Close()
	out := []quality.HourCounts{}
	for rows.Next() {
		h := quality.HourCounts{App: app}
		var hour int64
		if err := rows.Scan(&h.Monitor, &hour, &h.Matched, &h.Clipped, &h.SampledOut, &h.Due); err != nil {
			return nil, fail(ctx, "list counts", err)
		}
		h.Hour = time.Unix(0, hour).UTC()
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "list counts", err)
	}
	return out, nil
}

// FollowSessionsQuery is the statement FollowSessionsAfter runs (the plan test names it).
const FollowSessionsQuery = `SELECT session FROM quality_follow WHERE session > $1 ORDER BY session LIMIT $2`

// FollowSessionsAfter implements quality.Store.
func (s *Store) FollowSessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	if err := done(ctx, "follow sessions"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, FollowSessionsQuery, after, limit)
	if err != nil {
		return nil, fail(ctx, "follow sessions", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fail(ctx, "follow sessions", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "follow sessions", err)
	}
	return out, nil
}

// HasLiveGradeQuery is the statement HasLiveGrade runs (the plan test names it).
const HasLiveGradeQuery = `SELECT 1 FROM quality_grade WHERE app = $1 AND session = $2 AND run = '' LIMIT 1`

// HasLiveGrade implements quality.Store.
func (s *Store) HasLiveGrade(ctx context.Context, app, session string) (bool, error) {
	if err := done(ctx, "has live grade"); err != nil {
		return false, err
	}
	var one int
	err := s.pool.QueryRow(ctx, HasLiveGradeQuery, app, session).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fail(ctx, "has live grade", err)
	}
	return true, nil
}

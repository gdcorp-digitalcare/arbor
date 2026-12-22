package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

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

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// execRows runs a statement on the handle and returns the rows it touched.
func (s *Store) execRows(ctx context.Context, op, q string, args ...any) (int64, error) {
	if err := done(ctx, op); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	return n, nil
}

// txDocs reads docs inside a transaction, closing the cursor before it returns.
func txDocs[T any](ctx context.Context, tx *sql.Tx, q string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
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

func limitOf(n int) int {
	if n > 0 {
		return n
	}
	return -1
}

// ---- monitors -------------------------------------------------------------------------------

// PutMonitor implements quality.Store.
func (s *Store) PutMonitor(ctx context.Context, m quality.Monitor) error {
	m = quality.Micro(m)
	doc, err := enc(m.UTC())
	if err != nil {
		return err
	}
	_, err = s.execRows(ctx, "put monitor", `INSERT INTO quality_monitor (app, id, doc) VALUES (?, ?, ?)
		ON CONFLICT (app, id) DO UPDATE SET doc = excluded.doc`, m.App, m.ID, doc)
	return err
}

// GetMonitor implements quality.Store.
func (s *Store) GetMonitor(ctx context.Context, app, id string) (quality.Monitor, error) {
	return one[quality.Monitor](ctx, s, "get monitor", quality.MonitorNotFound(id), `SELECT doc FROM quality_monitor WHERE app = ? AND id = ?`, app, id)
}

// ListMonitors implements quality.Store.
func (s *Store) ListMonitors(ctx context.Context, app string) ([]quality.Monitor, error) {
	return many[quality.Monitor](ctx, s, "list monitors", `SELECT doc FROM quality_monitor WHERE app = ? ORDER BY id`, app)
}

// DeleteMonitor implements quality.Store.
func (s *Store) DeleteMonitor(ctx context.Context, app, id string) error {
	return s.remove(ctx, "delete monitor", quality.MonitorNotFound(id), `DELETE FROM quality_monitor WHERE app = ? AND id = ?`, app, id)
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
	_, err = s.execRows(ctx, "open follow", `INSERT INTO quality_follow (session, app, partition, done, owner, lease_until, created_at, doc) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (session) DO NOTHING`, f.Session, f.App, f.Partition, b2i(f.Done), f.Owner, nz(f.LeaseUntil), nz(f.CreatedAt), doc)
	return err
}

// GetFollow implements quality.Store.
func (s *Store) GetFollow(ctx context.Context, session string) (quality.Follow, error) {
	return one[quality.Follow](ctx, s, "get follow", quality.FollowNotFound(session), `SELECT doc FROM quality_follow WHERE session = ?`, session)
}

// ClaimFollows implements quality.Store.
func (s *Store) ClaimFollows(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Follow, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	out := []quality.Follow{}
	err := s.inTx(ctx, "claim follows", func(tx *sql.Tx) error {
		free, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow
			WHERE done = 0 AND (owner = ? OR owner = '' OR lease_until <= ?)
			ORDER BY created_at, session LIMIT ?`, node, nz(now), limitOf(limit))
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
			if _, err := tx.ExecContext(ctx, `UPDATE quality_follow SET owner = ?, lease_until = ?, doc = ? WHERE session = ?`, node, nz(f.LeaseUntil), doc, f.Session); err != nil {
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
	return s.inTx(ctx, "save follow", func(tx *sql.Tx) error {
		cur, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow WHERE session = ?`, f.Session)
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
		_, err = tx.ExecContext(ctx, `UPDATE quality_follow SET done = ?, doc = ? WHERE session = ?`, b2i(c.Done), doc, f.Session)
		return err
	})
}

// CloseFollow implements quality.Store.
func (s *Store) CloseFollow(ctx context.Context, session string, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	found := false
	err := s.inTx(ctx, "close follow", func(tx *sql.Tx) error {
		cur, err := txDocs[quality.Follow](ctx, tx, `SELECT doc FROM quality_follow WHERE session = ?`, session)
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
		_, err = tx.ExecContext(ctx, `UPDATE quality_follow SET doc = ? WHERE session = ?`, doc, session)
		return err
	})
	return found, err
}

// DeleteFollow implements quality.Store.
func (s *Store) DeleteFollow(ctx context.Context, session string) error {
	_, err := s.execRows(ctx, "delete follow", `DELETE FROM quality_follow WHERE session = ?`, session)
	return err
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
	n, err := s.execRows(ctx, "add match", `INSERT INTO quality_match (app, mkey, monitor, eval, session, partition, status, matched_at, due_at, owner, lease_until, doc)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (app, mkey) DO NOTHING`,
		m.App, m.Key(), m.Monitor, m.Eval, m.Session, m.Partition, m.Status, nz(m.MatchedAt), dueArg(m.DueAt), m.Owner, nz(m.LeaseUntil), doc)
	return n > 0, err
}

// UpdateMatch implements quality.Store.
func (s *Store) UpdateMatch(ctx context.Context, m quality.Match) error {
	m = quality.Micro(m)
	m = m.UTC()
	doc, err := enc(m)
	if err != nil {
		return err
	}
	n, err := s.execRows(ctx, "update match", `UPDATE quality_match SET monitor = ?, eval = ?, session = ?, status = ?, matched_at = ?, due_at = ?, owner = ?, lease_until = ?, doc = ?
		WHERE app = ? AND mkey = ?`,
		m.Monitor, m.Eval, m.Session, m.Status, nz(m.MatchedAt), dueArg(m.DueAt), m.Owner, nz(m.LeaseUntil), doc, m.App, m.Key())
	if err != nil {
		return err
	}
	if n == 0 {
		return quality.MatchNotFound(m.Key())
	}
	return nil
}

// ListMatches implements quality.Store.
func (s *Store) ListMatches(ctx context.Context, app string, f quality.MatchFilter) ([]quality.Match, error) {
	f = f.AtMicro()
	since, until := int64(0), int64(0)
	if !f.Since.IsZero() {
		since = nanos(f.Since)
	}
	if !f.Until.IsZero() {
		until = nanos(f.Until)
	}
	return many[quality.Match](ctx, s, "list matches", `SELECT doc FROM quality_match WHERE app = ?
		AND (? = '' OR monitor = ?) AND (? = '' OR session = ?) AND (? = '' OR eval = ?) AND (? = '' OR status = ?)
		AND (? = 0 OR matched_at >= ?) AND (? = 0 OR matched_at < ?)
		ORDER BY matched_at DESC, mkey DESC LIMIT ?`, app,
		f.Monitor, f.Monitor, f.Session, f.Session, f.Eval, f.Eval, f.Status, f.Status,
		b2i(!f.Since.IsZero()), since, b2i(!f.Until.IsZero()), until, limitOf(f.Limit))
}

// ClaimDue implements quality.Store.
func (s *Store) ClaimDue(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Match, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	out := []quality.Match{}
	err := s.inTx(ctx, "claim due", func(tx *sql.Tx) error {
		due, err := txDocs[quality.Match](ctx, tx, `SELECT doc FROM quality_match
			WHERE status = ? AND due_at IS NOT NULL AND due_at <= ? AND (owner = ? OR owner = '' OR lease_until <= ?)
			ORDER BY due_at, app, mkey LIMIT ?`, quality.MatchDue, nanos(now), node, nz(now), limitOf(limit))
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
			if _, err := tx.ExecContext(ctx, `UPDATE quality_match SET owner = ?, lease_until = ?, doc = ? WHERE app = ? AND mkey = ?`, node, nz(m.LeaseUntil), doc, m.App, m.Key()); err != nil {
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
	_, err := s.execRows(ctx, "add counts", `INSERT INTO quality_counts (app, monitor, hour, matched, clipped, sampled_out, due)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (app, monitor, hour) DO UPDATE SET matched = matched + excluded.matched,
		  clipped = clipped + excluded.clipped, sampled_out = sampled_out + excluded.sampled_out, due = due + excluded.due`,
		app, monitor, nanos(hour.UTC().Truncate(time.Hour)), c.Matched, c.Clipped, c.SampledOut, c.Due)
	return err
}

// ListCounts implements quality.Store.
func (s *Store) ListCounts(ctx context.Context, app, monitor string, since, until time.Time) ([]quality.HourCounts, error) {
	since, until = since.Truncate(time.Microsecond), quality.MicroUntil(until)
	if err := done(ctx, "list counts"); err != nil {
		return nil, err
	}
	q := `SELECT monitor, hour, matched, clipped, sampled_out, due FROM quality_counts
		WHERE app = ? AND (? = '' OR monitor = ?)`
	args := []any{app, monitor, monitor}
	if !since.IsZero() {
		q += ` AND hour >= ?`
		args = append(args, nanos(since))
	}
	if !until.IsZero() {
		q += ` AND hour < ?`
		args = append(args, nanos(until))
	}
	q += ` ORDER BY monitor, hour`
	rows, err := s.db.QueryContext(ctx, q, args...)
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
const FollowSessionsQuery = `SELECT session FROM quality_follow WHERE session > ? ORDER BY session LIMIT ?`

// FollowSessionsAfter implements quality.Store.
func (s *Store) FollowSessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	if err := done(ctx, "follow sessions"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, FollowSessionsQuery, after, limit)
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
const HasLiveGradeQuery = `SELECT 1 FROM quality_grade WHERE app = ? AND session = ? AND run = '' LIMIT 1`

// HasLiveGrade implements quality.Store.
func (s *Store) HasLiveGrade(ctx context.Context, app, session string) (bool, error) {
	if err := done(ctx, "has live grade"); err != nil {
		return false, err
	}
	var one int
	err := s.db.QueryRowContext(ctx, HasLiveGradeQuery, app, session).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fail(ctx, "has live grade", err)
	}
	return true, nil
}

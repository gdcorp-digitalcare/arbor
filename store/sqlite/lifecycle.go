package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The lifecycle calls owed to the resource modules (domain.LifecycleCall).

// owe writes the calls a lifecycle change of ses owes, one per module its
// app uses (domain.LifecycleCallsOf), in the change's transaction; a
// deleted call first removes the session's other owed calls.
func (t *tx) owe(ses domain.Session, call string, actors map[string]string) error {
	calls := domain.LifecycleCallsOf(ses, call, actors)
	if len(calls) == 0 {
		return nil
	}
	if call == domain.ModuleSessionDeleted {
		// the successor's open outlives the rows (its opener finds the
		// session archived, and links, or purged, and gives up)
		if _, err := t.Exec(`DELETE FROM lifecycle_call WHERE session_id = ? AND call_name NOT IN (?, ?)`, ses.ID, domain.KernelSessionSuccessor, domain.ModuleSessionPurged); err != nil {
			return err
		}
	}
	return t.oweCalls(calls)
}

// oweCalls writes the owed calls, in order.
func (t *tx) oweCalls(calls []domain.LifecycleCall) error {
	for _, c := range calls {
		var renames any
		if c.Actors != nil {
			renames = mustJSON(c.Actors)
		}
		if _, err := t.Exec(`INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, as_of, export)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.Session, c.App, c.Partition, c.Revision, c.Module, c.Call, c.From, c.At, renames, ns(c.AsOf), jsonText(c.Export)); err != nil {
			return err
		}
	}
	return nil
}

// owedLifecycleQuery is OwedLifecycleCalls' statement, one a shape (docs/tasks.md
// K-31): a session's calls seek lifecycle_call_session_idx, every session's
// are read in order. The same rows, order and limit (<= 0: all) in both.
func owedLifecycleQuery(sessionID string, limit int) (string, []any) {
	q := `SELECT id, session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, as_of, successor, export, attempted_at
		FROM lifecycle_call`
	var args []any
	if sessionID != "" {
		q += ` WHERE session_id = ?`
		args = append(args, sessionID)
	}
	q += ` ORDER BY attempted_at IS NOT NULL, attempted_at, id`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return q, args
}

// OwedLifecycleCalls implements domain.Sessions.
func (s *Store) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	out := []domain.LifecycleCall{}
	err := s.run(ctx, "OwedLifecycleCalls", func(t *tx) error {
		q, args := owedLifecycleQuery(sessionID, limit)
		rows, err := t.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c domain.LifecycleCall
			var actors, successor, export sql.NullString
			var asOf int64
			var attempted sql.NullInt64
			if err := rows.Scan(&c.ID, &c.Session, &c.App, &c.Partition, &c.Revision, &c.Module, &c.Call, &c.From, &c.At, &actors, &asOf, &successor, &export, &attempted); err != nil {
				return err
			}
			c.AttemptedAt = fromNSP(attempted)
			c.Successor, c.Export = rawOf(successor), rawOf(export)
			c.AsOf = fromNS(asOf)
			if actors.Valid {
				if err := json.Unmarshal([]byte(actors.String), &c.Actors); err != nil {
					return err
				}
				c.Actors = domain.CloneActorMap(c.Actors)
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeferLifecycleCall implements domain.Sessions.
func (s *Store) DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error {
	return s.run(ctx, "DeferLifecycleCall", func(t *tx) error {
		_, err := t.Exec(`UPDATE lifecycle_call SET attempted_at = ? WHERE id = ? AND session_id = ?`, ns(at), id, sessionID)
		return err
	})
}

// AckLifecycleCall implements domain.Sessions.
func (s *Store) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	return s.run(ctx, "AckLifecycleCall", func(t *tx) error {
		_, err := t.Exec(`DELETE FROM lifecycle_call WHERE id = ? AND session_id = ?`, id, sessionID)
		return err
	})
}

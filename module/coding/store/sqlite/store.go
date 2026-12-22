// Package sqlite is the coding module's Store on SQLite (coding.Store): its
// own tables (coding_workspace, coding_approval, coding_wait) beside the
// kernel's in the node's file, on the node's handle. A change of a row is
// one transaction: the row is read, changed as the memory store changes it,
// and written back.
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
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite coding store. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ coding.Store = (*Store)(nil)

// New applies the module's schema to db (idempotent) and returns the store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("coding sqlite: migrate", err)
	}
	return &Store{db: db}, nil
}

// fail maps a driver error through the shared classifier (sqliteerr, rule in package storeerr):
// unavailable only when the store could not be reached or the call could not be
// carried (a closed database, a lost connection, a done context), which callers retry;
// SQLite's own answers and every other error are internal.
func fail(ctx context.Context, op string, err error) error {
	if class, _ := sqliteerr.Classify(ctx, err); class == storeerr.Unavailable {
		return domain.Unavailable("coding sqlite: "+op, err)
	}
	return domain.Internal("coding sqlite: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("coding sqlite: "+op, err)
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

func (s *Store) exec(ctx context.Context, op, query string, args ...any) (int, error) {
	if err := done(ctx, op); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	return int(n), nil
}

// ---- the workspaces -----------------------------------------------------------------------

const cols = `actor, session, app, partition, name, alias, local, remote, mirror, clone, state_dir, node, branch, base, head, state, origin, policy, left_out, opened_at, closed_at`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (coding.Workspace, error) {
	var (
		w              coding.Workspace
		policy, left   string
		opened, closed int64
	)
	if err := row.Scan(&w.Actor, &w.Session, &w.App, &w.Partition, &w.Name, &w.Alias, &w.Local, &w.Remote, &w.Mirror, &w.Clone, &w.StateDir, &w.Node,
		&w.Branch, &w.Base, &w.Head, &w.State, &w.Origin, &policy, &left, &opened, &closed); err != nil {
		return coding.Workspace{}, err
	}
	if left != "" {
		if err := json.Unmarshal([]byte(left), &w.LeftOut); err != nil {
			return coding.Workspace{}, err
		}
	}
	if policy != "" {
		w.Policy = json.RawMessage(policy)
	}
	w.OpenedAt, w.ClosedAt = fromNanos(opened), fromNanos(closed)
	return w, nil
}

func get(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, actor string) (coding.Workspace, bool, error) {
	w, err := scan(q.QueryRowContext(ctx, `SELECT `+cols+` FROM coding_workspace WHERE actor = ?`, actor))
	if errors.Is(err, sql.ErrNoRows) {
		return coding.Workspace{}, false, nil
	}
	return w, err == nil, err
}

func put(ctx context.Context, tx *sql.Tx, w coding.Workspace) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO coding_workspace (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (actor) DO UPDATE SET clone = excluded.clone, state_dir = excluded.state_dir, node = excluded.node, branch = excluded.branch,
		base = excluded.base, head = excluded.head, state = excluded.state, left_out = excluded.left_out, closed_at = excluded.closed_at`,
		w.Actor, w.Session, w.App, w.Partition, w.Name, w.Alias, w.Local, w.Remote, w.Mirror, w.Clone, w.StateDir, w.Node, w.Branch, w.Base, w.Head,
		w.State, w.Origin, string(w.Policy), leftText(w.LeftOut), nanos(w.OpenedAt), nanos(w.ClosedAt))
	return err
}

// update reads actor's row in one transaction, applies fn and writes it back
// when fn says so. not_found.workspace when there is none.
func (s *Store) update(ctx context.Context, op, actor string, fn func(w *coding.Workspace) (bool, error)) (coding.Workspace, error) {
	var out coding.Workspace
	err := s.inTx(ctx, op, func(tx *sql.Tx) error {
		w, ok, err := get(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !ok {
			return coding.WorkspaceNotFound(actor)
		}
		write, err := fn(&w)
		if err != nil {
			return err
		}
		out = w
		if !write {
			return nil
		}
		return put(ctx, tx, w)
	})
	return out, err
}

func norm(w coding.Workspace) coding.Workspace {
	if !w.OpenedAt.IsZero() {
		w.OpenedAt = w.OpenedAt.UTC()
	}
	if !w.ClosedAt.IsZero() {
		w.ClosedAt = w.ClosedAt.UTC()
	}
	return w
}

// Create implements coding.Store.
func (s *Store) Create(ctx context.Context, w coding.Workspace) (coding.Workspace, bool, error) {
	var out coding.Workspace
	var created bool
	err := s.inTx(ctx, "create", func(tx *sql.Tx) error {
		have, ok, err := get(ctx, tx, w.Actor)
		if err != nil {
			return err
		}
		if ok {
			out = have
			return nil
		}
		w = norm(w)
		if err := put(ctx, tx, w); err != nil {
			return err
		}
		out, created = w, true
		return nil
	})
	if err != nil {
		return coding.Workspace{}, false, err
	}
	return out, created, nil
}

// Get implements coding.Store.
func (s *Store) Get(ctx context.Context, actor string) (coding.Workspace, error) {
	if err := done(ctx, "get"); err != nil {
		return coding.Workspace{}, err
	}
	w, ok, err := get(ctx, s.db, actor)
	if err != nil {
		return coding.Workspace{}, fail(ctx, "get", err)
	}
	if !ok {
		return coding.Workspace{}, coding.WorkspaceNotFound(actor)
	}
	return w, nil
}

func (s *Store) query(ctx context.Context, op, query string, args ...any) ([]coding.Workspace, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []coding.Workspace{}
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, fail(ctx, op, err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// List implements coding.Store.
func (s *Store) List(ctx context.Context, session string) ([]coding.Workspace, error) {
	return s.query(ctx, "list", `SELECT `+cols+` FROM coding_workspace WHERE session = ? ORDER BY opened_at, actor`, session)
}

// Materialize implements coding.Store.
func (s *Store) Materialize(ctx context.Context, actor string, p coding.Placed) (coding.Workspace, error) {
	return s.update(ctx, "materialize", actor, func(w *coding.Workspace) (bool, error) {
		switch {
		case w.State == coding.StateOpen && w.Clone == p.Clone:
			return false, nil
		case w.State != coding.StateForked:
			return false, coding.WrongState(actor, w.State, coding.StateForked)
		}
		w.State, w.Node, w.Clone, w.StateDir, w.Branch, w.Base, w.Head = coding.StateOpen, p.Node, p.Clone, p.StateDir, p.Branch, p.Base, p.Head
		return true, nil
	})
}

// leftText is a left-out fact as the column keeps it ("" for none).
func leftText(l coding.LeftOut) string {
	if !l.Any() {
		return ""
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// SetLeftOut implements coding.Store.
func (s *Store) SetLeftOut(ctx context.Context, actor string, l coding.LeftOut) error {
	_, err := s.update(ctx, "set_left_out", actor, func(w *coding.Workspace) (bool, error) {
		if w.State != coding.StateOpen {
			return false, coding.WrongState(actor, w.State, coding.StateOpen)
		}
		w.LeftOut = l
		return true, nil
	})
	return err
}

// SetHead implements coding.Store.
func (s *Store) SetHead(ctx context.Context, actor, head string) error {
	_, err := s.update(ctx, "set_head", actor, func(w *coding.Workspace) (bool, error) {
		if w.State != coding.StateOpen {
			return false, coding.WrongState(actor, w.State, coding.StateOpen)
		}
		w.Head = head
		return true, nil
	})
	return err
}

// Close implements coding.Store.
func (s *Store) Close(ctx context.Context, actor string, at time.Time) error {
	_, err := s.update(ctx, "close", actor, func(w *coding.Workspace) (bool, error) {
		if w.State == coding.StateClosed || w.State == coding.StatePruned {
			return false, nil
		}
		w.State, w.ClosedAt = coding.StateClosed, at.UTC()
		return true, nil
	})
	return err
}

// Prune implements coding.Store.
func (s *Store) Prune(ctx context.Context, actor string) error {
	_, err := s.update(ctx, "prune", actor, func(w *coding.Workspace) (bool, error) {
		switch w.State {
		case coding.StatePruned:
			return false, nil
		case coding.StateClosed:
			w.State = coding.StatePruned
			return true, nil
		}
		return false, coding.WrongState(actor, w.State, coding.StateClosed)
	})
	return err
}

// Closed implements coding.Store.
func (s *Store) Closed(ctx context.Context, before time.Time, limit int) ([]coding.Workspace, error) {
	q := `SELECT ` + cols + ` FROM coding_workspace WHERE state = ? AND closed_at <= ? ORDER BY closed_at, actor`
	args := []any{coding.StateClosed, nanos(before)}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return s.query(ctx, "closed", q, args...)
}

// Held implements coding.Store.
func (s *Store) Held(ctx context.Context, node string) ([]coding.Workspace, error) {
	return s.query(ctx, "held", `SELECT `+cols+` FROM coding_workspace WHERE node = ? AND state = ? ORDER BY opened_at, actor`, node, coding.StateOpen)
}

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) error {
	return s.inTx(ctx, "delete", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM coding_workspace WHERE actor = ?`, actor); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM coding_wait WHERE actor = ?`, actor)
		return err
	})
}

// DeleteSession implements coding.Store.
func (s *Store) DeleteSession(ctx context.Context, session string) ([]coding.Workspace, error) {
	out := []coding.Workspace{}
	err := s.inTx(ctx, "delete_session", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM coding_workspace WHERE session = ? ORDER BY actor`, session)
		if err != nil {
			return err
		}
		for rows.Next() {
			w, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, w)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM coding_workspace WHERE session = ?`, `DELETE FROM coding_approval WHERE session = ?`,
			`DELETE FROM coding_wait WHERE session = ?`} {
			if _, err := tx.ExecContext(ctx, q, session); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---- the approvals ------------------------------------------------------------------------

// RememberApproval implements coding.ApprovalStore.
func (s *Store) RememberApproval(ctx context.Context, session, key, by string, at time.Time) error {
	_, err := s.exec(ctx, "remember_approval", `INSERT INTO coding_approval (session, key, by, approved_at) VALUES (?, ?, ?, ?) ON CONFLICT (session, key) DO NOTHING`,
		session, key, by, nanos(at))
	return err
}

// Approval implements coding.ApprovalStore.
func (s *Store) Approval(ctx context.Context, session, key string) (string, bool, error) {
	if err := done(ctx, "approval"); err != nil {
		return "", false, err
	}
	var by string
	err := s.db.QueryRowContext(ctx, `SELECT by FROM coding_approval WHERE session = ? AND key = ?`, session, key).Scan(&by)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fail(ctx, "approval", err)
	}
	return by, true, nil
}

// ---- the held waits -----------------------------------------------------------------------

const waitCols = `id, actor, session, process, cond, pattern, agent, call_id, deadline`

func (s *Store) waits(ctx context.Context, op, q string, args ...any) ([]host.Wait, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []host.Wait{}
	for rows.Next() {
		var w host.Wait
		var deadline int64
		if err := rows.Scan(&w.ID, &w.Actor, &w.Session, &w.Process, &w.Until, &w.Pattern, &w.Agent, &w.Call, &deadline); err != nil {
			return nil, fail(ctx, op, err)
		}
		w.Deadline = time.Unix(0, deadline).UTC()
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// AddWait implements host.Store.
func (s *Store) AddWait(ctx context.Context, w host.Wait) error {
	_, err := s.exec(ctx, "add_wait", `INSERT INTO coding_wait (`+waitCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		w.ID, w.Actor, w.Session, w.Process, w.Until, w.Pattern, w.Agent, w.Call, nanos(w.Deadline))
	return err
}

// ListWaits implements host.Store.
func (s *Store) ListWaits(ctx context.Context, actor string) ([]host.Wait, error) {
	return s.waits(ctx, "list_waits", `SELECT `+waitCols+` FROM coding_wait WHERE actor = ? ORDER BY n`, actor)
}

// RemoveWaits implements host.Store.
func (s *Store) RemoveWaits(ctx context.Context, actor string, ids []string) error {
	if len(ids) == 0 {
		return done(ctx, "remove_waits")
	}
	args := []any{actor}
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.exec(ctx, "remove_waits", `DELETE FROM coding_wait WHERE actor = ? AND id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)`, args...)
	return err
}

// DueWaits implements host.Store.
func (s *Store) DueWaits(ctx context.Context, now time.Time) ([]host.Wait, error) {
	return s.waits(ctx, "due_waits", `SELECT `+waitCols+` FROM coding_wait WHERE deadline <= ? ORDER BY n`, nanos(now))
}

// DeleteActor implements host.Store.
func (s *Store) DeleteActor(ctx context.Context, actor string) (int, error) {
	return s.exec(ctx, "delete_actor", `DELETE FROM coding_wait WHERE actor = ?`, actor)
}

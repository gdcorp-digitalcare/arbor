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

const cols = `actor, session, app, partition, name, alias, local, remote, mirror, clone, state_dir, node, branch, base, head, state, origin, policy, left_out, opened_at, closed_at,
	host_backend, host_id, host_endpoint, host_state, host_generation, host_version, host_reason, host_deadline, host_next_at, host_created_at, host_active_at, host_state_at, host_token_sha256, host_ready_shown, host_attend_node, host_attend_until, host_saved_at, host_save_failures, host_save_cause, host_ends_by`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (coding.Workspace, error) {
	var (
		w              coding.Workspace
		policy, left   string
		opened, closed int64
		h              = &w.Host
		hostState      string
		deadline       int64
		nextAt         int64
		createdAt      int64
		activeAt       int64
		stateAt        int64
		shown          bool
		attendUntil    int64
		savedAt        int64
		endsBy         int64
	)
	if err := row.Scan(&w.Actor, &w.Session, &w.App, &w.Partition, &w.Name, &w.Alias, &w.Local, &w.Remote, &w.Mirror, &w.Clone, &w.StateDir, &w.Node,
		&w.Branch, &w.Base, &w.Head, &w.State, &w.Origin, &policy, &left, &opened, &closed,
		&h.Backend, &h.ID, &h.Endpoint, &hostState, &h.Generation, &h.Version, &h.Reason, &deadline, &nextAt, &createdAt, &activeAt, &stateAt,
		&h.TokenSHA256, &shown, &h.AttendNode, &attendUntil, &savedAt, &h.SaveFailures, &h.SaveCause, &endsBy); err != nil {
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
	h.State, h.ReadyShown = coding.HostState(hostState), shown
	h.Deadline, h.AttendUntil, h.SavedAt = fromNanos(deadline), fromNanos(attendUntil), fromNanos(savedAt)
	h.NextAt, h.CreatedAt, h.ActiveAt, h.StateAt = fromNanos(nextAt), fromNanos(createdAt), fromNanos(activeAt), fromNanos(stateAt)
	h.EndsBy = fromNanos(endsBy)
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
	_, err := tx.ExecContext(ctx, `INSERT INTO coding_workspace (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (actor) DO UPDATE SET clone = excluded.clone, state_dir = excluded.state_dir, node = excluded.node, branch = excluded.branch,
		base = excluded.base, head = excluded.head, state = excluded.state, left_out = excluded.left_out, closed_at = excluded.closed_at`,
		w.Actor, w.Session, w.App, w.Partition, w.Name, w.Alias, w.Local, w.Remote, w.Mirror, w.Clone, w.StateDir, w.Node, w.Branch, w.Base, w.Head,
		w.State, w.Origin, string(w.Policy), leftText(w.LeftOut), nanos(w.OpenedAt), nanos(w.ClosedAt),
		w.Host.Backend, w.Host.ID, w.Host.Endpoint, string(w.Host.State), w.Host.Generation, w.Host.Version, w.Host.Reason, nanos(w.Host.Deadline),
		nanos(w.Host.NextAt), nanos(w.Host.CreatedAt), nanos(w.Host.ActiveAt), nanos(w.Host.StateAt), w.Host.TokenSHA256, w.Host.ReadyShown,
		w.Host.AttendNode, nanos(w.Host.AttendUntil), nanos(w.Host.SavedAt), w.Host.SaveFailures, w.Host.SaveCause, nanos(w.Host.EndsBy))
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

// SetHost implements coding.Store.
func (s *Store) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if !to.State.Valid() {
		return coding.Workspace{}, false, coding.HostInvalid(actor, to.State)
	}
	var out coding.Workspace
	var swapped bool
	err := s.inTx(ctx, "set_host", func(tx *sql.Tx) error {
		w, ok, err := get(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !ok {
			return coding.WorkspaceNotFound(actor)
		}
		if !w.Host.Remote() {
			return coding.WrongState(actor, "local", "remote")
		}
		out = w
		if w.Host.Version != version {
			return nil
		}
		if w.Host.State == coding.HostClosed {
			return coding.WrongState(actor, "closed host", "a host not closed")
		}
		if to.Generation < w.Host.Generation {
			return coding.HostGeneration(actor, to.Generation, w.Host.Generation)
		}
		// the compare is also in the statement: nothing between the read
		// and the write may change the host's version
		res, err := tx.ExecContext(ctx, `UPDATE coding_workspace SET host_backend = ?, host_id = ?, host_endpoint = ?, host_state = ?, host_generation = ?,
			host_version = host_version + 1, host_reason = ?, host_deadline = ?, host_next_at = ?, host_created_at = ?, host_active_at = ?, host_state_at = ?,
			host_token_sha256 = ?, host_ready_shown = ?, host_saved_at = ?, host_save_failures = ?, host_save_cause = ?, host_ends_by = ? WHERE actor = ? AND host_version = ?`,
			to.Backend, to.ID, to.Endpoint, string(to.State), to.Generation, to.Reason, nanos(to.Deadline), nanos(to.NextAt), nanos(to.CreatedAt),
			nanos(to.ActiveAt), nanos(to.StateAt), to.TokenSHA256, to.ReadyShown, nanos(to.SavedAt), to.SaveFailures, to.SaveCause, nanos(to.EndsBy), actor, version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			swapped = true
			out, _, err = get(ctx, tx, actor)
		}
		return err
	})
	if err != nil {
		return coding.Workspace{}, false, err
	}
	return out, swapped, nil
}

// hostsQuery is the sweep's read of n states: the rows of those states due
// by now and not under another node's live lease, by when they are due
// (the index coding_workspace_host seeks each state and ranges its times).
func hostsQuery(n int, limit bool) string {
	q := `SELECT ` + cols + ` FROM coding_workspace WHERE host_state <> '' AND host_state IN (?` + strings.Repeat(", ?", n-1) +
		`) AND host_next_at <= ? AND (host_attend_node = '' OR host_attend_node = ? OR host_attend_until <= ?) ORDER BY host_next_at, actor`
	if limit {
		q += ` LIMIT ?`
	}
	return q
}

// Hosts implements coding.Store.
func (s *Store) Hosts(ctx context.Context, states []coding.HostState, node string, now time.Time, limit int) ([]coding.Workspace, error) {
	if len(states) == 0 {
		return s.query(ctx, "hosts", `SELECT `+cols+` FROM coding_workspace WHERE 0`)
	}
	args := []any{}
	for _, st := range states {
		args = append(args, string(st))
	}
	args = append(args, nanos(now), node, nanos(now))
	if limit > 0 {
		args = append(args, limit)
	}
	return s.query(ctx, "hosts", hostsQuery(len(states), limit > 0), args...)
}

// Attend implements coding.Store.
func (s *Store) Attend(ctx context.Context, actor, node string, now, until time.Time) (bool, error) {
	if err := coding.CheckLease(actor, node, now, until); err != nil {
		return false, err
	}
	var held bool
	err := s.inTx(ctx, "attend", func(tx *sql.Tx) error {
		w, ok, err := get(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !ok {
			return coding.WorkspaceNotFound(actor)
		}
		if !w.Host.Remote() {
			return coding.WrongState(actor, "local", "remote")
		}
		// the compare is in the statement: a lease taken between the read
		// and the write is not overwritten
		res, err := tx.ExecContext(ctx, `UPDATE coding_workspace SET host_attend_node = ?, host_attend_until = ?
			WHERE actor = ? AND (host_attend_node = '' OR host_attend_node = ? OR host_attend_until <= ?)`,
			node, nanos(until), actor, node, nanos(now))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		held = n == 1
		return err
	})
	return held, err
}

// Release implements coding.Store.
func (s *Store) Release(ctx context.Context, actor, node string) error {
	if node == "" {
		return done(ctx, "release")
	}
	_, err := s.exec(ctx, "release", `UPDATE coding_workspace SET host_attend_node = '', host_attend_until = 0 WHERE actor = ? AND host_attend_node = ?`, actor, node)
	return err
}

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) (coding.Workspace, bool, error) {
	var out coding.Workspace
	var found bool
	err := s.inTx(ctx, "delete", func(tx *sql.Tx) error {
		w, ok, err := get(ctx, tx, actor)
		if err != nil {
			return err
		}
		out, found = w, ok
		if _, err := tx.ExecContext(ctx, `DELETE FROM coding_workspace WHERE actor = ?`, actor); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM coding_call WHERE actor = ?`, actor); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM coding_wait WHERE actor = ?`, actor)
		return err
	})
	if err != nil {
		return coding.Workspace{}, false, err
	}
	return out, found, nil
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
			`DELETE FROM coding_wait WHERE session = ?`, `DELETE FROM coding_call WHERE session = ?`} {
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

// Environment implements coding.Store: one row, the first proposal's.
func (s *Store) Environment(ctx context.Context, proposed string, at time.Time) (string, error) {
	if _, err := s.exec(ctx, "environment", `INSERT INTO coding_environment (one, id, created_at) VALUES (1, ?, ?) ON CONFLICT (one) DO NOTHING`, proposed, nanos(at)); err != nil {
		return "", err
	}
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM coding_environment WHERE one = 1`).Scan(&id); err != nil {
		return "", fail(ctx, "environment", err)
	}
	return id, nil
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

// RecordCall implements coding.CallStore: the decision is the statement's.
func (s *Store) RecordCall(ctx context.Context, r coding.CallRecord) (coding.CallRecord, bool, error) {
	var out coding.CallRecord
	var mine bool
	err := s.inTx(ctx, "record_call", func(tx *sql.Tx) error {
		var gen, attempts int
		var holder, outcome string
		var lease, at int64
		row := tx.QueryRowContext(ctx, `INSERT INTO coding_call (actor, call_id, session, generation, holder, lease_until, at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (actor, call_id) DO UPDATE SET holder = excluded.holder, lease_until = excluded.lease_until, attempts = coding_call.attempts + 1, generation = excluded.generation
			WHERE (coding_call.generation = excluded.generation AND (coding_call.holder = excluded.holder OR coding_call.lease_until <= excluded.at))
			   OR (coding_call.outcome = 'refused' AND coding_call.lease_until <= excluded.at)
			RETURNING generation, holder, lease_until, at, attempts, outcome`,
			r.Actor, r.CallID, r.Session, r.Generation, r.Holder, nanos(r.Until), nanos(r.At))
		switch err := row.Scan(&gen, &holder, &lease, &at, &attempts, &outcome); {
		case err == nil:
			mine = true
		case errors.Is(err, sql.ErrNoRows):
			if err := tx.QueryRowContext(ctx, `SELECT generation, holder, lease_until, at, attempts, outcome FROM coding_call WHERE actor = ? AND call_id = ?`, r.Actor, r.CallID).Scan(&gen, &holder, &lease, &at, &attempts, &outcome); err != nil {
				return err
			}
		default:
			return err
		}
		out = coding.CallRecord{Actor: r.Actor, Session: r.Session, CallID: r.CallID, Generation: gen, Holder: holder, Until: fromNanos(lease), At: fromNanos(at), Attempts: attempts, Outcome: outcome}
		return nil
	})
	return out, mine, err
}

// EndCall implements coding.CallStore.
func (s *Store) EndCall(ctx context.Context, actor, callID, holder, outcome string) error {
	_, err := s.exec(ctx, "end_call", `UPDATE coding_call SET lease_until = 0, outcome = ? WHERE actor = ? AND call_id = ? AND holder = ?`, outcome, actor, callID, holder)
	return err
}

// ForgetCalls implements coding.CallStore.
func (s *Store) ForgetCalls(ctx context.Context, before time.Time) (int, error) {
	return s.exec(ctx, "forget_calls", `DELETE FROM coding_call WHERE at < ?`, nanos(before))
}

func cut(s string) string {
	if len(s) > coding.MaxSaveCause {
		return s[:coding.MaxSaveCause]
	}
	return s
}

// OweDestroy implements coding.OwedStore.
func (s *Store) OweDestroy(ctx context.Context, o coding.OwedDestroy) error {
	_, err := s.exec(ctx, "owe_destroy", `INSERT INTO coding_owed_destroy (backend, handle, actor, session, generation, first_failure, next_attempt, ends_by, attempts, cause)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (backend, handle) DO NOTHING`,
		o.Backend, o.Handle, o.Actor, o.Session, o.Generation, nanos(o.FirstFailure), nanos(o.NextAttempt), nanos(o.EndsBy), o.Attempts, cut(o.Cause))
	return err
}

const owedCols = `backend, handle, actor, session, generation, first_failure, next_attempt, ends_by, attempts, cause`

func (s *Store) owed(ctx context.Context, op, q string, args ...any) ([]coding.OwedDestroy, error) {
	if err := ctx.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []coding.OwedDestroy{}
	for rows.Next() {
		var o coding.OwedDestroy
		var first, next, ends int64
		if err := rows.Scan(&o.Backend, &o.Handle, &o.Actor, &o.Session, &o.Generation, &first, &next, &ends, &o.Attempts, &o.Cause); err != nil {
			return nil, fail(ctx, op, err)
		}
		o.FirstFailure, o.NextAttempt, o.EndsBy = fromNanos(first), fromNanos(next), fromNanos(ends)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// DueDestroys implements coding.OwedStore.
func (s *Store) DueDestroys(ctx context.Context, now time.Time, limit int) ([]coding.OwedDestroy, error) {
	if limit <= 0 {
		limit = -1
	}
	return s.owed(ctx, "due_destroys", `SELECT `+owedCols+` FROM coding_owed_destroy WHERE next_attempt <= ? ORDER BY first_failure, handle LIMIT ?`, nanos(now), limit)
}

// DestroyAttempted implements coding.OwedStore.
func (s *Store) DestroyAttempted(ctx context.Context, backend, handle string, next time.Time, cause string) error {
	_, err := s.exec(ctx, "destroy_attempted", `UPDATE coding_owed_destroy SET attempts = attempts + 1, next_attempt = ?, cause = ? WHERE backend = ? AND handle = ?`, nanos(next), cut(cause), backend, handle)
	return err
}

// DestroyDone implements coding.OwedStore.
func (s *Store) DestroyDone(ctx context.Context, backend, handle string) error {
	_, err := s.exec(ctx, "destroy_done", `DELETE FROM coding_owed_destroy WHERE backend = ? AND handle = ?`, backend, handle)
	return err
}

// OwedDestroys implements coding.OwedStore.
func (s *Store) OwedDestroys(ctx context.Context) ([]coding.OwedDestroy, error) {
	return s.owed(ctx, "owed_destroys", `SELECT `+owedCols+` FROM coding_owed_destroy ORDER BY first_failure, handle`)
}

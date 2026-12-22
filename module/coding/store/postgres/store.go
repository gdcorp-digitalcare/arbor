// Package postgres is the coding module's Store on Postgres (coding.Store):
// its own tables (coding_workspace, coding_approval, coding_wait) beside the
// kernel's in the node's database, on the node's pool. A change of a row is
// one transaction that reads it FOR UPDATE, changes it as the memory store
// changes it and writes it back.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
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
const migrateLock = "arbor.module.coding.migrate"

// Store is the Postgres coding store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ coding.Store = (*Store)(nil)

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
		return domain.Unavailable("coding postgres: "+op, err)
	}
	return domain.Internal("coding postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("coding postgres: "+op, err)
	}
	return nil
}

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

// epoch is the time of a host's next look that is none (due now): the
// column is not null, so the sweep's range read can use its index.
var epoch = time.Unix(0, 0).UTC()

func nextTS(t time.Time) time.Time {
	if t.IsZero() {
		return epoch
	}
	return t.UTC().Truncate(time.Microsecond)
}

func unNext(t time.Time) time.Time {
	if t.Equal(epoch) {
		return time.Time{}
	}
	return t.UTC()
}

const cols = `actor, session, app, partition, name, alias, local, remote, mirror, clone, state_dir, node, branch, base, head, state, origin, policy, left_out, opened_at, closed_at,
	host_backend, host_id, host_endpoint, host_state, host_generation, host_version, host_reason, host_deadline, host_next_at, host_created_at, host_active_at, host_state_at, host_token_sha256, host_ready_shown, host_attend_node, host_attend_until, host_saved_at, host_save_failures, host_save_cause, host_ends_by`

func scan(row pgx.Row) (coding.Workspace, error) {
	var (
		w              coding.Workspace
		policy, left   string
		opened, closed *time.Time
		h              = &w.Host
		hostState      string
		deadline       *time.Time
		nextAt         time.Time
		createdAt      *time.Time
		activeAt       *time.Time
		stateAt        *time.Time
		attendUntil    *time.Time
		savedAt        *time.Time
		endsBy         *time.Time
	)
	if err := row.Scan(&w.Actor, &w.Session, &w.App, &w.Partition, &w.Name, &w.Alias, &w.Local, &w.Remote, &w.Mirror, &w.Clone, &w.StateDir, &w.Node,
		&w.Branch, &w.Base, &w.Head, &w.State, &w.Origin, &policy, &left, &opened, &closed,
		&h.Backend, &h.ID, &h.Endpoint, &hostState, &h.Generation, &h.Version, &h.Reason, &deadline, &nextAt, &createdAt, &activeAt, &stateAt,
		&h.TokenSHA256, &h.ReadyShown, &h.AttendNode, &attendUntil, &savedAt, &h.SaveFailures, &h.SaveCause, &endsBy); err != nil {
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
	w.OpenedAt, w.ClosedAt = unts(opened), unts(closed)
	h.State, h.Deadline, h.AttendUntil, h.SavedAt = coding.HostState(hostState), unts(deadline), unts(attendUntil), unts(savedAt)
	h.NextAt, h.CreatedAt, h.ActiveAt, h.StateAt = unNext(nextAt), unts(createdAt), unts(activeAt), unts(stateAt)
	h.EndsBy = unts(endsBy)
	return w, nil
}

func locked(ctx context.Context, tx pgx.Tx, actor string) (coding.Workspace, bool, error) {
	w, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM coding_workspace WHERE actor = $1 FOR UPDATE`, actor))
	if errors.Is(err, pgx.ErrNoRows) {
		return coding.Workspace{}, false, nil
	}
	return w, err == nil, err
}

func put(ctx context.Context, tx pgx.Tx, w coding.Workspace) error {
	_, err := tx.Exec(ctx, `UPDATE coding_workspace SET clone = $2, state_dir = $3, node = $4, branch = $5, base = $6, head = $7, state = $8, left_out = $10, closed_at = $9
		WHERE actor = $1`, w.Actor, w.Clone, w.StateDir, w.Node, w.Branch, w.Base, w.Head, w.State, ts(w.ClosedAt), leftText(w.LeftOut))
	return err
}

func (s *Store) update(ctx context.Context, op, actor string, fn func(w *coding.Workspace) (bool, error)) (coding.Workspace, error) {
	var out coding.Workspace
	err := s.inTx(ctx, op, func(tx pgx.Tx) error {
		w, ok, err := locked(ctx, tx, actor)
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

// Create implements coding.Store.
func (s *Store) Create(ctx context.Context, w coding.Workspace) (coding.Workspace, bool, error) {
	var out coding.Workspace
	var created bool
	err := s.inTx(ctx, "create", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO coding_workspace (`+cols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21,
			$22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41)
			ON CONFLICT (actor) DO NOTHING`,
			w.Actor, w.Session, w.App, w.Partition, w.Name, w.Alias, w.Local, w.Remote, w.Mirror, w.Clone, w.StateDir, w.Node, w.Branch, w.Base, w.Head,
			w.State, w.Origin, string(w.Policy), leftText(w.LeftOut), ts(w.OpenedAt), ts(w.ClosedAt),
			w.Host.Backend, w.Host.ID, w.Host.Endpoint, string(w.Host.State), w.Host.Generation, w.Host.Version, w.Host.Reason, ts(w.Host.Deadline),
			nextTS(w.Host.NextAt), ts(w.Host.CreatedAt), ts(w.Host.ActiveAt), ts(w.Host.StateAt), w.Host.TokenSHA256, w.Host.ReadyShown,
			w.Host.AttendNode, ts(w.Host.AttendUntil), ts(w.Host.SavedAt), w.Host.SaveFailures, w.Host.SaveCause, ts(w.Host.EndsBy))
		if err != nil {
			return err
		}
		created = tag.RowsAffected() == 1
		got, _, err := locked(ctx, tx, w.Actor)
		out = got
		return err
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
	w, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM coding_workspace WHERE actor = $1`, actor))
	if errors.Is(err, pgx.ErrNoRows) {
		return coding.Workspace{}, coding.WorkspaceNotFound(actor)
	}
	if err != nil {
		return coding.Workspace{}, fail(ctx, "get", err)
	}
	return w, nil
}

func (s *Store) query(ctx context.Context, op, query string, args ...any) ([]coding.Workspace, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, query, args...)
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
	return s.query(ctx, "list", `SELECT `+cols+` FROM coding_workspace WHERE session = $1 ORDER BY opened_at, actor`, session)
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
		w.State, w.ClosedAt = coding.StateClosed, at.UTC().Truncate(time.Microsecond)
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
	q := `SELECT ` + cols + ` FROM coding_workspace WHERE state = $1 AND closed_at <= $2 ORDER BY closed_at, actor`
	args := []any{coding.StateClosed, before.UTC().Truncate(time.Microsecond)}
	if limit > 0 {
		q += ` LIMIT $3`
		args = append(args, limit)
	}
	return s.query(ctx, "closed", q, args...)
}

// Held implements coding.Store.
func (s *Store) Held(ctx context.Context, node string) ([]coding.Workspace, error) {
	return s.query(ctx, "held", `SELECT `+cols+` FROM coding_workspace WHERE node = $1 AND state = $2 ORDER BY opened_at, actor`, node, coding.StateOpen)
}

// SetHost implements coding.Store.
func (s *Store) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if !to.State.Valid() {
		return coding.Workspace{}, false, coding.HostInvalid(actor, to.State)
	}
	var out coding.Workspace
	var swapped bool
	err := s.inTx(ctx, "set_host", func(tx pgx.Tx) error {
		// the row is locked, so the compare and the write are one step
		w, ok, err := locked(ctx, tx, actor)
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
		if _, err := tx.Exec(ctx, `UPDATE coding_workspace SET host_backend = $2, host_id = $3, host_endpoint = $4, host_state = $5, host_generation = $6,
			host_version = host_version + 1, host_reason = $7, host_deadline = $8, host_next_at = $9, host_created_at = $10, host_active_at = $11,
			host_state_at = $12, host_token_sha256 = $13, host_ready_shown = $14, host_saved_at = $15, host_save_failures = $16, host_save_cause = $17, host_ends_by = $18 WHERE actor = $1`,
			actor, to.Backend, to.ID, to.Endpoint, string(to.State), to.Generation, to.Reason, ts(to.Deadline), nextTS(to.NextAt), ts(to.CreatedAt),
			ts(to.ActiveAt), ts(to.StateAt), to.TokenSHA256, to.ReadyShown, ts(to.SavedAt), to.SaveFailures, to.SaveCause, ts(to.EndsBy)); err != nil {
			return err
		}
		swapped = true
		out, _, err = locked(ctx, tx, actor)
		return err
	})
	if err != nil {
		return coding.Workspace{}, false, err
	}
	return out, swapped, nil
}

// hostsQuery is the sweep's read: the rows of the states due by now and not
// under another node's live lease, by when they are due (the index
// coding_workspace_host seeks each state and ranges its times).
func hostsQuery(limit bool) string {
	q := `SELECT ` + cols + ` FROM coding_workspace WHERE host_state <> '' AND host_state = ANY($1) AND host_next_at <= $2 AND
		(host_attend_node = '' OR host_attend_node = $3 OR host_attend_until IS NULL OR host_attend_until <= $2) ORDER BY host_next_at, actor`
	if limit {
		q += ` LIMIT $4`
	}
	return q
}

// Hosts implements coding.Store.
func (s *Store) Hosts(ctx context.Context, states []coding.HostState, node string, now time.Time, limit int) ([]coding.Workspace, error) {
	names := make([]string, 0, len(states))
	for _, st := range states {
		if st != "" {
			names = append(names, string(st))
		}
	}
	args := []any{names, now.UTC().Truncate(time.Microsecond), node}
	if limit > 0 {
		args = append(args, limit)
	}
	return s.query(ctx, "hosts", hostsQuery(limit > 0), args...)
}

// Attend implements coding.Store.
func (s *Store) Attend(ctx context.Context, actor, node string, now, until time.Time) (bool, error) {
	if err := coding.CheckLease(actor, node, now, until); err != nil {
		return false, err
	}
	var held bool
	err := s.inTx(ctx, "attend", func(tx pgx.Tx) error {
		w, ok, err := locked(ctx, tx, actor)
		if err != nil {
			return err
		}
		if !ok {
			return coding.WorkspaceNotFound(actor)
		}
		if !w.Host.Remote() {
			return coding.WrongState(actor, "local", "remote")
		}
		h := w.Host
		cut := now.UTC().Truncate(time.Microsecond)
		if h.AttendNode != "" && h.AttendNode != node && h.AttendUntil.After(cut) {
			return nil
		}
		held = true
		_, err = tx.Exec(ctx, `UPDATE coding_workspace SET host_attend_node = $2, host_attend_until = $3 WHERE actor = $1`, actor, node, ts(until))
		return err
	})
	return held, err
}

// Release implements coding.Store.
func (s *Store) Release(ctx context.Context, actor, node string) error {
	if node == "" {
		return done(ctx, "release")
	}
	_, err := s.exec(ctx, "release", `UPDATE coding_workspace SET host_attend_node = '', host_attend_until = NULL WHERE actor = $1 AND host_attend_node = $2`, actor, node)
	return err
}

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) (coding.Workspace, bool, error) {
	var out coding.Workspace
	var found bool
	err := s.inTx(ctx, "delete", func(tx pgx.Tx) error {
		w, err := scan(tx.QueryRow(ctx, `DELETE FROM coding_workspace WHERE actor = $1 RETURNING `+cols, actor))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			out, found = w, true
		}
		if _, err = tx.Exec(ctx, `DELETE FROM coding_call WHERE actor = $1`, actor); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM coding_wait WHERE actor = $1`, actor)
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
	err := s.inTx(ctx, "delete_session", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM coding_workspace WHERE session = $1 RETURNING `+cols, session)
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
		if _, err := tx.Exec(ctx, `DELETE FROM coding_approval WHERE session = $1`, session); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM coding_call WHERE session = $1`, session); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM coding_wait WHERE session = $1`, session)
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Actor < out[j].Actor })
	return out, nil
}

func (s *Store) exec(ctx context.Context, op, query string, args ...any) (int, error) {
	if err := done(ctx, op); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return 0, fail(ctx, op, err)
	}
	return int(tag.RowsAffected()), nil
}

// ---- the approvals ------------------------------------------------------------------------

// RememberApproval implements coding.ApprovalStore.
func (s *Store) RememberApproval(ctx context.Context, session, key, by string, at time.Time) error {
	_, err := s.exec(ctx, "remember_approval", `INSERT INTO coding_approval (session, key, by, approved_at) VALUES ($1, $2, $3, $4) ON CONFLICT (session, key) DO NOTHING`,
		session, key, by, ts(at))
	return err
}

// Environment implements coding.Store: one row, the first proposal's.
func (s *Store) Environment(ctx context.Context, proposed string, at time.Time) (string, error) {
	if _, err := s.exec(ctx, "environment", `INSERT INTO coding_environment (one, id, created_at) VALUES (TRUE, $1, $2) ON CONFLICT (one) DO NOTHING`, proposed, ts(at)); err != nil {
		return "", err
	}
	var id string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM coding_environment WHERE one`).Scan(&id); err != nil {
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
	err := s.pool.QueryRow(ctx, `SELECT by FROM coding_approval WHERE session = $1 AND key = $2`, session, key).Scan(&by)
	if errors.Is(err, pgx.ErrNoRows) {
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
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []host.Wait{}
	for rows.Next() {
		var w host.Wait
		if err := rows.Scan(&w.ID, &w.Actor, &w.Session, &w.Process, &w.Until, &w.Pattern, &w.Agent, &w.Call, &w.Deadline); err != nil {
			return nil, fail(ctx, op, err)
		}
		w.Deadline = w.Deadline.UTC().Truncate(time.Microsecond)
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// AddWait implements host.Store.
func (s *Store) AddWait(ctx context.Context, w host.Wait) error {
	_, err := s.exec(ctx, "add_wait", `INSERT INTO coding_wait (`+waitCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (id) DO NOTHING`,
		w.ID, w.Actor, w.Session, w.Process, w.Until, w.Pattern, w.Agent, w.Call, w.Deadline.UTC().Truncate(time.Microsecond))
	return err
}

// ListWaits implements host.Store.
func (s *Store) ListWaits(ctx context.Context, actor string) ([]host.Wait, error) {
	return s.waits(ctx, "list_waits", `SELECT `+waitCols+` FROM coding_wait WHERE actor = $1 ORDER BY n`, actor)
}

// RemoveWaits implements host.Store.
func (s *Store) RemoveWaits(ctx context.Context, actor string, ids []string) error {
	if len(ids) == 0 {
		return done(ctx, "remove_waits")
	}
	_, err := s.exec(ctx, "remove_waits", `DELETE FROM coding_wait WHERE actor = $1 AND id = ANY($2)`, actor, ids)
	return err
}

// DueWaits implements host.Store.
func (s *Store) DueWaits(ctx context.Context, now time.Time) ([]host.Wait, error) {
	return s.waits(ctx, "due_waits", `SELECT `+waitCols+` FROM coding_wait WHERE deadline <= $1 ORDER BY n`, now.UTC().Truncate(time.Microsecond))
}

// DeleteActor implements host.Store.
func (s *Store) DeleteActor(ctx context.Context, actor string) (int, error) {
	return s.exec(ctx, "delete_actor", `DELETE FROM coding_wait WHERE actor = $1`, actor)
}

// RecordCall implements coding.CallStore: the decision is the statement's.
func (s *Store) RecordCall(ctx context.Context, r coding.CallRecord) (coding.CallRecord, bool, error) {
	var out coding.CallRecord
	var mine bool
	err := s.inTx(ctx, "record_call", func(tx pgx.Tx) error {
		var gen, attempts int
		var holder, outcome string
		var lease, at time.Time
		err := tx.QueryRow(ctx, `INSERT INTO coding_call (actor, call_id, session, generation, holder, lease_until, at) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (actor, call_id) DO UPDATE SET holder = excluded.holder, lease_until = excluded.lease_until, attempts = coding_call.attempts + 1, generation = excluded.generation
			WHERE (coding_call.generation = excluded.generation AND (coding_call.holder = excluded.holder OR coding_call.lease_until <= excluded.at))
			   OR (coding_call.outcome = 'refused' AND coding_call.lease_until <= excluded.at)
			RETURNING generation, holder, lease_until, at, attempts, outcome`,
			r.Actor, r.CallID, r.Session, r.Generation, r.Holder, nextTS(r.Until), nextTS(r.At)).Scan(&gen, &holder, &lease, &at, &attempts, &outcome)
		switch {
		case err == nil:
			mine = true
		case errors.Is(err, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx, `SELECT generation, holder, lease_until, at, attempts, outcome FROM coding_call WHERE actor = $1 AND call_id = $2`, r.Actor, r.CallID).Scan(&gen, &holder, &lease, &at, &attempts, &outcome); err != nil {
				return err
			}
		default:
			return err
		}
		out = coding.CallRecord{Actor: r.Actor, Session: r.Session, CallID: r.CallID, Generation: gen, Holder: holder, Until: unNext(lease), At: at.UTC(), Attempts: attempts, Outcome: outcome}
		return nil
	})
	return out, mine, err
}

// EndCall implements coding.CallStore.
func (s *Store) EndCall(ctx context.Context, actor, callID, holder, outcome string) error {
	_, err := s.exec(ctx, "end_call", `UPDATE coding_call SET lease_until = 'epoch', outcome = $4 WHERE actor = $1 AND call_id = $2 AND holder = $3`, actor, callID, holder, outcome)
	return err
}

// ForgetCalls implements coding.CallStore.
func (s *Store) ForgetCalls(ctx context.Context, before time.Time) (int, error) {
	return s.exec(ctx, "forget_calls", `DELETE FROM coding_call WHERE at < $1`, before.UTC().Truncate(time.Microsecond))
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
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (backend, handle) DO NOTHING`,
		o.Backend, o.Handle, o.Actor, o.Session, o.Generation, nextTS(o.FirstFailure), nextTS(o.NextAttempt), nextTS(o.EndsBy), o.Attempts, cut(o.Cause))
	return err
}

const owedCols = `backend, handle, actor, session, generation, first_failure, next_attempt, ends_by, attempts, cause`

func (s *Store) owed(ctx context.Context, op, q string, args ...any) ([]coding.OwedDestroy, error) {
	if err := done(ctx, op); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fail(ctx, op, err)
	}
	defer rows.Close()
	out := []coding.OwedDestroy{}
	for rows.Next() {
		var o coding.OwedDestroy
		var first, next, ends time.Time
		if err := rows.Scan(&o.Backend, &o.Handle, &o.Actor, &o.Session, &o.Generation, &first, &next, &ends, &o.Attempts, &o.Cause); err != nil {
			return nil, fail(ctx, op, err)
		}
		o.FirstFailure, o.NextAttempt, o.EndsBy = first.UTC(), next.UTC(), unNext(ends)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, op, err)
	}
	return out, nil
}

// DueDestroys implements coding.OwedStore.
func (s *Store) DueDestroys(ctx context.Context, now time.Time, limit int) ([]coding.OwedDestroy, error) {
	var lim any
	if limit > 0 {
		lim = limit
	}
	return s.owed(ctx, "due_destroys", `SELECT `+owedCols+` FROM coding_owed_destroy WHERE next_attempt <= $1 ORDER BY first_failure, handle LIMIT $2`, now.UTC().Truncate(time.Microsecond), lim)
}

// DestroyAttempted implements coding.OwedStore.
func (s *Store) DestroyAttempted(ctx context.Context, backend, handle string, next time.Time, cause string) error {
	_, err := s.exec(ctx, "destroy_attempted", `UPDATE coding_owed_destroy SET attempts = attempts + 1, next_attempt = $1, cause = $2 WHERE backend = $3 AND handle = $4`, nextTS(next), cut(cause), backend, handle)
	return err
}

// DestroyDone implements coding.OwedStore.
func (s *Store) DestroyDone(ctx context.Context, backend, handle string) error {
	_, err := s.exec(ctx, "destroy_done", `DELETE FROM coding_owed_destroy WHERE backend = $1 AND handle = $2`, backend, handle)
	return err
}

// OwedDestroys implements coding.OwedStore.
func (s *Store) OwedDestroys(ctx context.Context) ([]coding.OwedDestroy, error) {
	return s.owed(ctx, "owed_destroys", `SELECT `+owedCols+` FROM coding_owed_destroy ORDER BY first_failure, handle`)
}

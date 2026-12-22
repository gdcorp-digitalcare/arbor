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

const cols = `actor, session, app, partition, name, alias, local, remote, mirror, clone, state_dir, node, branch, base, head, state, origin, policy, left_out, opened_at, closed_at`

func scan(row pgx.Row) (coding.Workspace, error) {
	var (
		w              coding.Workspace
		policy, left   string
		opened, closed *time.Time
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
	w.OpenedAt, w.ClosedAt = unts(opened), unts(closed)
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
		tag, err := tx.Exec(ctx, `INSERT INTO coding_workspace (`+cols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
			ON CONFLICT (actor) DO NOTHING`,
			w.Actor, w.Session, w.App, w.Partition, w.Name, w.Alias, w.Local, w.Remote, w.Mirror, w.Clone, w.StateDir, w.Node, w.Branch, w.Base, w.Head,
			w.State, w.Origin, string(w.Policy), leftText(w.LeftOut), ts(w.OpenedAt), ts(w.ClosedAt))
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

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) error {
	return s.inTx(ctx, "delete", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM coding_workspace WHERE actor = $1`, actor); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM coding_wait WHERE actor = $1`, actor)
		return err
	})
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

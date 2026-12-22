// Package postgres is the connections module's Store on Postgres: its own
// tables (connections_state, connections_status) beside the kernel's in the
// node's database, on the node's pool. A take deletes and returns the row
// in one statement; a claim and a finish read their row FOR UPDATE, so two
// nodes refreshing one record are serialized.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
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
const migrateLock = "arbor.module.connections.migrate"

// Store is the Postgres connections store. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ connections.Store = (*Store)(nil)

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
		return domain.Unavailable("connections postgres: "+op, err)
	}
	return domain.Internal("connections postgres: "+op, err)
}

func done(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("connections postgres: "+op, err)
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

const stateCols = `id, app, holder, holder_key, name, provider, session, scopes, verifier, redirect_uri, return_to, created_at, expires_at`

func scanState(row pgx.Row) (connections.State, error) {
	var (
		st               connections.State
		kind             string
		scopes, verifier []byte
	)
	if err := row.Scan(&st.ID, &st.Holder.App, &kind, &st.Holder.Key, &st.Name, &st.Provider, &st.Session, &scopes, &verifier, &st.RedirectURI, &st.ReturnTo, &st.CreatedAt, &st.ExpiresAt); err != nil {
		return connections.State{}, err
	}
	st.Holder.Kind = domain.ConnectionHolder(kind)
	if err := json.Unmarshal(scopes, &st.Scopes); err != nil {
		return connections.State{}, err
	}
	if err := json.Unmarshal(verifier, &st.Verifier); err != nil {
		return connections.State{}, err
	}
	st.CreatedAt, st.ExpiresAt = st.CreatedAt.UTC(), st.ExpiresAt.UTC()
	return st, nil
}

// PutState implements connections.Store.
func (s *Store) PutState(ctx context.Context, st connections.State) error {
	if err := done(ctx, "put state"); err != nil {
		return err
	}
	scopes, err := json.Marshal(st.Scopes)
	if err != nil {
		return domain.Internal("connections postgres: encode scopes", err)
	}
	verifier, err := json.Marshal(st.Verifier)
	if err != nil {
		return domain.Internal("connections postgres: encode verifier", err)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO connections_state (`+stateCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		st.ID, st.Holder.App, string(st.Holder.Kind), st.Holder.Key, st.Name, st.Provider, st.Session, scopes, verifier, st.RedirectURI, st.ReturnTo,
		st.CreatedAt.UTC(), st.ExpiresAt.UTC())
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return domain.Conflict(connections.CodeStateTaken, "a state of that id is in progress")
	}
	if err != nil {
		return fail(ctx, "put state", err)
	}
	return nil
}

// TakeState implements connections.Store.
func (s *Store) TakeState(ctx context.Context, id string, now time.Time) (connections.State, error) {
	now = now.Truncate(time.Microsecond)
	if err := done(ctx, "take state"); err != nil {
		return connections.State{}, err
	}
	st, err := scanState(s.pool.QueryRow(ctx, `DELETE FROM connections_state WHERE id = $1 RETURNING `+stateCols, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return connections.State{}, connections.StateNotFound()
	}
	if err != nil {
		return connections.State{}, fail(ctx, "take state", err)
	}
	if !now.Before(st.ExpiresAt) {
		return connections.State{}, connections.StateNotFound()
	}
	return st, nil
}

// SweepStates implements connections.Store.
func (s *Store) SweepStates(ctx context.Context, now time.Time) (int, error) {
	if err := done(ctx, "sweep states"); err != nil {
		return 0, err
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM connections_state WHERE expires_at <= $1`, now.UTC().Truncate(time.Microsecond))
	if err != nil {
		return 0, fail(ctx, "sweep states", err)
	}
	return int(res.RowsAffected()), nil
}

const statusCols = `app, holder, holder_key, name, provider, scopes, obtained_at, expires_at, expired, refreshable, owner, lease_until, updated_at`

func scanStatus(row pgx.Row) (connections.Status, error) {
	var (
		st                            connections.Status
		kind                          string
		scopes                        []byte
		obtained, expires, lease, upd *time.Time
	)
	if err := row.Scan(&st.Holder.App, &kind, &st.Holder.Key, &st.Name, &st.Provider, &scopes, &obtained, &expires, &st.Expired, &st.Refreshable, &st.Owner, &lease, &upd); err != nil {
		return connections.Status{}, err
	}
	st.Holder.Kind = domain.ConnectionHolder(kind)
	if err := json.Unmarshal(scopes, &st.Scopes); err != nil {
		return connections.Status{}, err
	}
	st.ObtainedAt, st.ExpiresAt, st.LeaseUntil, st.UpdatedAt = unts(obtained), unts(expires), unts(lease), unts(upd)
	return st, nil
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func putStatus(ctx context.Context, db execer, st connections.Status) error {
	scopes, err := json.Marshal(st.Scopes)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `INSERT INTO connections_status (`+statusCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, '', NULL, $11)
		ON CONFLICT (app, holder, holder_key, name) DO UPDATE SET provider = EXCLUDED.provider, scopes = EXCLUDED.scopes, obtained_at = EXCLUDED.obtained_at,
		expires_at = EXCLUDED.expires_at, expired = EXCLUDED.expired, refreshable = EXCLUDED.refreshable, owner = '', lease_until = NULL,
		updated_at = EXCLUDED.updated_at`,
		st.Holder.App, string(st.Holder.Kind), st.Holder.Key, st.Name, st.Provider, scopes, ts(st.ObtainedAt), ts(st.ExpiresAt), st.Expired, st.Refreshable, ts(st.UpdatedAt))
	return err
}

const whereHolder = `app = $1 AND holder = $2 AND holder_key = $3`

func holderArgs(h connections.Holder, more ...any) []any {
	return append([]any{h.App, string(h.Kind), h.Key}, more...)
}

// PutStatus implements connections.Store.
func (s *Store) PutStatus(ctx context.Context, st connections.Status) error {
	if err := done(ctx, "put status"); err != nil {
		return err
	}
	if err := putStatus(ctx, s.pool, st); err != nil {
		return fail(ctx, "put status", err)
	}
	return nil
}

// GetStatus implements connections.Store.
func (s *Store) GetStatus(ctx context.Context, h connections.Holder, name string) (connections.Status, error) {
	if err := done(ctx, "get status"); err != nil {
		return connections.Status{}, err
	}
	st, err := scanStatus(s.pool.QueryRow(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` AND name = $4`, holderArgs(h, name)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return connections.Status{}, connections.StatusNotFound(name)
	}
	if err != nil {
		return connections.Status{}, fail(ctx, "get status", err)
	}
	return st, nil
}

// ListStatus implements connections.Store.
func (s *Store) ListStatus(ctx context.Context, h connections.Holder) ([]connections.Status, error) {
	if err := done(ctx, "list status"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` ORDER BY name`, holderArgs(h)...)
	if err != nil {
		return nil, fail(ctx, "list status", err)
	}
	defer rows.Close()
	out := []connections.Status{}
	for rows.Next() {
		st, err := scanStatus(rows)
		if err != nil {
			return nil, fail(ctx, "list status", err)
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "list status", err)
	}
	return out, nil
}

// DeleteStatus implements connections.Store.
func (s *Store) DeleteStatus(ctx context.Context, h connections.Holder, name string) (bool, error) {
	if err := done(ctx, "delete status"); err != nil {
		return false, err
	}
	res, err := s.pool.Exec(ctx, `DELETE FROM connections_status WHERE `+whereHolder+` AND name = $4`, holderArgs(h, name)...)
	if err != nil {
		return false, fail(ctx, "delete status", err)
	}
	return res.RowsAffected() > 0, nil
}

// DeleteHolder implements connections.Store.
func (s *Store) DeleteHolder(ctx context.Context, h connections.Holder) (int, error) {
	if err := done(ctx, "delete holder"); err != nil {
		return 0, err
	}
	n := 0
	for _, table := range []string{"connections_status", "connections_state", "connections_wait"} {
		res, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE `+whereHolder, holderArgs(h)...)
		if err != nil {
			return n, fail(ctx, "delete holder", err)
		}
		n += int(res.RowsAffected())
	}
	return n, nil
}

// ClaimRefresh implements connections.Store.
func (s *Store) ClaimRefresh(ctx context.Context, h connections.Holder, name, node string, until, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	var won bool
	err := s.inTx(ctx, "claim refresh", func(tx pgx.Tx) error {
		st, err := scanStatus(tx.QueryRow(ctx, `SELECT `+statusCols+` FROM connections_status WHERE `+whereHolder+` AND name = $4 FOR UPDATE`, holderArgs(h, name)...))
		if errors.Is(err, pgx.ErrNoRows) {
			return connections.StatusNotFound(name)
		}
		if err != nil {
			return err
		}
		if st.Owner != "" && st.Owner != node && st.LeaseUntil.After(now) {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE connections_status SET owner = $5, lease_until = $6, updated_at = $7 WHERE `+whereHolder+` AND name = $4`,
			holderArgs(h, name, node, until.UTC(), now.UTC())...)
		won = err == nil
		return err
	})
	return won, err
}

// FinishRefresh implements connections.Store.
func (s *Store) FinishRefresh(ctx context.Context, st connections.Status, node string) (bool, error) {
	var wrote bool
	err := s.inTx(ctx, "finish refresh", func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `SELECT owner FROM connections_status WHERE `+whereHolder+` AND name = $4 FOR UPDATE`, holderArgs(st.Holder, st.Name)...).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && owner != node {
			return nil
		}
		if err != nil {
			return err
		}
		wrote = true
		return putStatus(ctx, tx, st)
	})
	return wrote, err
}

const waitCols = `session, agent, call_id, app, holder, holder_key, name, created_at, expires_at`

// PutWait implements connections.Store.
func (s *Store) PutWait(ctx context.Context, w connections.Wait) error {
	if err := done(ctx, "put wait"); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO connections_wait (`+waitCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (session, agent, call_id) DO UPDATE SET app = excluded.app, holder = excluded.holder, holder_key = excluded.holder_key,
		name = excluded.name, created_at = excluded.created_at, expires_at = excluded.expires_at`,
		w.Session, w.Agent, w.CallID, w.Holder.App, string(w.Holder.Kind), w.Holder.Key, w.Name, w.CreatedAt.UTC(), w.ExpiresAt.UTC())
	if err != nil {
		return fail(ctx, "put wait", err)
	}
	return nil
}

// TakeWaits implements connections.Store: one statement deletes the waits
// and returns them, so two callbacks never answer one call twice.
func (s *Store) TakeWaits(ctx context.Context, h connections.Holder, name string, now time.Time) ([]connections.Wait, error) {
	now = now.Truncate(time.Microsecond)
	if err := done(ctx, "take waits"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `DELETE FROM connections_wait WHERE `+whereHolder+` AND name = $4 RETURNING `+waitCols, holderArgs(h, name)...)
	if err != nil {
		return nil, fail(ctx, "take waits", err)
	}
	defer rows.Close()
	out := []connections.Wait{}
	for rows.Next() {
		var (
			w    connections.Wait
			kind string
		)
		if err := rows.Scan(&w.Session, &w.Agent, &w.CallID, &w.Holder.App, &kind, &w.Holder.Key, &w.Name, &w.CreatedAt, &w.ExpiresAt); err != nil {
			return nil, fail(ctx, "take waits", err)
		}
		w.Holder.Kind = domain.ConnectionHolder(kind)
		w.CreatedAt, w.ExpiresAt = w.CreatedAt.UTC(), w.ExpiresAt.UTC()
		if now.Before(w.ExpiresAt) {
			out = append(out, w)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "take waits", err)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].CallID < out[j].CallID
	})
	return out, nil
}

// SweepWaits implements connections.Store.
func (s *Store) SweepWaits(ctx context.Context, now time.Time) (int, error) {
	if err := done(ctx, "sweep waits"); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM connections_wait WHERE expires_at <= $1`, now.UTC().Truncate(time.Microsecond))
	if err != nil {
		return 0, fail(ctx, "sweep waits", err)
	}
	return int(tag.RowsAffected()), nil
}

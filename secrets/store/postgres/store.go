// Package postgres is the secret plane's Store on Postgres: its own table
// (secret_record) beside the kernel's in the node's database, on the
// node's pool. Every method is one transaction; every write and delete is
// told on the channel arbor_secret (Watch), so each node's cache drops
// what changed at once.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

const (
	migrateLock = "arbor.secrets.migrate"
	channel     = "arbor_secret"
	attempts    = 5
)

// Store is the Postgres secret plane. Safe for concurrent use.
type Store struct {
	pool *pgxpool.Pool
	ping domain.ListenerPing
}

// Option configures a Store.
type Option func(*Store)

// WithListenerPing sets the triggers of Watch's pings (K-64): the watch pings
// its own connection once per tick under a deadline, and a failed or late
// ping closes the channel as a lost connection does (the chain reopens it).
// The default is a tick every second (the node's default poll interval) and a deadline of 5 s.
func WithListenerPing(p domain.ListenerPing) Option {
	return func(s *Store) { s.ping = p.OrDefault() }
}

var (
	_ secrets.Store   = (*Store)(nil)
	_ secrets.Watcher = (*Store)(nil)
)

// New applies the schema to the pool's database (idempotent; concurrent
// News serialize on an advisory lock) and returns the store.
func New(ctx context.Context, pool *pgxpool.Pool, opts ...Option) (*Store, error) {
	s := &Store{pool: pool, ping: domain.ListenerPing{}.OrDefault()}
	for _, o := range opts {
		o(s)
	}
	err := s.inTx(ctx, "migrate", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, migrateLock); err != nil {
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

// fail maps a driver error by storeerr's rule. Unavailable (retryable) only
// when the store could not be reached or the call could not be carried: a
// done context, a closed pool, a connection refused or dropped, a server
// going away (SQLSTATE class 08, 57P01 to 57P03, 53300). The server's own
// answer is mapped by its SQLSTATE: 40P01 and 40001
// are conflict.store_retry (retryable; nothing was applied), any other code
// is internal. Everything else, a Scan or argument bug among it, is
// internal and never retried. A domain error passes through.
func fail(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	if domain.As(err) != nil {
		return err
	}
	class, pe := pgerr.Classify(ctx, err)
	switch class {
	case storeerr.Unavailable:
		return domain.Unavailable("secrets postgres: "+op, err)
	case storeerr.Driver:
		switch pe.Code {
		case "40P01", "40001": // deadlock_detected, serialization_failure
			return &domain.Error{Code: domain.CodeStoreRetry, Reason: "secrets postgres: " + op + ": " + pe.Message + " (SQLSTATE " + pe.Code + ")",
				Retryable: true, Cause: err}
		}
	}
	return domain.Internal("secrets postgres: "+op, err)
}

func (s *Store) inTx(ctx context.Context, op string, fn func(tx pgx.Tx) error) error {
	var err error
	for range attempts {
		err = s.once(ctx, op, fn)
		if !domain.HasCode(err, domain.CodeStoreRetry) {
			return err
		}
	}
	return err
}

func (s *Store) once(ctx context.Context, op string, fn func(tx pgx.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("secrets postgres: "+op+": the caller's context is done", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fail(ctx, op, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return fail(ctx, op, err)
	}
	return fail(ctx, op, tx.Commit(ctx))
}

const cols = `scope, kind, name, key_id, key_version, ciphertext, version,
	prev_key_id, prev_key_version, prev_ciphertext, prev_version, prev_until,
	created_at, created_by, rotated_at, rotated_by`

func tsp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func scan(r pgx.Row) (secrets.Record, error) {
	var rec secrets.Record
	var scope, kind string
	var pKeyID *string
	var pKeyVersion, pVersion *int
	var pData []byte
	var pUntil, created, rotated *time.Time
	if err := r.Scan(&scope, &kind, &rec.Name, &rec.Envelope.KeyID, &rec.Envelope.Version, &rec.Envelope.Data, &rec.Version,
		&pKeyID, &pKeyVersion, &pData, &pVersion, &pUntil, &created, &rec.CreatedBy, &rotated, &rec.RotatedBy); err != nil {
		return secrets.Record{}, err
	}
	rec.Scope, rec.Kind = domain.ScopeKey(scope), secrets.Kind(kind)
	if rec.Envelope.Data == nil {
		rec.Envelope.Data = []byte{}
	}
	if created != nil {
		rec.CreatedAt = created.UTC()
	}
	if rotated != nil {
		rec.RotatedAt = rotated.UTC()
	}
	if pKeyID != nil {
		p := &secrets.Prior{Envelope: domain.Envelope{KeyID: *pKeyID, Data: pData}}
		if p.Envelope.Data == nil {
			p.Envelope.Data = []byte{}
		}
		if pKeyVersion != nil {
			p.Envelope.Version = *pKeyVersion
		}
		if pVersion != nil {
			p.Version = *pVersion
		}
		if pUntil != nil {
			p.Until = pUntil.UTC()
		}
		rec.Previous = p
	}
	return rec, nil
}

func tell(ctx context.Context, tx pgx.Tx, c secrets.Change) error {
	raw, _ := json.Marshal(changeJSON{Scope: string(c.Scope), Kind: string(c.Kind), Name: c.Name}) // strings always marshal
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(raw))
	return err
}

type changeJSON struct {
	Scope string `json:"scope"`
	Kind  string `json:"kind,omitempty"`
	Name  string `json:"name,omitempty"`
}

// Get implements secrets.Store.
func (s *Store) Get(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (secrets.Record, error) {
	var out secrets.Record
	err := s.inTx(ctx, "get", func(tx pgx.Tx) error {
		r, err := scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM secret_record WHERE scope = $1 AND kind = $2 AND name = $3`, string(scope), string(kind), name))
		if errors.Is(err, pgx.ErrNoRows) {
			return secrets.NotFound(scope, kind, name)
		}
		out = r
		return err
	})
	return out, err
}

// List implements secrets.Store.
func (s *Store) List(ctx context.Context, f secrets.Filter) ([]secrets.Record, error) {
	var out []secrets.Record
	err := s.inTx(ctx, "list", func(tx pgx.Tx) error {
		out = []secrets.Record{}
		q := `SELECT ` + cols + ` FROM secret_record WHERE kind = $1`
		args := []any{string(f.Kind)}
		switch {
		case f.Under && f.Scope == domain.EnvScope():
		case f.Under && f.Scope.Kind() == domain.ScopeApp:
			q += ` AND app = $2`
			args = append(args, f.Scope.App())
		default:
			q += ` AND scope = $2`
			args = append(args, string(f.Scope))
		}
		rows, err := tx.Query(ctx, q+` ORDER BY app COLLATE "C", scope COLLATE "C", name COLLATE "C"`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Write implements secrets.Store.
func (s *Store) Write(ctx context.Context, r secrets.Record, prev int) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("secrets postgres: write: the caller's context is done", err)
	}
	if err := secrets.CheckWrite(r, prev); err != nil {
		return err
	}
	return s.inTx(ctx, "write", func(tx pgx.Tx) error {
		var cur int
		err := tx.QueryRow(ctx, `SELECT version FROM secret_record WHERE scope = $1 AND kind = $2 AND name = $3 FOR UPDATE`,
			string(r.Scope), string(r.Kind), r.Name).Scan(&cur)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if prev != 0 {
				return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
			}
		case err != nil:
			return err
		case cur != prev:
			return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
		}
		data := r.Envelope.Data
		if data == nil {
			data = []byte{}
		}
		var pKeyID *string
		var pKeyVersion, pVersion *int
		var pData []byte
		var pUntil *time.Time
		if p := r.Previous; p != nil {
			pKeyID, pKeyVersion, pVersion, pUntil = &p.Envelope.KeyID, &p.Envelope.Version, &p.Version, tsp(p.Until)
			pData = p.Envelope.Data
			if pData == nil {
				pData = []byte{}
			}
		}
		// A create (prev 0) found no row to lock, so two creates at once both
		// reach the insert; the conflict must then lose, never update (the
		// contract: exactly one wins). A rotation holds the row's lock from the
		// select above, so its upsert is alone.
		onConflict := `DO UPDATE SET key_id = excluded.key_id, key_version = excluded.key_version,
				ciphertext = excluded.ciphertext, version = excluded.version, prev_key_id = excluded.prev_key_id,
				prev_key_version = excluded.prev_key_version, prev_ciphertext = excluded.prev_ciphertext,
				prev_version = excluded.prev_version, prev_until = excluded.prev_until, created_at = excluded.created_at,
				created_by = excluded.created_by, rotated_at = excluded.rotated_at, rotated_by = excluded.rotated_by`
		if prev == 0 {
			onConflict = `DO NOTHING`
		}
		tag, err := tx.Exec(ctx, `INSERT INTO secret_record (scope, kind, name, app, scope_kind, scope_key,
			key_id, key_version, ciphertext, version, prev_key_id, prev_key_version, prev_ciphertext, prev_version, prev_until,
			created_at, created_by, rotated_at, rotated_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
			ON CONFLICT (scope, kind, name) `+onConflict,
			string(r.Scope), string(r.Kind), r.Name, r.Scope.App(), string(r.Scope.Kind()), r.Scope.Holder(),
			r.Envelope.KeyID, r.Envelope.Version, data, r.Version, pKeyID, pKeyVersion, pData, pVersion, pUntil,
			tsp(r.CreatedAt), r.CreatedBy, tsp(r.RotatedAt), r.RotatedBy)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			// another create of the record won the primary key
			return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
		}
		if err != nil {
			return err
		}
		if prev == 0 && tag.RowsAffected() == 0 {
			// another create of the record landed between the select and the insert
			return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
		}
		return tell(ctx, tx, secrets.Change{Scope: r.Scope, Kind: r.Kind, Name: r.Name})
	})
}

// Delete implements secrets.Store.
func (s *Store) Delete(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (bool, error) {
	var n int64
	err := s.inTx(ctx, "delete", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM secret_record WHERE scope = $1 AND kind = $2 AND name = $3`, string(scope), string(kind), name)
		if err != nil {
			return err
		}
		if n = tag.RowsAffected(); n == 0 {
			return nil
		}
		return tell(ctx, tx, secrets.Change{Scope: scope, Kind: kind, Name: name})
	})
	return n > 0, err
}

// DeleteUnder implements secrets.Store.
func (s *Store) DeleteUnder(ctx context.Context, scope domain.ScopeKey) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, domain.Unavailable("secrets postgres: delete under: the caller's context is done", err)
	}
	if err := scope.Check("scope"); err != nil {
		return 0, err
	}
	var n int64
	err := s.inTx(ctx, "delete under", func(tx pgx.Tx) error {
		q, args := `DELETE FROM secret_record`, []any{}
		switch scope.Kind() {
		case domain.ScopeEnv:
		case domain.ScopeApp:
			q, args = q+` WHERE app = $1`, append(args, scope.App())
		default:
			q, args = q+` WHERE scope = $1`, append(args, string(scope))
		}
		tag, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if n = tag.RowsAffected(); n == 0 {
			return nil
		}
		return tell(ctx, tx, secrets.Change{Scope: scope})
	})
	return int(n), err
}

// Watch implements secrets.Watcher: a connection of its own LISTENs on
// arbor_secret (subscribed before Watch returns, so no change after the
// call is missed) until ctx is done or the connection is lost, when the
// channel closes.
func (s *Store) Watch(ctx context.Context) (<-chan secrets.Change, error) {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		return nil, fail(ctx, "watch", err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fail(ctx, "watch", err)
	}
	ch := make(chan secrets.Change, 64)
	go func() {
		defer close(ch)
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = conn.Close(closeCtx)
		}()
		s.ping.Listen(ctx, func(wctx context.Context) (string, bool, error) {
			n, err := conn.WaitForNotification(wctx)
			if n != nil {
				return n.Payload, true, err
			}
			return "", false, err
		}, conn.Ping, func(payload string) {
			var c changeJSON
			if json.Unmarshal([]byte(payload), &c) != nil {
				return
			}
			select {
			case ch <- secrets.Change{Scope: domain.ScopeKey(c.Scope), Kind: secrets.Kind(c.Kind), Name: c.Name}:
			case <-ctx.Done():
			}
		})
	}()
	return ch, nil
}

// Package postgres is the directory's Store on Postgres: its own tables
// (directory_identity, directory_invite) beside the kernel's in the node's
// database, on the node's pool. Every method is one transaction; the ones
// that write lock the identity row first and its invites after, so two of
// them never wait on each other in opposite orders.
package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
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
const migrateLock = "arbor.directory.migrate"

// attempts is how many times a transaction the server aborted to break a
// conflict (deadlock, serialization failure) is made before the error
// surfaces; such an attempt applied nothing.
const attempts = 5

// Store is the Postgres directory. Safe for concurrent use.
type Store struct{ pool *pgxpool.Pool }

var _ directory.Store = (*Store)(nil)

// New applies the directory's schema to the pool's database (idempotent;
// concurrent News on one database serialize on an advisory lock) and
// returns the store.
func New(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	s := &Store{pool: pool}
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
// answer is mapped by its SQLSTATE: 23505 is conflict.duplicate, 40P01 and 40001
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
		return domain.Unavailable("directory postgres: "+op, err)
	case storeerr.Driver:
		switch pe.Code {
		case "23505": // unique_violation
			return domain.New(domain.CodeDuplicate, "directory postgres: "+op+": "+pe.Message)
		case "40P01", "40001": // deadlock_detected, serialization_failure
			return &domain.Error{Code: domain.CodeStoreRetry, Reason: "directory postgres: " + op + ": " + pe.Message + " (SQLSTATE " + pe.Code + ")",
				Retryable: true, Cause: err}
		}
	}
	return domain.Internal("directory postgres: "+op, err)
}

// inTx runs fn in one transaction, committing when it returns nil; one the
// server aborted to break a conflict is made again, up to attempts times.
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
		return domain.Unavailable("directory postgres: "+op+": the caller's context is done", err)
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

// ---- codecs ---------------------------------------------------------------

const identityCols = "subject, name, audience, attributes, created_by, created_at, revoked_at, invited_at, redeemed_at, generation, invite_expires_at"
const inviteCols = "subject, name, audience, attributes, created_by, created_at, expires_at, redeemed_at"

// attrsJSON is attributes as jsonb, NULL when empty.
func attrsJSON(a map[string]string) any {
	if len(a) == 0 {
		return nil
	}
	raw, _ := json.Marshal(a) // a map of strings always marshals
	return raw
}

func attrsOf(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var a map[string]string
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, domain.Internal("directory postgres: decode attributes", err)
	}
	if len(a) == 0 {
		return nil, nil
	}
	return a, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func scanIdentity(r pgx.Row) (directory.ManagedIdentity, error) {
	var m directory.ManagedIdentity
	var aud string
	var attrs []byte
	if err := r.Scan(&m.Subject, &m.Name, &aud, &attrs, &m.CreatedBy, &m.CreatedAt, &m.RevokedAt, &m.InvitedAt, &m.RedeemedAt, &m.Generation, &m.InviteExpiresAt); err != nil {
		return directory.ManagedIdentity{}, err
	}
	m.Audience = domain.Audience(aud)
	m.CreatedAt, m.InvitedAt = m.CreatedAt.UTC(), m.InvitedAt.UTC()
	m.RevokedAt, m.RedeemedAt, m.InviteExpiresAt = utcPtr(m.RevokedAt), utcPtr(m.RedeemedAt), utcPtr(m.InviteExpiresAt)
	var err error
	m.Attributes, err = attrsOf(attrs)
	return m, err
}

func scanInvite(r pgx.Row) (directory.Invite, error) {
	var i directory.Invite
	var aud string
	var attrs []byte
	if err := r.Scan(&i.Subject, &i.Name, &aud, &attrs, &i.CreatedBy, &i.CreatedAt, &i.ExpiresAt, &i.RedeemedAt); err != nil {
		return directory.Invite{}, err
	}
	i.Audience = domain.Audience(aud)
	i.CreatedAt, i.ExpiresAt = i.CreatedAt.UTC(), i.ExpiresAt.UTC()
	i.RedeemedAt = utcPtr(i.RedeemedAt)
	var err error
	i.Attributes, err = attrsOf(attrs)
	return i, err
}

// ---- in a transaction -----------------------------------------------------

func putIdentity(ctx context.Context, tx pgx.Tx, m directory.ManagedIdentity) error {
	_, err := tx.Exec(ctx, `INSERT INTO directory_identity (`+identityCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (subject) DO UPDATE SET name = EXCLUDED.name, audience = EXCLUDED.audience, attributes = EXCLUDED.attributes,
			created_by = EXCLUDED.created_by, created_at = EXCLUDED.created_at, revoked_at = EXCLUDED.revoked_at,
			invited_at = EXCLUDED.invited_at, redeemed_at = EXCLUDED.redeemed_at, generation = EXCLUDED.generation,
			invite_expires_at = EXCLUDED.invite_expires_at`,
		m.Subject, m.Name, string(m.Audience), attrsJSON(m.Attributes), m.CreatedBy, m.CreatedAt.UTC(), utcPtr(m.RevokedAt), m.InvitedAt.UTC(), utcPtr(m.RedeemedAt), m.Generation, utcPtr(m.InviteExpiresAt))
	return err
}

// lockIdentity reads the subject's row and locks it to the transaction.
func lockIdentity(ctx context.Context, tx pgx.Tx, subject string) (directory.ManagedIdentity, error) {
	m, err := scanIdentity(tx.QueryRow(ctx, `SELECT `+identityCols+` FROM directory_identity WHERE subject = $1 FOR UPDATE`, subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(subject)
	}
	return m, err
}

func dropOpenInvites(ctx context.Context, tx pgx.Tx, subject string) error {
	_, err := tx.Exec(ctx, `DELETE FROM directory_invite WHERE subject = $1 AND redeemed_at IS NULL`, subject)
	return err
}

// ---- directory.Store ------------------------------------------------------

// PutIdentity implements directory.Store.
func (s *Store) PutIdentity(ctx context.Context, m directory.ManagedIdentity) error {
	return s.inTx(ctx, "put identity", func(tx pgx.Tx) error { return putIdentity(ctx, tx, m) })
}

// GetIdentity implements directory.Store.
func (s *Store) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	if err := ctx.Err(); err != nil {
		return directory.ManagedIdentity{}, domain.Unavailable("directory postgres: get identity: the caller's context is done", err)
	}
	m, err := scanIdentity(s.pool.QueryRow(ctx, `SELECT `+identityCols+` FROM directory_identity WHERE subject = $1`, subject))
	if errors.Is(err, pgx.ErrNoRows) {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(subject)
	}
	if err != nil {
		return directory.ManagedIdentity{}, fail(ctx, "get identity", err)
	}
	return m, nil
}

// ListIdentities implements directory.Store.
func (s *Store) ListIdentities(ctx context.Context) ([]directory.ManagedIdentity, error) {
	if err := ctx.Err(); err != nil {
		return nil, domain.Unavailable("directory postgres: list identities: the caller's context is done", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+identityCols+` FROM directory_identity ORDER BY created_at, subject`)
	if err != nil {
		return nil, fail(ctx, "list identities", err)
	}
	defer rows.Close()
	out := []directory.ManagedIdentity{}
	for rows.Next() {
		m, err := scanIdentity(rows)
		if err != nil {
			return nil, fail(ctx, "list identities", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fail(ctx, "list identities", err)
	}
	return out, nil
}

// RevokeIdentity implements directory.Store.
func (s *Store) RevokeIdentity(ctx context.Context, subject string, now time.Time) (directory.ManagedIdentity, error) {
	var out directory.ManagedIdentity
	err := s.inTx(ctx, "revoke identity", func(tx pgx.Tx) error {
		cur, err := lockIdentity(ctx, tx, subject)
		if err != nil {
			return err
		}
		if out, err = directory.PlanRevoke(cur, now.UTC().Truncate(time.Microsecond)); err != nil {
			return err
		}
		if err := dropOpenInvites(ctx, tx, subject); err != nil {
			return err
		}
		return putIdentity(ctx, tx, out)
	})
	return out, err
}

// PutInvite implements directory.Store.
func (s *Store) PutInvite(ctx context.Context, inv directory.Invite, now time.Time) error {
	hash := directory.HashInviteCode(inv.Code)
	return s.inTx(ctx, "put invite", func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM directory_invite WHERE code_hash = $1)`, hash).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return domain.New(domain.CodeDuplicate, "invite code already exists")
		}
		// the row is created pending, or locked and marked invited again
		// (directory.PlanInvite); an insert racing this one waits on the
		// conflict and then takes the update
		_, err := tx.Exec(ctx, `INSERT INTO directory_identity (subject, name, audience, attributes, created_by, created_at, invited_at, invite_expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $6, $7)
			ON CONFLICT (subject) DO UPDATE SET
				invited_at = EXCLUDED.invited_at,
				invite_expires_at = EXCLUDED.invite_expires_at,
				name       = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE directory_identity.name END,
				audience   = EXCLUDED.audience,
				attributes = EXCLUDED.attributes`,
			inv.Subject, inv.Name, string(inv.Audience), attrsJSON(inv.Attributes), inv.CreatedBy, now.UTC().Truncate(time.Microsecond), inv.ExpiresAt.UTC())
		if err != nil {
			return err
		}
		if err := dropOpenInvites(ctx, tx, inv.Subject); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO directory_invite (code_hash, `+inviteCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			hash, inv.Subject, inv.Name, string(inv.Audience), attrsJSON(inv.Attributes), inv.CreatedBy, inv.CreatedAt.UTC(), inv.ExpiresAt.UTC(), utcPtr(inv.RedeemedAt))
		return err
	})
}

// RedeemInvite implements directory.Store. The invite names the subject;
// the identity row is locked first, then the invite is read again under
// that lock, so of concurrent redeems of one code one wins and the rest see
// it redeemed.
func (s *Store) RedeemInvite(ctx context.Context, code, name string, now time.Time) (directory.ManagedIdentity, error) {
	var out directory.ManagedIdentity
	hash := directory.HashInviteCode(code)
	err := s.inTx(ctx, "redeem invite", func(tx pgx.Tx) error {
		var subject string
		err := tx.QueryRow(ctx, `SELECT subject FROM directory_invite WHERE code_hash = $1`, hash).Scan(&subject)
		if errors.Is(err, pgx.ErrNoRows) {
			return directory.InviteNotFound()
		}
		if err != nil {
			return err
		}
		cur, err := lockIdentity(ctx, tx, subject)
		if err != nil {
			return err
		}
		inv, err := scanInvite(tx.QueryRow(ctx, `SELECT `+inviteCols+` FROM directory_invite WHERE code_hash = $1 FOR UPDATE`, hash))
		if errors.Is(err, pgx.ErrNoRows) {
			return directory.InviteNotFound() // replaced or revoked while this waited
		}
		if err != nil {
			return err
		}
		inv, out, err = directory.PlanRedeem(inv, cur, name, now.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE directory_invite SET redeemed_at = $2 WHERE code_hash = $1`, hash, utcPtr(inv.RedeemedAt)); err != nil {
			return err
		}
		return putIdentity(ctx, tx, out)
	})
	return out, err
}

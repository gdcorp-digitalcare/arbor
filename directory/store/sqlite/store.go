// Package sqlite is the directory's Store on SQLite: its own tables
// (directory_identity, directory_invite) beside the kernel's in the node's
// file, on the node's handle. Every method is one transaction.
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
	"fmt"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/sqliteerr"
)

//go:embed schema.sql
var schema string

// Schema is the table DDL this store runs at create, exactly: the root
// compares it with the live database at open (schema_check.go) so a node
// refuses a database an older build made.
func Schema() string { return schema }

// Store is the SQLite directory. Safe for concurrent use (database/sql
// serializes on the handle).
type Store struct{ db *sql.DB }

var _ directory.Store = (*Store)(nil)

// New applies the directory's schema to db (idempotent) and returns the
// store.
func New(db *sql.DB) (*Store, error) {
	if _, err := db.Exec(schema); err != nil {
		return nil, domain.Internal("directory sqlite: schema", err)
	}
	return &Store{db: db}, nil
}

// run executes f in one transaction. A caller that gave up is told the
// store is unavailable; a domain error from f rolls back and is returned
// as is; anything else is internal.
func (s *Store) run(ctx context.Context, op string, f func(tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("directory sqlite: "+op+": the caller's context is done", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(ctx, op, err)
	}
	if err := f(tx); err != nil {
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

// fail maps a driver error by storeerr's rule: unavailable (retryable) only
// when the store could not be reached or the call could not be carried (a
// closed database, a done context, an I/O error underneath); SQLite's own
// answer (a result code) and anything else, a Scan or argument bug among
// them, is internal and never retried.
func fail(ctx context.Context, op string, err error) error {
	class, _ := sqliteerr.Classify(ctx, err)
	if class == storeerr.Unavailable {
		return domain.Unavailable("directory sqlite: "+op, err)
	}
	return domain.Internal("directory sqlite: "+op, err)
}

// ---- codecs ---------------------------------------------------------------

const identityCols = `subject, name, audience, attributes, created_by, created_at, revoked_at, invited_at, redeemed_at, generation, invite_expires_at`
const inviteCols = `code_hash, subject, name, audience, attributes, created_by, created_at, expires_at, redeemed_at`

func ns(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Truncate(time.Microsecond).UnixNano()
}

func fromNS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func nsp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ns(*t)
}

func fromNSP(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := fromNS(n.Int64)
	return &t
}

// attrsText is attributes as JSON, NULL when empty.
func attrsText(a map[string]string) any {
	if len(a) == 0 {
		return nil
	}
	b, err := json.Marshal(a)
	if err != nil {
		panic(fmt.Sprintf("directory sqlite: marshal attributes: %v", err)) // a map of strings always marshals
	}
	return string(b)
}

func attrsOf(s sql.NullString) (map[string]string, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	var a map[string]string
	if err := json.Unmarshal([]byte(s.String), &a); err != nil {
		return nil, domain.Internal("directory sqlite: decode attributes", err)
	}
	if len(a) == 0 {
		return nil, nil
	}
	return a, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanIdentity(r scanner) (directory.ManagedIdentity, error) {
	var m directory.ManagedIdentity
	var aud string
	var attrs sql.NullString
	var created, invited int64
	var revoked, redeemed, lapses sql.NullInt64
	if err := r.Scan(&m.Subject, &m.Name, &aud, &attrs, &m.CreatedBy, &created, &revoked, &invited, &redeemed, &m.Generation, &lapses); err != nil {
		return directory.ManagedIdentity{}, err
	}
	m.Audience = domain.Audience(aud)
	m.CreatedAt, m.InvitedAt = fromNS(created), fromNS(invited)
	m.RevokedAt, m.RedeemedAt, m.InviteExpiresAt = fromNSP(revoked), fromNSP(redeemed), fromNSP(lapses)
	var err error
	m.Attributes, err = attrsOf(attrs)
	return m, err
}

func scanInvite(r scanner) (directory.Invite, error) {
	var i directory.Invite
	var aud string
	var attrs sql.NullString
	var created, expires int64
	var redeemed sql.NullInt64
	var hash string // the code is never stored; the hash is not returned
	if err := r.Scan(&hash, &i.Subject, &i.Name, &aud, &attrs, &i.CreatedBy, &created, &expires, &redeemed); err != nil {
		return directory.Invite{}, err
	}
	i.Audience = domain.Audience(aud)
	i.CreatedAt, i.ExpiresAt = fromNS(created), fromNS(expires)
	i.RedeemedAt = fromNSP(redeemed)
	var err error
	i.Attributes, err = attrsOf(attrs)
	return i, err
}

// ---- in a transaction -----------------------------------------------------

func putIdentity(ctx context.Context, tx *sql.Tx, m directory.ManagedIdentity) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO directory_identity (`+identityCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (subject) DO UPDATE SET name = excluded.name, audience = excluded.audience, attributes = excluded.attributes,
			created_by = excluded.created_by, created_at = excluded.created_at, revoked_at = excluded.revoked_at,
			invited_at = excluded.invited_at, redeemed_at = excluded.redeemed_at, generation = excluded.generation,
			invite_expires_at = excluded.invite_expires_at`,
		m.Subject, m.Name, string(m.Audience), attrsText(m.Attributes), m.CreatedBy, ns(m.CreatedAt), nsp(m.RevokedAt), ns(m.InvitedAt), nsp(m.RedeemedAt), m.Generation, nsp(m.InviteExpiresAt))
	return err
}

func getIdentity(ctx context.Context, tx *sql.Tx, subject string) (directory.ManagedIdentity, error) {
	m, err := scanIdentity(tx.QueryRowContext(ctx, `SELECT `+identityCols+` FROM directory_identity WHERE subject = ?`, subject))
	if errors.Is(err, sql.ErrNoRows) {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(subject)
	}
	return m, err
}

func dropOpenInvites(ctx context.Context, tx *sql.Tx, subject string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM directory_invite WHERE subject = ? AND redeemed_at IS NULL`, subject)
	return err
}

// ---- directory.Store ------------------------------------------------------

// PutIdentity implements directory.Store.
func (s *Store) PutIdentity(ctx context.Context, m directory.ManagedIdentity) error {
	return s.run(ctx, "put identity", func(tx *sql.Tx) error { return putIdentity(ctx, tx, m) })
}

// GetIdentity implements directory.Store.
func (s *Store) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	var out directory.ManagedIdentity
	err := s.run(ctx, "get identity", func(tx *sql.Tx) error {
		var err error
		out, err = getIdentity(ctx, tx, subject)
		return err
	})
	return out, err
}

// ListIdentities implements directory.Store.
func (s *Store) ListIdentities(ctx context.Context) ([]directory.ManagedIdentity, error) {
	out := []directory.ManagedIdentity{}
	err := s.run(ctx, "list identities", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+identityCols+` FROM directory_identity ORDER BY created_at, subject`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := scanIdentity(rows)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeIdentity implements directory.Store.
func (s *Store) RevokeIdentity(ctx context.Context, subject string, now time.Time) (directory.ManagedIdentity, error) {
	var out directory.ManagedIdentity
	err := s.run(ctx, "revoke identity", func(tx *sql.Tx) error {
		cur, err := getIdentity(ctx, tx, subject)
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
	return s.run(ctx, "put invite", func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM directory_invite WHERE code_hash = ?`, hash).Scan(&exists)
		if err == nil {
			return domain.New(domain.CodeDuplicate, "invite code already exists")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var cur *directory.ManagedIdentity
		m, err := getIdentity(ctx, tx, inv.Subject)
		switch {
		case err == nil:
			cur = &m
		case !domain.HasCode(err, directory.CodeIdentityNotFound):
			return err
		}
		if err := dropOpenInvites(ctx, tx, inv.Subject); err != nil {
			return err
		}
		if err := putIdentity(ctx, tx, directory.PlanInvite(cur, inv, now.UTC().Truncate(time.Microsecond))); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO directory_invite (`+inviteCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			hash, inv.Subject, inv.Name, string(inv.Audience), attrsText(inv.Attributes), inv.CreatedBy, ns(inv.CreatedAt), ns(inv.ExpiresAt), nsp(inv.RedeemedAt))
		return err
	})
}

// RedeemInvite implements directory.Store.
func (s *Store) RedeemInvite(ctx context.Context, code, name string, now time.Time) (directory.ManagedIdentity, error) {
	var out directory.ManagedIdentity
	hash := directory.HashInviteCode(code)
	err := s.run(ctx, "redeem invite", func(tx *sql.Tx) error {
		inv, err := scanInvite(tx.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM directory_invite WHERE code_hash = ?`, hash))
		if errors.Is(err, sql.ErrNoRows) {
			return directory.InviteNotFound()
		}
		if err != nil {
			return err
		}
		cur, err := getIdentity(ctx, tx, inv.Subject)
		if err != nil {
			return err
		}
		inv, out, err = directory.PlanRedeem(inv, cur, name, now.UTC().Truncate(time.Microsecond))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE directory_invite SET redeemed_at = ? WHERE code_hash = ?`, nsp(inv.RedeemedAt), hash); err != nil {
			return err
		}
		return putIdentity(ctx, tx, out)
	})
	return out, err
}

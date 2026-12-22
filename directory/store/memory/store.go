// Package memory is the directory's in-memory Store: the identities and
// the invites (keyed by the code's hash) in maps under one lock. It models
// the failure modes a real store has (a done context, the store down, one
// call failing), so the edge's tests can provoke them.
package memory

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// Operations FailNext names: the Store methods' Go names.
const (
	OpPutIdentity    = "PutIdentity"
	OpGetIdentity    = "GetIdentity"
	OpListIdentities = "ListIdentities"
	OpRevokeIdentity = "RevokeIdentity"
	OpPutInvite      = "PutInvite"
	OpRedeemInvite   = "RedeemInvite"
)

// Store is the in-memory directory. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	idents      map[string]directory.ManagedIdentity
	invites     map[string]directory.Invite // by directory.HashInviteCode; Code is never kept
	unavailable bool
	failNext    map[string]error
}

var _ directory.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{idents: map[string]directory.ManagedIdentity{}, invites: map[string]directory.Invite{}, failNext: map[string]error{}}
}

// Unavailable makes every call fail as unavailable (true) or work again
// (false).
func (s *Store) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unavailable = down
}

// FailNext makes the next call of op (an Op constant) fail once with err,
// applying nothing; a nil err fails it as unavailable.
func (s *Store) FailNext(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = domain.Unavailable("directory store unavailable: "+op+" (injected)", nil)
	}
	s.failNext[op] = err
}

// check refuses a done context, a store that is down, and a call FailNext
// set to fail. Called with s.mu held.
func (s *Store) check(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("directory store unavailable: the caller's context is done", err)
	}
	if s.unavailable {
		return domain.Unavailable("directory store unavailable", nil)
	}
	if err, ok := s.failNext[op]; ok {
		delete(s.failNext, op)
		return err
	}
	return nil
}

// attrs is a deep copy with empty as nil, which is what every store returns.
func attrs(a map[string]string) map[string]string {
	if len(a) == 0 {
		return nil
	}
	return maps.Clone(a)
}

func copyIdentity(m directory.ManagedIdentity) directory.ManagedIdentity {
	m.Attributes = attrs(m.Attributes)
	m.CreatedAt = m.CreatedAt.UTC().Truncate(time.Microsecond)
	m.InvitedAt = m.InvitedAt.UTC().Truncate(time.Microsecond)
	m.RevokedAt = utcPtr(m.RevokedAt)
	m.RedeemedAt = utcPtr(m.RedeemedAt)
	m.InviteExpiresAt = utcPtr(m.InviteExpiresAt)
	return m
}

func copyInvite(i directory.Invite) directory.Invite {
	i.Attributes = attrs(i.Attributes)
	i.CreatedAt = i.CreatedAt.UTC().Truncate(time.Microsecond)
	i.ExpiresAt = i.ExpiresAt.UTC().Truncate(time.Microsecond)
	i.RedeemedAt = utcPtr(i.RedeemedAt)
	return i
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}

// PutIdentity implements directory.Store.
func (s *Store) PutIdentity(ctx context.Context, m directory.ManagedIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutIdentity); err != nil {
		return err
	}
	s.idents[m.Subject] = copyIdentity(m)
	return nil
}

// GetIdentity implements directory.Store.
func (s *Store) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetIdentity); err != nil {
		return directory.ManagedIdentity{}, err
	}
	m, ok := s.idents[subject]
	if !ok {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(subject)
	}
	return copyIdentity(m), nil
}

// ListIdentities implements directory.Store.
func (s *Store) ListIdentities(ctx context.Context) ([]directory.ManagedIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListIdentities); err != nil {
		return nil, err
	}
	out := make([]directory.ManagedIdentity, 0, len(s.idents))
	for _, m := range s.idents {
		out = append(out, copyIdentity(m))
	}
	slices.SortFunc(out, func(a, b directory.ManagedIdentity) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Subject, b.Subject)
	})
	return out, nil
}

// RevokeIdentity implements directory.Store.
func (s *Store) RevokeIdentity(ctx context.Context, subject string, now time.Time) (directory.ManagedIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpRevokeIdentity); err != nil {
		return directory.ManagedIdentity{}, err
	}
	cur, ok := s.idents[subject]
	if !ok {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(subject)
	}
	m, err := directory.PlanRevoke(cur, now.UTC().Truncate(time.Microsecond))
	if err != nil {
		return directory.ManagedIdentity{}, err
	}
	s.dropOpenInvites(subject)
	s.idents[subject] = copyIdentity(m)
	return copyIdentity(m), nil
}

// dropOpenInvites deletes the subject's unredeemed invites; caller holds the lock.
func (s *Store) dropOpenInvites(subject string) {
	for key, inv := range s.invites {
		if inv.Subject == subject && inv.RedeemedAt == nil {
			delete(s.invites, key)
		}
	}
}

// PutInvite implements directory.Store.
func (s *Store) PutInvite(ctx context.Context, inv directory.Invite, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutInvite); err != nil {
		return err
	}
	key := directory.HashInviteCode(inv.Code)
	if _, ok := s.invites[key]; ok {
		return domain.New(domain.CodeDuplicate, "invite code already exists")
	}
	var cur *directory.ManagedIdentity
	if m, ok := s.idents[inv.Subject]; ok {
		cur = &m
	}
	s.dropOpenInvites(inv.Subject)
	s.idents[inv.Subject] = copyIdentity(directory.PlanInvite(cur, inv, now.UTC().Truncate(time.Microsecond)))
	stored := copyInvite(inv)
	stored.Code = "" // only the hash (the key) is kept
	s.invites[key] = stored
	return nil
}

// RedeemInvite implements directory.Store.
func (s *Store) RedeemInvite(ctx context.Context, code, name string, now time.Time) (directory.ManagedIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpRedeemInvite); err != nil {
		return directory.ManagedIdentity{}, err
	}
	key := directory.HashInviteCode(code)
	inv, ok := s.invites[key]
	if !ok {
		return directory.ManagedIdentity{}, directory.InviteNotFound()
	}
	cur, ok := s.idents[inv.Subject]
	if !ok {
		return directory.ManagedIdentity{}, directory.IdentityNotFound(inv.Subject)
	}
	inv, m, err := directory.PlanRedeem(inv, cur, name, now.UTC().Truncate(time.Microsecond))
	if err != nil {
		return directory.ManagedIdentity{}, err
	}
	s.invites[key] = copyInvite(inv)
	s.idents[m.Subject] = copyIdentity(m)
	return copyIdentity(m), nil
}

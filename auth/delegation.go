package auth

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// Delegation is authentication's (docs/2026-10-04-design-access.md §4 "Decided" 2): a
// service acting for a person presents its own credentials and names the
// person in HeaderOnBehalfOf; Delegation, a wrapper around the chain (not
// an authenticator: it judges the authenticated caller, not a credential),
// turns the two into ONE identity, the person's, carrying who really called as its Actor
// (domain.Delegated). The kernel stamps that identity as the sender (the
// actor as posted_by) and knows nothing else about delegation: no use case
// or route takes an `as`.

// HeaderOnBehalfOf names the subject a service acts for: one this
// deployment can resolve to an identity (SubjectResolver).
const HeaderOnBehalfOf = "X-Arbor-On-Behalf-Of"

// SubjectResolver resolves a subject this deployment knows to its identity
// (its audience, scopes and attributes); ok is false for a subject it does
// not know.
type SubjectResolver interface {
	ResolveSubject(ctx context.Context, subject string) (id domain.Identity, ok bool, err error)
}

// SessionFinder is the session listing a resolver reads participants from
// (domain.Sessions.FindSessions).
type SessionFinder interface {
	FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error)
}

// Subjects is the deployment's resolver: a managed identity (Identities,
// when the node runs them; a revoked one is unknown), else a present
// participant of a session of this deployment (the newest; its audience).
type Subjects struct {
	Identities directory.Reader // nil: no managed identities
	Sessions   SessionFinder
}

// ResolveSubject implements SubjectResolver.
func (s Subjects) ResolveSubject(ctx context.Context, subject string) (domain.Identity, bool, error) {
	if s.Identities != nil {
		m, err := s.Identities.GetIdentity(ctx, subject)
		switch {
		case err == nil && !m.Revoked():
			return m.AsIdentity(), true, nil
		case err == nil:
			return domain.Identity{}, false, nil
		case !domain.HasCode(err, directory.CodeIdentityNotFound):
			return domain.Identity{}, false, err
		}
	}
	if s.Sessions == nil {
		return domain.Identity{}, false, nil
	}
	found, err := s.Sessions.FindSessions(ctx, domain.SessionFilter{Participant: subject, Limit: 1})
	if err != nil {
		return domain.Identity{}, false, err
	}
	if len(found) == 0 {
		return domain.Identity{}, false, nil
	}
	p, ok := domain.PresentParticipant(found[0], subject)
	if !ok {
		return domain.Identity{}, false, nil
	}
	return domain.Identity{Subject: p.Subject, Audience: p.Audience}, true, nil
}

// Delegation wraps the chain: Next authenticates the caller itself; when
// the request names a subject in HeaderOnBehalfOf (the edge reads the
// header into onBehalfOf), the caller must be a service (the reserved service
// audience), or an operator on a development node (Dev: what `as=` allowed
// before), judged with its scopes as Scopes resolves them; the subject must
// resolve (Subjects). The result is the person's identity, its scopes left
// to the edge's authorizer as for any caller, carrying the caller as its
// Actor. A request that names nobody is Next's alone.
type Delegation struct {
	Next     domain.Authenticator
	Scopes   ScopeResolver // the edge's authorizer: who is an operator; nil = the credential's own scopes
	Subjects SubjectResolver
	Dev      bool
}

// Authenticate authenticates c through Next and, when onBehalfOf names a
// subject ("" names none), judges the caller acting for it.
func (d Delegation) Authenticate(ctx context.Context, c domain.Credential, onBehalfOf string) (domain.Identity, bool, error) {
	id, handled, err := d.Next.Authenticate(ctx, c)
	subject := onBehalfOf
	if err != nil || subject == "" {
		return id, handled, err
	}
	if !handled {
		return domain.Identity{}, true, domain.Unauthenticated("acting on behalf of someone needs the caller's own credentials")
	}
	return Delegate(ctx, Authorize(id, d.Scopes), subject, d.Subjects, d.Dev)
}

// Delegate is the rule, for the authenticator and an in-process caller that
// takes a subject from outside: caller (with its scopes) acting for
// subject. A service may, always; an operator only on a development node;
// anyone else is auth.forbidden. An unknown subject is req.invalid.
func Delegate(ctx context.Context, caller domain.Identity, subject string, subjects SubjectResolver, dev bool) (domain.Identity, bool, error) {
	switch domain.KindOf(caller, false) {
	case domain.CallerService:
	case domain.CallerOperator:
		if !dev {
			return domain.Identity{}, true, domain.Forbidden("an operator acts on behalf of someone only on a node in development mode (--dev); a service identity may always")
		}
	default:
		return domain.Identity{}, true, domain.Forbidden("only a service identity (or an operator in development mode) may act on behalf of someone")
	}
	if subjects == nil {
		return domain.Identity{}, true, domain.Invalid("this node resolves no subjects", domain.FieldDetail(HeaderOnBehalfOf, "unknown_subject", "no subject resolver"))
	}
	person, ok, err := subjects.ResolveSubject(ctx, subject)
	if err != nil {
		return domain.Identity{}, true, err
	}
	if !ok {
		return domain.Identity{}, true, domain.Invalid(fmt.Sprintf("no identity of this deployment has subject %q", subject),
			domain.FieldDetail(HeaderOnBehalfOf, "unknown_subject", "name a managed identity or a participant's subject"))
	}
	if person.Subject == caller.Subject {
		return caller, true, nil // acting for oneself is being oneself
	}
	return domain.Delegated(person, caller), true, nil
}

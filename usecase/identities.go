package usecase

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// Managed identities (model.md §4, tier 2): the admin use cases behind the
// users authenticator. The edge checks the coarse scopes (admin:read to
// list, identities:write, which admin:write implies, to invite, revoke and
// reissue); these record who acted, and hold an identities:write holder
// that lacks admin:write to the identities whose scopes it holds itself
// (domain.MayHandOut over handedOut).

// AudienceScopes is what an audience holds by the deployment's table
// (auth.ScopeTable): the scopes an identity of it is given beyond its
// scopes attribute.
type AudienceScopes interface {
	Scopes(id domain.Identity) []string
}

// handedOut is the bound check of an identity with audience and
// attributes, handed out by the caller in ctx: its audience's scopes
// (none known with a nil table, which refuses a narrow caller outright)
// and its scopes attribute's must all be the caller's.
func handedOut(ctx context.Context, table AudienceScopes, audience domain.Audience, attributes map[string]string) error {
	caller := domain.IdentityFrom(ctx)
	scopes := directory.AttributeScopes(attributes)
	if table == nil {
		if err := domain.MayHandOut(caller, []string{domain.ScopeAdminWrite}); err != nil {
			return domain.Forbidden("this node cannot tell what an audience holds, so only an admin:write holder hands out identities")
		}
		return nil
	}
	scopes = append(scopes, table.Scopes(domain.Identity{Subject: directory.ManagedSubjectPrefix + "invitee", Audience: audience})...)
	return domain.MayHandOut(caller, scopes)
}

// IdentityTokenMinter mints a managed identity's long-lived token
// (auth.Issuer is one).
type IdentityTokenMinter interface {
	MintIdentityToken(ctx context.Context, m directory.ManagedIdentity) (string, error)
}

// CodeGen makes an invite code: random, at least 128 bits, URL-safe. The
// composition root gives it crypto/rand; tests give a sequence.
type CodeGen func() (string, error)

// BootstrapCreator is the created_by of a bootstrap invite.
const BootstrapCreator = "arbor:bootstrap"

// ListIdentities lists every managed identity, revoked ones included.
type ListIdentities struct {
	Identities directory.Store
}

// Do runs the query.
func (u ListIdentities) Do(ctx context.Context) ([]directory.ManagedIdentity, error) {
	return u.Identities.ListIdentities(ctx)
}

// InviteIdentity mints an invite for a new identity: a pre-assigned subject
// (u_ and a short id), the audience and attributes asked for, created_by
// the caller.
type InviteIdentity struct {
	Identities directory.Store
	Clock      domain.Clock
	IDs        domain.IDGen
	Codes      CodeGen
	Audiences  AudienceScopes // the deployment's table; nil: only admin:write invites
}

// InviteIdentityCmd is what the invite binds; TTL 0 = DefaultInviteTTL.
type InviteIdentityCmd struct {
	Name       string
	Audience   domain.Audience
	Attributes map[string]string
	TTL        time.Duration
}

// Do runs the command.
func (u InviteIdentity) Do(ctx context.Context, cmd InviteIdentityCmd) (directory.Invite, error) {
	caller := domain.IdentityFrom(ctx)
	if cmd.TTL == 0 {
		cmd.TTL = directory.DefaultInviteTTL
	}
	if err := directory.ValidateInvite(cmd.Name, cmd.Audience, cmd.Attributes, cmd.TTL); err != nil {
		return directory.Invite{}, err
	}
	if err := domain.MayAssignAudience(caller, "audience", cmd.Audience); err != nil {
		return directory.Invite{}, err
	}
	if err := handedOut(ctx, u.Audiences, cmd.Audience, cmd.Attributes); err != nil {
		return directory.Invite{}, err
	}
	subject, err := u.freshSubject(ctx)
	if err != nil {
		return directory.Invite{}, err
	}
	return mintInvite(ctx, u.Identities, u.Clock, u.Codes, directory.Invite{
		Subject: subject, Name: strings.TrimSpace(cmd.Name), Audience: cmd.Audience, Attributes: maps.Clone(cmd.Attributes), CreatedBy: caller.Subject,
	}, cmd.TTL)
}

// freshSubject draws subjects until one is unused (a short id may collide).
func (u InviteIdentity) freshSubject(ctx context.Context) (string, error) {
	for range 5 {
		s := directory.ManagedSubject(u.IDs.NewID())
		_, err := u.Identities.GetIdentity(ctx, s)
		if domain.HasCode(err, directory.CodeIdentityNotFound) {
			return s, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", domain.Internal("could not draw an unused identity subject", nil)
}

func mintInvite(ctx context.Context, store directory.Store, clock domain.Clock, codes CodeGen, inv directory.Invite, ttl time.Duration) (directory.Invite, error) {
	code, err := codes()
	if err != nil {
		return directory.Invite{}, domain.Internal("generate invite code", err)
	}
	now := clock.Now()
	inv.Code, inv.CreatedAt, inv.ExpiresAt = code, now, now.Add(ttl)
	if err := store.PutInvite(ctx, inv, now); err != nil {
		return directory.Invite{}, err
	}
	return inv, nil
}

// RedeemInvite consumes an invite (anyone holding the code may) and mints
// the identity's long-lived token.
type RedeemInvite struct {
	Identities directory.Store
	Clock      domain.Clock
	Tokens     IdentityTokenMinter
}

// RedeemInviteCmd is the code and, when the invite left it empty, the
// display name the redeemer picks.
type RedeemInviteCmd struct {
	Code string
	Name string
}

// RedeemInviteResult is the token and the identity it is for.
type RedeemInviteResult struct {
	Token    string
	Identity directory.ManagedIdentity
}

// Do runs the command.
func (u RedeemInvite) Do(ctx context.Context, cmd RedeemInviteCmd) (RedeemInviteResult, error) {
	code := strings.TrimSpace(cmd.Code)
	if code == "" {
		return RedeemInviteResult{}, domain.Invalid("code is required", domain.FieldDetail("code", "required", "the invite's code"))
	}
	name := strings.TrimSpace(cmd.Name)
	if err := directory.ValidateIdentityName(name); err != nil {
		return RedeemInviteResult{}, err
	}
	m, err := u.Identities.RedeemInvite(ctx, code, name, u.Clock.Now())
	if err != nil {
		return RedeemInviteResult{}, err
	}
	tok, err := u.Tokens.MintIdentityToken(ctx, m)
	if err != nil {
		return RedeemInviteResult{}, err
	}
	return RedeemInviteResult{Token: tok, Identity: m}, nil
}

// RevokeIdentity revokes an identity: every token of it stops verifying.
type RevokeIdentity struct {
	Identities directory.Store
	Clock      domain.Clock
	Audiences  AudienceScopes // the deployment's table; nil: only admin:write revokes
}

// Do runs the command.
func (u RevokeIdentity) Do(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	if narrow(ctx) {
		m, err := u.Identities.GetIdentity(ctx, subject)
		if err != nil {
			return directory.ManagedIdentity{}, err
		}
		if err := handedOut(ctx, u.Audiences, m.Audience, m.Attributes); err != nil {
			return directory.ManagedIdentity{}, err
		}
	}
	return u.Identities.RevokeIdentity(ctx, subject, u.Clock.Now())
}

// narrow says the caller in ctx is bound by identities:write
// (domain.MayHandOut applies to it).
func narrow(ctx context.Context) bool {
	return domain.MayHandOut(domain.IdentityFrom(ctx), []string{domain.ScopeAdminWrite}) != nil
}

// ReissueIdentity revokes an identity (when it is not already) and mints a
// fresh invite for the same subject, name, audience and attributes; the
// redeem restores it at the next generation, and the old tokens stay dead.
type ReissueIdentity struct {
	Identities directory.Store
	Clock      domain.Clock
	Codes      CodeGen
	Audiences  AudienceScopes // the deployment's table; nil: only admin:write reissues
}

// ReissueIdentityCmd names the identity; TTL 0 = DefaultInviteTTL.
type ReissueIdentityCmd struct {
	Subject string
	TTL     time.Duration
}

// Do runs the command.
func (u ReissueIdentity) Do(ctx context.Context, cmd ReissueIdentityCmd) (directory.Invite, error) {
	caller := domain.IdentityFrom(ctx)
	if cmd.TTL == 0 {
		cmd.TTL = directory.DefaultInviteTTL
	}
	if cmd.TTL < directory.MinInviteTTL || cmd.TTL > directory.MaxInviteTTL {
		return directory.Invite{}, domain.Invalid("invalid invite", domain.FieldDetail("ttl", "range", "between "+directory.MinInviteTTL.String()+" and "+directory.MaxInviteTTL.String()))
	}
	m, err := u.Identities.GetIdentity(ctx, cmd.Subject)
	if err != nil {
		return directory.Invite{}, err
	}
	if err := handedOut(ctx, u.Audiences, m.Audience, m.Attributes); err != nil {
		return directory.Invite{}, err
	}
	if _, err := u.Identities.RevokeIdentity(ctx, m.Subject, u.Clock.Now()); err != nil && !domain.HasCode(err, directory.CodeIdentityRevoked) {
		return directory.Invite{}, err
	}
	inv, err := mintInvite(ctx, u.Identities, u.Clock, u.Codes, directory.Invite{
		Subject: m.Subject, Name: m.Name, Audience: m.Audience, Attributes: maps.Clone(m.Attributes), CreatedBy: caller.Subject,
	}, cmd.TTL)
	if err != nil {
		// The revoke is committed (it drops the identity's open invites, so
		// it must come first) but there is no invite to redeem: put the row
		// back as it was, so a failure leaves the old state. If this write
		// fails too the identity stays revoked and the retry mints the
		// invite.
		if !m.Revoked() {
			_ = u.Identities.PutIdentity(ctx, m)
		}
		return directory.Invite{}, err
	}
	return inv, nil
}

// Bootstrap mints the setup invite (model.md §4 "Bootstrap"): the first
// admin, an employee with admin:write (attributes bootstrap=true,
// scopes="admin:write sessions:read_all": an operator whatever the
// deployment lists as operator audiences), for BootstrapInviteTTL. Unless
// forced (`arbor admin bootstrap`, the admin lost) it mints nothing when
// any identity exists.
type Bootstrap struct {
	Identities directory.Store
	Clock      domain.Clock
	IDs        domain.IDGen
	Codes      CodeGen
}

// Do runs the command; minted is false when there was nothing to do.
func (u Bootstrap) Do(ctx context.Context, force bool) (inv directory.Invite, minted bool, err error) {
	if !force {
		all, err := u.Identities.ListIdentities(ctx)
		if err != nil {
			return directory.Invite{}, false, err
		}
		if len(all) > 0 {
			return directory.Invite{}, false, nil
		}
	}
	subject, err := InviteIdentity{Identities: u.Identities, IDs: u.IDs}.freshSubject(ctx)
	if err != nil {
		return directory.Invite{}, false, err
	}
	inv, err = mintInvite(ctx, u.Identities, u.Clock, u.Codes, directory.Invite{
		Subject: subject, Audience: domain.AudienceEmployee, CreatedBy: BootstrapCreator,
		Attributes: map[string]string{directory.AttrBootstrap: "true", directory.AttrScopes: domain.ScopeAdminWrite + " " + domain.ScopeSessionsReadAll},
	}, directory.BootstrapInviteTTL)
	return inv, err == nil, err
}

// WhoAmI is the caller's managed identity row, when the caller is one; nil
// (no error) for every other caller and on a node without managed
// identities (Identities nil).
type WhoAmI struct {
	Identities directory.Reader
}

// Do runs the query.
func (u WhoAmI) Do(ctx context.Context) (*directory.ManagedIdentity, error) {
	id := domain.IdentityFrom(ctx)
	if u.Identities == nil || id.IsAnonymous() || !strings.HasPrefix(id.Subject, directory.ManagedSubjectPrefix) {
		return nil, nil
	}
	m, err := u.Identities.GetIdentity(ctx, id.Subject)
	if domain.HasCode(err, directory.CodeIdentityNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Capabilities answers what this node offers; the composition root computes
// it once from the node's config.
type Capabilities struct {
	Offered domain.Capabilities
}

// Do runs the query. Anyone may ask: it names features, nothing more.
func (u Capabilities) Do(context.Context) domain.Capabilities {
	out := u.Offered
	out.Features = append([]domain.Capability(nil), u.Offered.Features...)
	out.Auth.Chain = append([]string(nil), u.Offered.Auth.Chain...)
	out.Auth.Tiers = append([]string(nil), u.Offered.Auth.Tiers...)
	out.Auth.Audiences = append([]domain.Audience(nil), u.Offered.Auth.Audiences...)
	return out
}

// Package directory is who may sign in (model.md §4, tier 2): the managed
// identities and their invites. It is the edge's, not the kernel's: what
// reads it is authentication (the users authenticator's revocation check,
// the delegation authenticator's subject lookup) and the operator's
// identity routes. The kernel keeps only the principal it stamps on
// messages. The directory brings its own storage (Store; store/memory,
// store/sqlite and store/postgres beside the node's tables, on the node's
// handle), as a resource module does.
package directory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// Managed identities (model.md §4 "Managed identities, invites, bootstrap,
// and the four auth tiers", tier 2): Arbor is not an IdP. An admin mints an
// invite (a one-time code with a TTL bound to an audience and attributes);
// whoever redeems it picks a display name and receives a long-lived token
// Arbor issued. The identity row holds no secret; the tokens it was given
// carry its subject and its generation, and stop verifying when the row is
// revoked or reissued. All of it is the `users` authenticator's: a node
// whose chain does not name it has none of it.

// Codes of the managed identity surface.
const (
	CodeInviteNotFound   = "not_found.invite"
	CodeInviteRedeemed   = "conflict.invite_redeemed"
	CodeInviteExpired    = "auth.invite_expired"
	CodeIdentityNotFound = "not_found.identity"
	CodeIdentityRevoked  = "conflict.identity_revoked"
	CodeUsersUnavailable = "unavailable.users"
)

// Invite and identity bounds.
const (
	DefaultInviteTTL   = 24 * time.Hour
	BootstrapInviteTTL = 10 * time.Minute
	MinInviteTTL       = time.Minute
	MaxInviteTTL       = 30 * 24 * time.Hour
	MaxIdentityName    = domain.MaxDisplayName
	MaxAttributes      = 32
	MaxAttributeValue  = 256
	// AttrScopes is the one attribute Arbor reads: extra coarse scopes the
	// identity holds beyond its audience's, space-separated (OAuth style).
	// The bootstrap admin is an employee with "admin:write" here.
	AttrScopes = "scopes"
	// AttrBootstrap marks the identity a bootstrap invite created.
	AttrBootstrap = "bootstrap"
	// ManagedSubjectPrefix starts every managed identity's subject.
	ManagedSubjectPrefix = "u_"
)

// ManagedIdentity is one identity row. It exists from the invite on
// (InvitedAt set, RedeemedAt nil: pending); a redeem sets RedeemedAt and
// bumps Generation, which every token minted for it carries, so a reissue's
// redeem retires the tokens of the one before. RevokedAt set: no token of it
// verifies.
type ManagedIdentity struct {
	Subject    string
	Name       string
	Audience   domain.Audience
	Attributes map[string]string
	CreatedBy  string
	CreatedAt  time.Time
	RevokedAt  *time.Time
	InvitedAt  time.Time
	RedeemedAt *time.Time
	Generation int
	// InviteExpiresAt is when the identity's open invite lapses (its
	// newest invite's ExpiresAt, PlanInvite); nil once it is redeemed or
	// revoked, and for a row no invite made.
	InviteExpiresAt *time.Time
}

// Revoked reports whether the identity's tokens are refused.
func (m ManagedIdentity) Revoked() bool { return m.RevokedAt != nil }

// Scopes are the coarse scopes the identity's attributes grant
// (AttrScopes); its audience's come from the authorizer.
func (m ManagedIdentity) Scopes() []string { return AttributeScopes(m.Attributes) }

// AsIdentity is the caller this identity is at the edge: its subject,
// audience, display name (Identity.Name), attribute scopes and attributes, each stored string split into
// its values (domain.AttributeValues: "rpg-dm, players" is two), so a role
// admits on any of them (docs/2026-11-11-design-identity.md §5). The row keeps its
// strings; nil when it has no attributes.
func (m ManagedIdentity) AsIdentity() domain.Identity {
	var attrs map[string][]string
	if len(m.Attributes) > 0 {
		attrs = make(map[string][]string, len(m.Attributes))
		for k, v := range m.Attributes {
			attrs[k] = domain.AttributeValues(v)
		}
	}
	return domain.Identity{Subject: m.Subject, Audience: m.Audience, Name: m.Name, Scopes: m.Scopes(), Attributes: attrs}
}

// HashInviteCode is how an invite code is kept: a store never holds the code
// in clear, only this hash (the one rule, as HashCallToken is for tokens).
func HashInviteCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// Invite is a one-time code bound to a pre-assigned subject, an audience and
// attributes. Code is random (≥ 128 bits, URL-safe); a store keeps only
// HashInviteCode(Code), so it is the key by its hash and never read back.
type Invite struct {
	Code       string
	Subject    string
	Name       string // "" = the redeemer picks it
	Audience   domain.Audience
	Attributes map[string]string
	CreatedBy  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RedeemedAt *time.Time
}

// Store is the directory's storage: the managed identities and their
// invites (tables directory_identity and directory_invite). Every method is
// atomic; a done context is refused as unavailable and changes nothing.
//
//   - PutIdentity upserts a row by subject, stored as given.
//   - GetIdentity reads one (not_found.identity).
//   - ListIdentities is every row, revoked ones included, by CreatedAt then
//     Subject; empty (not an error) when there are none.
//   - RevokeIdentity sets RevokedAt (PlanRevoke: not_found.identity,
//     conflict.identity_revoked when it already is) and deletes the
//     subject's unredeemed invites.
//   - PutInvite stores an invite and creates its identity row when there is
//     none, or marks the existing one invited again (PlanInvite); the
//     subject's other unredeemed invites are deleted, so an identity has at
//     most one live invite. A code already stored is conflict.duplicate.
//     The store keeps HashInviteCode(Code), never the code.
//   - RedeemInvite consumes an invite once (PlanRedeem) and returns the
//     identity as it now is; of concurrent redeems of one code exactly one
//     succeeds and the rest are conflict.invite_redeemed.
type Store interface {
	Reader
	PutIdentity(ctx context.Context, m ManagedIdentity) error
	ListIdentities(ctx context.Context) ([]ManagedIdentity, error)
	RevokeIdentity(ctx context.Context, subject string, now time.Time) (ManagedIdentity, error)
	PutInvite(ctx context.Context, inv Invite, now time.Time) error
	RedeemInvite(ctx context.Context, code, name string, now time.Time) (ManagedIdentity, error)
}

// Reader is what the users authenticator holds: one read per request
// carrying a managed identity's token (the revocation check).
type Reader interface {
	GetIdentity(ctx context.Context, subject string) (ManagedIdentity, error)
}

// IdentityNotFound is not_found.identity.
func IdentityNotFound(subject string) error {
	return domain.New(CodeIdentityNotFound, fmt.Sprintf("identity %q not found", subject))
}

// InviteNotFound is not_found.invite; the code is never echoed.
func InviteNotFound() error {
	return domain.New(CodeInviteNotFound, "no such invite (it may have been replaced by a newer one, or revoked)")
}

// PlanInvite is the identity row a PutInvite leaves: a new pending row from
// the invite, or the existing row marked invited at now (its name, audience
// and attributes follow the invite when the invite names them).
func PlanInvite(cur *ManagedIdentity, inv Invite, now time.Time) ManagedIdentity {
	lapses := inv.ExpiresAt
	if cur == nil {
		return ManagedIdentity{
			Subject: inv.Subject, Name: inv.Name, Audience: inv.Audience, Attributes: maps.Clone(inv.Attributes),
			CreatedBy: inv.CreatedBy, CreatedAt: now, InvitedAt: now, InviteExpiresAt: &lapses,
		}
	}
	m := *cur
	m.InvitedAt, m.InviteExpiresAt = now, &lapses
	if inv.Name != "" {
		m.Name = inv.Name
	}
	m.Audience = inv.Audience
	m.Attributes = maps.Clone(inv.Attributes)
	return m
}

// PlanRedeem is the store's redeem rule: an invite redeemed is
// conflict.invite_redeemed, one past ExpiresAt is auth.invite_expired; the
// identity takes the invite's name, or name when the invite left it empty,
// or the name it already had (req.invalid.params when all are empty), the
// invite's audience and
// attributes, RedeemedAt now, RevokedAt and InviteExpiresAt cleared and the
// next generation.
func PlanRedeem(inv Invite, cur ManagedIdentity, name string, now time.Time) (Invite, ManagedIdentity, error) {
	if inv.RedeemedAt != nil {
		return Invite{}, ManagedIdentity{}, domain.Conflict(CodeInviteRedeemed, "this invite has already been used").WithRetryable(false)
	}
	if !now.Before(inv.ExpiresAt) {
		return Invite{}, ManagedIdentity{}, domain.New(CodeInviteExpired, "this invite has expired; ask for a new one")
	}
	name = strings.TrimSpace(name)
	if inv.Name != "" {
		name = inv.Name
	} else if name == "" {
		name = cur.Name // a reissue's redeem keeps the name it had
	}
	if name == "" {
		return Invite{}, ManagedIdentity{}, domain.Invalid("a display name is required", domain.FieldDetail("name", "required", "pick a display name"))
	}
	if err := ValidateIdentityName(name); err != nil {
		return Invite{}, ManagedIdentity{}, err
	}
	t := now
	inv.RedeemedAt = &t
	m := cur
	m.Name = name
	m.Audience = inv.Audience
	m.Attributes = maps.Clone(inv.Attributes)
	m.RedeemedAt = &t
	m.RevokedAt = nil
	m.InviteExpiresAt = nil
	m.Generation = cur.Generation + 1
	return inv, m, nil
}

// PlanRevoke is the store's revoke rule: a revoked identity is
// conflict.identity_revoked; otherwise RevokedAt is now.
func PlanRevoke(cur ManagedIdentity, now time.Time) (ManagedIdentity, error) {
	if cur.RevokedAt != nil {
		return ManagedIdentity{}, domain.Conflict(CodeIdentityRevoked, "identity "+cur.Subject+" is already revoked").WithRetryable(false)
	}
	t := now
	cur.RevokedAt = &t
	cur.InviteExpiresAt = nil // the revoke drops its open invites
	return cur, nil
}

// ValidateIdentityName checks a display name: at most MaxIdentityName
// characters, no control characters.
func ValidateIdentityName(name string) error {
	if domain.ValidDisplayName(name) {
		return nil
	}
	if utf8.RuneCountInString(name) > MaxIdentityName {
		return domain.Invalid("display name too long", domain.FieldDetail("name", "max_length", fmt.Sprintf("at most %d characters", MaxIdentityName)))
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return domain.Invalid("display name has control characters", domain.FieldDetail("name", "format", "no control characters"))
	}
	return nil
}

// ValidateInvite checks what an admin asks an invite to bind: an optional
// name, an audience (any well-formed one but anonymous; MayAssignAudience
// is the caller-dependent rule for service), attributes (keys
// ^[a-z][a-z0-9_.-]{0,63}$, values ≤ MaxAttributeValue, ≤ MaxAttributes,
// AttrScopes only known coarse scopes) and a TTL in [MinInviteTTL,
// MaxInviteTTL].
func ValidateInvite(name string, audience domain.Audience, attributes map[string]string, ttl time.Duration) error {
	var details []domain.Detail
	if err := ValidateIdentityName(strings.TrimSpace(name)); err != nil {
		details = append(details, domain.As(err).Details...)
	}
	switch {
	case audience == "":
		details = append(details, domain.FieldDetail("audience", "required", "an invite binds an audience"))
	case audience == domain.AudienceAnonymous:
		details = append(details, domain.FieldDetail("audience", "reserved", "an invite never binds the anonymous audience"))
	default:
		if d := domain.AudienceDetail("audience", audience); d != nil {
			details = append(details, *d)
		}
	}
	if len(attributes) > MaxAttributes {
		details = append(details, domain.FieldDetail("attributes", "max_items", fmt.Sprintf("at most %d attributes", MaxAttributes)))
	}
	for _, k := range slices.Sorted(maps.Keys(attributes)) {
		v := attributes[k]
		if !domain.ValidAttributeKey(k) {
			details = append(details, domain.FieldDetail("attributes."+k, "format", "keys are ^[a-z][a-z0-9_.-]{0,63}$"))
		}
		if len(v) > MaxAttributeValue {
			details = append(details, domain.FieldDetail("attributes."+k, "max_length", fmt.Sprintf("at most %d bytes", MaxAttributeValue)))
		}
		if k == AttrScopes {
			for _, s := range strings.Fields(v) {
				if !slices.Contains(domain.CoarseScopes(), s) {
					details = append(details, domain.FieldDetail("attributes.scopes", "enum", fmt.Sprintf("unknown scope %q", s)))
				}
			}
		}
	}
	if ttl < MinInviteTTL || ttl > MaxInviteTTL {
		details = append(details, domain.FieldDetail("ttl", "range", fmt.Sprintf("between %s and %s", MinInviteTTL, MaxInviteTTL)))
	}
	if len(details) > 0 {
		return domain.Invalid("invalid invite", details...)
	}
	return nil
}

// AttributeScopes reads AttrScopes: the known coarse scopes it lists, sorted.
func AttributeScopes(attributes map[string]string) []string {
	var out []string
	for _, s := range strings.Fields(attributes[AttrScopes]) {
		if slices.Contains(domain.CoarseScopes(), s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// ManagedSubject builds a subject from a fresh id: ManagedSubjectPrefix and
// up to 16 of the id's letters and digits.
func ManagedSubject(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if b.Len() == 16 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return ManagedSubjectPrefix + b.String()
}

// InviteURL is where an invite is redeemed: the join page of the operator
// console at console (its full URL, e.g. "https://h:8080/ui/"; the
// edge knows where the console is mounted, domain does not).
func InviteURL(console, code string) string {
	return strings.TrimRight(console, "/") + "/join?code=" + url.QueryEscape(code)
}

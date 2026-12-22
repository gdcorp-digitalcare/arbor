package domain

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
)

// Audience classifies who a caller is: the authenticator's vocabulary
// (model.md §4 "Audiences are the authenticator's vocabulary; roles are the
// app's"). The set is open: any id matching ^[a-z][a-z0-9_-]{0,31}$
// (ValidAudience) that a deployment's authenticator produces and its
// settings name ("customer", "dm", "player", ...). Two are reserved because
// core behaviour hangs on them: anonymous (a minted session token, or no
// credentials) and service (the platform's own machinery). Nothing in core
// branches on any other audience string: what a caller may do comes from
// its scopes (the authorizer maps an audience to scopes, from deployment
// config) and from grants and role admission on the session.
type Audience string

const (
	// AudienceAnonymous is reserved: a caller with no credentials, or a
	// minted session token. It is never granted operator scopes.
	AudienceAnonymous Audience = "anonymous"
	// AudienceService is reserved: the platform's own machinery (the node
	// building apps, arbor run, an application's backend). An invite or a
	// participant may name it only when the caller is itself a service or
	// holds admin:write (MayAssignAudience).
	AudienceService Audience = "service"
	// AudienceAuthenticated is reserved: any signed-in caller, whatever
	// its audience (anyone who is not anonymous). Only an admit names it
	// (the configuration's role map, Admit.Matches); no authenticator
	// produces it and no participant carries it.
	AudienceAuthenticated Audience = "authenticated"
	// AudienceCustomer and AudienceEmployee are conventional names, nothing
	// more: the default scope table (auth.DefaultScopes) maps them, the
	// default operator audiences list employee, and a few defaults use them
	// (an app with no settings admits employee; the bootstrap admin is an
	// employee). Core never checks them.
	AudienceCustomer Audience = "customer"
	AudienceEmployee Audience = "employee"
)

var audienceFormat = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidAudience reports whether a is a well-formed audience id.
func ValidAudience(a Audience) bool { return audienceFormat.MatchString(string(a)) }

// Reserved reports whether a is one of the three platform-reserved
// audiences.
func (a Audience) Reserved() bool {
	return a == AudienceAnonymous || a == AudienceService || a == AudienceAuthenticated
}

// AudienceDetail is the validation detail for a malformed audience at
// field, or nil when a is well formed.
func AudienceDetail(field string, a Audience) *Detail {
	if ValidAudience(a) {
		return nil
	}
	d := FieldDetail(field, "format.audience", fmt.Sprintf("audience %q: lower-case letters, digits, _ and -, starting with a letter, at most 32 bytes", a))
	return &d
}

// MayAssignAudience is the rule for a caller naming someone else's audience
// (an invite's, an invited participant's): it must be well formed, and the
// reserved service audience is the caller's to hand out only when the
// caller is itself a service or holds admin:write. anonymous is allowed
// here (an invited participant may be anonymous); an identity invite
// refuses it separately (ValidateInvite).
func MayAssignAudience(caller Identity, field string, a Audience) error {
	if d := AudienceDetail(field, a); d != nil {
		return Invalid("malformed audience", *d)
	}
	if a == AudienceAuthenticated {
		return Invalid("authenticated is no one's audience", FieldDetail(field, "reserved", "authenticated is reserved for a role map's admit: any signed-in caller; name the invitee's own audience"))
	}
	if a == AudienceService && caller.Audience != AudienceService && !caller.HasScope(ScopeAdminWrite) {
		return Forbidden("only a service or an admin:write holder may hand out the service audience")
	}
	return nil
}

// MayHandOut is the bound of identities:write: a caller that holds it but
// not admin:write may hand out (invite, reissue, revoke) only an identity
// whose scopes, its audience's and its scopes attribute's, it holds
// itself; auth.forbidden names what it lacks. An admin:write holder hands
// out anything, and a caller holding neither is the route table's to
// refuse, never this rule's.
func MayHandOut(caller Identity, scopes []string) error {
	if caller.HasScope(ScopeAdminWrite) || !caller.HasScope(ScopeIdentitiesWrite) {
		return nil
	}
	var lack []string
	for _, s := range scopes {
		if !caller.Holds(s) && !slices.Contains(lack, s) {
			lack = append(lack, s)
		}
	}
	if len(lack) > 0 {
		return Forbidden("an identities:write holder hands out only the scopes it holds; it lacks " + strings.Join(lack, ", "))
	}
	return nil
}

// Identity is the authenticated caller. The protocol layer builds it from
// credentials and maps Subject to coarse Scopes; use cases only apply
// fine-grained rules against it.
type Identity struct {
	Subject  string
	Audience Audience
	Scopes   []string
	// Attributes are what the authenticator exposed about the caller beyond
	// its audience (a managed identity's attributes, later an OIDC
	// provider's mapped claims), each with its values (a caller's groups);
	// nil for most callers. A role's admit matches one of an attribute's
	// values, compared whole (Admit.Matches).
	Attributes map[string][]string
	// Partition is the token's partition claim (docs/2026-10-04-design-access.md §6
	// "The partition claim"): the one partition the caller stands in, ""
	// for none. A BFF decides it once when it mints the token
	// (auth.InPartition); the authenticator reads it off the token and
	// never invents one. It narrows, never widens: StandsIn is the rule,
	// for an operator's token as for anyone's.
	Partition string
	// Name is the caller's display name (an outside token's name claim, a
	// development token's, a managed identity's row): for display only, no
	// rule reads it. "" for none. A participant row takes it when the open
	// or the self-join names none (docs/2026-11-11-design-identity.md §4.6).
	Name string
	// Issuer is the URL of the outside issuer that vouched for the
	// identity (docs/2026-11-11-design-identity.md §4.4); "" for the node's own
	// callers. An identity with an Issuer holds the session scopes at most
	// (auth.ScopeTable) and never opens an operator route (httpapi's
	// admit).
	Issuer string
	// Apps are the apps the token's audience names, the audience claim:
	// the identity stands at those apps and no other (InApp). Nil for the
	// node's own callers, which stand at every app.
	Apps []string
	// Actor is who really called when the identity was delegated
	// (Delegated: a service acting for this person, docs/2026-10-04-design-access.md
	// §4 "Decided" 2); nil when the caller is the person. The kernel stamps
	// it with what the person posts (posted_by) and knows nothing else
	// about delegation.
	Actor *IdentityRef
	// Internal says the identity is Arbor's own machinery acting in
	// process (ServiceIdentity: the node building its apps, the evals
	// module's host, arbor run; ScheduleIdentity: a schedule's firing):
	// the one kind of caller, beside an operator on a development node,
	// that reaches an internal actor (docs/2026-11-06-design-exposure.md D3;
	// Caller.ReachesInternal). Only a constructor in this package sets it;
	// no credential carries it, so a service calling through the API (an
	// application's backend, arbor:node's calls) is outside whatever its
	// audience. Never persisted.
	Internal bool
	// Ext is opaque typed data for middleware on the other side (an
	// outbound interceptor that knows the type: what a tool call needs to
	// reach a downstream system as this person). The kernel never reads it,
	// and it is never persisted, logged or exported: what is stored with a
	// message is the principal (IdentityRef). Read it with ExtOf.
	Ext []Ext
}

// IdentityRef is an identity as it is stored with what it sends: the
// subject and the audience (never its scopes, attributes or extension).
type IdentityRef struct {
	Subject  string   `json:"subject"`
	Audience Audience `json:"audience,omitempty"`
}

// Ext is one entry of an identity's extension (Identity.Ext): Type names
// what Data is, for the middleware that knows it to cast. It does not
// serialize, format or log its data: a slip that marshals or prints an
// identity shows the type only.
type Ext struct {
	Type string
	Data any
}

// MarshalJSON writes the type only.
func (e Ext) MarshalJSON() ([]byte, error) { return []byte(fmt.Sprintf(`{"type":%q}`, e.Type)), nil }

// String is the type only.
func (e Ext) String() string { return "ext(" + e.Type + ")" }

// GoString is the type only.
func (e Ext) GoString() string { return e.String() }

// Format prints the type only, whatever the verb.
func (e Ext) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(e.String())) }

// LogValue logs the type only.
func (e Ext) LogValue() slog.Value { return slog.StringValue(e.String()) }

// ExtOf is the data of the identity's extension of type typ.
func (i Identity) ExtOf(typ string) (any, bool) {
	for _, e := range i.Ext {
		if e.Type == typ {
			return e.Data, true
		}
	}
	return nil, false
}

// WithExt is the identity carrying e (replacing an entry of its type).
func (i Identity) WithExt(e Ext) Identity {
	out := make([]Ext, 0, len(i.Ext)+1)
	for _, x := range i.Ext {
		if x.Type != e.Type {
			out = append(out, x)
		}
	}
	i.Ext = append(out, e)
	return i
}

// Ref is the identity as it is stored with what it sends.
func (i Identity) Ref() IdentityRef {
	return IdentityRef{Subject: i.Subject, Audience: i.Audience}
}

// Delegated is the one identity a caller acting for person is judged as
// (docs/2026-10-04-design-access.md §4 "Decided" 2): the person's own, carrying actor
// (who really called) as Actor. The edge's delegation authenticator builds
// it from a service's credentials and the subject it names; an in-process
// caller (a test) builds it here. Whether actor may delegate is
// the caller's to have checked: this only builds the identity.
// A bound actor (one whose token carries a partition claim) stays bound:
// the person's identity carries the actor's claim, so delegating never
// widens where the caller stands. An actor held to apps (the audience
// claim) holds the person to them in the same way: to the actor's apps, or
// to those both name when the person is held already. The design models
// one delegating actor, and the claim that binds is the identity that
// results, which the edge asks (InApp) as it asks any.
func Delegated(person, actor Identity) Identity {
	a := actor.Ref()
	person.Actor = &a
	if actor.Partition != "" {
		person.Partition = actor.Partition
	}
	if actor.Issuer != "" || actor.Apps != nil {
		if person.Issuer == "" && person.Apps == nil {
			person.Issuer, person.Apps = actor.Issuer, slices.Clone(actor.Apps)
		} else {
			both := []string{}
			for _, app := range person.Apps {
				if slices.Contains(actor.Apps, app) {
					both = append(both, app)
				}
			}
			person.Apps = both
		}
		if person.Apps == nil {
			person.Apps = []string{} // held to apps, and to none
		}
	}
	return person
}

// CodeAppClaim is the detail code of a refusal by the audience claim
// (InApp): a good token at an app it is not for.
const CodeAppClaim = "app_claim"

// CodeOutsideIdentity is the detail code of an operator route's refusal of
// an identity from an outside issuer (docs/2026-11-11-design-identity.md §6).
const CodeOutsideIdentity = "outside_identity"

// InApp is the audience claim's one rule: nil when the identity names no
// apps (the node's own tokens) or app is among them; auth.forbidden otherwise,
// the detail {field: "aud", code: "app_claim", value: <the token's apps>}.
// An identity from an outside issuer that names no app stands at none: an
// empty list is never the node's own "no claim". It is a fact about the
// token, as the partition claim is (StandsIn), asked once per request by
// the edge before the route runs (httpapi's authn), never by a use case.
func (i Identity) InApp(app string) error {
	if i.Issuer == "" && i.Apps == nil {
		return nil
	}
	if app != "" && slices.Contains(i.Apps, app) {
		return nil
	}
	where := fmt.Sprintf("app %q", app)
	if app == "" {
		where = "no app"
	}
	held := "no app"
	if len(i.Apps) > 0 {
		held = "app " + strings.Join(i.Apps, ", ")
	}
	return Forbidden(fmt.Sprintf("this token is for %s, and this is %s", held, where)).
		WithDetails(Detail{Field: "aud", Code: CodeAppClaim, Message: "the token's audience claim: the apps it is for", Value: strings.Join(i.Apps, ",")})
}

// CodePartitionClaim is the detail code of a refusal by the partition
// claim (StandsIn, and an input naming another partition than the claim).
const CodePartitionClaim = "partition_claim"

// StandsIn is the partition claim's one rule (docs/2026-10-04-design-access.md §6):
// nil when the identity carries no claim (it stands wherever its scopes and
// grants take it, as before) or when partition is its claim; auth.forbidden
// otherwise, the detail naming the claim. "" (no partition: a session or an
// app that has none) is outside every claim. The claim is a fact about the
// token, not a scope: an operator's or a service's token with a claim is
// bound by it too. Opening, posting to a partition, joining or reading a
// session, a partition's module routes and the session listing all ask it
// (ResolvePartition, usecase.Callers, module.Serve, usecase.FindSessions).
func (i Identity) StandsIn(partition string) error {
	if i.Partition == "" || i.Partition == partition {
		return nil
	}
	where := fmt.Sprintf("partition %q", partition)
	if partition == "" {
		where = "no partition"
	}
	return Forbidden(fmt.Sprintf("this token is bound to partition %q, and this is %s", i.Partition, where)).
		WithDetails(Detail{Field: "partition", Code: CodePartitionClaim, Message: "the token's partition claim", Value: i.Partition})
}

// IsDelegated reports whether someone acted for the identity's person.
func (i Identity) IsDelegated() bool { return i.Actor != nil }

// Anonymous is the null-object identity used when no credentials are present.
func Anonymous() Identity { return Identity{Subject: "anonymous", Audience: AudienceAnonymous} }

func (i Identity) IsAnonymous() bool { return i.Audience == AudienceAnonymous || i.Audience == "" }

// Refusal is the one place the edge decides how a refused caller is told
// (docs/model.md §4 "Anonymous callers"): auth.unauthenticated (401) for an
// anonymous caller where anonymous callers are not supported, since signing
// in is what would change the answer; auth.forbidden (403) otherwise, an
// anonymous caller included where they are supported (nobody in particular
// would be answered differently; a grant would), and every identity that is
// not anonymous. anonymousSupported is whether the route's scope is held by
// the anonymous audience and, where the route names an app, whether the
// app's settings admit that audience. An operation that cannot be done by
// nobody at all (joining, identifying, "my sessions") passes false.
func (i Identity) Refusal(anonymousSupported bool, why string) error {
	if i.IsAnonymous() && !anonymousSupported {
		return Unauthenticated("sign in: " + why)
	}
	return Forbidden(why)
}

// HasScope reports whether the identity carries a coarse-grained scope.
func (i Identity) HasScope(scope string) bool { return slices.Contains(i.Scopes, scope) }

// Holds reports whether the identity may act with a coarse scope: it
// carries it, or a wider scope that implies it (admin:write implies
// admin:read, bundles:publish, settings:write and identities:write; sessions:read_all implies
// sessions:read). The edge's coarse check, and arbor:node's.
func (i Identity) Holds(scope string) bool {
	if i.HasScope(scope) {
		return true
	}
	switch scope {
	case ScopeAdminRead, ScopeBundlesPublish, ScopeSettingsWrite, ScopeIdentitiesWrite:
		return i.HasScope(ScopeAdminWrite)
	case ScopeSessionsRead:
		return i.HasScope(ScopeSessionsReadAll)
	}
	return false
}

// ServiceIdentity is the platform's own machinery acting in-process (the
// node building its apps and putting its settings files, arbor run, the
// quality module's host): the service audience holding every coarse scope,
// Internal (it reaches an internal actor).
func ServiceIdentity(subject string) Identity {
	return Identity{Subject: subject, Audience: AudienceService, Scopes: CoarseScopes(), Internal: true}
}

type identityKey struct{}

// WithIdentity attaches an identity to the context.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFrom returns the identity in ctx, or Anonymous. It never returns a
// zero value.
func IdentityFrom(ctx context.Context) Identity {
	if id, ok := ctx.Value(identityKey{}).(Identity); ok {
		return id
	}
	return Anonymous()
}

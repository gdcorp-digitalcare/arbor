package auth

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The audience → scopes mapping (model.md §4 "Audiences are the
// authenticator's vocabulary; roles are the app's"). An audience is any
// well-formed id a deployment's authenticator produces; what it may do is
// this table, which is deployment configuration (Config.OperatorAudiences,
// Config.AudienceScopes; --operator-audiences, --audience-scopes):
//
//   - every audience holds the user scopes (sessions:create, sessions:read,
//     sessions:write, and packages:read: the node's registry) unless its row
//     says otherwise; grants on a session narrow which sessions;
//   - an audience with a row holds exactly that row (the default rows:
//     employee adds admin:read, service adds admin:read and admin:write);
//   - an operator audience (default employee, service) also holds
//     sessions:read_all and admin:read: the operator's reads
//     (domain.KindOf: an operator caller; the admin scopes, the route table's);
//   - anonymous is reserved: it is never an operator audience and its row
//     may hold only the session scopes, whatever the config says (no
//     packages:read: a registry token is a signed-in caller's).

// SessionScopes are the session scopes: anonymous's whole row by default.
func SessionScopes() []string {
	return []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
}

// UserScopes are what every audience but anonymous holds by default: the
// session scopes and packages:read.
func UserScopes() []string {
	return append([]string{domain.ScopePackagesRead}, SessionScopes()...)
}

// OperatorScopes are what an operator audience holds beyond its row.
func OperatorScopes() []string {
	return []string{domain.ScopeSessionsReadAll, domain.ScopeAdminRead}
}

// DefaultOperatorAudiences are the operator audiences when the config
// names none: today's behavior (employees and services read any session).
func DefaultOperatorAudiences() []domain.Audience {
	return []domain.Audience{domain.AudienceEmployee, domain.AudienceService}
}

// ScopeTable resolves an identity's coarse scopes from its audience.
type ScopeTable struct {
	// Rows are the explicit per-audience scopes.
	Rows map[domain.Audience][]string
	// Operators additionally hold OperatorScopes.
	Operators []domain.Audience
	// Fallback is what an audience with no row holds.
	Fallback []string
}

var _ ScopeResolver = ScopeTable{}

// DefaultScopes is the platform's default table: every audience (named or
// not) holds the user scopes, employee adds admin:read, service adds
// admin:read and admin:write, and employee and service are the operator
// audiences (so both also hold sessions:read_all).
func DefaultScopes() ScopeTable {
	t, err := NewScopeTable(nil, nil)
	if err != nil {
		panic(err) // the defaults are well formed
	}
	return t
}

// NewScopeTable builds the table from config: operators (nil = the
// defaults, DefaultOperatorAudiences) and explicit rows over the default
// rows (an audience named here replaces its default row). Malformed
// audiences, unknown scopes and operator scopes for anonymous are a
// req.invalid error naming the offending entry.
func NewScopeTable(operators []domain.Audience, rows map[domain.Audience][]string) (ScopeTable, error) {
	user := UserScopes()
	t := ScopeTable{
		Rows: map[domain.Audience][]string{
			domain.AudienceAnonymous: SessionScopes(),
			domain.AudienceCustomer:  user,
			domain.AudienceEmployee:  append(slices.Clone(user), domain.ScopeAdminRead),
			domain.AudienceService:   append(slices.Clone(user), domain.ScopeAdminRead, domain.ScopeAdminWrite),
		},
		Operators: DefaultOperatorAudiences(),
		Fallback:  user,
	}
	var details []domain.Detail
	if operators != nil {
		t.Operators = nil
		for _, a := range operators {
			switch {
			case domain.AudienceDetail("operator_audiences", a) != nil:
				details = append(details, *domain.AudienceDetail("operator_audiences", a))
			case a == domain.AudienceAnonymous:
				details = append(details, domain.FieldDetail("operator_audiences", "reserved", "anonymous is never an operator audience"))
			case !slices.Contains(t.Operators, a):
				t.Operators = append(t.Operators, a)
			}
		}
	}
	for _, a := range sortedAudiences(rows) {
		field := "audience_scopes." + string(a)
		if d := domain.AudienceDetail(field, a); d != nil {
			details = append(details, *d)
			continue
		}
		var row []string
		for _, s := range rows[a] {
			switch {
			case !slices.Contains(domain.CoarseScopes(), s):
				details = append(details, domain.FieldDetail(field, "enum", fmt.Sprintf("unknown scope %q", s)))
			case a == domain.AudienceAnonymous && !slices.Contains(SessionScopes(), s):
				details = append(details, domain.FieldDetail(field, "reserved", fmt.Sprintf("anonymous may hold only %s, not %q", strings.Join(SessionScopes(), ", "), s)))
			case !slices.Contains(row, s):
				row = append(row, s)
			}
		}
		t.Rows[a] = row
	}
	if len(details) > 0 {
		return ScopeTable{}, domain.Invalid("invalid audience scope mapping", details...)
	}
	return t, nil
}

// Scopes implements ScopeResolver. An identity from an outside issuer
// (domain.Identity.Issuer) holds its audience's row capped to the session
// scopes (docs/2026-11-11-design-identity.md §6): never packages:read, an operator's
// or an admin's scope, whatever the operator audiences and the rows say.
// The cap is the second lock: the first is the boot's refusal of a
// configuration that names an outside audience an operator audience (not
// built yet: it comes with the issuer file, --identity-issuer, among the
// root's boot refusals, docs/2026-11-11-design-identity.md §4.2 and §11's ID5), and
// the edge's admit refuses an outside identity
// every operator route beside both.
func (t ScopeTable) Scopes(id domain.Identity) []string {
	row, ok := t.Rows[id.Audience]
	if !ok {
		row = t.Fallback
	}
	out := slices.Clone(row)
	if id.IsAnonymous() {
		return out
	}
	if slices.Contains(t.Operators, id.Audience) {
		out = union(out, OperatorScopes())
	}
	if id.Issuer != "" {
		out = slices.DeleteFunc(out, func(s string) bool { return !slices.Contains(SessionScopes(), s) })
	}
	return out
}

// Audiences is every audience the table names, anonymous aside, sorted:
// what GET /v1/capabilities offers a form as suggestions (any well-formed
// audience is still accepted).
func (t ScopeTable) Audiences() []domain.Audience {
	var out []domain.Audience
	add := func(a domain.Audience) {
		if a != domain.AudienceAnonymous && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for a := range t.Rows {
		add(a)
	}
	for _, a := range t.Operators {
		add(a)
	}
	slices.Sort(out)
	return out
}

// ParseAudienceScopes reads the --audience-scopes form: comma-separated
// "<audience>=<scope>+<scope>..." entries (an empty right side is an
// audience with no scopes at all), e.g.
// "dm=sessions:create+sessions:read+sessions:write,player=sessions:read".
func ParseAudienceScopes(spec string) (map[domain.Audience][]string, error) {
	out := map[domain.Audience][]string{}
	for _, entry := range strings.Split(spec, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		aud, scopes, ok := strings.Cut(entry, "=")
		aud = strings.TrimSpace(aud)
		if !ok || aud == "" {
			return nil, domain.Invalid("invalid audience scope mapping", domain.FieldDetail("audience_scopes", "format", fmt.Sprintf("%q: want <audience>=<scope>+<scope>", entry)))
		}
		row := []string{}
		for _, s := range strings.Split(scopes, "+") {
			if s = strings.TrimSpace(s); s != "" {
				row = append(row, s)
			}
		}
		out[domain.Audience(aud)] = row
	}
	return out, nil
}

func sortedAudiences(m map[domain.Audience][]string) []domain.Audience {
	out := make([]domain.Audience, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

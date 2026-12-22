package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Managed identities (model.md §4, tier 2) and the capabilities a node
// advertises. The identity routes answer unavailable.users on a node whose
// chain does not run the users authenticator (the Deps are nil).

// ListIdentities lists the managed identities.
type ListIdentities interface {
	Do(ctx context.Context) ([]directory.ManagedIdentity, error)
}

// InviteIdentity mints an invite for a new identity.
type InviteIdentity interface {
	Do(ctx context.Context, cmd usecase.InviteIdentityCmd) (directory.Invite, error)
}

// RevokeIdentity revokes an identity.
type RevokeIdentity interface {
	Do(ctx context.Context, subject string) (directory.ManagedIdentity, error)
}

// ReissueIdentity revokes an identity and mints a fresh invite for it.
type ReissueIdentity interface {
	Do(ctx context.Context, cmd usecase.ReissueIdentityCmd) (directory.Invite, error)
}

// RedeemInvite consumes an invite and mints the identity's token.
type RedeemInvite interface {
	Do(ctx context.Context, cmd usecase.RedeemInviteCmd) (usecase.RedeemInviteResult, error)
}

// WhoAmI reads the caller's managed identity row, when it is one.
type WhoAmI interface {
	Do(ctx context.Context) (*directory.ManagedIdentity, error)
}

// Capabilities answers what the node offers.
type Capabilities interface {
	Do(ctx context.Context) domain.Capabilities
}

type identityJSON struct {
	Subject    string            `json:"subject"`
	Name       string            `json:"name"`
	Audience   string            `json:"audience"`
	Attributes map[string]string `json:"attributes"`
	CreatedBy  string            `json:"created_by"`
	CreatedAt  time.Time         `json:"created_at"`
	RevokedAt  *time.Time        `json:"revoked_at,omitempty"`
	InvitedAt  *time.Time        `json:"invited_at,omitempty"`
	RedeemedAt *time.Time        `json:"redeemed_at,omitempty"`
	// InviteExpiresAt is when the open invite lapses; absent once
	// redeemed or revoked.
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
}

func attrsOrEmpty(a map[string]string) map[string]string {
	if a == nil {
		return map[string]string{}
	}
	return a
}

func utcp(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func toIdentityJSON(m directory.ManagedIdentity) identityJSON {
	return identityJSON{
		Subject: m.Subject, Name: m.Name, Audience: string(m.Audience), Attributes: attrsOrEmpty(m.Attributes),
		CreatedBy: m.CreatedBy, CreatedAt: m.CreatedAt.UTC(), RevokedAt: utcp(m.RevokedAt), InvitedAt: utcp(&m.InvitedAt), RedeemedAt: utcp(m.RedeemedAt),
		InviteExpiresAt: utcp(m.InviteExpiresAt),
	}
}

type inviteJSON struct {
	Code       string            `json:"code"`
	URL        string            `json:"url"`
	ExpiresAt  time.Time         `json:"expires_at"`
	Audience   string            `json:"audience"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

func toInviteJSON(r *http.Request, inv directory.Invite) inviteJSON {
	return inviteJSON{
		Code: inv.Code, URL: directory.InviteURL(ConsoleURL(baseURL(r)), inv.Code), ExpiresAt: inv.ExpiresAt.UTC(),
		Audience: string(inv.Audience), Name: inv.Name, Attributes: attrsOrEmpty(inv.Attributes),
	}
}

// baseURL is the server's base as the caller reached it: the forwarded
// scheme and host behind a proxy, else the request's own.
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host, _, _ = strings.Cut(h, ",")
		host = strings.TrimSpace(host)
	}
	return scheme + "://" + host
}

func usersUnavailable() error {
	return domain.New(directory.CodeUsersUnavailable, "this node does not manage identities (the users authenticator is not in its --auth chain)")
}

// parseTTL reads a duration ("10m", "24h", "7d"); "" is zero (the default).
func parseTTL(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, domain.Invalid("ttl is not a duration", domain.FieldDetail("ttl", "format", `a duration such as "10m", "24h" or "7d"`))
	}
	return d, nil
}

// listIdentities answers GET /v1/admin/identities.
func (s *Server) listIdentities(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListIdentities == nil {
		return usersUnavailable()
	}
	list, err := s.deps.ListIdentities.Do(r.Context())
	if err != nil {
		return err
	}
	out := make([]identityJSON, 0, len(list))
	for _, m := range list {
		out = append(out, toIdentityJSON(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": out})
	return nil
}

// inviteIdentity answers POST /v1/admin/identities/invites.
func (s *Server) inviteIdentity(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.InviteIdentity == nil {
		return usersUnavailable()
	}
	var body struct {
		Name       string            `json:"name"`
		Audience   string            `json:"audience"`
		Attributes map[string]string `json:"attributes"`
		TTL        string            `json:"ttl"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	ttl, err := parseTTL(body.TTL)
	if err != nil {
		return err
	}
	inv, err := s.deps.InviteIdentity.Do(r.Context(), usecase.InviteIdentityCmd{
		Name: body.Name, Audience: domain.Audience(body.Audience), Attributes: body.Attributes, TTL: ttl,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": toInviteJSON(r, inv)})
	return nil
}

// revokeIdentity answers POST /v1/admin/identities/{subject}/revoke.
func (s *Server) revokeIdentity(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.RevokeIdentity == nil {
		return usersUnavailable()
	}
	m, err := s.deps.RevokeIdentity.Do(r.Context(), r.PathValue("subject"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"identity": toIdentityJSON(m)})
	return nil
}

// reissueIdentity answers POST /v1/admin/identities/{subject}/reissue; the
// body ({ttl?}) is optional.
func (s *Server) reissueIdentity(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReissueIdentity == nil {
		return usersUnavailable()
	}
	var body struct {
		TTL string `json:"ttl"`
	}
	if err := decodeJSON(w, r, &body, true); err != nil {
		return err
	}
	ttl, err := parseTTL(body.TTL)
	if err != nil {
		return err
	}
	inv, err := s.deps.ReissueIdentity.Do(r.Context(), usecase.ReissueIdentityCmd{Subject: r.PathValue("subject"), TTL: ttl})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": toInviteJSON(r, inv)})
	return nil
}

// redeemInvite answers POST /v1/auth/redeem (no authentication: the code is
// the credential).
func (s *Server) redeemInvite(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.RedeemInvite == nil {
		return usersUnavailable()
	}
	var body struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	res, err := s.deps.RedeemInvite.Do(r.Context(), usecase.RedeemInviteCmd{Code: body.Code, Name: body.Name})
	if err != nil {
		return err
	}
	m := res.Identity
	writeJSON(w, http.StatusOK, map[string]any{
		"token": res.Token,
		"identity": map[string]any{
			"subject": m.Subject, "name": m.Name, "audience": string(m.Audience), "attributes": attrsOrEmpty(m.Attributes),
		},
	})
	return nil
}

type capabilityJSON struct {
	Scope   string `json:"scope"`
	Enabled bool   `json:"enabled"`
}

// getCapabilities answers GET /v1/capabilities (no authentication: it
// names features, nothing more).
func (s *Server) getCapabilities(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	var c domain.Capabilities
	if s.deps.Capabilities != nil {
		c = s.deps.Capabilities.Do(r.Context())
	}
	features := map[string]capabilityJSON{}
	for _, f := range c.Features {
		features[f.Name] = capabilityJSON{Scope: f.Scope, Enabled: true}
	}
	chain, tiers := c.Auth.Chain, c.Auth.Tiers
	if chain == nil {
		chain = []string{}
	}
	if tiers == nil {
		tiers = []string{}
	}
	audiences := make([]string, 0, len(c.Auth.Audiences))
	for _, a := range c.Auth.Audiences {
		audiences = append(audiences, string(a))
	}
	auth := map[string]any{"chain": chain, "tiers": tiers, "audiences": audiences}
	if c.Auth.Issuer != "" {
		auth["issuer"] = c.Auth.Issuer
	}
	if c.Auth.SignIn != "" {
		// a page a person can open; the node never redirects to it
		auth["sign_in"] = map[string]string{"url": c.Auth.SignIn}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"capabilities": features,
		"auth":         auth,
		"modules":      orEmpty(c.Modules),
	})
	return nil
}

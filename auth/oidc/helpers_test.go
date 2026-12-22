package oidc_test

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc"
	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// The example issuer is a made-up host: no test reaches a network.
const (
	tenant    = "2f1c9a4e-7b8d-4c1e-9a3f-5d6e7f8a9b0c"
	issuerURL = "https://id.example.test/t/" + tenant
	userSub   = "user:95c9b1d2-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	agentSub  = "agent:0d1e2f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
)

var t0 = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

// baseYAML is the first outside issuer's file (docs/2026-11-11-design-identity.md
// §4.3), with EdDSA accepted too so both keys of the fake are exercised.
const baseYAML = `
issuer: ` + issuerURL + `
algorithms: [ES256, EdDSA]
token_type: at+jwt
audience: arbor:{app}
apps: [support, desk]
claims:
  tid: ` + tenant + `
subject:
  kinds:
    "user:": member
    "agent:": agent
    "service:": edge-service
attributes:
  groups: groups
name: name
actor: act.sub
partition: partition
`

// syncBuffer is a log sink safe for the fetch goroutine's lines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	t     *testing.T
	fake  *fakeissuer.Issuer
	clock *memory.Clock
	cfg   oidc.Config
	p     *oidc.Provider
	logs  *syncBuffer
}

// config is baseYAML parsed, with the changes given.
func config(t *testing.T, change ...func(*oidc.Config)) oidc.Config {
	t.Helper()
	cfg, err := oidc.ParseConfig([]byte(baseYAML))
	require.NoError(t, err)
	for _, c := range change {
		c(&cfg)
	}
	return cfg
}

// newEnv is a provider over the fake on the injected clock, its
// configuration baseYAML with the changes given and checked as the boot
// checks it.
func newEnv(t *testing.T, change ...func(*oidc.Config)) *env {
	t.Helper()
	cfg := config(t, change...)
	require.NoError(t, cfg.Check(nil, nil), "the test's configuration passes the boot's checks")
	e := &env{t: t, fake: fakeissuer.New(issuerURL, "seed-"+t.Name()), clock: memory.NewClock(t0), cfg: cfg, logs: &syncBuffer{}}
	log := slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.p = oidc.New(cfg, e.clock, e.fake.Client(), log)
	t.Cleanup(e.p.Close)
	return e
}

// claims are a good token's claims at the clock's now, with the changes
// given (a nil value leaves the claim out).
func (e *env) claims(change map[string]any) map[string]any {
	now := e.clock.Now()
	c := map[string]any{
		"iss": issuerURL, "sub": userSub, "aud": "arbor:support", "app": "support",
		"iat": now.Unix(), "exp": now.Add(15 * time.Minute).Unix(), "jti": e.fake.NextJTI(),
		"tid": tenant, "groups": []string{"support-tier2", "support-leads"}, "name": "Ada Lovelace",
		"scope": "edge.blobs:use",
	}
	maps.Copy(c, change)
	for k, v := range change {
		if v == nil {
			delete(c, k)
		}
	}
	return c
}

func (e *env) mint(change map[string]any, opts ...fakeissuer.MintOption) string {
	e.t.Helper()
	tok, err := e.fake.Mint(e.claims(change), opts...)
	require.NoError(e.t, err)
	return tok
}

func bearer(tok string) domain.Credential {
	return domain.Credential{Scheme: domain.CredentialBearer, Token: tok}
}

func (e *env) auth(tok string) (domain.Identity, bool, error) {
	return e.p.Authenticate(context.Background(), bearer(tok))
}

// accepts asserts tok verifies and returns its identity.
func (e *env) accepts(tok string) domain.Identity {
	e.t.Helper()
	id, ok, err := e.auth(tok)
	require.NoError(e.t, err)
	require.True(e.t, ok)
	return id
}

// refuses asserts tok is this issuer's and refused 401 with a reason
// containing class, never echoing the token.
func (e *env) refuses(tok, class string) {
	e.t.Helper()
	_, ok, err := e.auth(tok)
	require.Error(e.t, err)
	assert.True(e.t, ok, "a token of this issuer's that fails is handled")
	assert.True(e.t, domain.HasCode(err, domain.CodeUnauthenticated), "want auth.unauthenticated, got %v", err)
	assert.False(e.t, domain.HasCode(err, domain.CodeForbidden))
	assert.Contains(e.t, domain.As(err).Reason, class)
	assert.NotContains(e.t, domain.As(err).Reason, tok)
}

// unavailable asserts tok is answered unavailable.identity_issuer,
// retryable.
func (e *env) unavailable(tok string) {
	e.t.Helper()
	_, ok, err := e.auth(tok)
	require.Error(e.t, err)
	assert.True(e.t, ok)
	assert.True(e.t, domain.HasCode(err, oidc.CodeIssuerUnavailable), "want %s, got %v", oidc.CodeIssuerUnavailable, err)
	assert.True(e.t, domain.As(err).Retryable)
}

// stepsAside asserts tok is not this provider's to judge.
func (e *env) stepsAside(tok string) {
	e.t.Helper()
	id, ok, err := e.auth(tok)
	require.NoError(e.t, err)
	assert.False(e.t, ok)
	assert.Equal(e.t, domain.Identity{}, id)
}

func (e *env) keyFetches() int       { return e.fake.Fetches(fakeissuer.Keys) }
func (e *env) discoveryFetches() int { return e.fake.Fetches(fakeissuer.Discovery) }

// warm verifies a good token, so the key set is fetched.
func (e *env) warm() {
	e.t.Helper()
	e.accepts(e.mint(nil))
}

func es256() fakeissuer.MintOption { return fakeissuer.WithAlg(jose.ES256) }

package oidc_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc"
	"github.com/loaapp/arbor/domain"
)

func TestParseConfigAppliesTheDefaults(t *testing.T) {
	cfg, err := oidc.ParseConfig([]byte(`
issuer: https://id.example.test/t/1
apps: [helpdesk]
subject:
  kinds: {"user:": member}
`))
	require.NoError(t, err)
	assert.Equal(t, []string{"ES256"}, cfg.Algorithms)
	assert.Equal(t, "arbor:{app}", cfg.Audience)
	assert.Equal(t, "sub", cfg.Subject.Claim)
	assert.Equal(t, 60*time.Second, cfg.Skew)
	assert.Equal(t, 5*time.Second, cfg.AssertionSkew, "the issuer's tolerance on a client assertion")
	assert.Equal(t, oidc.DefaultAssertionSkew, cfg.AssertionSkew)
	assert.Equal(t, 50, cfg.MaxValues)
	assert.Equal(t, time.Minute, cfg.JWKSRefetch)
	assert.Equal(t, 24*time.Hour, cfg.JWKSMaxStale)
	assert.Empty(t, cfg.JWKS)
	assert.Empty(t, cfg.TokenType)
	assert.Empty(t, cfg.Actor)
	assert.Empty(t, cfg.SignIn, "no sign_in: the deployment offers no sign-in page")
	require.NoError(t, cfg.Check(nil, nil))
}

// sign_in is the page a person signs in at (docs/2026-11-11-design-identity.md §4.2):
// read as written, published and never followed by the node.
func TestParseConfigReadsSignIn(t *testing.T) {
	cfg, err := oidc.ParseConfig([]byte("issuer: https://id.example.test/t/1\napps: [helpdesk]\nsubject: {kinds: {\"user:\": member}}\nsign_in: https://id.example.test/t/1/login\n"))
	require.NoError(t, err)
	assert.Equal(t, "https://id.example.test/t/1/login", cfg.SignIn)
	require.NoError(t, cfg.Check(nil, nil))
}

func TestParseConfigReadsTheFirstIssuersFile(t *testing.T) {
	cfg := config(t)
	assert.Equal(t, issuerURL, cfg.Issuer)
	assert.Equal(t, []string{"support", "desk"}, cfg.Apps)
	assert.Equal(t, map[string]string{"tid": tenant}, cfg.Claims)
	assert.Equal(t, map[string]domain.Audience{"user:": "member", "agent:": "agent", "service:": "edge-service"}, cfg.Subject.Kinds)
	assert.Equal(t, map[string]string{"groups": "groups"}, cfg.Attributes)
	assert.Equal(t, "act.sub", cfg.Actor)
	assert.Equal(t, "at+jwt", cfg.TokenType)
}

func TestParseConfigReadsJSON(t *testing.T) {
	cfg, err := oidc.ParseConfig([]byte(`{"issuer": "https://id.example.test/t/1", "apps": ["a1x"], "subject": {"kinds": {"user:": "member"}, "claim": "oid"}, "skew": "30s", "jwks_max_stale": "1h", "max_values": 10}`))
	require.NoError(t, err)
	assert.Equal(t, "oid", cfg.Subject.Claim)
	assert.Equal(t, 30*time.Second, cfg.Skew)
	assert.Equal(t, time.Hour, cfg.JWKSMaxStale)
	assert.Equal(t, 10, cfg.MaxValues)
}

// assertion_skew is the issuer's tolerance on a client assertion, apart
// from skew, the node's leeway on the tokens it verifies.
func TestParseConfigReadsAssertionSkew(t *testing.T) {
	cfg, err := oidc.ParseConfig([]byte("issuer: https://id.example.test/t/1\napps: [a1x]\nsubject: {kinds: {\"user:\": member}}\nassertion_skew: 30s\n"))
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, cfg.AssertionSkew)
	assert.Equal(t, oidc.DefaultSkew, cfg.Skew, "skew stays its own key")
	require.NoError(t, cfg.Check(nil, nil))
}

func TestParseConfigKeepsAnExplicitZero(t *testing.T) {
	cfg, err := oidc.ParseConfig([]byte("issuer: https://id.example.test/t/1\napps: [a1x]\nsubject: {kinds: {\"user:\": member}}\nskew: 0s\n"))
	require.NoError(t, err)
	assert.Zero(t, cfg.Skew, "skew: 0s is no leeway, not the default")
}

func TestParseConfigRefusesAnUnknownKey(t *testing.T) {
	for _, doc := range []string{
		"issuer: https://id.example.test/t/1\nissuers: [x]\n",
		"issuer: https://id.example.test/t/1\nsubject: {kind: {}}\n",
		`{"issuer": "https://id.example.test/t/1", "jwks_url": "x"}`,
		"skew: 60\n", // a duration is written with its unit
	} {
		_, err := oidc.ParseConfig([]byte(doc))
		require.Error(t, err, doc)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", doc, err)
	}
	_, err := oidc.ParseConfig(nil)
	require.Error(t, err)
}

// The boot's checks (docs/2026-11-11-design-identity.md §4.2), one case each, the
// detail's field naming the key.
func TestTheBootChecks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*oidc.Config)
		operators []domain.Audience
		scopes    map[domain.Audience][]string
		field     string
	}{
		{name: "issuer required", change: func(c *oidc.Config) { c.Issuer = "" }, field: "issuer"},
		{name: "issuer an absolute URL", change: func(c *oidc.Config) { c.Issuer = "id.example.test/t/1" }, field: "issuer"},
		{name: "jwks an absolute URL", change: func(c *oidc.Config) { c.JWKS = "/jwks" }, field: "jwks"},
		{name: "apps required", change: func(c *oidc.Config) { c.Apps = nil }, field: "apps"},
		{name: "subject.kinds required", change: func(c *oidc.Config) { c.Subject.Kinds = nil }, field: "subject.kinds"},
		{name: "subject.claim required", change: func(c *oidc.Config) { c.Subject.Claim = "" }, field: "subject.claim"},
		{name: "algorithms: none", change: func(c *oidc.Config) { c.Algorithms = []string{"none"} }, field: "algorithms"},
		{name: "algorithms: HS256", change: func(c *oidc.Config) { c.Algorithms = []string{"ES256", "HS256"} }, field: "algorithms"},
		{name: "algorithms: HS512", change: func(c *oidc.Config) { c.Algorithms = []string{"HS512"} }, field: "algorithms"},
		{name: "algorithms: RS256", change: func(c *oidc.Config) { c.Algorithms = []string{"RS256"} }, field: "algorithms"},
		{name: "algorithms: PS256", change: func(c *oidc.Config) { c.Algorithms = []string{"PS256"} }, field: "algorithms"},
		{name: "algorithms: ES384", change: func(c *oidc.Config) { c.Algorithms = []string{"ES384"} }, field: "algorithms"},
		{name: "algorithms empty", change: func(c *oidc.Config) { c.Algorithms = []string{} }, field: "algorithms"},
		{name: "a kind's audience service", change: func(c *oidc.Config) { c.Subject.Kinds["service:"] = domain.AudienceService }, field: "subject.kinds"},
		{name: "a kind's audience anonymous", change: func(c *oidc.Config) { c.Subject.Kinds["user:"] = domain.AudienceAnonymous }, field: "subject.kinds"},
		{name: "a kind's audience authenticated", change: func(c *oidc.Config) { c.Subject.Kinds["user:"] = domain.AudienceAuthenticated }, field: "subject.kinds"},
		{name: "a kind's audience malformed", change: func(c *oidc.Config) { c.Subject.Kinds["user:"] = "Member" }, field: "subject.kinds"},
		{name: "an operator audience", change: func(*oidc.Config) {}, operators: []domain.Audience{"employee", "agent"}, field: "subject.kinds"},
		{name: "an audience holding more than the session scopes", change: func(*oidc.Config) {},
			scopes: map[domain.Audience][]string{"member": {domain.ScopeSessionsRead, domain.ScopePackagesRead}}, field: "subject.kinds"},
		{name: "an audience holding an admin scope", change: func(*oidc.Config) {},
			scopes: map[domain.Audience][]string{"edge-service": {domain.ScopeAdminRead}}, field: "subject.kinds"},
		{name: "attribute scopes", change: func(c *oidc.Config) { c.Attributes["scopes"] = "scp" }, field: "attributes"},
		{name: "attribute bootstrap", change: func(c *oidc.Config) { c.Attributes["bootstrap"] = "bs" }, field: "attributes"},
		{name: "attribute name format", change: func(c *oidc.Config) { c.Attributes["Groups"] = "groups" }, field: "attributes"},
		{name: "attribute naming no claim", change: func(c *oidc.Config) { c.Attributes["dept"] = "" }, field: "attributes"},
		{name: "a kind meeting session:", change: func(c *oidc.Config) { c.Subject.Kinds["session:"] = "member" }, field: "subject.kinds"},
		{name: "a kind meeting u_", change: func(c *oidc.Config) { c.Subject.Kinds["u"] = "member" }, field: "subject.kinds"},
		{name: "a kind meeting dev-", change: func(c *oidc.Config) { c.Subject.Kinds["dev-ops:"] = "member" }, field: "subject.kinds"},
		{name: "a kind meeting local", change: func(c *oidc.Config) { c.Subject.Kinds["loc"] = "member" }, field: "subject.kinds"},
		{name: "a prefix making a kind meet the node's", change: func(c *oidc.Config) { c.Subject.Prefix = "u_" }, field: "subject.kinds"},
		{name: "the empty prefix without subject.prefix", change: func(c *oidc.Config) { c.Subject.Kinds = map[string]domain.Audience{"": "staff"} }, field: "subject.kinds"},
		{name: "the empty prefix with a subject.prefix meeting the node's", change: func(c *oidc.Config) {
			c.Subject.Kinds = map[string]domain.Audience{"": "staff"}
			c.Subject.Prefix = "local"
		}, field: "subject.prefix"},
		{name: "skew over 5m", change: func(c *oidc.Config) { c.Skew = 5*time.Minute + time.Second }, field: "skew"},
		{name: "skew negative", change: func(c *oidc.Config) { c.Skew = -time.Second }, field: "skew"},
		{name: "assertion_skew over 5m", change: func(c *oidc.Config) { c.AssertionSkew = 5*time.Minute + time.Second }, field: "assertion_skew"},
		{name: "assertion_skew negative", change: func(c *oidc.Config) { c.AssertionSkew = -time.Second }, field: "assertion_skew"},
		{name: "assertion_skew zero", change: func(c *oidc.Config) { c.AssertionSkew = 0 }, field: "assertion_skew"},
		{name: "audience without {app}", change: func(c *oidc.Config) { c.Audience = "arbor" }, field: "audience"},
		{name: "a claims entry with no value", change: func(c *oidc.Config) { c.Claims["tid"] = "" }, field: "claims"},
		{name: "actor not a claim path", change: func(c *oidc.Config) { c.Actor = "act..sub" }, field: "actor"},
		{name: "max_values below 1", change: func(c *oidc.Config) { c.MaxValues = 0 }, field: "max_values"},
		{name: "jwks_refetch not positive", change: func(c *oidc.Config) { c.JWKSRefetch = 0 }, field: "jwks_refetch"},
		{name: "jwks_max_stale not positive", change: func(c *oidc.Config) { c.JWKSMaxStale = 0 }, field: "jwks_max_stale"},
		{name: "sign_in not a URL", change: func(c *oidc.Config) { c.SignIn = "id.example.test/login" }, field: "sign_in"},
		{name: "sign_in relative", change: func(c *oidc.Config) { c.SignIn = "/login" }, field: "sign_in"},
		{name: "sign_in over http", change: func(c *oidc.Config) { c.SignIn = "http://id.example.test/login" }, field: "sign_in"},
		{name: "sign_in another scheme", change: func(c *oidc.Config) { c.SignIn = "ftp://id.example.test/login" }, field: "sign_in"},
		{name: "sign_in with a fragment", change: func(c *oidc.Config) { c.SignIn = "https://id.example.test/login#top" }, field: "sign_in"},
		{name: "sign_in with an empty fragment", change: func(c *oidc.Config) { c.SignIn = "https://id.example.test/login#" }, field: "sign_in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config(t, tc.change)
			err := cfg.Check(tc.operators, tc.scopes)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "req.invalid: %v", err)
			var fields []string
			for _, d := range domain.As(err).Details {
				fields = append(fields, d.Field)
			}
			assert.Contains(t, fields, tc.field, "the detail names the key")
		})
	}
}

func TestTheBootChecksPassWhatTheyShould(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*oidc.Config)
		operators []domain.Audience
		scopes    map[domain.Audience][]string
	}{
		{name: "the first issuer's file", change: func(*oidc.Config) {}},
		{name: "the default operator audiences", change: func(*oidc.Config) {}, operators: []domain.Audience{domain.AudienceEmployee, domain.AudienceService}},
		{name: "an audience holding the session scopes", change: func(*oidc.Config) {},
			scopes: map[domain.Audience][]string{"member": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}},
		{name: "another audience's row", change: func(*oidc.Config) {}, scopes: map[domain.Audience][]string{"employee": {domain.ScopeAdminRead}}},
		{name: "the empty prefix with subject.prefix", change: func(c *oidc.Config) {
			c.Subject.Kinds = map[string]domain.Audience{"": "staff"}
			c.Subject.Prefix = "example:"
		}},
		{name: "skew 5m", change: func(c *oidc.Config) { c.Skew = 5 * time.Minute }},
		{name: "assertion_skew 5m", change: func(c *oidc.Config) { c.AssertionSkew = 5 * time.Minute }},
		{name: "assertion_skew 1s", change: func(c *oidc.Config) { c.AssertionSkew = time.Second }},
		{name: "EdDSA alone", change: func(c *oidc.Config) { c.Algorithms = []string{"EdDSA"} }},
		{name: "a jwks URL", change: func(c *oidc.Config) { c.JWKS = "https://id.example.test/keys" }},
		{name: "sign_in over https", change: func(c *oidc.Config) { c.SignIn = "https://id.example.test/t/1/login?client=console" }},
		{name: "sign_in over http to loopback", change: func(c *oidc.Config) { c.SignIn = "http://127.0.0.1:9000/login" }},
		{name: "sign_in over http to localhost", change: func(c *oidc.Config) { c.SignIn = "http://localhost:9000/login" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.NoError(t, config(t, tc.change).Check(tc.operators, tc.scopes))
		})
	}
}

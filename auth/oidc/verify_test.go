package oidc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/authtest"
	"github.com/loaapp/arbor/auth/oidc"
	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
)

// The contract suite (docs/2026-11-11-design-identity.md §2.4) on the provider over
// the fake. Its unreachable case is one the design calls unavailable: the
// issuer down before the key set was ever fetched (a provider whose issuer
// goes down later still verifies a cached kid, §4.5, which is not the
// suite's "cannot decide").
func TestProviderKeepsTheContract(t *testing.T) {
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		e := newEnv(t)
		other, err := e.fake.MintHS256(map[string]any{"iss": "arbor", "sub": "dev-alice", "exp": t0.Add(time.Hour).Unix()})
		require.NoError(t, err)
		return authtest.Harness{
			Authenticator: e.p,
			Good:          bearer(e.mint(nil)), Subject: userSub, Audience: "member", Scopes: nil,
			Ext:         oidc.ExtType,
			Other:       bearer(other),
			Malformed:   bearer(e.mint(nil, fakeissuer.Unlisted())),
			Expire:      func(*testing.T) { e.clock.Advance(15*time.Minute + e.cfg.Skew) },
			Unreachable: func(*testing.T) { e.fake.Down(true) },
			Reads:       func() int { return e.keyFetches() + e.discoveryFetches() },
		}
	})
}

// The result: the subject verbatim, the kind's audience, the attributes,
// the name, the issuer and the apps the audience names; no scopes,
// Internal false, no extension without a cnf.
func TestAGoodTokenIsAnIdentityWithNoScopes(t *testing.T) {
	e := newEnv(t)
	id := e.accepts(e.mint(nil))
	assert.Equal(t, domain.Identity{
		Subject: userSub, Audience: "member",
		Attributes: map[string][]string{"groups": {"support-tier2", "support-leads"}},
		Name:       "Ada Lovelace", Issuer: issuerURL, Apps: []string{"support"},
	}, id)
	assert.Nil(t, id.Scopes, "an outside identity carries no scopes; the authorizer adds them by audience")
	assert.False(t, id.Internal)
	assert.Empty(t, id.Ext)
}

func TestAnEdDSATokenVerifies(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, userSub, e.accepts(e.mint(nil, fakeissuer.WithAlg(jose.EdDSA))).Subject)
}

// Step 1: a token of another issuer steps aside, so the chain reaches the
// next authenticator.
func TestAWrongIssuerStepsAsideAndTheChainReachesTheNext(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(map[string]any{"iss": "https://id.example.test/t/another"})
	e.stepsAside(tok)
	next := auth.NewStatic(map[string]domain.Identity{tok: {Subject: "ana", Audience: "player"}})
	id, ok, err := auth.Chain{Links: []domain.Authenticator{e.p, next}}.Authenticate(context.Background(), bearer(tok))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "ana", id.Subject, "the next authenticator judged it")
	assert.Equal(t, 0, e.keyFetches(), "a token not this issuer's fetches nothing")
}

func TestAnIssuerDifferingByATrailingSlashStepsAside(t *testing.T) {
	e := newEnv(t)
	e.stepsAside(e.mint(map[string]any{"iss": issuerURL + "/"}))
}

func TestWhatIsNotAJWSStepsAside(t *testing.T) {
	e := newEnv(t)
	for _, tok := range []string{"opaque-token", "a.b.c", "eyJhbGciOiJFUzI1NiJ9.e30"} {
		e.stepsAside(tok)
	}
	none, err := e.fake.MintNone(map[string]any{"iss": "arbor", "sub": "x"})
	require.NoError(t, err)
	e.stepsAside(none)
	hs, err := e.fake.MintHS256(map[string]any{"iss": "arbor", "sub": "x"})
	require.NoError(t, err)
	e.stepsAside(hs)
}

// Step 2, alg: none and the HMAC confusion token naming this issuer are
// refused, never stepped aside from.
func TestAlgNoneIsRefused(t *testing.T) {
	e := newEnv(t)
	tok, err := e.fake.MintNone(e.claims(nil))
	require.NoError(t, err)
	e.refuses(tok, "token algorithm not accepted")
}

func TestHS256WithThePublicKeyAsTheSecretIsRefused(t *testing.T) {
	e := newEnv(t)
	tok, err := e.fake.MintHS256(e.claims(nil))
	require.NoError(t, err)
	e.refuses(tok, "token algorithm not accepted")
	assert.Equal(t, 0, e.keyFetches(), "refused before any key is looked up")
}

func TestAnAlgorithmTheFileDoesNotNameIsRefused(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Algorithms = []string{oidc.ES256} })
	e.refuses(e.mint(nil, fakeissuer.WithAlg(jose.EdDSA)), "token algorithm not accepted")
	e.accepts(e.mint(nil, es256()))
}

func TestAWrongTypIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(nil, fakeissuer.WithHeader("typ", "JWT")), "token type not accepted")
	e.refuses(e.mint(nil, fakeissuer.WithoutHeader("typ")), "token type not accepted")
	e.accepts(e.mint(nil, fakeissuer.WithHeader("typ", "application/at+jwt")))
}

func TestNoTypIsAcceptedWhenTheFileNamesNoTokenType(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.TokenType = "" })
	e.accepts(e.mint(nil, fakeissuer.WithoutHeader("typ")))
}

func TestNoKidIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(nil, fakeissuer.WithKid("")), "token names no signing key")
	assert.Equal(t, 0, e.keyFetches(), "the node never tries every key")
}

// Step 3: a signature by a key not in the set under a kid that is.
func TestASignatureByAKeyNotInTheSetIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(nil, fakeissuer.Unlisted()), "token signature not valid")
}

// Step 3: a key's alg, when the JWK names one, must match the header's.
func TestAKeysAlgMustMatchTheHeaders(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(nil, fakeissuer.WithHeader("alg", "EdDSA")) // an ES256 key's kid and signature, alg EdDSA
	e.refuses(tok, "token algorithm does not match its signing key")
}

// Step 4: exp, iat and nbf, each within skew, at the injected clock.
func TestAnExpiredTokenOneSecondPastTheSkewIsRefusedAndOneInsideIsNot(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(nil)
	e.clock.Advance(15*time.Minute + e.cfg.Skew - time.Second)
	e.accepts(tok)
	e.clock.Advance(2 * time.Second)
	e.refuses(tok, "token expired")
}

func TestAnIssueTimeInTheFuturePastTheSkewIsRefusedAndInsideIsNot(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	e.accepts(e.mint(map[string]any{"iat": now.Add(e.cfg.Skew - time.Second).Unix()}))
	e.refuses(e.mint(map[string]any{"iat": now.Add(e.cfg.Skew + time.Second).Unix()}), "token issued in the future")
}

func TestANotBeforeInTheFuturePastTheSkewIsRefusedAndInsideIsNot(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	e.accepts(e.mint(map[string]any{"nbf": now.Add(e.cfg.Skew - time.Second).Unix()}))
	e.refuses(e.mint(map[string]any{"nbf": now.Add(e.cfg.Skew + time.Second).Unix()}), "token not yet valid")
}

func TestTheTimeClaimsMustBeNumbersAndExpAndIatPresent(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"exp": nil}), "token has no expiry")
	e.refuses(e.mint(map[string]any{"iat": nil}), "token has no issue time")
	e.refuses(e.mint(map[string]any{"exp": "tomorrow"}), "token claim exp malformed")
	e.refuses(e.mint(map[string]any{"nbf": true}), "token claim nbf malformed")
}

func TestAWrongTenantIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"tid": "another-tenant"}), "token tenant not recognized")
	e.refuses(e.mint(map[string]any{"tid": nil}), "token tenant not recognized")
}

func TestAnyClaimsEntryMustEqualItsString(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Claims["region"] = "eu" })
	e.refuses(e.mint(nil), "token claim region not recognized")
	e.accepts(e.mint(map[string]any{"region": "eu"}))
}

func TestAnAudienceNamingNoAppOfTheFileIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"aud": "arbor:billing", "app": nil}), "token audience names no app of this node")
	e.refuses(e.mint(map[string]any{"aud": []string{"edge:uplink"}, "app": nil}), "token audience names no app of this node")
	e.refuses(e.mint(map[string]any{"aud": nil, "app": nil}), "token audience malformed")
	e.refuses(e.mint(map[string]any{"aud": 7, "app": nil}), "token audience malformed")
}

func TestAnAudienceArrayNamingTwoAppsNamesBoth(t *testing.T) {
	e := newEnv(t)
	id := e.accepts(e.mint(map[string]any{"aud": []string{"arbor:desk", "edge:blobs", "arbor:support"}, "app": nil}))
	assert.Equal(t, []string{"support", "desk"}, id.Apps, "the apps so named, in the file's order")
	assert.Equal(t, []string{"desk"}, e.accepts(e.mint(map[string]any{"aud": []string{"arbor:desk"}, "app": nil})).Apps, "a one-element array")
}

func TestAnAppClaimDisagreeingWithTheAudienceIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"aud": "arbor:support", "app": "desk"}), "token app claim disagrees with its audience")
	e.refuses(e.mint(map[string]any{"app": 1}), "token app claim disagrees with its audience")
	e.accepts(e.mint(map[string]any{"aud": []string{"arbor:support", "arbor:desk"}, "app": "desk"}))
}

func TestAnAudienceTemplateOfTheFilesOwn(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Audience = "https://arbor.example.test/{app}" })
	assert.Equal(t, []string{"desk"}, e.accepts(e.mint(map[string]any{"aud": "https://arbor.example.test/desk", "app": nil})).Apps)
	e.refuses(e.mint(map[string]any{"aud": "arbor:desk", "app": nil}), "token audience names no app of this node")
}

func TestNoJTIIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"jti": nil}), "token has no id")
	e.refuses(e.mint(map[string]any{"jti": ""}), "token has no id")
}

func TestNoSubjectIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"sub": nil}), "token has no subject")
	e.refuses(e.mint(map[string]any{"sub": 42}), "token has no subject")
}

func TestTheSubjectClaimIsTheFilesChoice(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Subject.Claim = "oid" })
	assert.Equal(t, agentSub, e.accepts(e.mint(map[string]any{"oid": agentSub, "sub": "ignored"})).Subject)
}

// Step 5: the subject's kind gives the audience, the longest prefix
// deciding; an unknown kind is refused.
func TestAnUnknownSubjectKindIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"sub": "robot:1"}), "token subject kind not recognized")
	e.refuses(e.mint(map[string]any{"sub": "session:abc"}), "token subject kind not recognized")
}

func TestTheLongestPrefixGivesTheAudience(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Subject.Kinds["user:bot:"] = "bot" })
	assert.Equal(t, domain.Audience("bot"), e.accepts(e.mint(map[string]any{"sub": "user:bot:7"})).Audience)
	assert.Equal(t, domain.Audience("member"), e.accepts(e.mint(nil)).Audience)
	assert.Equal(t, domain.Audience("agent"), e.accepts(e.mint(map[string]any{"sub": agentSub})).Audience)
}

func TestTheEmptyPrefixWithASubjectPrefix(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) {
		c.Subject.Kinds = map[string]domain.Audience{"": "staff"}
		c.Subject.Prefix = "example:"
	})
	id := e.accepts(e.mint(map[string]any{"sub": "8f3a2b", "act": map[string]any{"sub": "9c4d"}}))
	assert.Equal(t, "example:8f3a2b", id.Subject)
	assert.Equal(t, domain.Audience("staff"), id.Audience)
	assert.Equal(t, &domain.IdentityRef{Subject: "example:9c4d", Audience: "staff"}, id.Actor, "the actor's subject gets the prefix too")
}

// Step 6: the actor.
func TestActSubGivesTheActor(t *testing.T) {
	e := newEnv(t)
	id := e.accepts(e.mint(map[string]any{"act": map[string]any{"sub": agentSub}}))
	assert.Equal(t, userSub, id.Subject, "the person acted for")
	assert.Equal(t, &domain.IdentityRef{Subject: agentSub, Audience: "agent"}, id.Actor)
}

func TestANestedActIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"act": map[string]any{"sub": agentSub, "act": map[string]any{"sub": "service:x"}}}), "token actor nested")
}

func TestAMalformedActIsRefused(t *testing.T) {
	e := newEnv(t)
	for _, act := range []any{"agent:1", map[string]any{}, map[string]any{"sub": 7}, map[string]any{"sub": ""}} {
		e.refuses(e.mint(map[string]any{"act": act}), "token actor malformed")
	}
	e.refuses(e.mint(map[string]any{"act": map[string]any{"sub": "robot:1"}}), "token actor kind not recognized")
}

func TestActWithActorUnconfiguredIsRefused(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Actor = "" })
	e.refuses(e.mint(map[string]any{"act": map[string]any{"sub": agentSub}}), "token actor not accepted")
	assert.Nil(t, e.accepts(e.mint(nil)).Actor)
}

// Step 7: the attributes.
func TestFiftyOneGroupsAgainstTheDefaultMaxValuesAreRefused(t *testing.T) {
	e := newEnv(t)
	groups := make([]string, 51)
	for i := range groups {
		groups[i] = fmt.Sprintf("g%02d", i)
	}
	e.refuses(e.mint(map[string]any{"groups": groups}), "token attribute has too many values")
	assert.Len(t, e.accepts(e.mint(map[string]any{"groups": groups[:50]})).Attributes["groups"], 50)
}

func TestAGroupOf257BytesIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"groups": []string{"ok", strings.Repeat("g", 257)}}), "token attribute value malformed")
	e.accepts(e.mint(map[string]any{"groups": []string{strings.Repeat("g", 256)}}))
	e.refuses(e.mint(map[string]any{"groups": []string{"tier\n2"}}), "token attribute value malformed")
}

func TestAnAttributeThatIsANumberIsRefused(t *testing.T) {
	e := newEnv(t)
	e.refuses(e.mint(map[string]any{"groups": 7}), "token attribute malformed")
	e.refuses(e.mint(map[string]any{"groups": []any{"a", 7}}), "token attribute malformed")
	e.refuses(e.mint(map[string]any{"groups": map[string]any{"a": "b"}}), "token attribute malformed")
}

func TestAnAttributeThatIsOneStringIsOneValue(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Attributes["department"] = "dept" })
	id := e.accepts(e.mint(map[string]any{"dept": "Domain Users", "groups": nil}))
	assert.Equal(t, map[string][]string{"department": {"Domain Users"}}, id.Attributes, "kept verbatim; an absent claim is no attribute")
}

// Step 8: the name, dropped when it fails.
func TestANameOf65CharactersIsDroppedAndTheTokenStillGood(t *testing.T) {
	e := newEnv(t)
	assert.Empty(t, e.accepts(e.mint(map[string]any{"name": strings.Repeat("é", 65)})).Name)
	assert.Empty(t, e.accepts(e.mint(map[string]any{"name": "Ada\nLovelace"})).Name)
	assert.Empty(t, e.accepts(e.mint(map[string]any{"name": 7})).Name)
	assert.Equal(t, strings.Repeat("é", 64), e.accepts(e.mint(map[string]any{"name": strings.Repeat("é", 64)})).Name)
}

// The partition claim.
func TestThePartitionClaim(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, "acme", e.accepts(e.mint(map[string]any{"partition": "acme"})).Partition)
	assert.Empty(t, e.accepts(e.mint(nil)).Partition)
	e.refuses(e.mint(map[string]any{"partition": 3}), "token partition claim malformed")
	e.refuses(e.mint(map[string]any{"partition": "a b"}), "token partition claim malformed")
}

// Step 9: cnf carried, unverified, in Ext.
func TestCnfIsCarriedInExt(t *testing.T) {
	e := newEnv(t)
	cnf := map[string]any{"jkt": "0ZcOCORZNYy-DWpqq30jZyJGHTN0d2HglBV3uiguA4I"}
	id := e.accepts(e.mint(map[string]any{"cnf": cnf}))
	data, ok := id.ExtOf(oidc.ExtType)
	require.True(t, ok)
	ext, ok := data.(oidc.Ext)
	require.True(t, ok)
	want, err := json.Marshal(cnf)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(ext.Confirmation))
	assert.NotContains(t, fmt.Sprintf("%v %+v", id, id), "0ZcOCORZ", "an identity printed shows the extension's type only")
}

// The chain, unmarked: the provider's identity is accepted as it is. An
// identity with a reserved audience cannot come from it, since the boot
// refuses a file naming one (TestTheBootChecks: subject.kinds reserved).
func TestThroughTheChainUnmarkedTheIdentityIsAccepted(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(nil)
	id, ok, err := auth.Chain{Links: []domain.Authenticator{e.p}}.Authenticate(context.Background(), bearer(tok))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, userSub, id.Subject)
	assert.Equal(t, []string{"support"}, id.Apps)
}

// Logging: a refusal's class and the subject when one was read; never the
// token, a claim's value, the name, the groups, the jti or the tenant id.
func TestARefusalLogsItsClassAndSubjectOnly(t *testing.T) {
	e := newEnv(t)
	c := e.claims(map[string]any{"sub": "robot:7f1e", "name": "Grace Hopper", "groups": []string{"secret-group"}, "jti": "jti-unique-77"})
	tok, err := e.fake.Mint(c)
	require.NoError(t, err)
	e.refuses(tok, "token subject kind not recognized")
	expired := e.mint(map[string]any{"exp": t0.Add(-time.Hour).Unix(), "iat": t0.Add(-2 * time.Hour).Unix()})
	e.refuses(expired, "token expired")
	logs := e.logs.String()
	assert.Contains(t, logs, "token subject kind not recognized")
	assert.Contains(t, logs, "robot:7f1e", "the subject, once read")
	for _, secret := range []string{tok, expired, "Grace Hopper", "secret-group", "jti-unique-77", tenant} {
		assert.NotContains(t, logs, secret)
	}
}

func TestAReasonNeverEchoesAClaimsValue(t *testing.T) {
	e := newEnv(t)
	_, _, err := e.auth(e.mint(map[string]any{"tid": "tenant-value-x"}))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "tenant-value-x")
	assert.NotContains(t, err.Error(), tenant)
}

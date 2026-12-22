package auth_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/authtest"
	"github.com/loaapp/arbor/directory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

func bearerCred(tok string) domain.Credential {
	return domain.Credential{Scheme: domain.CredentialBearer, Token: tok}
}

// tampered is tok with its signature changed: the same claims, refused.
func tampered(tok string) string {
	i := strings.LastIndexByte(tok, '.')
	sig := []byte(tok[i+1:])
	if sig[0] == 'A' {
		sig[0] = 'B'
	} else {
		sig[0] = 'A'
	}
	return tok[:i+1] + string(sig)
}

func TestStaticKeepsTheContract(t *testing.T) {
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		s := auth.NewStatic(map[string]domain.Identity{
			"tok-ana": {Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsWrite}},
			"tok-bob": {Subject: "bob", Audience: "player"},
		})
		s.Revoke("tok-bob")
		return authtest.Harness{
			Authenticator: s,
			Good:          bearerCred("tok-ana"), Subject: "ana", Audience: "player", Scopes: []string{domain.ScopeSessionsWrite},
			Other:       bearerCred("eyJ.not.mine"),
			Malformed:   bearerCred("tok-bob"),
			Expire:      func(*testing.T) { s.Expire("tok-ana") },
			Unreachable: func(*testing.T) { s.Unavailable(true) },
		}
	})
}

func TestJWTKeepsTheContract(t *testing.T) {
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		clock := memory.NewClock(t0)
		// the scopes are the token's alone: the node's issuer also unions
		// its authorizer's (WithScopes), which the edge adds anyway
		iss := auth.NewIssuer(secret, "arbor", clock, auth.WithScopes(auth.StaticScopes{}))
		good, err := iss.MintUserToken(ctx, "alice", domain.AudienceCustomer, []string{domain.ScopeSessionsRead}, time.Hour)
		require.NoError(t, err)
		return authtest.Harness{
			Authenticator: auth.JWT{Verifier: iss},
			Good:          bearerCred(good), Subject: "alice", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsRead},
			Other:         domain.Credential{Scheme: "basic", Token: "Zm9vOmJhcg=="},
			Malformed:     bearerCred(tampered(good)),
			Expire:        func(*testing.T) { clock.Advance(time.Hour + time.Second) },
			NotApplicable: map[string]string{authtest.ScenarioUnreachable: "the node's issuer verifies with its own secret: there is no store or key set to lose"},
		}
	})
}

// countingReader counts the directory reads Users makes.
type countingReader struct {
	directory.Reader
	n *atomic.Int64
}

func (c countingReader) GetIdentity(ctx context.Context, subject string) (directory.ManagedIdentity, error) {
	c.n.Add(1)
	return c.Reader.GetIdentity(ctx, subject)
}

// usersHarness is the users authenticator over a directory store a test
// opened (the memory one here, SQLite and Postgres under the integration
// tag); unreachable makes that store unable to answer.
func usersHarness(t *testing.T, store directory.Store, unreachable func(t *testing.T)) authtest.Harness {
	t.Helper()
	clock := memory.NewClock(t0)
	iss := auth.NewIssuer(secret, "arbor", clock, auth.WithIdentityTTL(48*time.Hour))
	require.NoError(t, store.PutInvite(ctx, directory.Invite{Code: "c1", Subject: "u_sam", Audience: domain.AudienceEmployee,
		Attributes: map[string]string{"scopes": domain.ScopeSessionsWrite}, CreatedBy: "admin", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}, t0))
	m, err := store.RedeemInvite(ctx, "c1", "Sam", t0)
	require.NoError(t, err)
	good, err := iss.MintIdentityToken(ctx, m)
	require.NoError(t, err)
	plain, err := iss.MintUserToken(ctx, "alice", domain.AudienceEmployee, nil, time.Hour)
	require.NoError(t, err)
	n := &atomic.Int64{}
	h := authtest.Harness{
		Authenticator: auth.Users{Tokens: iss, Identities: countingReader{store, n}},
		Good:          bearerCred(good), Subject: "u_sam", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsWrite},
		Other:       bearerCred(plain),
		Malformed:   bearerCred(tampered(good)),
		Expire:      func(*testing.T) { clock.Advance(49 * time.Hour) },
		Unreachable: unreachable,
		Reads:       func() int { return int(n.Load()) },
	}
	if unreachable == nil {
		h.NotApplicable = map[string]string{authtest.ScenarioUnreachable: "the caller models no outage of this store"}
	}
	return h
}

func TestUsersKeepsTheContract(t *testing.T) {
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		s := dirmem.New()
		return usersHarness(t, s, func(*testing.T) { s.Unavailable(true) })
	})
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		s := dirmem.New()
		return usersHarness(t, s, func(*testing.T) { s.FailNext(dirmem.OpGetIdentity, nil) })
	})
}

func TestLocalKeepsTheContract(t *testing.T) {
	authtest.Run(t, func(t *testing.T) authtest.Harness {
		return authtest.Harness{
			Authenticator: auth.Local{Token: "s3cret-local", TrustLoopback: true},
			Good:          bearerCred("s3cret-local"), Subject: "local", Audience: domain.AudienceEmployee, Scopes: auth.AllScopes(),
			Other:      bearerCred("eyJ.some.jwt"),
			LocalTrust: true,
			NotApplicable: map[string]string{
				authtest.ScenarioRefusal:     "the static token matches or is somebody else's: there is no credential of its own to refuse",
				authtest.ScenarioExpiry:      "the static token does not expire",
				authtest.ScenarioUnreachable: "the static token is in memory: there is no store to lose",
			},
		}
	})
}

package arbor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
)

// An authenticator a composer adds runs after users and before the rest of
// the chain Config.Auth names, is advertised as custom, and may not
// produce the reserved service audience, which only the node's own
// authenticators answer (docs/2026-11-11-design-identity.md §2.2 point 3, §2.5).
func TestAnAddedAuthenticatorJoinsTheChainAndMayNotMintTheService(t *testing.T) {
	outside := auth.NewStatic(map[string]domain.Identity{
		"outside-ana": {Subject: "ana", Audience: "player"},
		"outside-svc": {Subject: "house", Audience: domain.AudienceService},
	})
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Auth: "local,jwt,users", Secret: "s", NodeID: "n", Behavior: "echo"},
		arbor.WithAuthenticator(outside))
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(context.Background()) })
	srv := httptest.NewServer(a.Handler)
	defer srv.Close()

	status, body := call(t, http.MethodGet, srv.URL+"/v1/capabilities", "", "")
	require.Equal(t, http.StatusOK, status)
	chain := body["auth"].(map[string]any)
	assert.Equal(t, []any{"users", "custom", "local", "jwt"}, chain["chain"])
	assert.Equal(t, []any{"local", "custom", "none"}, chain["tiers"])

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "outside-ana", "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "ana", body["subject"])

	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", "outside-svc", "")
	assert.Equal(t, http.StatusInternalServerError, status, body)
	assert.Equal(t, "internal.authenticator", body["code"])

	// the node's own issuer still answers the service audience
	tok, err := a.Issuer.MintUserToken(context.Background(), "builder", domain.AudienceService, nil, time.Hour)
	require.NoError(t, err)
	status, body = call(t, http.MethodGet, srv.URL+"/v1/me", tok, "")
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "service", body["audience"])
}

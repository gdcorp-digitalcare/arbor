package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Found by the 2026-10-02 soak: GET /v1/apps/{app}/sessions/{id} returns the session's
// pinned params verbatim, and those include the resolved model config per
// agent (SessionParams.Models) with the gateway's api_key, its fallbacks'
// keys, and any auth headers. Anyone who may read the session (its creator,
// a customer, at the exposed root; any employee) reads the provider
// credentials. The ledger's session envelope (ledger.go) carries the same
// sessionJSON. Settings-only credentials must never leave the node.
func TestSoakGetSessionDoesNotExposeModelCredentials(t *testing.T) {
	e := newEnv(t)
	params := domain.SessionParams{Vars: map[string]string{"X": "y"}, Models: map[string]domain.ModelConfig{
		"front": {Model: "m", BaseURL: "https://gw/v1", APIKey: "sk-secret-123", Headers: map[string]string{"Authorization": "Bearer hdr-secret-456"},
			Fallbacks: []domain.ModelConfig{{Model: "m2", APIKey: "sk-secret-789"}}},
	}}
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	e.deps.GetSession = getFn(func(_ context.Context, id string) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: domain.Session{
			ID:         "s1",
			Definition: domain.Definition{App: "demo", Release: "1.0.0", Params: raw},
			Status:     domain.SessionRunning,
			CreatedAt:  t0,
			Grants:     []domain.Grant{grant("alice", domain.ActionRead)},
		}}, nil
	})
	tok := e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.NotContains(t, body, "sk-secret-123")
	assert.NotContains(t, body, "sk-secret-789")
	assert.NotContains(t, body, "hdr-secret-456")
}

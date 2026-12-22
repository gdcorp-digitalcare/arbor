package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The open-session request's X-Arbor-Contract reaches the use case, and a
// contract_drift warning it returns is the response's warnings, beside the
// session (docs/2026-10-10-design-application.md §9). No header, no warnings field.
func TestCreateSessionCarriesContractDrift(t *testing.T) {
	e := newEnv(t)
	var got usecase.CreateSessionCmd
	e.deps.CreateSession = createFn(func(_ context.Context, c usecase.CreateSessionCmd) (usecase.CreateSessionResult, error) {
		got = c
		res := usecase.CreateSessionResult{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: c.App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0},
			Roots: map[string]string{"root": "a1"}}
		if c.Contract != "" && c.Contract != "served" {
			res.Warnings = []usecase.Warning{{Code: usecase.WarningContractDrift, Reason: "drifted",
				Details: []domain.Detail{{Field: "contract", Code: "served", Message: "the contract this session runs", Value: "served"}}}}
		}
		return res, nil
	})
	assert.Equal(t, "X-Arbor-Contract", httpapi.ContractHeader)

	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`, header(httpapi.ContractHeader, "stale"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "stale", got.Contract)
	body := decode(t, rec)
	assert.Equal(t, "s1", body["session_id"])
	assert.Equal(t, []any{map[string]any{"code": "contract_drift", "reason": "drifted",
		"details": []any{map[string]any{"field": "contract", "code": "served", "message": "the contract this session runs", "value": "served"}}}}, body["warnings"])

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`, header(httpapi.ContractHeader, "served"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, decode(t, rec), "warnings")

	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/demo/ingress/latest/sessions", `{}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Empty(t, got.Contract)
	assert.NotContains(t, decode(t, rec), "warnings")
}

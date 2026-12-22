package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type putPriceFn func(context.Context, []byte) (usecase.PriceSheetResult, error)

func (f putPriceFn) Do(ctx context.Context, raw []byte) (usecase.PriceSheetResult, error) {
	return f(ctx, raw)
}

type getPriceFn func(context.Context) (usecase.PriceSheetResult, error)

func (f getPriceFn) Do(ctx context.Context) (usecase.PriceSheetResult, error) { return f(ctx) }

// PUT takes the sheet itself as the body and needs the admin write scope;
// GET returns the effective sheet, with its version and whether it is the
// live one or the built-in one in headers: before any put, the built-in
// sheet (200, never not_found: it prices every call).
func TestPriceSheetRoutes(t *testing.T) {
	e := newEnv(t)
	var stored []byte
	e.deps.PutPriceSheet = putPriceFn(func(_ context.Context, raw []byte) (usecase.PriceSheetResult, error) {
		stored = raw
		return usecase.PriceSheetResult{Version: "v7", Sheet: raw}, nil
	})
	e.deps.GetPriceSheet = getPriceFn(func(context.Context) (usecase.PriceSheetResult, error) {
		if stored == nil {
			return usecase.PriceSheetResult{Version: "builtin-1", Sheet: []byte("version: builtin-1\n"), BuiltIn: true}, nil
		}
		return usecase.PriceSheetResult{Version: "v7", Sheet: stored}, nil
	})
	write := e.token(t, "ops", domain.AudienceService, domain.ScopeAdminWrite, domain.ScopeAdminRead)
	read := e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/price", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "version: builtin-1\n", rec.Body.String())
	assert.Equal(t, "builtin-1", rec.Header().Get("X-Arbor-Price-Sheet-Version"))
	assert.Equal(t, "builtin", rec.Header().Get("X-Arbor-Price-Sheet"))
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/price", "version: v7\nmodels: []\n", bearer(read), header("Content-Type", "application/yaml"))
	require.Equal(t, http.StatusForbidden, rec.Code, "read scope cannot put")
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/price", "version: v7\nmodels: []\n", bearer(write), header("Content-Type", "application/yaml"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "version: v7\nmodels: []\n", string(stored))
	assert.Contains(t, rec.Body.String(), `"version":"v7"`)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/price", nil, bearer(read))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "version: v7\nmodels: []\n", rec.Body.String())
	assert.Equal(t, "v7", rec.Header().Get("X-Arbor-Price-Sheet-Version"))
	assert.Equal(t, "live", rec.Header().Get("X-Arbor-Price-Sheet"))

	e.deps.PutPriceSheet, e.deps.GetPriceSheet = nil, nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/price", nil, bearer(read))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "a node without the store says so")
}

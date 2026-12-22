package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

func (e *env) wireProviders(list usecase.ModelLister) {
	sheet := func(_ context.Context, api, model string) (domain.ModelPrice, bool) {
		if api == "chat" && model == "qwen3.8-27b" {
			z, one := 0.0, 1.0
			return domain.ModelPrice{Input: &one, Output: &one, CacheRead: &z, CacheWrite: &z}, true
		}
		return domain.ModelPrice{}, false
	}
	listed, err := domain.NewEnvRefPolicy("ACCOUNT,CLOUDFLARE_GW_API_TOKEN", "")
	if err != nil {
		panic(err)
	}
	e.deps.Providers = &httpapi.Providers{
		List:    usecase.ListProviders{Store: e.cat, SheetPrice: sheet},
		Get:     usecase.GetProvider{Store: e.cat, SheetPrice: sheet},
		Models:  usecase.ListProviderModels{Store: e.cat, SheetPrice: sheet},
		Put:     usecase.PutProvider{Store: e.cat, Clock: e.clock, SheetPrice: sheet, EnvRefs: listed},
		Delete:  usecase.DeleteProvider{Store: e.cat},
		Refresh: usecase.RefreshProvider{Store: e.cat, Clock: e.clock, List: list, SheetPrice: sheet},
	}
}

// The providers' wire (docs/2026-10-08-design-providers.md §5): operators read,
// settings:write puts, refreshes and deletes; a provider is read redacted
// and a round trip keeps its credentials; a model carries price and the
// read-only sheet_price; the settings' JSON Schema completes the names.
func TestProvidersWire(t *testing.T) {
	e := newEnv(t)
	e.wireProviders(func(context.Context, domain.ModelConfig) ([]string, error) {
		return []string{"qwen3.8-27b", "llama-3.3"}, nil
	})
	h := e.handler()
	reader := bearer(e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead))
	writer := bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite))

	body := map[string]any{
		"api": "chat", "base_url": "https://gw.example/v1", "api_key": "sk-literal",
		"headers": map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}"},
		"models":  []map[string]any{{"id": "qwen3.8-27b", "offered": true, "note": "cheap"}},
	}
	decodeErr(t, do(t, h, http.MethodPut, "/v1/admin/providers/cf", body, reader), http.StatusForbidden)
	rec := do(t, h, http.MethodPut, "/v1/admin/providers/cf", body, writer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "cf", got["name"])
	assert.Equal(t, domain.Redacted, got["api_key"])
	assert.Equal(t, "ops", got["updated_by"])
	assert.Contains(t, got, "updated_at")
	assert.NotContains(t, got, "listed_at", "never listed")

	rec = do(t, h, http.MethodGet, "/v1/admin/providers", nil, reader)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Providers []map[string]any `json:"providers"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Providers, 1)
	assert.Equal(t, domain.Redacted, list.Providers[0]["api_key"])

	// the page's round trip of what it was shown
	got["note"] = "edited"
	delete(got, "name")
	rec = do(t, h, http.MethodPut, "/v1/admin/providers/cf", got, writer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored, err := e.cat.GetProvider(context.Background(), "cf")
	require.NoError(t, err)
	assert.Equal(t, "sk-literal", stored.APIKey, "[redacted] kept the stored key")
	assert.Equal(t, "edited", stored.Note)

	rec = do(t, h, http.MethodPost, "/v1/admin/providers/cf/refresh", nil, writer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/providers/cf/refresh", nil, reader), http.StatusForbidden)

	rec = do(t, h, http.MethodGet, "/v1/admin/providers/cf/models?offered=1", nil, reader)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var models struct {
		Models []map[string]any `json:"models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &models))
	require.Len(t, models.Models, 1)
	assert.Equal(t, "qwen3.8-27b", models.Models[0]["id"])
	assert.Equal(t, "cheap", models.Models[0]["note"], "the curation survived the refresh")
	assert.Contains(t, models.Models[0], "sheet_price")
	assert.NotContains(t, models.Models[0], "price")
	rec = do(t, h, http.MethodGet, "/v1/admin/providers/cf/models", nil, reader)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &models))
	assert.Len(t, models.Models, 2, "the new one, un-offered")

	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/settings/schema.json", nil, reader)
	require.Equal(t, http.StatusOK, rec.Code)
	var schema struct {
		Defs map[string]struct {
			Properties map[string]map[string]any `json:"properties"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &schema))
	assert.Equal(t, []any{"cf"}, schema.Defs["ModelConfig"].Properties["provider"]["enum"])

	decodeErr(t, do(t, h, http.MethodDelete, "/v1/admin/providers/cf", nil, reader), http.StatusForbidden)
	rec = do(t, h, http.MethodDelete, "/v1/admin/providers/cf", nil, writer)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	decodeErr(t, do(t, h, http.MethodGet, "/v1/admin/providers/cf", nil, reader), http.StatusNotFound)
}

func TestProvidersUnwiredAnswer503(t *testing.T) {
	e := newEnv(t)
	reader := bearer(e.token(t, "viewer", domain.AudienceEmployee, domain.ScopeAdminRead))
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/providers", nil, reader), http.StatusServiceUnavailable)
}

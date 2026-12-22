package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func TestGetSettingsJSONSchema(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/schema.json", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/schema+json", rec.Header().Get("Content-Type"))
	assert.Equal(t, string(catalog.SettingsJSONSchema(nil)), rec.Body.String())

	var s map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &s))
	assert.Equal(t, "https://loa.run/arbor/settings.schema.json", s["$id"])

	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/schema.json", nil), http.StatusUnauthorized)
	customer := e.token(t, "cust", domain.AudienceCustomer)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/settings/schema.json", nil, bearer(customer)), http.StatusForbidden)
}

func TestGetConfigurationReference(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/reference/configuration", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got usecase.ConfigurationReferenceDoc
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, usecase.ConfigurationReference{}.Do(), got)
	require.Len(t, got.Groups, 3)
	assert.Equal(t, "Access", got.Groups[0].Title)

	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/reference/configuration", nil), http.StatusUnauthorized)
}

package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// TestGetSettingsSchema checks the route is wired to catalog.SettingsSchema
// (content is domain's to test in depth; settings_schema_test.go covers
// drift) and that it needs admin:read.
func TestGetSettingsSchema(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/settings/schema", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Fields []catalog.SchemaField `json:"fields"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, catalog.SettingsSchema(nil), body.Fields)

	var names []string
	for _, f := range body.Fields {
		names = append(names, f.Path)
	}
	assert.Contains(t, names, "name")
	assert.Contains(t, names, "app")
	assert.NotContains(t, names, "gateway", "no gateway in the configuration")
	assert.Contains(t, names, "model")

	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/settings/schema", nil), http.StatusUnauthorized)
}

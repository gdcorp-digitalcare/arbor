package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The schema marks what may live only in the environment: a model's whole
// configuration (the app's, a role's, an agent's), an endpoint's URL,
// credential and headers, the capabilities and the schedules.
func TestSettingsSchemaHomes(t *testing.T) {
	homes := map[string]catalog.SettingsHome{}
	var walk func([]catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			homes[f.Path] = f.HomeOf()
			walk(f.Fields)
		}
	}
	walk(catalog.SettingsSchema(shipped()))
	for _, p := range []string{"app.model", "model", "actor.*.model", "http.*.url", "http.*.credential", "http.*.headers", "capability", "schedule", "app.tools"} {
		assert.Equal(t, catalog.HomeEnvironment, homes[p], p)
	}
	for _, p := range []string{"role", "var", "app", "app.budget", "actor", "actor.*.lifetime", "http", "http.*.timeout", "prompt", "tool"} {
		assert.Equal(t, catalog.HomeAny, homes[p], p)
	}
}

// A defaults document carrying an environment-only field is refused,
// req.invalid.params with one detail per field on its concrete path, code
// environment_only; everything else passes.
func TestCheckDefaultsDoc(t *testing.T) {
	ok := json.RawMessage(`{"role":{"user":["employee"]},"var":{"A":"1"},"app":{"budget":{"session_micros":5},"model":null},
	  "actor":{"front":{"lifetime":{"idle":"1h"}}},"http":{"crm":{"timeout":"5s"}},"prompt":{"style":{"text":"Be brief."}},"tool":{"lookup":{"description":"d"}}}`)
	require.NoError(t, catalog.CheckDefaultsDoc(nil, ok), "a null is a removal, not a value")

	bad := json.RawMessage(`{"app":{"model":{"model":"m"}},"model":{"smart":{"model":"x"}},
	  "actor":{"front":{"model":{"api_key":"k"},"lifetime":{"idle":"1h"}}},
	  "http":{"crm":{"url":"https://crm.example","credential":"secret:c","headers":{"X":"y"},"timeout":"5s"}},
	  "capability":{"arbor:http":false},"schedule":{"morning":{"spec":"0 7 * * *"}}}`)
	err := catalog.CheckDefaultsDoc(nil, bad)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	assert.Equal(t, map[string]string{
		"app.model":             "environment_only",
		"model.smart":           "environment_only",
		"actor.front.model":     "environment_only",
		"http.crm.url":          "environment_only",
		"http.crm.credential":   "environment_only",
		"http.crm.headers":      "environment_only",
		"capability.arbor:http": "environment_only",
		"schedule.morning":      "environment_only",
	}, fieldsOf(domain.As(err).Details))

	assert.Error(t, catalog.CheckDefaultsDoc(nil, json.RawMessage(`[1]`)), "a document is an object")
}

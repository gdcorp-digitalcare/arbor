package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A bundle's own defaults and endpoint URLs name only variables the node
// lists: a revision whose manifest names another is blocked at publish, at
// the key it sits under, naming the variable and the flag and no value.
func TestARevisionBlocksAManifestNamingAnUnlistedVariable(t *testing.T) {
	pol, err := domain.NewEnvRefPolicy("LISTED_KEY", "")
	require.NoError(t, err)
	w := domain.KernelSettings().WithEnvRefs(pol)
	m := domain.Manifest{
		Roots:  []string{"a"},
		Agents: map[string]domain.AgentDef{"a": {Defaults: json.RawMessage(`{"model":"m","api_key":"${UNLISTED_KEY}","base_url":"https://x/${LISTED_KEY}","headers":{"x-k":"${ARBOR_SECRET}"},"fallbacks":[{"model":"f","api_key":"${HOME}"}]}`)}},
		HTTP:   map[string]domain.HTTPEndpointDecl{"api": {URL: "https://api.example/${AWS_SECRET_ACCESS_KEY}"}, "ok": {URL: "https://api.example/${LISTED_KEY}"}},
	}
	check := catalog.CheckRevision(w, m, domain.AppSettings{App: "care"}, nil, nil)
	var fields, text []string
	for _, d := range check.Blocking {
		if d.Code == "env_ref" {
			fields = append(fields, d.Field)
			text = append(text, d.Message)
		}
	}
	assert.ElementsMatch(t, []string{"agent.a.defaults.api_key", "agent.a.defaults.headers.x-k", "agent.a.defaults.fallbacks[0].api_key", "http.api.url"}, fields)
	all := strings.Join(text, " ")
	for _, v := range []string{"UNLISTED_KEY", "ARBOR_SECRET", "HOME", "AWS_SECRET_ACCESS_KEY", "--env-refs"} {
		assert.Contains(t, all, v)
	}
	assert.Error(t, check.Err())
}

package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The one refusal every consumer of a "secret:" value shares
// (domain.CheckNoNodeSecretRef): a configuration that names a secret the
// node keeps for itself is refused at the write, req.invalid, with a detail
// whose field is the key it was written at, one per value.
func settingsDocFields(t *testing.T, doc string) map[string]string {
	t.Helper()
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(doc), &s))
	err := domain.ValidateSettingsDocShape(s)
	got := map[string]string{}
	if err == nil {
		return got
	}
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	for _, d := range domain.As(err).Details {
		if d.Code == "node_owned" {
			got[d.Field] = d.Code
		}
	}
	return got
}

func TestASettingsDocumentNamingTheNodesSecretsIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want []string
	}{
		{"arbor:http endpoint header and credential",
			`{"http":{"crm":{"url":"https://crm.example","credential":"secret:fleet-key.active","headers":{"X-Key":"secret:Fleet-Key.kid","X-Tenant":"acme"}}}}`,
			[]string{"http.crm.credential", "http.crm.headers.X-Key"}},
		{"model provider api_key and header",
			`{"model":{"smart":{"provider":"openai","model":"m","api_key":"secret:env/fleet-key.active","headers":{"X-Gw":"secret:CODING-HOST-KEY"}}}}`,
			[]string{"model.smart.api_key", "model.smart.headers.X-Gw"}},
		{"an actor's model override",
			`{"actor":{"front":{"model":{"provider":"openai","model":"m","base_url":"secret:app/coding-host-key.v2"}}}}`,
			[]string{"actor.front.model.base_url"}},
		{"coding.env",
			`{"coding":{"env":{"NPM_TOKEN":"secret:fleet-key.kid","MODE":"test"}}}`,
			[]string{"coding.env.NPM_TOKEN"}},
		{"coding repo auth",
			`{"coding":{"repo":{"app":{"url":"https://git.example/app.git","auth":"secret:participant/coding-host-key"}}}}`,
			[]string{"coding.repo.app.auth"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := settingsDocFields(t, tc.doc)
			var fields []string
			for f := range got {
				fields = append(fields, f)
			}
			assert.ElementsMatch(t, tc.want, fields)
		})
	}
	// the app's own secrets, an environment reference and a literal that only
	// looks like a reserved name are not the node's
	for _, doc := range []string{
		`{"http":{"crm":{"url":"https://crm.example","credential":"secret:crm","headers":{"X":"${CRM}"}}}}`,
		`{"coding":{"env":{"NPM_TOKEN":"secret:my-coding-host-key","B":"fleet-key.x"}}}`,
	} {
		assert.Empty(t, settingsDocFields(t, doc), doc)
	}
}

func TestAnOutboundTargetNamingTheNodesSecretsIsRefused(t *testing.T) {
	target := domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x", Auth: domain.OutboundAuthBearer,
		Credential: "secret:fleet-key.active", Headers: map[string]string{"X-Api-Key": "secret:coding-host-key", "X-Tenant": "acme"}}
	fields := map[string]bool{}
	for _, d := range domain.OutboundTargetDetails("outbound", target) {
		if d.Code == "node_owned" {
			fields[d.Field] = true
		}
	}
	assert.Equal(t, map[string]bool{"outbound.credential": true, "outbound.headers.X-Api-Key": true}, fields)

	ok := target
	ok.Credential, ok.Headers = "secret:hook", map[string]string{"X-Api-Key": "secret:hook"}
	assert.Empty(t, domain.OutboundTargetDetails("outbound", ok))
}

func TestAConnectionRecipeNamingTheNodesSecretsIsRefused(t *testing.T) {
	for _, r := range []domain.ConnectionRecipe{oauthRecipe(), {Name: "mcp-x", Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp"}} {
		r.ClientSecret = "secret:fleet-key.kid-1"
		got := recipeFields(t, r.Validate())
		assert.Equal(t, "node_owned", got["client_secret"], r.Kind)
		assert.True(t, domain.HasCode(r.Validate(), "req.invalid"))
	}
}

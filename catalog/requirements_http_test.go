package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func httpReqManifest(t *testing.T) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "support", "roots": []string{"front"},
		"session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": []string{"arbor:http"},
		"http": map[string]any{
			"billing": map[string]any{"url": "https://billing.example/api", "description": "Billing", "auth": map[string]any{"header": "Authorization", "prefix": "Bearer "}},
			"weather": map[string]any{"url": "https://api.weather.gov"},
			"later":   map[string]any{"auth": map[string]any{"query": "key"}},
		},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

func detailFields(ds []domain.Detail) map[string]string {
	out := map[string]string{}
	for _, d := range ds {
		out[d.Field] = d.Code
	}
	return out
}

// Each declared endpoint says what the environment must give it: a URL
// from somewhere, and a credential when it declares auth.
func TestRequirementsOfHTTPEndpoints(t *testing.T) {
	m := httpReqManifest(t)
	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)
	require.Len(t, reqs.HTTP, 3)
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "billing", Description: "Billing", URL: "https://billing.example/api", URLSource: domain.HTTPFromBundle, NeedsCredential: true}, reqs.HTTP[0])
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "later", NeedsCredential: true}, reqs.HTTP[1])
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "weather", URL: "https://api.weather.gov", URLSource: domain.HTTPFromBundle, Satisfied: true}, reqs.HTTP[2])

	s := domain.AppSettings{HTTP: map[string]domain.HTTPEndpointSettings{
		"billing": {Credential: "sk-literal-123456"},
		"later":   {URL: "${LATER_URL}", Credential: "secret:later"},
	}}
	reqs = catalog.RequirementsOf(nil, m, s, nil, nil)
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "billing", Description: "Billing", URL: "https://billing.example/api", URLSource: domain.HTTPFromBundle,
		NeedsCredential: true, Credential: domain.Redacted, Satisfied: true}, reqs.HTTP[0], "a literal is shown redacted")
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "later", URL: "${LATER_URL}", URLSource: domain.HTTPFromSettings,
		NeedsCredential: true, Credential: "secret:later", Satisfied: true}, reqs.HTTP[1], "a reference is shown as it is")
}

// What a session could not run without blocks a revision and a session
// (CrashRiskDetails); what the operator should look at is a warning.
func TestCheckRevisionHTTP(t *testing.T) {
	m := httpReqManifest(t)
	check := catalog.CheckRevision(nil, m, domain.AppSettings{HTTP: map[string]domain.HTTPEndpointSettings{
		"stray":   {URL: "https://stray.example"},
		"weather": {URL: "https://10.0.0.7/api"},
	}}, nil, nil)
	blocking := detailFields(check.Blocking)
	assert.Equal(t, "required", blocking["http.billing.credential"])
	assert.Equal(t, "required", blocking["http.later.url"])
	assert.Equal(t, "required", blocking["http.later.credential"])
	assert.NotContains(t, blocking, "http.weather.url")
	warnings := detailFields(check.Warnings)
	assert.Equal(t, catalog.CodeUnused, warnings["http.stray"])
	assert.Equal(t, "private_host", warnings["http.weather.url"])

	ok := catalog.CheckRevision(nil, m, domain.AppSettings{HTTP: map[string]domain.HTTPEndpointSettings{
		"billing": {Credential: "secret:billing"}, "later": {URL: "https://later.example", Credential: "${LATER}"},
	}}, nil, nil)
	assert.Empty(t, ok.Blocking)

	err := catalog.CheckCrashRisk(m, domain.AppSettings{})
	require.Error(t, err)
	assert.Contains(t, detailFields(domain.As(err).Details), "http.billing.credential")

	warn := detailFields(catalog.RequirementWarnings(catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)))
	assert.Equal(t, "required", warn["http.billing.credential"])
	assert.Equal(t, "required", warn["http.later.url"])
}

// An endpoint whose auth names a connection needs no credential of the
// settings: its credential is the calling actor's holder's token.
func TestAConnectionsEndpointNeedsNoCredentialSetting(t *testing.T) {
	m := domain.Manifest{HTTP: map[string]domain.HTTPEndpointDecl{"jira": {URL: "https://api.atlassian.com", Auth: &domain.HTTPAuth{Connection: "jira"}}}}
	reqs := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)
	require.Len(t, reqs.HTTP, 1)
	assert.Equal(t, catalog.HTTPRequirement{Endpoint: "jira", URL: "https://api.atlassian.com", URLSource: domain.HTTPFromBundle, Connection: "jira", Satisfied: true}, reqs.HTTP[0])
	assert.Empty(t, catalog.CrashRiskDetails(m, domain.AppSettings{}), "a session opens without one")
}

package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func httpManifest(t *testing.T, http map[string]any) (domain.Manifest, error) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "support", "roots": []string{"front"}, "session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": []string{"arbor:http"},
		"http":    http,
	})
	require.NoError(t, err)
	return domain.ParseManifest(raw)
}

func fieldsOf(err error) []string {
	var out []string
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			out = append(out, d.Field)
		}
	}
	return out
}

// A bundle declares its endpoints by name, never a secret: the manifest
// keeps them typed (Manifest.HTTP) and validates their shape.
func TestAManifestDeclaresHTTPEndpoints(t *testing.T) {
	m, err := httpManifest(t, map[string]any{
		"billing": map[string]any{"url": "https://billing.example/api/v2", "auth": map[string]any{"header": "Authorization", "prefix": "Bearer "},
			"methods": []string{"GET", "POST"}, "idempotency": "Idempotency-Key", "timeout": "10s"},
		"weather": map[string]any{"url": "https://api.weather.gov", "methods": []string{"GET"}},
		"news":    map[string]any{"url": "https://api.nytimes.com/svc", "hosts": []string{"www.nytimes.com", "*.nyt.com"}, "auth": map[string]any{"query": "api-key"}},
		"later":   map[string]any{"description": "the URL comes from settings"},
		"local":   map[string]any{"url": "http://127.0.0.1:9000"},
	})
	require.NoError(t, err)
	require.Len(t, m.HTTP, 5)
	b := m.HTTP["billing"]
	assert.Equal(t, "https://billing.example/api/v2", b.URL)
	require.NotNil(t, b.Auth)
	assert.Equal(t, "Authorization", b.Auth.Header)
	assert.Equal(t, 10*time.Second, b.Timeout.D())
	assert.Equal(t, []string{"GET", "POST"}, b.Methods)
}

func TestAManifestRefusesABadHTTPEndpoint(t *testing.T) {
	cases := map[string]struct {
		decl  map[string]any
		field string
	}{
		"name":           {map[string]any{"Billing": map[string]any{"url": "https://x.example"}}, "http.Billing"},
		"plain http":     {map[string]any{"b": map[string]any{"url": "http://billing.example"}}, "http.b.url"},
		"no host":        {map[string]any{"b": map[string]any{"url": "https://"}}, "http.b.url"},
		"query":          {map[string]any{"b": map[string]any{"url": "https://x.example/a?k=v"}}, "http.b.url"},
		"userinfo":       {map[string]any{"b": map[string]any{"url": "https://u:p@x.example/a"}}, "http.b.url"},
		"method":         {map[string]any{"b": map[string]any{"url": "https://x.example", "methods": []string{"FETCH"}}}, "http.b.methods[0]"},
		"host pattern":   {map[string]any{"b": map[string]any{"url": "https://x.example", "hosts": []string{"https://y.example"}}}, "http.b.hosts[0]"},
		"wild in middle": {map[string]any{"b": map[string]any{"url": "https://x.example", "hosts": []string{"a.*.example"}}}, "http.b.hosts[0]"},
		"two auths":      {map[string]any{"b": map[string]any{"url": "https://x.example", "auth": map[string]any{"header": "X-Key", "query": "key"}}}, "http.b.auth"},
		"empty auth":     {map[string]any{"b": map[string]any{"url": "https://x.example", "auth": map[string]any{}}}, "http.b.auth"},
		"refused header": {map[string]any{"b": map[string]any{"url": "https://x.example", "auth": map[string]any{"header": "Cookie"}}}, "http.b.auth.header"},
		"timeout":        {map[string]any{"b": map[string]any{"url": "https://x.example", "timeout": "-1s"}}, "http.b.timeout"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := httpManifest(t, c.decl)
			require.Error(t, err)
			assert.Contains(t, fieldsOf(err), c.field)
		})
	}
}

// Settings hold the environment's values: the URL, the credential and the
// headers' values (references only: a literal is refused), a timeout.
func TestHTTPSettingsAreValidatedForShape(t *testing.T) {
	ok := domain.AppSettings{App: "support", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer")}}, HTTP: map[string]domain.HTTPEndpointSettings{
		"billing": {URL: "${BILLING_URL}", Credential: "secret:ftai/billing-token", Headers: map[string]string{"X-Tenant": "${TENANT}"}},
		"news":    {Credential: "${NYT_KEY}", URL: "https://api.nytimes.com/svc"},
	}}
	require.NoError(t, domain.ValidateSettingsShape(ok))

	bad := domain.AppSettings{App: "support", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer")}}, HTTP: map[string]domain.HTTPEndpointSettings{
		"Bad":     {},
		"billing": {URL: "ftp://x.example", Headers: map[string]string{"Host": "evil.example", "bad header": "v"}},
		"crm":     {URL: "https://crm.example", Credential: "sk-literal", Headers: map[string]string{"X-Tenant": "acme"}},
	}}
	err := domain.ValidateSettingsShape(bad)
	require.Error(t, err)
	fields := fieldsOf(err)
	assert.Contains(t, fields, "http.Bad")
	assert.Contains(t, fields, "http.billing.url")
	assert.Contains(t, fields, "http.billing.headers.Host")
	assert.Contains(t, fields, "http.billing.headers.bad header")
	codes := map[string]string{}
	for _, d := range domain.As(err).Details {
		codes[d.Field] = d.Code
	}
	assert.Equal(t, "format.secret_ref", codes["http.crm.credential"], "a literal credential is refused")
	assert.Equal(t, "format.secret_ref", codes["http.crm.headers.X-Tenant"], "a literal header value is refused")
}

// A session pins each declared endpoint merged with its settings: the
// settings' URL over the bundle's, references kept as references, and
// settings for an endpoint the bundle does not declare left out.
func TestPinHTTPMergesTheDeclarationWithTheSettings(t *testing.T) {
	ten := domain.Duration(10 * time.Second)
	fifteen := domain.Duration(15 * time.Second)
	decls := map[string]domain.HTTPEndpointDecl{
		"billing": {URL: "https://billing.example/api", Auth: &domain.HTTPAuth{Header: "Authorization", Prefix: "Bearer "}, Methods: []string{"GET"}, Timeout: &ten},
		"weather": {URL: "https://api.weather.gov"},
	}
	settings := map[string]domain.HTTPEndpointSettings{
		"billing": {URL: "${BILLING_URL}", Credential: "secret:billing", Headers: map[string]string{"X-Tenant": "t"}, Timeout: &fifteen},
		"stray":   {URL: "https://stray.example"},
	}
	pins := domain.PinHTTP(decls, settings)
	require.Len(t, pins, 2)
	b := pins["billing"]
	assert.Equal(t, "${BILLING_URL}", b.URL)
	assert.Equal(t, domain.HTTPFromSettings, b.URLSource)
	assert.Equal(t, "secret:billing", b.Credential)
	assert.Equal(t, 15*time.Second, b.Timeout.D())
	assert.Equal(t, []string{"GET"}, b.Methods)
	assert.Equal(t, "Bearer ", b.Auth.Prefix)
	w := pins["weather"]
	assert.Equal(t, "https://api.weather.gov", w.URL)
	assert.Equal(t, domain.HTTPFromBundle, w.URLSource)
	assert.Nil(t, domain.PinHTTP(nil, settings))
}

// A credential or a header is shown as a reference, never as a literal:
// the read redacts it, a PUT of the redacted read keeps what is stored,
// and a session's pinned params are redacted the same way.
func TestHTTPCredentialsAreRedacted(t *testing.T) {
	s := domain.AppSettings{App: "a", HTTP: map[string]domain.HTTPEndpointSettings{
		"billing": {Credential: "sk-live-1234567890", Headers: map[string]string{"X-Tenant": "ftai", "X-Key": "${KEY}"}},
		"news":    {Credential: "${NYT_KEY}"},
	}}
	r := domain.RedactSettings(s)
	assert.Equal(t, domain.Redacted, r.HTTP["billing"].Credential)
	assert.Equal(t, domain.Redacted, r.HTTP["billing"].Headers["X-Tenant"])
	assert.Equal(t, "${KEY}", r.HTTP["billing"].Headers["X-Key"])
	assert.Equal(t, "${NYT_KEY}", r.HTTP["news"].Credential)
	assert.Equal(t, "sk-live-1234567890", s.HTTP["billing"].Credential, "the caller's settings are untouched")

	back, err := domain.ResolveRedactedSettings(r, &s)
	require.NoError(t, err)
	assert.Equal(t, "sk-live-1234567890", back.HTTP["billing"].Credential)
	assert.Equal(t, "ftai", back.HTTP["billing"].Headers["X-Tenant"])
	_, err = domain.ResolveRedactedSettings(r, nil)
	require.Error(t, err)
	assert.Contains(t, fieldsOf(err), "http.billing.credential")

	params, _ := json.Marshal(domain.SessionParams{HTTP: domain.PinHTTP(
		map[string]domain.HTTPEndpointDecl{"billing": {URL: "https://b.example"}}, s.HTTP)})
	shown := string(domain.RedactParams(params))
	assert.NotContains(t, shown, "sk-live-1234567890")
	assert.NotContains(t, shown, "ftai")
	assert.Contains(t, shown, "${KEY}")
}

// The key is what replay matches on: method, canonical URL and the body's
// digest; stable for the same request.
func TestHTTPKeyIsStable(t *testing.T) {
	a := domain.HTTPKey("GET", "https://b.example/x?a=1&b=2", nil)
	assert.Equal(t, a, domain.HTTPKey("GET", "https://b.example/x?a=1&b=2", []byte{}))
	assert.NotEqual(t, a, domain.HTTPKey("POST", "https://b.example/x?a=1&b=2", nil))
	assert.NotEqual(t, domain.HTTPKey("POST", "https://b.example/x", []byte(`{"a":1}`)), domain.HTTPKey("POST", "https://b.example/x", []byte(`{"a":2}`)))
	assert.Regexp(t, `^GET https://b\.example/x\?a=1&b=2 b=[0-9a-f]{64}$`, a)
}

// The counters a call adds: the totals and the endpoint's own.
func TestHTTPMeter(t *testing.T) {
	m := domain.HTTPMeter("billing", 10, 912)
	assert.Equal(t, domain.Meter{"http_calls": 1, "http_bytes_out": 10, "http_bytes_in": 912, "http_calls.billing": 1, "http_bytes_in.billing": 912}, m)
	assert.ElementsMatch(t, []string{"http_calls", "http_bytes_out", "http_bytes_in", "http_calls.billing", "http_bytes_in.billing"}, domain.HTTPCounters("billing"))
}

func TestDecodeHTTPExchange(t *testing.T) {
	x := domain.HTTPExchange{V: 1, Endpoint: "billing", Request: domain.HTTPMessage{Method: "GET", URL: "https://b.example/x"}}
	raw, _ := json.Marshal(x)
	got, err := domain.DecodeHTTPExchange(domain.Artifact{Ref: "art_1", Mime: domain.HTTPExchangeMIME}, raw)
	require.NoError(t, err)
	assert.Equal(t, "art_1", got.Ref)
	assert.Equal(t, "billing", got.Endpoint)
	_, err = domain.DecodeHTTPExchange(domain.Artifact{Ref: "art_2", Mime: domain.ExchangeMIME}, raw)
	assert.True(t, domain.HasCode(err, "not_found.http_exchange"))
}

// A tool call's handle keeps the counters a host module adds on it
// (StepCall.Count): the loop commits them with the call's result.
func TestAToolCallRecorderKeepsCounters(t *testing.T) {
	r := domain.NewToolCallRecorder("c1")
	var sc domain.StepCall = &stepCallOnRecorder{r}
	sc.Count(domain.Meter{"http_calls": 1})
	sc.Count(domain.Meter{"http_calls": 1, "http_bytes_in": 5})
	assert.Equal(t, domain.Meter{"http_calls": 2, "http_bytes_in": 5}, r.Counted())
}

type stepCallOnRecorder struct{ *domain.ToolCallRecorder }

func (stepCallOnRecorder) Emit(string, json.RawMessage)                     {}
func (stepCallOnRecorder) EmitFor(string, json.RawMessage, domain.EntryFor) {}
func (stepCallOnRecorder) State(string) json.RawMessage                     { return nil }
func (stepCallOnRecorder) UpdateState(string, func(json.RawMessage) (json.RawMessage, error)) error {
	return nil
}
func (stepCallOnRecorder) JournalAs(json.RawMessage) {}

// A stored exchange reads back with what its record redacted, by path
// (Redacted): the URL's credential parameter, a credential header, a
// body a resolved secret was scrubbed from, on either side; none for a
// record with nothing hidden.
func TestDecodeHTTPExchange_SaysWhatWasRedacted(t *testing.T) {
	x := domain.HTTPExchange{V: 1, Endpoint: "billing",
		Request: domain.HTTPMessage{Method: "GET", URL: "https://b.example/x?key=" + domain.Redacted,
			Headers: map[string]string{"Authorization": "Bearer " + domain.Redacted, "Accept": "application/json"}},
		Response: &domain.HTTPMessage{Status: 200, Headers: map[string]string{"X-Echo": domain.Redacted}, Body: `{"token":"` + domain.Redacted + `"}`}}
	raw, _ := json.Marshal(x)
	got, err := domain.DecodeHTTPExchange(domain.Artifact{Ref: "art_1", Mime: domain.HTTPExchangeMIME}, raw)
	require.NoError(t, err)
	assert.Equal(t, []string{"request.url", "request.headers.Authorization", "response.headers.X-Echo", "response.body"}, got.Redacted)

	plain, _ := json.Marshal(domain.HTTPExchange{V: 1, Request: domain.HTTPMessage{Method: "GET", URL: "https://b.example/x"}})
	got, err = domain.DecodeHTTPExchange(domain.Artifact{Ref: "art_2", Mime: domain.HTTPExchangeMIME}, plain)
	require.NoError(t, err)
	assert.Empty(t, got.Redacted)
}

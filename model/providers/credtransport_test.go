package providers_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
)

// credSource is a CredentialSource the tests drive: the token it serves, how
// many times it was asked and expired, and the token it serves after Expire.
type credSource struct {
	mu      sync.Mutex
	token   string
	next    string
	calls   int
	expired int
	apps    []string
	err     error
}

func (s *credSource) Credential(_ context.Context, in domain.SecretContext) (domain.AccessToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.apps = append(s.apps, in.App)
	if s.err != nil {
		return domain.AccessToken{}, s.err
	}
	return domain.AccessToken{Value: s.token}, nil
}

func (s *credSource) Expire(domain.SecretContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expired++
	if s.next != "" {
		s.token = s.next
	}
}

func (s *credSource) set(token string) { s.mu.Lock(); s.token = token; s.mu.Unlock() }

func (s *credSource) asked() int { s.mu.Lock(); defer s.mu.Unlock(); return s.calls }

// credSources is a CredentialSources over named bindings.
type credSources struct {
	byName map[string]domain.CredentialBinding
	looked int
}

func (c *credSources) Lookup(_ context.Context, app, name string) (domain.CredentialBinding, error) {
	c.looked++
	b, ok := c.byName[name]
	if !ok {
		return domain.CredentialBinding{}, domain.New("not_found.credential_source", "no credential source "+name)
	}
	return b, nil
}

// httpFake is a provider that sends the requests its tests ask for, through
// the client the registry built for it.
type httpFake struct{ ep model.Endpoint }

func (httpFake) Name() string                     { return "mine" }
func (httpFake) Capabilities() model.Capabilities { return model.Capabilities{} }
func (httpFake) Generate(context.Context, model.Request) iter.Seq2[model.Event, error] {
	return func(func(model.Event, error) bool) {}
}

// do sends one request the way a provider does: the endpoint's own headers,
// then the client.
func (f httpFake) do(ctx context.Context, method, target string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	for k, v := range f.ep.Headers {
		req.Header.Set(k, v)
	}
	return f.ep.HTTPClient.Do(req)
}

// gateway is a model gateway on loopback: it records each request's
// authorization and answers by a function of it.
type gateway struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func newGateway(t *testing.T, answer func(auth string) int) *gateway {
	g := &gateway{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.seen = append(g.seen, r.Header.Get("Authorization"))
		g.mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(answer(r.Header.Get("Authorization")))
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *gateway) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.seen...)
}

// host is the gateway's host:port, as a hosts entry spells it.
func (g *gateway) host(t *testing.T) string {
	u, err := url.Parse(g.URL)
	require.NoError(t, err)
	return u.Host
}

func credConfig(base string) domain.ModelConfig {
	return domain.ModelConfig{Model: "m", API: "mine", BaseURL: base, Headers: map[string]string{"Authorization": "Bearer ${credential:gw}"}}
}

func credRegistry(src *credSource, hosts ...string) (*providers.Registry, *credSources, *int) {
	built := new(int)
	cs := &credSources{byName: map[string]domain.CredentialBinding{"gw": {Source: src, Hosts: hosts, Apps: []string{"support", "billing"}, ID: "v1"}}}
	r := providers.New()
	r.Credentials = cs
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { *built++; return httpFake{ep}, nil })
	return r, cs, built
}

func TestACredentialHeaderIsFilledPerRequestAndTheClientIsReused(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	src := &credSource{token: "tok-1"}
	r, _, built := credRegistry(src, g.host(t))
	ctx := context.Background()

	for i, tok := range []string{"tok-1", "tok-2", "tok-3"} {
		src.set(tok)
		p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
		require.NoError(t, err)
		resp, err := p.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
		require.NoError(t, err, i)
		_ = resp.Body.Close()
	}
	assert.Equal(t, []string{"Bearer tok-1", "Bearer tok-2", "Bearer tok-3"}, g.requests())
	assert.Equal(t, 1, *built, "three refreshes, one client")
	assert.Equal(t, []string{"support", "support", "support"}, src.apps, "the call's app reaches the source")
}

func TestTheEndpointHoldsNoTokenAndNoCredentialHeader(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	src := &credSource{token: "tok-planted-9f3"}
	r, _, _ := credRegistry(src, g.host(t))
	var got model.Endpoint
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { got = ep; return httpFake{ep}, nil })
	_, err := r.ForIn(context.Background(), domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprintf("%+v", got.Headers), "tok-planted-9f3")
	assert.NotContains(t, got.Headers, "Authorization", "the transport sets it on each request")
	assert.Zero(t, src.asked(), "building the client asks nothing of the source")
	// a changed declaration is another client; the same one is not
	r2 := r
	r2.Credentials = &credSources{byName: map[string]domain.CredentialBinding{"gw": {Source: src, Hosts: []string{g.host(t)}, Apps: []string{"support"}, ID: "v2"}}}
	built := 0
	r2.Register("mine", func(ep model.Endpoint) (model.Provider, error) { built++; return httpFake{ep}, nil })
	_, err = r2.ForIn(context.Background(), domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	_, err = r2.ForIn(context.Background(), domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	assert.Equal(t, 1, built)
}

func TestA401ExpiresTheTokenAndRetriesOnceWhenTheBodyCanBeReplayed(t *testing.T) {
	g := newGateway(t, func(auth string) int {
		if auth == "Bearer new" {
			return 200
		}
		return 401
	})
	src := &credSource{token: "old", next: "new"}
	r, _, _ := credRegistry(src, g.host(t))
	ctx := context.Background()
	p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)

	// bytes.Reader: the request has a GetBody
	resp, err := p.(httpFake).do(ctx, http.MethodPost, g.URL+"/chat", bytes.NewReader([]byte(`{"a":1}`)))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, []string{"Bearer old", "Bearer new"}, g.requests())
	assert.Equal(t, 1, src.expired)

	// a token that keeps being refused is retried once, not forever
	g2 := newGateway(t, func(string) int { return 401 })
	src2 := &credSource{token: "a", next: "b"}
	r2, _, _ := credRegistry(src2, g2.host(t))
	p2, err := r2.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g2.URL))
	require.NoError(t, err)
	resp, err = p2.(httpFake).do(ctx, http.MethodGet, g2.URL+"/x", nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 401, resp.StatusCode)
	assert.Equal(t, []string{"Bearer a", "Bearer b"}, g2.requests())
}

func TestA401IsReturnedAsItIsWhenTheBodyCannotBeReplayed(t *testing.T) {
	g := newGateway(t, func(string) int { return 401 })
	src := &credSource{token: "old", next: "new"}
	r, _, _ := credRegistry(src, g.host(t))
	ctx := context.Background()
	p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	// a streamed body: no GetBody
	resp, err := p.(httpFake).do(ctx, http.MethodPost, g.URL+"/chat", io.NopCloser(strings.NewReader(`{"a":1}`)))
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 401, resp.StatusCode)
	assert.Equal(t, []string{"Bearer old"}, g.requests(), "no second request")
}

func TestAHostOutsideTheSourcesHostsIsRefusedBeforeAnyRequest(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	src := &credSource{token: "tok-zz9"}
	r, _, _ := credRegistry(src, "gateway.example.com")
	ctx := context.Background()
	p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	_, err = p.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialHost), "%v", err)
	assert.Empty(t, g.requests(), "the server saw nothing")
	assert.Zero(t, src.asked(), "and the source was never asked for a token")
	assert.NotContains(t, err.Error(), "zz9")
}

func TestAnAppOutsideTheSourcesAppsIsRefused(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	src := &credSource{token: "tok"}
	r, cs, _ := credRegistry(src, g.host(t))
	b := cs.byName["gw"]
	b.Apps = []string{"support"}
	cs.byName["gw"] = b
	ctx := context.Background()
	_, err := r.ForIn(ctx, domain.SecretContext{App: "billing"}, credConfig(g.URL))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialApp), "%v", err)
	_, err = r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	_, err = r.ForIn(ctx, domain.SecretContext{}, credConfig(g.URL))
	require.Error(t, err, "a call with no app is not one the source admits")
}

func TestWithoutSourcesAHeaderNamingOneIsRefused(t *testing.T) {
	r := providers.New()
	r.Register("mine", func(ep model.Endpoint) (model.Provider, error) { return httpFake{ep}, nil })
	_, err := r.ForIn(context.Background(), domain.SecretContext{}, credConfig("http://127.0.0.1:1"))
	require.Error(t, err)
	var me *model.Error
	require.ErrorAs(t, err, &me)
	assert.Equal(t, model.ClassInvalid, me.Class)
	cs := &credSources{byName: map[string]domain.CredentialBinding{}}
	r.Credentials = cs
	_, err = r.ForIn(context.Background(), domain.SecretContext{}, credConfig("http://127.0.0.1:1"))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.credential_source"), "an undefined name: %v", err)
}

// ListModels builds its endpoint the same way, and has no app: a source that
// lists its apps does not admit it (a provider's listing is the fleet's).
func TestListModelsTakesTheSamePathAndHasNoApp(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	src := &credSource{token: "tok-list"}
	r, _, _ := credRegistry(src, g.host(t))
	r.RegisterLister("mine", func(ctx context.Context, ep model.Endpoint) ([]string, error) { return nil, nil })
	_, err := r.ListModels(context.Background(), credConfig(g.URL))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialApp), "%v", err)
	assert.Empty(t, g.requests())
}

// recordHandler keeps every attribute of every record it is handed.
type recordHandler struct {
	mu   sync.Mutex
	text []string
}

func (h *recordHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := r.Message
	r.Attrs(func(a slog.Attr) bool { line += " " + a.Key + "=" + a.Value.String(); return true })
	h.text = append(h.text, line)
	return nil
}
func (h *recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordHandler) WithGroup(string) slog.Handler      { return h }

// A planted token is nowhere in what the model layer says about a call: not
// in an error the call returns (a refused host, a source's failure, a gateway
// that answers 500), not in a log line, not in the endpoint the client was
// built from.
func TestAPlantedTokenIsInNoErrorLogOrEndpoint(t *testing.T) {
	const planted = "tok-PLANTED-7c1d"
	h := &recordHandler{}
	old := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(old) })

	g := newGateway(t, func(string) int { return 500 })
	src := &credSource{token: planted}
	r, _, _ := credRegistry(src, g.host(t))
	ctx := context.Background()
	p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	var texts []string
	resp, err := p.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	texts = append(texts, fmt.Sprintf("%+v", p.(httpFake).ep.Headers), resp.Status)

	src.err = domain.New(domain.CodeCredentialSource, "the credential source could not answer")
	_, err = p.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.Error(t, err)
	texts = append(texts, err.Error())

	r2, _, _ := credRegistry(&credSource{token: planted}, "elsewhere.example.com")
	p2, err := r2.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	_, err = p2.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.Error(t, err)
	texts = append(texts, err.Error())

	h.mu.Lock()
	texts = append(texts, h.text...)
	h.mu.Unlock()
	for _, s := range texts {
		assert.NotContains(t, s, planted)
	}
}

// The token goes over https only, and to a host and a port the source lists:
// http is refused for any host that is not loopback, whatever hosts says.
func TestTheTokenIsSentOverHTTPSOnlyAndToTheListedPort(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	ctx := context.Background()

	// a non-loopback host over http: refused, nothing dialed
	src := &credSource{token: "tok-zz9"}
	r, _, _ := credRegistry(src, "gateway.example.com:80", "gateway.example.com")
	p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig("http://gateway.example.com"))
	require.NoError(t, err)
	_, err = p.(httpFake).do(ctx, http.MethodGet, "http://gateway.example.com/x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialHost), "%v", err)
	assert.Contains(t, err.Error(), "https")
	assert.Zero(t, src.asked())

	// a loopback host over http with the wrong port: refused
	src2 := &credSource{token: "tok-zz9"}
	r2, _, _ := credRegistry(src2, "127.0.0.1:1")
	p2, err := r2.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	_, err = p2.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialHost), "%v", err)
	assert.Empty(t, g.requests())

	// the right host and port over http on loopback: sent
	src3 := &credSource{token: "tok-ok"}
	r3, _, _ := credRegistry(src3, g.host(t))
	p3, err := r3.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
	require.NoError(t, err)
	resp, err := p3.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, []string{"Bearer tok-ok"}, g.requests())
}

// A source redefined or reloaded is another generation: the client built for
// the old one is evicted and never served again, so going A, B, A does not
// bring back a client whose source was closed, and the registry's clients do
// not pile up with reloads or with token rotation.
func TestAReloadedSourceReplacesItsClientAndNothingPilesUp(t *testing.T) {
	g := newGateway(t, func(string) int { return 200 })
	ctx := context.Background()
	closed := &credSource{token: "closed", err: domain.New(domain.CodeCredentialSource, "closed")}
	a1, b, a2 := &credSource{token: "tok-a1"}, &credSource{token: "tok-b"}, &credSource{token: "tok-a2"}
	r, cs, _ := credRegistry(a1, g.host(t))
	use := func(src *credSource, id string) string {
		cs.byName["gw"] = domain.CredentialBinding{Source: src, Hosts: []string{g.host(t)}, Apps: []string{"support"}, ID: id}
		p, err := r.ForIn(ctx, domain.SecretContext{App: "support"}, credConfig(g.URL))
		require.NoError(t, err)
		resp, err := p.(httpFake).do(ctx, http.MethodGet, g.URL+"/x", nil)
		if err != nil {
			return err.Error()
		}
		_ = resp.Body.Close()
		return "ok"
	}
	_ = closed
	assert.Equal(t, "ok", use(a1, "g1"))
	assert.Equal(t, "ok", use(b, "g2"))
	assert.Equal(t, "ok", use(a2, "g3"))
	assert.Equal(t, []string{"Bearer tok-a1", "Bearer tok-b", "Bearer tok-a2"}, g.requests(), "each generation's own source answers")
	assert.Equal(t, 1, r.ClientCount(), "the superseded clients are gone")
	for i := 0; i < 5; i++ {
		a2.set(fmt.Sprintf("rot-%d", i))
		assert.Equal(t, "ok", use(a2, "g3"))
	}
	assert.Equal(t, 1, r.ClientCount(), "token rotation adds no client")
	// another app is another slot, not a replacement
	cs.byName["gw"] = domain.CredentialBinding{Source: a2, Hosts: []string{g.host(t)}, Apps: []string{"support", "billing"}, ID: "g3"}
	_, err := r.ForIn(ctx, domain.SecretContext{App: "billing"}, credConfig(g.URL))
	require.NoError(t, err)
	assert.Equal(t, 2, r.ClientCount())
}

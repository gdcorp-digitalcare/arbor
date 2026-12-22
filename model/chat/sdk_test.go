package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

// headers is a server that records the headers and the path of each request.
type headers struct {
	srv   *httptest.Server
	got   http.Header
	path  string
	calls atomic.Int32
}

func recordHeaders(t *testing.T) *headers {
	t.Helper()
	h := &headers{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls.Add(1)
		h.got, h.path = r.Header.Clone(), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, text("ok"))
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// field is one top-level field of a request body; nil when it was not sent.
func field(t *testing.T, body, name string) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(body), &fields))
	return fields[name]
}

// The SDK's own client reads its endpoint and credentials from the
// environment. An endpoint comes from settings alone: nothing a process
// happens to have exported may reach it.
func TestTheEnvironmentNeverReachesTheEndpoint(t *testing.T) {
	elsewhere := recordHeaders(t)
	t.Setenv("OPENAI_API_KEY", "sk-from-the-environment")
	t.Setenv("OPENAI_ADMIN_KEY", "sk-admin-from-the-environment")
	t.Setenv("OPENAI_BASE_URL", elsewhere.srv.URL)
	t.Setenv("OPENAI_ORG_ID", "org-from-the-environment")
	t.Setenv("OPENAI_PROJECT_ID", "proj-from-the-environment")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-From-The-Environment: yes")

	h := recordHeaders(t)
	p, err := chat.New(model.Endpoint{BaseURL: h.srv.URL + "/v1", HTTPClient: h.srv.Client()})
	require.NoError(t, err)
	for _, stream := range []bool{false, true} {
		req := ask()
		req.Stream = stream
		// The reply is not a stream; only what was sent matters here.
		_, _, _ = model.Collect(p.Generate(context.Background(), req))
	}
	assert.EqualValues(t, 2, h.calls.Load(), "the endpoint's base URL is the one called")
	assert.Zero(t, elsewhere.calls.Load(), "OPENAI_BASE_URL is not")
	assert.Equal(t, "/v1/chat/completions", h.path)
	assert.Empty(t, h.got.Values("Authorization"), "no key on the endpoint, no credentials")
	assert.Empty(t, h.got.Values("OpenAI-Organization"))
	assert.Empty(t, h.got.Values("OpenAI-Project"))
	assert.Empty(t, h.got.Values("X-From-The-Environment"))
}

func TestTheEndpointsKeyWinsOverTheEnvironments(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-the-environment")
	h := recordHeaders(t)
	p, err := chat.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(), APIKey: "sk-from-settings"})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, []string{"Bearer sk-from-settings"}, h.got.Values("Authorization"))
}

// A gateway with unified billing (or one that holds the provider's key
// itself, BYOK) authenticates with its own header and expects none of
// ours: no key on the endpoint means no Authorization header, but the
// endpoint's own headers still go out.
func TestNoProviderAuthHeaderWhenKeyIsEmpty(t *testing.T) {
	h := recordHeaders(t)
	p, err := chat.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(),
		Headers: map[string]string{"cf-aig-authorization": "Bearer gw-token"}})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Empty(t, h.got.Values("Authorization"), "no key on the endpoint, no credentials")
	assert.Equal(t, []string{"Bearer gw-token"}, h.got.Values("cf-aig-authorization"), "the gateway's own header still goes out")
}

// Gateways authenticate with their own headers, which may replace the ones
// the provider would send.
func TestEndpointHeadersOverrideDefaults(t *testing.T) {
	h := recordHeaders(t)
	p, err := chat.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(), APIKey: "k-123",
		Headers: map[string]string{"Authorization": "Basic Z3c6cHc=", "Accept": "application/json", "X-Tenant": "t1"}})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, []string{"Basic Z3c6cHc="}, h.got.Values("Authorization"))
	assert.Equal(t, []string{"application/json"}, h.got.Values("Accept"))
	assert.Equal(t, "t1", h.got.Get("X-Tenant"))
}

// marker is a propagator that writes one fixed header.
type marker struct{}

func (marker) Inject(_ context.Context, c propagation.TextMapCarrier) {
	c.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
}
func (marker) Extract(ctx context.Context, _ propagation.TextMapCarrier) context.Context { return ctx }
func (marker) Fields() []string                                                          { return []string{"traceparent"} }

func TestTraceContextIsPropagated(t *testing.T) {
	before := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(marker{})
	t.Cleanup(func() { otel.SetTextMapPropagator(before) })
	h := recordHeaders(t)
	p, err := chat.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client()})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", h.got.Get("traceparent"))
}

// deadlines is a transport that records the deadline on each outbound
// request's context.
type deadlines struct {
	next http.RoundTripper
	mu   sync.Mutex
	seen []time.Time // the zero time when the request had no deadline
}

func (d *deadlines) RoundTrip(r *http.Request) (*http.Response, error) {
	dl, _ := r.Context().Deadline()
	d.mu.Lock()
	d.seen = append(d.seen, dl)
	d.mu.Unlock()
	return d.next.RoundTrip(r)
}

// A model call runs as long as the caller allows: the SDK adds no timeout of
// its own, and shortens none the caller set.
func TestTheCallIsBoundedByTheContextAlone(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	rt := &deadlines{next: http.DefaultTransport}
	p, err := chat.New(model.Endpoint{BaseURL: s.srv.URL, HTTPClient: &http.Client{Transport: rt}})
	require.NoError(t, err)

	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)

	want := time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	_, _, err = model.Collect(p.Generate(ctx, ask()))
	require.NoError(t, err)

	rt.mu.Lock()
	defer rt.mu.Unlock()
	require.Len(t, rt.seen, 2)
	assert.True(t, rt.seen[0].IsZero(), "a call without a deadline is sent without one, got %v", rt.seen[0])
	assert.True(t, rt.seen[1].Equal(want), "the caller's deadline is the request's, got %v want %v", rt.seen[1], want)
}

// A proxy in front of the API answers in its own words. The status and the
// headers still classify the failure, and it is still asked only once.
func TestErrorReplyThatIsNotTheAPIsIsClassified(t *testing.T) {
	for _, stream := range []bool{false, true} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "<html><body>502 Bad Gateway</body></html>")
		}))
		t.Cleanup(srv.Close)
		p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
		require.NoError(t, err)
		req := ask()
		req.Stream = stream
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.Error(t, err)
		assert.Nil(t, resp)
		var me *model.Error
		require.True(t, errors.As(err, &me), "a *model.Error, got %T %v", err, err)
		assert.Equal(t, model.ClassTransient, me.Class)
		assert.Equal(t, http.StatusBadGateway, me.Status)
		assert.Equal(t, 3*time.Second, me.RetryAfter)
		assert.Contains(t, me.Message, "502 Bad Gateway")
		assert.EqualValues(t, 1, calls.Load(), "a provider never retries")
	}
}

// Only a 2xx is a reply. The SDK takes anything under 400 for one.
func TestStatusThatIsNeitherSuccessNorErrorIsClassified(t *testing.T) {
	for _, stream := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMultipleChoices)
			io.WriteString(w, "pick one")
		}))
		t.Cleanup(srv.Close)
		p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
		require.NoError(t, err)
		req := ask()
		req.Stream = stream
		var types []model.EventType
		var failure error
		for ev, err := range p.Generate(context.Background(), req) {
			types, failure = append(types, ev.Type), err
		}
		var me *model.Error
		require.True(t, errors.As(failure, &me), "a *model.Error, got %T %v", failure, failure)
		assert.Equal(t, model.ClassInvalid, me.Class)
		assert.Equal(t, http.StatusMultipleChoices, me.Status)
		assert.Contains(t, me.Message, "pick one")
		assert.Equal(t, []model.EventType{""}, types, "nothing started")
	}
}

// The servers behind this API do not all label what they send.
func TestReplyWithoutAJSONContentTypeIsRead(t *testing.T) {
	s := serve(t, "text/plain", text("ok"))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Text())
}

func TestUnusableBaseURLIsInvalid(t *testing.T) {
	p, err := chat.New(model.Endpoint{BaseURL: "http://host:port with spaces"})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestToolParametersThatAreNotJSONAreInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Tools = []model.Tool{{Name: "lookup", Parameters: json.RawMessage(`{not json`)}}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, s.bodies)
}

// A schema goes out as it was written: no number in it is rounded. A tool
// without parameters is declared with an empty object schema, which every
// server accepts where an absent one is not.
func TestToolParametersKeepTheirNumbers(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	schema := `{"type":"object","properties":{"n":{"type":"integer","maximum":9007199254740993,"multipleOf":0.1}}}`
	req := ask()
	req.Tools = []model.Tool{{Name: "lookup", Description: "Look it up.", Parameters: json.RawMessage(schema)}, {Name: "bare"}}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	tools := string(field(t, s.body(0), "tools"))
	assert.Contains(t, tools, "9007199254740993")
	assert.Contains(t, tools, `"multipleOf":0.1`)
	assert.JSONEq(t, `[
		{"type":"function","function":{"name":"lookup","description":"Look it up.","parameters":`+schema+`}},
		{"type":"function","function":{"name":"bare","parameters":{"type":"object","properties":{}}}}
	]`, tools)
}

// llama.cpp and Ollama stream thinking in `reasoning`; DeepSeek and vLLM in
// `reasoning_content`. Both are reasoning events, and both end up in the
// reasoning item, never in the text.
func TestReasoningFieldVariantsStreamed(t *testing.T) {
	chunk := func(delta string) string {
		return `{"id":"c1","model":"m","choices":[{"index":0,"delta":` + delta + `}]}`
	}
	s := serve(t, "text/event-stream", sse(
		chunk(`{"role":"assistant","content":""}`),
		chunk(`{"reasoning":"first "}`),
		chunk(`{"reasoning_content":"second"}`),
		chunk(`{"content":"Hello"}`),
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`))
	req := ask()
	req.Stream = true
	var reasoning, text []string
	var resp *model.Response
	for ev, err := range s.provider().Generate(context.Background(), req) {
		require.NoError(t, err)
		switch ev.Type {
		case model.EventReasoningDelta:
			reasoning = append(reasoning, ev.Delta)
		case model.EventTextDelta:
			text = append(text, ev.Delta)
		case model.EventDone:
			resp = ev.Response
		}
	}
	assert.Equal(t, []string{"first ", "second"}, reasoning)
	assert.Equal(t, []string{"Hello"}, text)
	require.NotNil(t, resp)
	require.Len(t, resp.Output, 2)
	assert.Equal(t, "first second", resp.Output[0].RawContent[0].Text)
	assert.Equal(t, "Hello", resp.Text())
}

// The SDK reads leniently: what it would coerce or drop is still malformed.
func TestRepliesTheSDKWouldCoerceAreMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"a reply that is not an object":   `[{"choices":[]}]`,
		"choices that are not a list":     `{"choices":"none"}`,
		"a choice that is not an object":  `{"choices":[5]}`,
		"a choice without a message":      `{"choices":[{"index":0,"finish_reason":"stop"}]}`,
		"content that is not text":        `{"choices":[{"index":0,"message":{"role":"assistant","content":5},"finish_reason":"stop"}]}`,
		"arguments that are not a string": `{"choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":{"q":"x"}}}]},"finish_reason":"tool_calls"}]}`,
	} {
		s := serve(t, "application/json", body)
		req := ask()
		req.Tools = []model.Tool{lookup}
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
		require.Error(t, err, name)
		assert.Nil(t, resp, name)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), name)
	}
	for name, chunk := range map[string]string{
		"a chunk that is not an object": `5`,
		"a delta that is not text":      `{"choices":[{"index":0,"delta":{"content":5}}]}`,
	} {
		s := serve(t, "text/event-stream", sse(chunk, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`))
		req := ask()
		req.Stream = true
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
		require.Error(t, err, name)
		assert.Nil(t, resp, name)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), name)
	}
}

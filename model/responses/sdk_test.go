package responses_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/responses"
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
		io.WriteString(w, completed(message("ok")))
	}))
	t.Cleanup(h.srv.Close)
	return h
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
	p, err := responses.New(model.Endpoint{BaseURL: h.srv.URL + "/v1", HTTPClient: h.srv.Client()})
	require.NoError(t, err)
	for _, stream := range []bool{false, true} {
		req := ask()
		req.Stream = stream
		// The reply is not a stream; only what was sent matters here.
		_, _, _ = model.Collect(p.Generate(context.Background(), req))
	}
	assert.EqualValues(t, 2, h.calls.Load(), "the endpoint's base URL is the one called")
	assert.Zero(t, elsewhere.calls.Load(), "OPENAI_BASE_URL is not")
	assert.Equal(t, "/v1/responses", h.path)
	assert.Empty(t, h.got.Values("Authorization"), "no key on the endpoint, no credentials")
	assert.Empty(t, h.got.Values("OpenAI-Organization"))
	assert.Empty(t, h.got.Values("OpenAI-Project"))
	assert.Empty(t, h.got.Values("X-From-The-Environment"))
}

func TestTheEndpointsKeyWinsOverTheEnvironments(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-from-the-environment")
	h := recordHeaders(t)
	p, err := responses.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(), APIKey: "sk-from-settings"})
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
	p, err := responses.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(),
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
	p, err := responses.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client(), APIKey: "k-123",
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
	p, err := responses.New(model.Endpoint{BaseURL: h.srv.URL, HTTPClient: h.srv.Client()})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", h.got.Get("traceparent"))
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
		p, err := responses.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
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

// The servers behind this API do not all label what they send.
func TestReplyWithoutAJSONContentTypeIsRead(t *testing.T) {
	s := serve(t, "text/plain", completed(message("ok")))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Text())
}

func TestUnusableBaseURLIsInvalid(t *testing.T) {
	p, err := responses.New(model.Endpoint{BaseURL: "http://host:port with spaces"})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestToolParametersThatAreNotJSONAreInvalid(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.Tools = []model.Tool{{Name: "lookup", Parameters: json.RawMessage(`{not json`)}}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, s.bodies)
}

// A schema goes out as it was written: no number in it is rounded.
func TestToolParametersKeepTheirNumbers(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	schema := `{"type":"object","properties":{"n":{"type":"integer","maximum":9007199254740993,"multipleOf":0.1}}}`
	req := ask()
	req.Tools = []model.Tool{{Name: "lookup", Parameters: json.RawMessage(schema)}}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, string(s.field(0, "tools")), "9007199254740993")
	assert.Contains(t, string(s.field(0, "tools")), `"multipleOf":0.1`)
	assert.JSONEq(t, `[{"type":"function","name":"lookup","parameters":`+schema+`,"strict":false}]`, string(s.field(0, "tools")))
}

func TestReasoningWithoutAnIDIsSentWithoutOne(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	sealed := domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
		ProviderData: json.RawMessage(`{"provider":"responses","encrypted_content":"gAAAA-sealed"}`)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), sealed)))
	require.NoError(t, err)
	assert.JSONEq(t, `[`+userHi+`,{"type":"reasoning","summary":[],"encrypted_content":"gAAAA-sealed"}]`, string(s.field(0, "input")))
}

// The SDK reads leniently: what it would coerce or drop is still malformed.
func TestRepliesTheSDKWouldCoerceAreMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"one output item of many not an item": completed(message("kept"), `5`),
		"an output that is not a list":        `{"id":"resp_1","status":"completed","output":"text"}`,
		"arguments that are not a string":     completed(`{"type":"function_call","call_id":"c1","name":"lookup","arguments":{"q":"x"}}`),
		"an output item without a type":       completed(`{"id":"x_1"}`),
	} {
		s := serve(t, "application/json", body)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.Error(t, err, name)
		assert.Nil(t, resp, name)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), name)
	}
	s := serve(t, "text/event-stream", sse(`{"type":"response.output_text.delta","delta":5}`))
	_, _, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.Error(t, err)
	assert.Equal(t, model.ClassMalformed, model.ClassOf(err), "a delta that is not text")
}

// An option may name any field of the body, the ones the provider sets too.
func TestOptionKeysAreFieldNames(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.Options = map[string]json.RawMessage{"metadata.v2": json.RawMessage(`{"a":1}`), "include": json.RawMessage(`[]`)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(s.field(0, "metadata.v2")), "a key is a field's name, never a path into the body")
	assert.JSONEq(t, `[]`, string(s.field(0, "include")))
	assert.Nil(t, s.field(0, "metadata"))
}

// Only a 2xx is a reply. The SDK takes anything under 400 for one.
func TestStatusThatIsNeitherSuccessNorErrorIsClassified(t *testing.T) {
	for _, stream := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMultipleChoices)
			io.WriteString(w, "pick one")
		}))
		t.Cleanup(srv.Close)
		p, err := responses.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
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

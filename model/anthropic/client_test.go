package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// An endpoint comes from settings alone. The SDK would take a key, a token,
// a base URL and headers from the environment of whoever runs the node;
// none of it may reach the endpoint, or draw the call away from it.
func TestTheEnvironmentNeverReachesTheEndpoint(t *testing.T) {
	var strayed atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		strayed.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(elsewhere.Close)
	t.Setenv("ANTHROPIC_API_KEY", "env-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "env-token")
	t.Setenv("ANTHROPIC_BASE_URL", elsewhere.URL)
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "X-From-Env: leaked")
	t.Setenv("ANTHROPIC_CONFIG_DIR", t.TempDir())

	for _, stream := range []bool{false, true} {
		s := serve(t, "application/json", text("ok"))
		req := ask()
		if stream {
			s = serve(t, "text/event-stream", sse(started, ended, stopped))
			req = streamed()
		}
		generate(t, s.provider(), req)
		require.Equal(t, 1, s.sent(), "the call went to the endpoint's base URL")
		assert.Equal(t, "/v1/messages", s.path(0))
		h := s.header(0)
		for _, name := range []string{"X-Api-Key", "Authorization", "X-From-Env"} {
			_, sent := h[name]
			assert.False(t, sent, "%s is not sent (stream %v)", name, stream)
		}

		generate(t, s.provider(func(ep *model.Endpoint) { ep.APIKey = "k-123" }), req)
		h = s.header(1)
		assert.Equal(t, "k-123", h.Get("x-api-key"), "the endpoint's key, not the environment's")
		assert.Empty(t, h.Get("Authorization"))
	}
	assert.Zero(t, strayed.Load(), "nothing went to the environment's base URL")
}

// A gateway with unified billing (or one that holds the provider's key
// itself, BYOK) authenticates with its own header and expects none of
// ours: no key on the endpoint means no x-api-key and no Authorization,
// but the endpoint's own headers still go out.
func TestNoProviderAuthHeaderWhenKeyIsEmpty(t *testing.T) {
	for _, stream := range []bool{false, true} {
		s := serve(t, "application/json", text("ok"))
		req := ask()
		if stream {
			s = serve(t, "text/event-stream", sse(started, ended, stopped))
			req = streamed()
		}
		generate(t, s.provider(func(ep *model.Endpoint) {
			ep.Headers = map[string]string{"cf-aig-authorization": "Bearer gw-token"}
		}), req)
		h := s.header(0)
		assert.Empty(t, h.Get("X-Api-Key"), "no key on the endpoint, no credentials (stream %v)", stream)
		assert.Empty(t, h.Get("Authorization"), "stream %v", stream)
		assert.Equal(t, "Bearer gw-token", h.Get("cf-aig-authorization"), "the gateway's own header still goes out (stream %v)", stream)
	}
}

// The caller's context bounds a call; the SDK's own limits on a blocking
// call (ten minutes, and a refusal to send one it expects to take longer)
// are not applied.
func TestABlockingCallHasNoTimeoutOfItsOwn(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := askModel("claude-opus-4-8")
	req.MaxTokens = 128000
	generate(t, s.provider(), req)
	assert.Equal(t, "128000", s.field(0, "max_tokens"))
	_, sent := s.header(0)["X-Stainless-Timeout"]
	assert.False(t, sent, "no timeout is announced")

	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	_, resp, err := model.Collect(s.provider().Generate(ctx, req))
	require.NoError(t, err)
	require.NotNil(t, resp)
}

// A stream's cost is in the headers it opens with.
func TestProviderReturnedCostOfAStream(t *testing.T) {
	s := serveReplies(t, "text/event-stream", reply{body: sse(started, ended, stopped), header: map[string]string{"x-litellm-response-cost": "0.000425"}})
	resp := generate(t, s.provider(), streamed())
	require.NotNil(t, resp.CostMicros)
	assert.EqualValues(t, 425, *resp.CostMicros)
}

func TestTheTraceIsPropagated(t *testing.T) {
	before := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(before) })
	traceID, err := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	require.NoError(t, err)
	spanID, err := trace.SpanIDFromHex("b7ad6b7169203331")
	require.NoError(t, err)
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled}))

	s := serveReplies(t, "application/json", reply{body: text("ok")}, reply{body: sse(started, ended, stopped), header: map[string]string{"Content-Type": "text/event-stream"}})
	for n, req := range []model.Request{ask(), streamed()} {
		_, resp, err := model.Collect(s.provider().Generate(ctx, req))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", s.header(n).Get("traceparent"))
	}
}

// A gateway answers failures in its own words. The status and the headers
// classify them, whatever the body is.
func TestErrorBodiesThatAreNotTheAPIs(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		class  model.Class
	}{
		{502, `<html><body>Bad Gateway</body></html>`, model.ClassTransient},
		{429, `"slow down"`, model.ClassRateLimited},
		{429, `["slow down"]`, model.ClassRateLimited},
		{401, `null`, model.ClassAuth},
		{400, ``, model.ClassInvalid},
		{400, `{"message":"This model's maximum context length is 8192 tokens"}`, model.ClassContextLength},
	} {
		for _, stream := range []bool{false, true} {
			s := serveReplies(t, "text/html", reply{status: tc.status, body: tc.body, header: map[string]string{"Retry-After": "3"}})
			req := ask()
			req.Stream = stream
			_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
			require.Error(t, err)
			assert.Nil(t, resp)
			var me *model.Error
			require.True(t, errors.As(err, &me), "HTTP %d %s: a *model.Error, got %T %v", tc.status, tc.body, err, err)
			assert.Equal(t, tc.class, me.Class, "HTTP %d %s", tc.status, tc.body)
			assert.Equal(t, tc.status, me.Status)
			assert.EqualValues(t, 3e9, me.RetryAfter)
			assert.Contains(t, me.Message, tc.body, "the body is kept")
			assert.Equal(t, 1, s.sent(), "a provider never retries")
		}
	}
}

func TestErrorBodyIsBounded(t *testing.T) {
	long := make([]byte, 3*model.MaxErrorBody)
	for i := range long {
		long[i] = 'x'
	}
	s := serveReplies(t, "application/json", reply{status: 500, body: `{"type":"error","error":{"type":"api_error","message":"` + string(long) + `"}}`})
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	var me *model.Error
	require.True(t, errors.As(err, &me))
	assert.Equal(t, model.ClassTransient, me.Class)
	assert.LessOrEqual(t, len(me.Message), model.MaxErrorBody)
	assert.Contains(t, me.Message, "api_error")
}

// An error can arrive as the body of a 200.
func TestErrorInsideABlockingReplyIsClassified(t *testing.T) {
	for kind, class := range map[string]model.Class{
		"overloaded_error": model.ClassTransient, "rate_limit_error": model.ClassRateLimited,
		"authentication_error": model.ClassAuth, "invalid_request_error": model.ClassInvalid,
	} {
		s := serve(t, "application/json", `{"type":"error","error":{"type":"`+kind+`","message":"no"}}`)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.Error(t, err, kind)
		assert.Nil(t, resp)
		var me *model.Error
		require.True(t, errors.As(err, &me), "%s: a *model.Error, got %T %v", kind, err, err)
		assert.Equal(t, class, me.Class, kind)
		assert.Zero(t, me.Status, "the reply was a 200")
		assert.Contains(t, me.Message, kind)
	}
}

// A server tool's block is kept (server_tool_use_test.go); a block this
// package knows nothing of, added since, is passed over and never fails the
// reply.
func TestBlocksWithoutAnItemArePassedOver(t *testing.T) {
	blocks := []string{
		`{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"x"}}`,
		`{"type":"something_new","payload":{"a":[1,2]}}`,
		`{"type":"text","text":"Hello"}`,
	}
	s := serve(t, "application/json", message("end_turn", blocks...))
	resp := generate(t, s.provider(), ask())
	require.Len(t, resp.Output, 2, "the server tool's block is an item; the new type is passed over")
	assert.Equal(t, domain.ItemType("server_tool_use"), resp.Output[0].Kind())
	assert.Equal(t, "Hello", resp.Text())

	s = serve(t, "text/event-stream", sse(started,
		`{"type":"content_block_start","index":0,"content_block":`+blocks[0]+`}`, blockStop("0"),
		`{"type":"content_block_start","index":1,"content_block":`+blocks[1]+`}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"something_delta","more":"x"}}`, blockStop("1"),
		textStart("2"), textDelta("2", "Hello"), blockStop("2"),
		`{"type":"something_else","detail":1}`,
		ended, stopped))
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.NoError(t, err)
	assert.Equal(t, []string{"Hello"}, deltas)
	require.Len(t, resp.Output, 2)
	assert.Equal(t, domain.ItemType("server_tool_use"), resp.Output[0].Kind())
	assert.Equal(t, "Hello", resp.Text())
}

// An event whose index cannot be read is as unreadable as one that is not
// JSON: nothing of it is attributed to a block it may not belong to.
func TestStreamEventWithoutAReadableIndexIsMalformed(t *testing.T) {
	for _, event := range []string{
		`{"type":"content_block_delta","index":"zero","delta":{"type":"text_delta","text":"x"}}`,
		`{"type":"content_block_delta","index":[0],"delta":{"type":"text_delta","text":"x"}}`,
		`{"type":"content_block_start","index":"one","content_block":{"type":"text","text":"x"}}`,
	} {
		s := serve(t, "text/event-stream", sse(started, textStart("0"), event, ended, stopped))
		deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
		require.Error(t, err, event)
		assert.Nil(t, resp, event)
		assert.Empty(t, deltas, event)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), "%s: %v", event, err)
	}
}

func TestUnusableBaseURLIsInvalidAndNeverSent(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	p := s.provider(func(ep *model.Endpoint) { ep.BaseURL = "http://exa mple.com\x7f/%zz" })
	for _, req := range []model.Request{ask(), streamed()} {
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.Error(t, err)
		assert.Nil(t, resp)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	}
	assert.Zero(t, s.sent())
}

// What cannot be encoded is the caller's mistake, found before sending.
func TestOptionsAndSchemasThatAreNotJSONAreInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Options = map[string]json.RawMessage{"metadata": json.RawMessage(`{not json`)}
	invalid(t, s, req)
	req = ask()
	req.Tools = []model.Tool{{Name: "lookup", Parameters: []byte(`{not json`)}}
	invalid(t, s, req)
}

// An option is one top-level field, whatever its name holds.
func TestOptionNamesAreNotPaths(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Options = map[string]json.RawMessage{
		"metadata.user_id": json.RawMessage(`"u-1"`),
		"messages.0.role":  json.RawMessage(`"assistant"`),
		"stop_sequences":   json.RawMessage(`["END"]`),
	}
	generate(t, s.provider(), req)
	assert.Equal(t, `"u-1"`, s.field(0, "metadata.user_id"))
	assert.Equal(t, `"assistant"`, s.field(0, "messages.0.role"))
	assert.JSONEq(t, `["END"]`, s.field(0, "stop_sequences"))
	assert.False(t, s.has(0, "metadata"))
	assert.JSONEq(t, `[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]`, s.field(0, "messages"))
}

// An empty output is still the call's result.
func TestEmptyToolOutputIsSent(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask(domain.UserText("hi"), domain.FunctionCall("c1", "lookup", `{}`), domain.FunctionResult("c1", "lookup", "")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
}

package arbor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

// A tool call to an MCP server over HTTP carries its caller's trace context
// (traceTransport, the client the root hands the MCP source): the server
// sees the tool call's request with a traceparent of the caller's trace.
func TestAnMCPToolCallOverHTTPCarriesItsTrace(t *testing.T) {
	srv := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	srv.AddTool(&sdk.Tool{Name: "echo", Description: "echoes", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
		})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{JSONResponse: true, DisableLocalhostProtection: true})
	var mu sync.Mutex
	var seen []string // the traceparent of each tools/call request
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"tools/call"`) {
				mu.Lock()
				seen = append(seen, r.Header.Get("traceparent"))
				mu.Unlock()
			}
			r.Body = io.NopCloser(strings.NewReader(string(body)))
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(hs.Close)

	src, err := mcp.New([]mcp.Server{{Name: "web", URL: hs.URL}}, mcp.Options{Clock: memory.NewClock(time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)),
		Client: &http.Client{Transport: traceTransport{base: http.DefaultTransport}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	agent := domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "app:a:1"}
	ts, err := src.Tools(context.Background(), agent, []string{"web.echo"})
	require.NoError(t, err)
	require.Len(t, ts, 1)

	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	ctx, span := tp.Tracer("test").Start(context.Background(), "arbor.tool.call")
	_, err = ts[0].Call(ctx, domain.NewToolCallRecorder("call_1"), json.RawMessage(`{}`))
	span.End()
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 1, "one tools/call request")
	assert.Contains(t, seen[0], span.SpanContext().TraceID().String(), "the tool call's request carries its caller's trace")
}

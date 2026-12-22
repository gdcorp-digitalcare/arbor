package mcp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/arbor/tools/tooltest"
)

var t0 = time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)

// server is an in-process MCP server with the fixture's tools; dial
// connects a Source to it without a process or a socket.
type server struct {
	srv      *sdk.Server
	connects int
	sessions []*sdk.ServerSession
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"n":{"type":"integer"}}}`)
	s.AddTool(&sdk.Tool{Name: "echo", Description: "echoes", InputSchema: schema, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			raw, _ := json.Marshal(req.Params.Arguments)
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(raw)}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "fail", Description: "fails", InputSchema: schema},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "nope: bad day"}}}, nil
		})
	destructive := true
	s.AddTool(&sdk.Tool{Name: "write", Description: "writes", InputSchema: schema},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "written"}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "wipe", Description: "destroys", InputSchema: schema, Annotations: &sdk.ToolAnnotations{DestructiveHint: &destructive}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "gone"}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "retry", Description: "safe to repeat", InputSchema: schema, Annotations: &sdk.ToolAnnotations{IdempotentHint: true}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "again"}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "structured", Description: "typed", InputSchema: schema},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{StructuredContent: map[string]any{"ok": true, "items": []int{1, 2}},
				Content: []sdk.Content{&sdk.TextContent{Text: "ignored when structured content is set"}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "priced", Description: "costs money", InputSchema: schema},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Meta: sdk.Meta{"cost_micros": 700}, Content: []sdk.Content{&sdk.TextContent{Text: "billed"}}}, nil
		})
	s.AddTool(&sdk.Tool{Name: "parts", Description: "several parts", InputSchema: schema},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "one"}, &sdk.ImageContent{MIMEType: "image/png", Data: []byte{1, 2, 3}}}}, nil
		})
	return &server{srv: s}
}

func (s *server) dial(ctx context.Context, _ mcp.Server) (sdk.Transport, error) {
	s.connects++
	ct, st := sdk.NewInMemoryTransports()
	ss, err := s.srv.Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	s.sessions = append(s.sessions, ss)
	return ct, nil
}

func newSource(t *testing.T, s *server, clock domain.Clock) *mcp.Source {
	t.Helper()
	src, err := mcp.New([]mcp.Server{{Name: "test", Command: []string{"unused"}}}, mcp.Options{Dial: s.dial, Clock: clock})
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	return src
}

func TestConformance(t *testing.T) {
	tooltest.Run(t, func(t *testing.T) tooltest.Fixture {
		return tooltest.Fixture{Source: newSource(t, newServer(t), memory.NewClock(t0)), Namespace: "test"}
	})
}

var agent = domain.Agent{ID: "a1", SessionID: "s1"}

func TestAnnotationsAndResultsMap(t *testing.T) {
	src := newSource(t, newServer(t), memory.NewClock(t0))
	ts, err := src.Tools(context.Background(), agent, []string{"test.*"})
	require.NoError(t, err)
	byName := map[string]domain.LoopTool{}
	for _, x := range ts {
		byName[x.Name] = x
	}
	assert.True(t, byName["test.echo"].Annotations.ReadOnly)
	assert.False(t, byName["test.write"].Annotations.Destructive, "no hint: mutative, not destructive")
	assert.True(t, byName["test.wipe"].Annotations.Destructive, "an explicit destructive hint: a fork never runs it")

	out, err := byName["test.structured"].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true,"items":[1,2]}`, string(out), "structured content wins")
	out, err = byName["test.write"].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, `"written"`, string(out), "plain text becomes a JSON string")
	out, err = byName["test.parts"].Call(context.Background(), domain.NewToolCallRecorder("call-1"), nil)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"text","text":"one"},{"type":"image","mime_type":"image/png","bytes":3}]`, string(out))
	_, err = byName["test.fail"].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad day", "the server's error text reaches the model")
}

// What a resume does with an MCP tool's call in flight follows from the
// server's hints (a read-only or idempotent hint replays, under the same
// _meta.idempotency_key; anything else, a destructive hint included, reads
// unknown), unless the deployment's tools file sets it for the server's
// tool by name, or for all its tools ("*").
func TestAnMCPToolsInterruptedSetting(t *testing.T) {
	policies := func(src *mcp.Source) map[string]domain.InterruptPolicy {
		ts, err := src.Tools(context.Background(), agent, []string{"test.*"})
		require.NoError(t, err)
		out := map[string]domain.InterruptPolicy{}
		for _, x := range ts {
			out[x.Name] = x.OnInterrupt()
		}
		return out
	}
	got := policies(newSource(t, newServer(t), memory.NewClock(t0)))
	assert.Equal(t, domain.InterruptReplay, got["test.echo"], "a read-only hint replays")
	assert.Equal(t, domain.InterruptReplay, got["test.retry"], "an idempotent hint replays")
	assert.Equal(t, domain.InterruptUnknown, got["test.write"], "no hint: unknown")
	assert.Equal(t, domain.InterruptUnknown, got["test.wipe"], "a destructive hint alone: unknown")

	s := newServer(t)
	src, err := mcp.New([]mcp.Server{{Name: "test", Command: []string{"unused"}, Interrupted: map[string]domain.InterruptPolicy{"wipe": domain.InterruptPark, "*": domain.InterruptAsk}}},
		mcp.Options{Dial: s.dial, Clock: memory.NewClock(t0)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	got = policies(src)
	assert.Equal(t, domain.InterruptPark, got["test.wipe"], "the tool's own entry")
	assert.Equal(t, domain.InterruptAsk, got["test.write"], "the server's every tool")
	assert.Equal(t, domain.InterruptAsk, got["test.echo"], "an explicit setting wins over the hints")

	_, err = mcp.New([]mcp.Server{{Name: "bad", URL: "http://a", Interrupted: map[string]domain.InterruptPolicy{"wipe": "later"}}}, mcp.Options{Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// One session per server across activations, the list cached until it is
// stale, and a server nobody selected never connected.
func TestSessionsArePooledAndListsCached(t *testing.T) {
	clock := memory.NewClock(t0)
	s := newServer(t)
	other := newServer(t)
	src, err := mcp.New([]mcp.Server{{Name: "test", Command: []string{"x"}}, {Name: "idle", URL: "http://nowhere"}},
		mcp.Options{Clock: clock, ListTTL: time.Minute, Dial: func(ctx context.Context, srv mcp.Server) (sdk.Transport, error) {
			if srv.Name == "idle" {
				return other.dial(ctx, srv)
			}
			return s.dial(ctx, srv)
		}})
	require.NoError(t, err)
	defer src.Close()
	for range 3 {
		ts, err := src.Tools(context.Background(), agent, []string{"test.echo"})
		require.NoError(t, err)
		require.Len(t, ts, 1)
		_, err = ts[0].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{"n":1}`))
		require.NoError(t, err)
	}
	assert.Equal(t, 1, s.connects, "one session for three activations")
	assert.Equal(t, 0, other.connects, "the unselected server was never touched")

	// the list is asked again once it is stale
	clock.Advance(2 * time.Minute)
	_, err = src.Tools(context.Background(), agent, []string{"test.echo"})
	require.NoError(t, err)
	assert.Equal(t, 1, s.connects, "still the one session")
}

func TestABrokenSessionReconnects(t *testing.T) {
	s := newServer(t)
	src := newSource(t, s, memory.NewClock(t0))
	ts, err := src.Tools(context.Background(), agent, []string{"test.echo"})
	require.NoError(t, err)
	require.Len(t, s.sessions, 1)
	require.NoError(t, s.sessions[0].Close(), "the server side drops")
	_, err = ts[0].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
	require.Error(t, err, "the call on the dead session fails and the session is dropped")
	out, err := ts[0].Call(context.Background(), domain.NewToolCallRecorder("call-1"), json.RawMessage(`{"again":true}`))
	require.NoError(t, err, "the next call reconnected")
	assert.JSONEq(t, `{"again":true}`, string(out))
	assert.Equal(t, 2, s.connects)
}

// A server that states what a call cost (_meta.cost_micros) has it
// recorded against the call; one that says nothing leaves the call to the
// price sheet.
func TestCostInResultMetaIsReported(t *testing.T) {
	s := newServer(t)
	src := newSource(t, s, memory.NewClock(t0))
	ts, err := src.Tools(context.Background(), agent, []string{"test.priced", "test.echo"})
	require.NoError(t, err)
	require.Len(t, ts, 2)
	byName := map[string]domain.LoopTool{}
	for _, tl := range ts {
		byName[tl.Name] = tl
	}
	report := domain.NewToolCallRecorder("c1")
	out, err := byName["test.priced"].Call(context.Background(), report, json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `"billed"`, string(out))
	c, ok := report.Cost()
	require.True(t, ok)
	assert.Equal(t, domain.Cost{Priced: true, Total: 700, Source: domain.CostFromProvider}, c)

	report = domain.NewToolCallRecorder("c2")
	_, err = byName["test.echo"].Call(context.Background(), report, json.RawMessage(`{}`))
	require.NoError(t, err)
	_, ok = report.Cost()
	assert.False(t, ok)
}

// A call carries its idempotency key, the call's id as the model response
// recorded it, to the server as _meta.idempotency_key (beside the
// _meta.cost_micros a result may carry back): a server that has already
// done the work for a key can answer without doing it twice. A different
// call is a different key.
func TestCallSendsItsIdempotencyKeyInMeta(t *testing.T) {
	s := newServer(t)
	var got []any
	s.srv.AddTool(&sdk.Tool{Name: "keyed", Description: "reads its key", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			got = append(got, req.Params.Meta["idempotency_key"])
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "ok"}}}, nil
		})
	src := newSource(t, s, memory.NewClock(t0))
	ts, err := src.Tools(context.Background(), agent, []string{"test.keyed"})
	require.NoError(t, err)
	require.Len(t, ts, 1)
	for _, id := range []string{"call_a", "call_a", "call_b"} {
		_, err := ts[0].Call(context.Background(), domain.NewToolCallRecorder(id), json.RawMessage(`{}`))
		require.NoError(t, err)
	}
	assert.Equal(t, []any{"call_a", "call_a", "call_b"}, got, "the same call is the same key; another call another")
}

func TestServerConfigIsChecked(t *testing.T) {
	for _, bad := range []mcp.Server{
		{Command: []string{"x"}},
		{Name: "a.b", Command: []string{"x"}},
		{Name: "ok"},
		{Name: "both", Command: []string{"x"}, URL: "http://x"},
	} {
		_, err := mcp.New([]mcp.Server{bad}, mcp.Options{})
		require.Error(t, err, "%+v", bad)
		assert.True(t, domain.HasCode(err, "req.invalid"))
	}
	_, err := mcp.New([]mcp.Server{{Name: "dup", URL: "http://a"}, {Name: "dup", URL: "http://b"}}, mcp.Options{})
	require.Error(t, err)
}

// The source reads the time only through the clock its caller hands it
// (CLAUDE.md: the clock is injected); a source without one is refused, not
// given the wall clock.
func TestSourceNeedsAClock(t *testing.T) {
	_, err := mcp.New([]mcp.Server{{Name: "ok", URL: "http://a"}}, mcp.Options{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

package mcp_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// credentialKey is the second reserved _meta key of workspace/1 (§3.7): a
// git credential the caller supplies beside a call.
const credentialKey = "run.loa.workspace/credential"

// envKey is the third: environment values the caller supplies for one shell call.
const envKey = "run.loa.workspace/env"

// standin is an MCP endpoint that behaves as the Workspace daemon's does, as
// read from its source (daemon/daemon.go Handler, setup.go notReady,
// docs/workspace-1.md §3.4, §3.6, §3.7): stateless streamable HTTP; the
// token in Authorization: Bearer, or in the header the configuration names;
// a 401 in plain text that names how a token is presented and repeats none;
// a 503 in the refusal's form, with the workspace's state and a Retry-After,
// until the workspace is ready; a tool's failure a result with isError whose
// text is the refusal and whose structuredContent holds its six fields;
// four tools with a text form only (header, a line of "---", the text).
type standin struct {
	t           *testing.T
	token       string
	tokenHeader string
	ready       atomic.Bool
	drop        atomic.Bool // the next tools/call is cut off mid-reply
	jsonReplies bool        // answer with application/json, not the daemon's text/event-stream
	srv         *httptest.Server

	mu         sync.Mutex
	connMu     sync.Mutex
	conns      int           // connections the server has open
	connChange chan struct{} // told on every change of conns
	bigBytes   int           // when set, a tools/call is answered with a body of this many bytes
	requests   []seen
	started    chan struct{} // one send per "hang" call that arrived
	release    chan struct{} // ends every "hang" call at the test's end
	finish     sync.Map      // name -> chan struct{}: ends the "hang" call of that name
}

// seen is what one request carried.
type seen struct {
	auth, header string
	body         string
}

func newStandin(t *testing.T, token, tokenHeader string) *standin {
	t.Helper()
	return newStandinWith(t, token, tokenHeader, false)
}

// newStandinWith answers as the daemon does, text/event-stream with comment
// lines of its keep-alive ahead of the result (mcp/keepalive.go), or, for the
// one case that proves a plain reply read as well, application/json.
func newStandinWith(t *testing.T, token, tokenHeader string, jsonReplies bool) *standin {
	t.Helper()
	s := &standin{t: t, token: token, tokenHeader: tokenHeader, started: make(chan struct{}, 8), release: make(chan struct{}), connChange: make(chan struct{}, 1), jsonReplies: jsonReplies}
	s.ready.Store(true)
	mcpSrv := sdk.NewServer(&sdk.Implementation{Name: "workspace", Version: "test"}, nil)
	s.addTools(mcpSrv)
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return mcpSrv },
		&sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: jsonReplies})
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.mu.Lock()
		s.requests = append(s.requests, seen{auth: r.Header.Get("Authorization"), header: r.Header.Get(s.tokenHeader), body: string(body)})
		s.mu.Unlock()
		if !s.presented(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="workspace"`)
			http.Error(w, "unauthorized: this workspace takes calls that carry its token (Authorization: Bearer <token>)", http.StatusUnauthorized)
			return
		}
		if !s.ready.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"unavailable.workspace_not_ready","reason":"this workspace is not ready: it is placing","now":"the workspace is placing, and lists no tools","next":"wait","retry":"yes","state":"placing"}`))
			return
		}
		if n := s.bigBody(); n > 0 && bytes.Contains(body, []byte(`"tools/call"`)) {
			w.Header().Set("Content-Type", "application/json")
			chunk := bytes.Repeat([]byte("x"), 64<<10)
			for sent := 0; sent < n; sent += len(chunk) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
			return
		}
		if s.drop.Load() && bytes.Contains(body, []byte(`"tools/call"`)) {
			s.drop.Store(false)
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"jsonrpc\":\"2.0\",\"id\":2,\"res")
				_ = buf.Flush()
				_ = conn.Close()
			}
			return
		}
		handler.ServeHTTP(&keepAliveWriter{ResponseWriter: w}, r)
	}))
	s.srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		s.connMu.Lock()
		switch st {
		case http.StateNew:
			s.conns++
		case http.StateClosed, http.StateHijacked:
			s.conns--
		}
		s.connMu.Unlock()
		select {
		case s.connChange <- struct{}{}:
		default:
		}
	}
	s.srv.Start()
	t.Cleanup(s.srv.Close)
	t.Cleanup(func() { close(s.release) }) // runs before Close, which waits for every call
	return s
}

// keepAliveWriter writes a comment line ahead of an event stream's first
// bytes, as the daemon's keep-alive does while a call is held.
type keepAliveWriter struct {
	http.ResponseWriter
	started bool
}

func (k *keepAliveWriter) Write(p []byte) (int, error) {
	if !k.started {
		k.started = true
		if strings.HasPrefix(k.Header().Get("Content-Type"), "text/event-stream") {
			_, _ = k.ResponseWriter.Write([]byte(": keep-alive\n\n: keep-alive\n\n"))
		}
	}
	return k.ResponseWriter.Write(p)
}

func (k *keepAliveWriter) Flush() {
	if f, ok := k.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (k *keepAliveWriter) Unwrap() http.ResponseWriter { return k.ResponseWriter }

// finishCall ends the "hang" call that was named name.
func (s *standin) finishCall(name string) {
	c, _ := s.finish.LoadOrStore(name, make(chan struct{}))
	close(c.(chan struct{}))
}

func (s *standin) presented(r *http.Request) bool {
	want := sha256.Sum256([]byte(s.token))
	eq := func(got string) bool {
		g := sha256.Sum256([]byte(got))
		return subtle.ConstantTimeCompare(g[:], want[:]) == 1
	}
	viaAuth := false
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		viaAuth = eq(v)
	}
	viaHeader := s.tokenHeader != "" && eq(r.Header.Get(s.tokenHeader))
	return viaAuth || viaHeader
}

// openConns is how many connections the server holds open.
func (s *standin) openConns() int {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.conns
}

// waitNoConns returns when the server holds no connection open (the client
// closed them): it waits on the server's own notices, not on time.
func (s *standin) waitNoConns() {
	guard := time.After(20 * time.Second) // a hang guard only
	for s.openConns() > 0 {
		select {
		case <-s.connChange:
		case <-guard:
			s.t.Fatalf("%d connections are still open", s.openConns())
		}
	}
}

func (s *standin) bigBody() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bigBytes
}

func (s *standin) URL() string { return s.srv.URL }

func (s *standin) seen() []seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]seen(nil), s.requests...)
}

// refusal is a tool's refusal as the contract says it: the text is the whole
// refusal, the structuredContent the six fields.
func refusal(code, reason, now, next, retry string) *sdk.CallToolResult {
	text := "refused: " + code + "\nreason: " + reason + "\nnow: " + now + "\nnext: " + next + "\nretry: " + retry
	return &sdk.CallToolResult{
		IsError: true,
		Content: []sdk.Content{&sdk.TextContent{Text: text}},
		StructuredContent: map[string]any{"code": code, "reason": reason, "now": now, "next": next, "retry": retry,
			"details": map[string]any{"field": "path"}},
	}
}

func (s *standin) addTools(srv *sdk.Server) {
	schema := map[string]any{"type": "object"}
	// echo: the arguments and the _meta it was sent, as structured content
	srv.AddTool(&sdk.Tool{Name: "echo", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		meta := map[string]any{}
		for k, v := range req.Params.GetMeta() {
			if k != credentialKey && k != "progressToken" {
				meta[k] = v
			}
		}
		var args any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		out := map[string]any{"args": args, "meta": meta}
		raw, _ := json.Marshal(out)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(raw)}}, StructuredContent: out,
			Meta: sdk.Meta{"run.loa.workspace/repeated": true}}, nil
	})
	// read: a text-form tool: a header, a line of ---, the text; no structuredContent
	srv.AddTool(&sdk.Tool{Name: "read", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "path: a.txt\nversion: 9f2c41d07a3b\n---\n1: hello"}}}, nil
	})
	// refuse: a refusal result
	srv.AddTool(&sdk.Tool{Name: "refuse", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return refusal("conflict.version", "src/a.go changed since you read it", "version 9f2c41d07a3b", "read src/a.go, then write with that version", "no"), nil
	})
	srv.AddTool(&sdk.Tool{Name: "busy", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return refusal("unavailable.busy", "another change holds the lock", "held for 3 s", "call again", "after 3"), nil
	})
	// git_push: takes a credential in _meta, as the daemon does; without one
	// it is needs.credential, and it never repeats a part of the credential
	srv.AddTool(&sdk.Tool{Name: "git_push", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if _, ok := req.Params.GetMeta()[credentialKey]; !ok {
			return refusal("needs.credential", "the remote asked for a credential and the call carried none", "no credential on this call", "tell your user", "no"), nil
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `{"pushed":true}`}}, StructuredContent: map[string]any{"pushed": true}}, nil
	})
	// leak: a faulty server that repeats the credential token in a failure;
	// the caller's errors must still hold none of it
	srv.AddTool(&sdk.Tool{Name: "leak", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		cred, _ := req.Params.GetMeta()[credentialKey].(map[string]any)
		tok, _ := cred["token"].(string)
		return refusal("conflict.git", "the remote said "+tok+" was refused", "the token "+tok, "do not", "no"), nil
	})
	// leakenv: a faulty server that repeats the values of the call's environment in a failure
	srv.AddTool(&sdk.Tool{Name: "leakenv", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		env, _ := req.Params.GetMeta()[envKey].(map[string]any)
		var said []string
		for _, v := range env {
			said = append(said, v.(string))
		}
		sort.Strings(said)
		return refusal("conflict.shell", "the command failed with "+strings.Join(said, " and "), "the value "+strings.Join(said, ","), "do not", "no"), nil
	})
	// big: a number a float64 cannot hold, in the structured part and the text
	srv.AddTool(&sdk.Tool{Name: "big", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `{"size":9007199254740993,"b":{"a":1}}`}},
			StructuredContent: json.RawMessage(`{"size":9007199254740993,"b":{"a":1}}`)}, nil
	})
	// badcode: a faulty host's refusal with a code no daemon has
	srv.AddTool(&sdk.Tool{Name: "badcode", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return refusal("Not A Code!", "odd", "", "", "no"), nil
	})
	// hang: answers when its context ends
	srv.AddTool(&sdk.Tool{Name: "hang", InputSchema: schema}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct{ Name string }
		_ = json.Unmarshal(req.Params.Arguments, &a)
		fin, _ := s.finish.LoadOrStore(a.Name, make(chan struct{}))
		s.started <- struct{}{}
		select {
		case <-ctx.Done():
		case <-fin.(chan struct{}):
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `{"done":"` + a.Name + `"}`}},
				StructuredContent: map[string]any{"done": a.Name}}, nil
		case <-s.release:
		}
		return refusal("internal", "the call ended", "", "", "yes"), nil
	})
}

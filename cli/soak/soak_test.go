package soak

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// httpAPI is the test's API over HTTP; error envelopes become domain errors
// by code, as the CLI's client does.
type httpAPI struct{ base string }

func (a httpAPI) send(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, rd)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		var env struct{ Code, Reason string }
		_ = json.Unmarshal(raw, &env)
		return nil, domain.New(env.Code, env.Reason)
	}
	return raw, nil
}

func (a httpAPI) Do(ctx context.Context, method, path string, body, out any) error {
	raw, err := a.send(ctx, method, path, body)
	if err != nil || out == nil || len(raw) == 0 {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (a httpAPI) Get(ctx context.Context, path string) ([]byte, error) {
	return a.send(ctx, "GET", path, nil)
}

// fakeNode replays a scripted session over the routes the soak reads. Turn
// 1 answers at once: the entry agent calls a tool (a spawn), its child
// answers, the entry agent replies. Turn 2 is the planted anomaly: the
// entry agent's instructions change (cache-defeating), a turn crashes and
// is retried, and the reply lands only on the third ledger poll after the
// post, so with a 40s poll it takes more than 60s.
type fakeNode struct {
	mu        sync.Mutex
	calls     []string
	rows      []map[string]any
	spent     int64
	turn      int
	pendingAt int64 // turn 2's seq while its reply is pending
	polls     int
	params    string // session.params JSON
	settings  string // app settings JSON ("" = not_found)
	exchanges map[string]string
	openRoot  string // the root the open's body named
}

const (
	sid   = "s-0001"
	entry = "a-front"
	child = "a-child"
)

// items is a request's items array with n user/assistant items of a fixed,
// realistic size, so appending one keeps nearly all of the prefix.
func items(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"message %d %s"}]}`, i, strings.Repeat("x", 120))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func newFakeNode() *fakeNode {
	n := &fakeNode{
		params: `{"models":{"front":{"model":"scripted-1","api":"scripted","base_url":"http://scripted.invalid","api_key":"sk-secret-1"}}}`,
		exchanges: map[string]string{
			"ex1": `{"ref":"ex1","agent_id":"a-front","epoch":2,"step":1,"purpose":"generate","latency_ms":900,"policy":{"candidates":[{"api_key":"sk-secret-2"}]},"request":{"instructions":"You are A.","items":` + items(1) + `,"tools":[]}}`,
			"ex2": `{"ref":"ex2","agent_id":"a-front","epoch":2,"step":2,"purpose":"generate","latency_ms":800,"request":{"instructions":"You are A.","items":` + items(2) + `,"tools":[]}}`,
			"ex3": `{"ref":"ex3","agent_id":"a-front","epoch":3,"step":1,"purpose":"generate","latency_ms":700,"request":{"instructions":"You are B now.","items":` + items(3) + `,"tools":[]}}`,
		},
	}
	n.add(map[string]any{"entry": "message", "kind": "boot", "to_agent": entry, "payload": map[string]any{}})
	n.add(map[string]any{"entry": "outbox", "kind": "reply", "from_agent": entry, "payload": map[string]any{"text": "hello"}})
	return n
}

func (n *fakeNode) add(r map[string]any) int64 {
	pos := int64(len(n.rows) + 1)
	r["pos"] = pos
	r["at"] = "2026-10-03T10:00:00Z"
	if r["entry"] == "message" {
		r["seq"] = pos
	}
	n.rows = append(n.rows, r)
	return pos
}

func (n *fakeNode) step(agent string, epoch, step int, cost int64, exchange string, entries string) {
	call := map[string]any{"kind": "llm", "name": "scripted-1", "cost": map[string]any{"total_micros": cost}}
	if exchange != "" {
		call["exchange"] = exchange
	}
	n.add(map[string]any{"entry": "step", "from_agent": agent, "step": map[string]any{
		"agent_id": agent, "epoch": epoch, "step": step, "entries": json.RawMessage(entries),
		"cost": map[string]any{"llm_micros": cost, "tool_micros": 0, "calls": []any{call}}}})
	n.spent += cost
}

func (n *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	write := func(status int, body string) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
	p := r.URL.Path
	switch {
	case p == "/v1/me":
		write(200, `{"subject":"soaker","audience":"service","scopes":["admin:read","sessions:create","sessions:write","sessions:read"]}`)
	case p == "/v1/admin/apps/seed-x/settings":
		if n.settings == "" {
			write(404, `{"code":"not_found.settings","reason":"no settings"}`)
			return
		}
		write(200, n.settings)
	case r.Method == "POST" && p == "/v1/apps/seed-x/ingress/latest/sessions":
		var open struct {
			Root string `json:"root"`
		}
		_ = json.NewDecoder(r.Body).Decode(&open)
		n.openRoot = open.Root
		write(201, `{"session_id":"`+sid+`","app":"seed-x","release":3,"roots":{"front":"`+entry+`"}}`)
	case r.Method == "DELETE" && p == "/v1/apps/seed-x/sessions/"+sid:
		write(200, `{}`)
	case p == "/v1/apps/seed-x/sessions/"+sid:
		write(200, `{"session":{"id":"`+sid+`","entry_agent":"`+entry+`","app":"seed-x","status":"running","params":`+n.params+`},"agents":[]}`)
	case r.Method == "POST" && p == "/v1/apps/seed-x/sessions/"+sid+"/agents/"+entry+"/messages":
		var body struct {
			Payload json.RawMessage `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		n.turn++
		seq := n.add(map[string]any{"entry": "message", "kind": "user_msg", "to_agent": entry, "payload": body.Payload})
		switch n.turn {
		case 1:
			n.step(entry, 2, 1, 100, "ex1", `[{"type":"function_call","name":"spawn","arguments":"{}"}]`)
			n.add(map[string]any{"entry": "event", "kind": "spawn", "from_agent": entry, "payload": map[string]any{"child": child}})
			n.step(child, 1, 1, 20, "exc", `[{"type":"message","role":"assistant"}]`)
			n.step(entry, 2, 2, 100, "ex2", `[{"type":"message","role":"assistant"}]`)
			n.add(map[string]any{"entry": "outbox", "kind": "reply", "from_agent": entry, "payload": map[string]any{"text": "Hi Dana."}})
		default:
			n.add(map[string]any{"entry": "event", "kind": "turn_crashed", "from_agent": entry, "payload": map[string]any{"agent_id": entry, "error": "boom"}})
			n.step(entry, 3, 1, 110, "ex3", `[{"type":"message","role":"assistant"}]`)
			n.pendingAt, n.polls = seq, 0
		}
		write(202, fmt.Sprintf(`{"message_id":"m%d","seq":%d}`, seq, seq))
	case p == "/v1/apps/seed-x/sessions/"+sid+"/ledger":
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if n.pendingAt > 0 && after >= n.pendingAt {
			n.polls++
			if n.polls >= 3 {
				n.add(map[string]any{"entry": "outbox", "kind": "reply", "from_agent": entry, "payload": map[string]any{"text": "Done."}})
				n.pendingAt = 0
			}
		}
		var out []map[string]any
		for _, row := range n.rows {
			if row["pos"].(int64) > after && (limit == 0 || len(out) < limit) {
				out = append(out, row)
			}
		}
		next := after
		if len(out) > 0 {
			next = out[len(out)-1]["pos"].(int64)
		}
		b, _ := json.Marshal(map[string]any{
			"session": json.RawMessage(`{"id":"` + sid + `","entry_agent":"` + entry + `","params":` + n.params + `}`),
			"agents":  []any{map[string]any{"id": entry}, map[string]any{"id": child, "parent_id": entry}},
			"entries": orEmptyRows(out), "steps": []any{}, "next": map[string]any{"after": next}})
		write(200, string(b))
	case p == "/v1/apps/seed-x/sessions/"+sid+"/costs":
		write(200, fmt.Sprintf(`{"session_id":"%s","spent_micros":%d,"budget_micros":500000,"mode":"normal"}`, sid, n.spent))
	case strings.HasPrefix(p, "/v1/apps/") && strings.HasSuffix(p, "/m/memory/notes") && r.URL.Query().Get("session") == sid:
		write(200, `{"items":[]}`)
	case strings.HasPrefix(p, "/v1/apps/seed-x/sessions/"+sid+"/exchanges/"):
		ref := strings.TrimPrefix(p, "/v1/apps/seed-x/sessions/"+sid+"/exchanges/")
		x, ok := n.exchanges[ref]
		if !ok {
			write(404, `{"code":"not_found.artifact","reason":"no such exchange"}`)
			return
		}
		write(200, x)
	default:
		write(404, `{"code":"not_found.route","reason":"`+r.Method+" "+p+`"}`)
	}
}

func orEmptyRows(r []map[string]any) []map[string]any {
	if r == nil {
		return []map[string]any{}
	}
	return r
}

func (n *fakeNode) count(call string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := 0
	for _, x := range n.calls {
		if x == call {
			c++
		}
	}
	return c
}

// fakeClock is time the test moves: Sleep advances it, nothing waits.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return ctx.Err()
}

func soakOptions(t *testing.T, srv *httptest.Server) Options {
	clk := &fakeClock{now: time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)}
	return Options{Server: srv.URL, App: "seed-x", Root: "front", Turns: []string{"Hi, I'm Dana.", "Three questions please."},
		StopMicros: 800000, OutDir: filepath.Join(t.TempDir(), "out"), Poll: 40 * time.Second, TurnTimeout: 5 * time.Minute,
		Now: clk.Now, Sleep: clk.Sleep}
}

func TestRunDrivesTurnsSnapshotsAndFlagsThePlantedAnomaly(t *testing.T) {
	node := newFakeNode()
	srv := httptest.NewServer(node)
	defer srv.Close()
	opts := soakOptions(t, srv)

	res, err := Run(context.Background(), httpAPI{srv.URL}, opts)
	require.NoError(t, err)
	require.Len(t, res.Sessions, 1)
	assert.Equal(t, "soaker", res.Subject)
	assert.Equal(t, 2, node.count("POST /v1/apps/seed-x/sessions/"+sid+"/agents/"+entry+"/messages"))

	s := res.Sessions[0]
	assert.Equal(t, sid, s.SessionID)
	assert.Equal(t, 2, s.Turns)
	assert.Equal(t, 2, s.Replies)
	assert.Equal(t, int64(330), s.SpentMicros)
	assert.Empty(t, s.Stopped)

	t1, t2 := s.PerTurn[0], s.PerTurn[1]
	assert.Equal(t, OutcomeReply, t1.Outcome)
	assert.Equal(t, int64(0), t1.LatencyMS, "turn 1's reply is on the first poll")
	assert.Equal(t, int64(220), t1.CostMicros)
	assert.Equal(t, int64(220), t1.SpentMicros)
	assert.Equal(t, 3, t1.LLMCalls)
	assert.Equal(t, 2, t1.EntryLLMCalls)
	assert.Equal(t, 1, t1.ToolCalls)
	assert.Equal(t, 3, t1.Steps)
	assert.Equal(t, OutcomeReply, t2.Outcome)
	assert.Equal(t, int64(80_000), t2.LatencyMS, "two 40s polls before the reply")
	assert.Equal(t, int64(110), t2.CostMicros)

	assert.Equal(t, 1, s.Events["spawn"])
	assert.Equal(t, 1, s.Events["turn_crashed"])
	assert.Equal(t, 2, s.Messages["user_msg"])

	// The entry agent's three exchanges: history appended (stable), then
	// the instructions changed.
	require.Len(t, s.Exchanges, 3)
	assert.Equal(t, []int{1, 1, 2}, []int{s.Exchanges[0].Turn, s.Exchanges[1].Turn, s.Exchanges[2].Turn})
	assert.Greater(t, s.Exchanges[1].Stability, 0.99)
	assert.Greater(t, s.Exchanges[2].Stability, 0.99)
	assert.False(t, s.Exchanges[1].InstructionsChanged)
	assert.True(t, s.Exchanges[2].InstructionsChanged)
	assert.Equal(t, 0, s.PrefixBreaks)
	require.NotNil(t, s.Largest)
	assert.Equal(t, "ex3", s.Largest.Ref)

	// Findings: the crash, the slow reply and the instruction change, all
	// on turn 2; nothing on turn 1.
	kinds := map[string]int{}
	for _, f := range s.Findings {
		kinds[f.Kind] = f.Turn
	}
	assert.Equal(t, map[string]int{"turn_crashed": 2, "slow_reply": 2, "instructions_changed": 2}, kinds)

	// Snapshots, with every api_key redacted.
	dir := filepath.Join(opts.OutDir, sid)
	for _, f := range []string{"ledger.json", "costs.json", "memory.json", "session.json", "turns.json", "exchanges/ex1.json", "exchanges/ex2.json", "exchanges/ex3.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, f))
		require.NoError(t, err, f)
		assert.NotContains(t, string(raw), "sk-secret", f)
	}
	var led struct {
		Entries []Entry `json:"entries"`
		Agents  []json.RawMessage
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "ledger.json"))
	require.NoError(t, json.Unmarshal(raw, &led))
	assert.Len(t, led.Entries, len(node.rows))
	assert.Len(t, led.Agents, 2)
	var turns []TurnRecord
	raw, _ = os.ReadFile(filepath.Join(dir, "turns.json"))
	require.NoError(t, json.Unmarshal(raw, &turns))
	require.Len(t, turns, 2)
	assert.Equal(t, "Done.", turns[1].Reply)

	md, err := os.ReadFile(filepath.Join(opts.OutDir, "report.md"))
	require.NoError(t, err)
	assert.Contains(t, string(md), "**instructions_changed**")
	assert.Contains(t, string(md), "**slow_reply**")
	_, err = os.Stat(filepath.Join(opts.OutDir, "report.json"))
	require.NoError(t, err)

	var sum bytes.Buffer
	Summary(&sum, res)
	assert.Contains(t, sum.String(), "FINDING slow_reply")
	assert.Contains(t, sum.String(), "2 turns, 2 replies")
}

func TestRunStopsAtTheCostCeiling(t *testing.T) {
	node := newFakeNode()
	srv := httptest.NewServer(node)
	defer srv.Close()
	opts := soakOptions(t, srv)
	opts.StopMicros = 150

	res, err := Run(context.Background(), httpAPI{srv.URL}, opts)
	require.NoError(t, err)
	assert.Equal(t, 1, node.count("POST /v1/apps/seed-x/sessions/"+sid+"/agents/"+entry+"/messages"))
	assert.Contains(t, res.Sessions[0].Stopped, "cost ceiling")
	assert.Equal(t, 1, res.Sessions[0].Turns)
}

func TestRunRefusesARealModelWithoutLive(t *testing.T) {
	node := newFakeNode()
	node.params = `{"models":{"front":{"model":"gpt-4.1-mini","api":"responses","base_url":"https://api.example.com/v1","api_key":"sk-secret-3"}}}`
	srv := httptest.NewServer(node)
	defer srv.Close()

	_, err := Run(context.Background(), httpAPI{srv.URL}, soakOptions(t, srv))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, CodeLiveRequired), err)
	assert.Contains(t, err.Error(), "responses at https://api.example.com")
	assert.NotContains(t, err.Error(), "sk-secret")
	assert.Equal(t, 1, node.count("DELETE /v1/apps/seed-x/sessions/"+sid), "the session opened for the check is terminated")
	assert.Equal(t, 0, node.count("POST /v1/apps/seed-x/sessions/"+sid+"/agents/"+entry+"/messages"))

	// With --live the same node is driven.
	opts := soakOptions(t, srv)
	opts.Live = true
	_, err = Run(context.Background(), httpAPI{srv.URL}, opts)
	require.NoError(t, err)
	assert.Equal(t, 2, node.count("POST /v1/apps/seed-x/sessions/"+sid+"/agents/"+entry+"/messages"))
}

func TestRunRefusesSettingsPinningARealModelBeforeOpeningASession(t *testing.T) {
	node := newFakeNode()
	node.settings = `{"app":"seed-x","models":{"default":{"model":"claude-x","api":"anthropic"}}}`
	srv := httptest.NewServer(node)
	defer srv.Close()

	_, err := Run(context.Background(), httpAPI{srv.URL}, soakOptions(t, srv))
	assert.True(t, domain.HasCode(err, CodeLiveRequired), err)
	assert.Equal(t, 0, node.count("POST /v1/apps/seed-x/ingress/latest/sessions"))
}

// failAPI fails the test on any call.
type failAPI struct{ t *testing.T }

func (f failAPI) Do(context.Context, string, string, any, any) error {
	f.t.Fatal("no call expected")
	return nil
}
func (f failAPI) Get(context.Context, string) ([]byte, error) {
	f.t.Fatal("no call expected")
	return nil, nil
}

func TestRunRefusesARemoteNodeWithoutLiveBeforeAnyCall(t *testing.T) {
	_, err := Run(context.Background(), failAPI{t}, Options{Server: "https://arbor.example.com", App: "care", Root: "front", Turns: []string{"hi"}, OutDir: t.TempDir()})
	assert.True(t, domain.HasCode(err, CodeLiveRequired), err)
}

// The sessions open through latest at the root named (the body's root),
// or, naming none, at the first root the app exposes: the body names none.
func TestRunOpensAtTheRootItNames(t *testing.T) {
	for _, root := range []string{"front", ""} {
		node := newFakeNode()
		srv := httptest.NewServer(node)
		opts := soakOptions(t, srv)
		opts.Root = root
		_, err := Run(context.Background(), httpAPI{srv.URL}, opts)
		srv.Close()
		require.NoError(t, err)
		assert.Equal(t, root, node.openRoot)
	}
}

func TestIsLoopback(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://localhost:8080": true, "https://127.0.0.1:8787": true, "http://[::1]:80": true, "http://127.3.4.5": true,
		"https://arbor.example.com": false, "http://10.0.0.2:8080": false, "": false, "not a url": false,
	} {
		assert.Equal(t, want, IsLoopback(raw), raw)
	}
}

func TestRealEndpoints(t *testing.T) {
	raw := json.RawMessage(`{"models":{
		"a":{"model":"m","api":"scripted","base_url":"http://scripted.invalid"},
		"b":{"model":"qwen","api":"responses","base_url":"http://localhost:11434/v1"},
		"c":{"model":"gpt","api":"responses","base_url":"https://api.example.com/v1","fallbacks":[{"model":"g2","api":"chat","base_url":"https://other.example.com"}]},
		"d":{"model":"inherits"}}}`)
	assert.Equal(t, []string{"chat at https://other.example.com", "responses (node default) at the provider's default URL", "responses at https://api.example.com"}, realEndpoints(raw, false))
	assert.Equal(t, []string{"chat at https://other.example.com", "responses at https://api.example.com"}, realEndpoints(raw, true))
	assert.Empty(t, realEndpoints(json.RawMessage(`{"vars":{}}`), false))
}

func TestCostOutlierAndManyCallsFindings(t *testing.T) {
	var rows []Entry
	pos := int64(0)
	add := func(e Entry) { pos++; e.Pos = pos; rows = append(rows, e) }
	costs := []int64{100, 100, 100, 1000}
	for i, c := range costs {
		add(Entry{Entry: "message", Kind: "user_msg", ToAgent: entry})
		calls := 1
		if i == 3 {
			calls = 11
		}
		for j := 0; j < calls; j++ {
			sc := &StepCost{LLMMicros: c / int64(calls)}
			sc.Calls = []CostCall{{Kind: "llm"}}
			add(Entry{Entry: "step", Step: &Step{AgentID: entry, Cost: sc}})
		}
	}
	r := Analyze(Input{SessionID: sid, EntryAgent: entry, Rows: rows})
	kinds := map[string]int{}
	for _, f := range r.Findings {
		kinds[f.Kind] = f.Turn
	}
	assert.Equal(t, map[string]int{"cost_outlier": 4, "many_llm_calls": 4}, kinds)
	assert.Equal(t, 4, r.Turns)
	assert.Equal(t, 0, r.Replies)
}

func TestParseTurnsAndDefaults(t *testing.T) {
	assert.Equal(t, []string{"a", "b c"}, ParseTurns("# comment\na\n\n  b c  \n"))
	assert.Len(t, DefaultTurns(), 47)
}

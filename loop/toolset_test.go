package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/tools"
)

// catalog is n registry tools x.00 … x.(n-1), plus x.weather, each
// answering with its own name; ran records what was called.
func catalog(n int, ran *[]string) tools.Static {
	var out tools.Static
	var mu sync.Mutex
	mk := func(name, desc string) domain.LoopTool {
		return domain.LoopTool{Name: name, Description: desc, Parameters: json.RawMessage(`{"type":"object"}`),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				mu.Lock()
				*ran = append(*ran, name)
				mu.Unlock()
				return json.RawMessage(`{"tool":"` + name + `"}`), nil
			}}
	}
	for i := range n {
		out = append(out, mk(fmt.Sprintf("x.%02d", i), fmt.Sprintf("Tool number %d.", i)))
	}
	return append(out, mk("x.weather", "Reports the weather forecast for a city."))
}

// toolsHarness is a harness whose registry offers catalog(n) under x.*,
// with the agent's tools module set to module.
func toolsHarness(t *testing.T, n int, module string, ran *[]string) *harness {
	t.Helper()
	h := newHarness(t, func(c *loop.Config) { c.Sources = []loop.ToolSource{catalog(n, ran)} })
	h.agent.Modules["tools"] = json.RawMessage(module)
	return h
}

func (h *harness) toolsRequest() domain.LoopRequest {
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}))
	req.ToolSelectors = []string{"x.*"}
	return req
}

func tailText(items []domain.Item) string {
	var b strings.Builder
	for _, it := range items {
		if it.Role == domain.RoleSystem {
			b.WriteString(it.Text())
			b.WriteString("\n")
		}
	}
	return b.String()
}

// resultOf is the journaled result of call id.
func (h *harness) resultOf(id string) string {
	h.t.Helper()
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == id {
			return it.OutputText()
		}
	}
	h.t.Fatalf("no result for %s", id)
	return ""
}

// At or below the threshold nothing changes: every resolved tool is
// offered, there are no loader tools and no tail line.
func TestProgressiveLoadingOffBelowThreshold(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 23, `{"select":["x.*"]}`, &ran) // 24 tools: x.00…x.22 and x.weather
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.toolsRequest())
	names := h.toolNames(0)
	assert.Contains(t, names, "x.00")
	assert.Contains(t, names, "x.weather")
	assert.NotContains(t, names, loop.ToolSearch)
	assert.NotContains(t, tailText(h.gw.requests()[0].Items), "more tools are available")
}

// Above the threshold the model sees the platform tools, the core tools and
// the three loaders, not the rest; the tail says how many wait.
func TestProgressiveLoadingOffersCoreAndLoaders(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 30, `{"select":["x.*"],"core":["x.01"]}`, &ran)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.toolsRequest())
	names := h.toolNames(0)
	assert.Equal(t, []string{"get_time", "echo", "wait", "x.01", loop.ToolSearch, loop.ToolLoad, loop.ToolUnload}, names)
	assert.Contains(t, tailText(h.gw.requests()[0].Items),
		"30 more tools are available: tool_search(query) finds them, tool_load(names) adds them for this conversation.")
}

// loading: 'all' turns it off whatever the count.
func TestProgressiveLoadingAllDisables(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 60, `{"select":["x.*"],"loading":"all"}`, &ran)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.toolsRequest())
	assert.Len(t, h.toolNames(0), 3+61)
	assert.NotContains(t, h.toolNames(0), loop.ToolSearch)
}

// tool_search ranks over name and description and says what is loaded;
// tool_load puts the tool in the next call's list, a tools_changed event
// records it with that call, the tool runs, and the loaded set is in the
// state the turn commits; the next activation offers it again.
func TestToolSearchThenLoadOffersTheToolNextCall(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 30, `{"select":["x.*"]}`, &ran)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", loop.ToolSearch, `{"query":"weather forecast"}`)}},
		{calls: []domain.Item{call("c2", loop.ToolLoad, `{"names":["x.weather","nope"]}`)}},
		{calls: []domain.Item{call("c3", "x.weather", `{}`)}},
		{text: "sunny"},
	}
	res := h.run(h.toolsRequest())
	assert.Equal(t, "sunny", res.Reply)

	var search struct {
		Matches []struct {
			Name   string `json:"name"`
			Loaded bool   `json:"loaded"`
		} `json:"matches"`
	}
	require.NoError(t, json.Unmarshal([]byte(h.resultOf("c1")), &search))
	require.NotEmpty(t, search.Matches)
	assert.Equal(t, "x.weather", search.Matches[0].Name)
	assert.False(t, search.Matches[0].Loaded)
	assert.JSONEq(t, `{"loaded":["x.weather"],"already":[],"unknown":["nope"],"evicted":[]}`, h.resultOf("c2"))
	assert.Equal(t, []string{"x.weather"}, ran)

	assert.NotContains(t, h.toolNames(1), "x.weather", "loaded during the second call's tools")
	assert.Contains(t, h.toolNames(2), "x.weather", "offered from the next call on")
	assert.Contains(t, tailText(h.gw.requests()[2].Items), "30 more tools", "31 resolved, one loaded")

	changed := h.events(domain.LedgerEventToolsChanged)
	require.Len(t, changed, 2, "the first call announces the set, the third the loaded tool")
	p := payloadOf[domain.ToolsChangedPayload](t, changed[1])
	require.Len(t, p.Added, 1)
	assert.Equal(t, "x.weather", p.Added[0].Name)
	assert.Equal(t, changed[1:2], notedFacts(h.checkpoints[4].notes), "with the model call that saw it: the loop's note")

	st, ok := domain.ToolsOf(res.State)
	require.True(t, ok, "the loaded set commits with the turn")
	assert.Equal(t, []domain.LoadedTool{{Name: "x.weather", LastUsed: h.agent.Epoch}}, st.Loaded)

	// the next activation reads it from state
	h2 := toolsHarness(t, 30, `{"select":["x.*"]}`, &ran)
	// on a journal of its own: the calls the state counts are not in it, so
	// the count goes too (or every id would be minted, defect pass P1)
	h2.agent.State = domain.UpdateAgentState(res.State, func(s *domain.AgentState) { s.Calls = nil })
	h2.agent.Epoch = h.agent.Epoch + 1
	h2.gw.plan = []reply{{calls: []domain.Item{call("d1", loop.ToolUnload, `{"names":["x.weather","x.03"]}`)}}, {text: "ok"}}
	res2 := h2.run(h2.toolsRequest())
	assert.Contains(t, h2.toolNames(0), "x.weather")
	assert.NotContains(t, h2.toolNames(1), "x.weather", "unloaded")
	assert.JSONEq(t, `{"unloaded":["x.weather"],"not_loaded":["x.03"]}`, h2.resultOf("d1"))
	st, ok = domain.ToolsOf(res2.State)
	require.True(t, ok)
	assert.Empty(t, st.Loaded)
}

// The loaded set is bounded: the least recently used leaves first, and a
// call bumps its tool.
func TestToolLoadEvictsLeastRecentlyUsed(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 30, `{"select":["x.*"],"max_loaded":2}`, &ran)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", loop.ToolLoad, `{"names":["x.01","x.02"]}`)}},
		{calls: []domain.Item{call("c2", "x.01", `{}`)}}, // x.01 is now the most recent
		{calls: []domain.Item{call("c3", loop.ToolLoad, `{"names":["x.03"]}`)}},
		{text: "done"},
	}
	res := h.run(h.toolsRequest())
	assert.JSONEq(t, `{"loaded":["x.03"],"already":[],"unknown":[],"evicted":["x.02"]}`, h.resultOf("c3"))
	assert.Contains(t, h.toolNames(3), "x.01")
	assert.Contains(t, h.toolNames(3), "x.03")
	assert.NotContains(t, h.toolNames(3), "x.02")
	st, _ := domain.ToolsOf(res.State)
	assert.Equal(t, []string{"x.01", "x.03"}, st.Names())
}

// A deferred tool called before it is loaded is not run: the model is told
// to load it first. That is not a policy block.
func TestCallingADeferredToolAsksToLoadIt(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 30, `{"select":["x.*"]}`, &ran)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "x.07", `{}`)}}, {text: "ok"}}
	res := h.run(h.toolsRequest())
	assert.Empty(t, ran)
	assert.Contains(t, h.resultOf("c1"), "x.07 is not loaded: call tool_load")
	for _, a := range res.Audit {
		assert.NotContains(t, string(a), "guardrail.block")
	}
}

// tool_load's change of the loaded set commits with its result (the
// agent's own state): a node that claims the agent after a crash reads it
// from the row, with nothing replayed from the journal.
func TestLoadedSetSurvivesAClaimByAnotherNode(t *testing.T) {
	var ran []string
	h := toolsHarness(t, 30, `{"select":["x.*"]}`, &ran)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolLoad, `{"names":["x.09"]}`)}}, {text: "never committed"}}
	h.run(h.toolsRequest())
	require.GreaterOrEqual(t, len(h.checkpoints), 2)
	st, ok := domain.ToolsOf(h.checkpoints[1].state)
	require.True(t, ok, "the result's checkpoint carries the state")
	assert.Equal(t, []string{"x.09"}, st.Names())

	tc := h.crashAfter(2)
	row, err := h.coord.GetAgent(context.Background(), "a1")
	require.NoError(t, err)
	got, ok := domain.ToolsOf(row.State)
	require.True(t, ok, "the row has the loaded set: no fold")
	assert.Equal(t, []string{"x.09"}, got.Names())

	req := h.toolsRequest()
	req.Turn = tc
	req.Turn.Agent.Modules = map[string]json.RawMessage{"tools": json.RawMessage(`{"select":["x.*"]}`)}
	h.gw.plan = []reply{{text: "ok"}}
	n := len(h.gw.requests())
	h.run(req)
	assert.Contains(t, h.toolNames(n), "x.09")
}

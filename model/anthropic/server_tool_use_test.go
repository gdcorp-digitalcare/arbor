package anthropic_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

func tool(obj string) json.RawMessage { return json.RawMessage(obj) }

// toolTypes is the types of the request's tools, in order.
func toolTypes(t *testing.T, s *raw, i int) []string {
	t.Helper()
	var tools []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.field(i, "tools")), &tools))
	var out []string
	for _, tl := range tools {
		if tl.Type == "" {
			out = append(out, tl.Name) // a function tool has no type
		} else {
			out = append(out, tl.Type)
		}
	}
	return out
}

// The provider's own tools follow the agent's, never replacing them, each
// field as written apart from the type, which takes the version the model
// supports.
func TestServerToolsFollowTheFunctionTools(t *testing.T) {
	for model_, want := range map[string][]string{
		"claude-sonnet-5-5": {"lookup", "web_search_20260209", "web_fetch_20260209"},
		"claude-sonnet-4-5": {"lookup", "web_search_20250305", "web_fetch_20250910"},
	} {
		s := serve(t, "application/json", text("ok"))
		req := ask()
		req.Model = model_
		req.Tools = []model.Tool{lookup}
		req.ServerTools = []json.RawMessage{
			tool(`{"type":"web_search","max_uses":5,"allowed_domains":["a.test"],"user_location":{"type":"approximate","city":"Reno"}}`),
			tool(`{"type":"web_fetch"}`),
		}
		generate(t, s.provider(), req)
		assert.Equal(t, want, toolTypes(t, s, 0), model_)
		var tools []json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(s.field(0, "tools")), &tools))
		assert.JSONEq(t, `{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`, string(tools[0]), "the function tool is as it was")
		assert.JSONEq(t, `{"type":"`+want[1]+`","name":"web_search","max_uses":5,"allowed_domains":["a.test"],"user_location":{"type":"approximate","city":"Reno"}}`, string(tools[1]),
			"every field as written, and the name the API requires (found by the live test: tools.0.web_search_20260209.name: Field required)")
		assert.JSONEq(t, `{"type":"`+want[2]+`","name":"web_fetch"}`, string(tools[2]))
	}
}

// A server tool that names itself keeps its name; a versioned type is named
// without its version.
func TestAServerToolsNameIsKeptOrDerived(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Model = "claude-sonnet-5-5"
	req.ServerTools = []json.RawMessage{tool(`{"type":"web_search_20250305"}`), tool(`{"type":"web_fetch","name":"web_fetch"}`)}
	generate(t, s.provider(), req)
	var tools []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(s.field(0, "tools")), &tools))
	assert.JSONEq(t, `{"type":"web_search_20250305","name":"web_search"}`, string(tools[0]))
	assert.JSONEq(t, `{"type":"web_fetch_20260209","name":"web_fetch"}`, string(tools[1]))
}

// The version is read from the whole model id, one id from each side of
// every line of the table.
func TestServerToolVersionsByModel(t *testing.T) {
	const search, fetch = "web_search_20260209", "web_fetch_20260209"
	const searchOld, fetchOld = "web_search_20250305", "web_fetch_20250910"
	for id, current := range map[string]bool{
		"claude-opus-4-6": true, "claude-opus-4-5": false, "claude-opus-4-7": true, "claude-opus-4-8": true,
		"claude-sonnet-4-6": true, "claude-sonnet-4-5": false,
		"claude-opus-5": true, "claude-opus-5-5": true, "claude-sonnet-5": true, "claude-sonnet-5-5": true,
		"claude-fable-5": true, "claude-fable-5-1": true, "claude-mythos-5": true, "claude-mythos-5-2": true,
		"claude-fable-4": false, "claude-fable-6": false, "claude-fable-5-x": false,
		"claude-haiku-5-5": false, "claude-haiku-4-5": false, "test-model": false, "": false,
		// a date, a gateway's vendor prefix, both; nothing else is stripped
		"claude-opus-4-6-20260115": true, "claude-opus-4-5-20251001": false,
		"anthropic/claude-sonnet-4-6": true, "anthropic/claude-sonnet-4-5": false,
		"anthropic/claude-fable-5-20261001": true,
		"claude-opus-4-6-latest":            false, "my-claude-opus-4-6": false, "claude-opus-4-60": false,
	} {
		s := serve(t, "application/json", text("ok"))
		req := ask()
		if id == "" {
			continue // a request names its model (TestRequestWithoutAModelIsInvalid)
		}
		req.Model = id
		req.ServerTools = []json.RawMessage{tool(`{"type":"web_search"}`), tool(`{"type":"web_fetch"}`)}
		generate(t, s.provider(), req)
		want := []string{searchOld, fetchOld}
		if current {
			want = []string{search, fetch}
		}
		assert.Equal(t, want, toolTypes(t, s, 0), id)
	}
}

// A type that names its version goes as written, and so does one the table
// does not know.
func TestServerToolWithAVersionIsSentAsWritten(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Model = "claude-sonnet-5-5"
	req.ServerTools = []json.RawMessage{tool(`{"type":"web_search_20250305"}`), tool(`{"type":"web_fetch_20250910"}`), tool(`{"type":"code_execution_20250522","name":"code_execution"}`)}
	generate(t, s.provider(), req)
	assert.Equal(t, []string{"web_search_20250305", "web_fetch_20250910", "code_execution_20250522"}, toolTypes(t, s, 0))
}

func TestMalformedServerToolIsInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	for _, bad := range []string{`"web_search"`, `{"max_uses":1}`, `{"type":""}`, `[1]`, `null`} {
		req := ask()
		req.ServerTools = []json.RawMessage{tool(bad)}
		invalid(t, s, req)
	}
}

const (
	srvUse    = `{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"arbor"}}`
	srvResult = `{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[{"type":"web_search_result","url":"https://a.test","title":"A","encrypted_content":"ENC","page_age":null}]}`
	cite      = `{"type":"web_search_result_location","cited_text":"x","url":"https://a.test","title":"A","encrypted_index":"IDX"}`
	cited     = `{"type":"text","text":"It says x.","citations":[` + cite + `]}`
)

// A server tool turn's blocks are items of their own type, kept whole and
// in their place among the turn's output, the text before and after them
// its own messages; a text block's citations stay with its text; and the
// whole goes back as it came, in the order the API verifies.
func TestServerToolBlocksAreKeptInPlaceAndGoBack(t *testing.T) {
	blocks := []string{`{"type":"text","text":"Let me look. "}`, srvUse, srvResult, cited, `{"type":"text","text":" More."}`}
	s := serve(t, "application/json", message("end_turn", blocks...), text("ok"))
	resp := generate(t, s.provider(), ask())
	require.Len(t, resp.Output, 4)
	assert.Equal(t, "Let me look. ", resp.Output[0].Text())
	assert.Equal(t, domain.ItemType("server_tool_use"), resp.Output[1].Kind())
	assert.Equal(t, "srvtoolu_1", resp.Output[1].ID)
	assert.Equal(t, domain.ItemType("web_search_tool_result"), resp.Output[2].Kind())
	assert.Equal(t, "It says x. More.", resp.Output[3].Text())
	for _, it := range resp.Output {
		assert.NoError(t, it.Check(), it.Kind())
	}
	var data struct {
		Provider string          `json:"provider"`
		Model    string          `json:"model"`
		Raw      json.RawMessage `json:"raw"`
	}
	require.NoError(t, json.Unmarshal(resp.Output[1].ProviderData, &data))
	assert.Equal(t, "anthropic", data.Provider)
	assert.Equal(t, "m", data.Model)
	assert.JSONEq(t, srvUse, string(data.Raw))
	assert.Contains(t, string(resp.Output[3].ProviderData), "web_search_result_location", "the citations are kept with the item")
	assert.NotContains(t, string(resp.Output[0].ProviderData), "text_blocks", "a text with none keeps nothing more")
	require.Len(t, resp.Output[3].Content.Parts, 1, "the text reads as one")

	generate(t, s.provider(), ask(append(append([]domain.Item{domain.UserText("hi")}, resp.Output...), domain.UserText("again"))...))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[
			{"type":"text","text":"Let me look. "},
			`+srvUse+`,
			`+srvResult+`,
			{"type":"text","text":"It says x.","citations":[`+cite+`]},
			{"type":"text","text":" More."}]},
		{"role":"user","content":[{"type":"text","text":"again","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(1, "messages"))
}

// The same turn streamed: the use's input arrives as fragments, the result
// whole, the citation as a delta.
func TestServerToolBlocksStreamed(t *testing.T) {
	events := []string{started,
		textStart("0"), textDelta("0", "Let me look. "), blockStop("0"),
		`{"type":"content_block_start","index":1,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"query\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"arbor\"}"}}`,
		blockStop("1"),
		`{"type":"content_block_start","index":2,"content_block":` + srvResult + `}`, blockStop("2"),
		`{"type":"content_block_start","index":3,"content_block":{"type":"text","text":"","citations":null}}`,
		textDelta("3", "It says x."),
		`{"type":"content_block_delta","index":3,"delta":{"type":"citations_delta","citation":` + cite + `}}`,
		blockStop("3"),
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":9}}`, stopped}
	s := serve(t, "text/event-stream", sse(events...), sse(started, textStart("0"), textDelta("0", "ok"), blockStop("0"), ended, stopped))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.NoError(t, err)
	require.Len(t, resp.Output, 4)
	assert.Equal(t, domain.ItemType("server_tool_use"), resp.Output[1].Kind())
	var data struct {
		Raw json.RawMessage `json:"raw"`
	}
	require.NoError(t, json.Unmarshal(resp.Output[1].ProviderData, &data))
	assert.JSONEq(t, srvUse, string(data.Raw), "the assembled input")

	_, _, err = model.Collect(s.provider().Generate(context.Background(), streamed(append([]domain.Item{domain.UserText("hi")}, resp.Output...)...)))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[
			{"type":"text","text":"Let me look. "},
			`+srvUse+`,
			`+srvResult+`,
			{"type":"text","text":"It says x.","citations":[`+cite+`],"cache_control":{"type":"ephemeral"}}]}
	]`, s.field(1, "messages"))
}

// Server blocks beside function calls: the calls stay last.
func TestServerBlocksBesideAFunctionCall(t *testing.T) {
	s := serve(t, "application/json", message("tool_use", srvUse, srvResult,
		`{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"x"}}`))
	req := ask()
	req.Tools = []model.Tool{lookup}
	resp := generate(t, s.provider(), req)
	require.Len(t, resp.Output, 3)
	assert.Equal(t, domain.ItemFunctionCall, resp.Output[2].Kind())
	assert.Equal(t, model.FinishStop, resp.Finish)
}

// An item another provider kept whole (a Responses web_search_call) is left
// out of the request and the rest is sent: a fallback after a search is not
// refused. An item no provider stamped stays refused.
func TestAnotherProvidersKeptItemIsLeftOut(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	foreign := domain.Item{Type: "web_search_call", ID: "ws_1",
		ProviderData: json.RawMessage(`{"provider":"responses","raw":{"type":"web_search_call","id":"ws_1"}}`)}
	generate(t, s.provider(), ask(domain.UserText("hi"), foreign, domain.AssistantText("hello"), domain.UserText("again")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[{"type":"text","text":"hello"}]},
		{"role":"user","content":[{"type":"text","text":"again","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
	invalid(t, s, ask(domain.UserText("hi"), domain.Item{Type: "web_search_call", ID: "ws_1"}))
	// one of ours with no raw block to send is refused too
	invalid(t, s, ask(domain.UserText("hi"), domain.Item{Type: "server_tool_use", ProviderData: json.RawMessage(`{"provider":"anthropic"}`)}))
}

// The API's usage.server_tool_use is the call's server tool counts, by the
// tool's versionless name; a count it leaves out or reports as 0 is not
// recorded (a call that searched nothing carries no map).
func TestBlockingUsageCountsServerTools(t *testing.T) {
	s := serve(t, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6,"server_tool_use":{"web_search_requests":2,"web_fetch_requests":1}}}`)
	resp := generate(t, s.provider(), ask())
	assert.Equal(t, domain.Usage{Input: 10, Output: 6, ServerTools: map[string]int64{"web_search": 2, "web_fetch": 1}}, resp.Usage)

	s = serve(t, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6,"server_tool_use":{"web_search_requests":0}}}`)
	resp = generate(t, s.provider(), ask())
	assert.Nil(t, resp.Usage.ServerTools, "a zero count is not a use")

	s = serve(t, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`)
	resp = generate(t, s.provider(), ask())
	assert.Nil(t, resp.Usage.ServerTools, "no field, no counts")
}

// A stream's counts are the final message_delta's (cumulative), whatever the
// start said.
func TestStreamedUsageCountsServerTools(t *testing.T) {
	s := serve(t, "text/event-stream", sse(started, textStart("0"), textDelta("0", "ok"), blockStop("0"),
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":12,"server_tool_use":{"web_search_requests":3,"web_fetch_requests":0}}}`,
		stopped))
	resp := generate(t, s.provider(), streamed())
	assert.Equal(t, map[string]int64{"web_search": 3}, resp.Usage.ServerTools)
	assert.EqualValues(t, 12, resp.Usage.Output)
}

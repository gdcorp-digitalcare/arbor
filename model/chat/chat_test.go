package chat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

// raw is a server answering fixed bodies, for behaviors particular to
// Chat Completions and to the servers that implement it.
type raw struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
}

func serve(t *testing.T, contentType string, replies ...string) *raw {
	t.Helper()
	r := &raw{t: t}
	i := 0
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.bodies = append(r.bodies, string(b))
		reply := replies[min(i, len(replies)-1)]
		i++
		r.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, reply)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *raw) provider() model.Provider {
	r.t.Helper()
	p, err := chat.New(model.Endpoint{BaseURL: r.srv.URL, HTTPClient: r.srv.Client()})
	require.NoError(r.t, err)
	return p
}

func (r *raw) body(i int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(r.t, len(r.bodies), i)
	return r.bodies[i]
}

func text(s string) string {
	b, _ := json.Marshal(map[string]any{"id": "c1", "model": "m", "choices": []map[string]any{
		{"index": 0, "message": map[string]any{"role": "assistant", "content": s}, "finish_reason": "stop"}}})
	return string(b)
}

func sse(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString("data: " + c + "\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func delta(content string) string {
	b, _ := json.Marshal(map[string]any{"id": "c1", "model": "m", "choices": []map[string]any{
		{"index": 0, "delta": map[string]any{"content": content}}}})
	return string(b)
}

func ask(items ...domain.Item) model.Request {
	if len(items) == 0 {
		items = []domain.Item{domain.UserText("hi")}
	}
	return model.Request{Model: "test-model", Items: items}
}

var lookup = model.Tool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}

func TestNewRequiresABaseURL(t *testing.T) {
	_, err := chat.New(model.Endpoint{})
	require.Error(t, err)
	p, err := chat.New(model.Endpoint{BaseURL: "http://localhost:11434/v1/"})
	require.NoError(t, err)
	assert.Equal(t, "chat", p.Name())
	assert.True(t, p.Capabilities().Images)
	assert.False(t, p.Capabilities().CacheControl, "Chat Completions has no cache breakpoints")
}

// Qwen-family templates on llama.cpp write their thinking inline. It is
// reasoning, never text, and a tag split across chunks never leaks.
func TestThinkTagsBecomeReasoning(t *testing.T) {
	s := serve(t, "text/event-stream", sse(delta("<thi"), delta("nk>\nplan"), delta("ning</th"), delta("ink>\n\nHello"), delta(" world"),
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`))
	req := ask()
	req.Stream = true
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Equal(t, "Hello world", strings.TrimLeft(strings.Join(deltas, ""), "\n"))
	assert.NotContains(t, strings.Join(deltas, ""), "think")
	assert.NotContains(t, strings.Join(deltas, ""), "planning")
	assert.Equal(t, "Hello world", resp.Text(), "newlines left by the removed block are dropped")
	require.Len(t, resp.Output, 2)
	assert.Equal(t, domain.ItemReasoning, resp.Output[0].Kind())
	require.Len(t, resp.Output[0].RawContent, 1)
	assert.Equal(t, "\nplanning", resp.Output[0].RawContent[0].Text)
}

func TestEmptyThinkBlockDoesNotLeak(t *testing.T) {
	s := serve(t, "application/json", text("<think>\n\n</think>\n\nThe time is noon."))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "The time is noon.", resp.Text())
}

// llama.cpp and Ollama report thinking in `reasoning`; DeepSeek and vLLM in
// `reasoning_content`.
func TestReasoningFieldVariants(t *testing.T) {
	for _, field := range []string{"reasoning", "reasoning_content"} {
		s := serve(t, "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok","`+field+`":"because"},"finish_reason":"stop"}]}`)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.NoError(t, err, field)
		require.Len(t, resp.Output, 2, field)
		assert.Equal(t, "because", resp.Output[0].RawContent[0].Text, field)
	}
}

// A small model that writes its tool call as text gets it honored as a
// call, when it names a tool the request declared.
func TestRecoversTextEncodedToolCalls(t *testing.T) {
	s := serve(t, "application/json",
		text("Checking now.\n<tool_call>\n{\"name\":\"lookup\",\"arguments\":{\"q\":\"x\"}}\n</tool_call>"),
		text(`{"name":"launch_missiles","arguments":{}}`))
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Equal(t, "Checking now.", resp.Text(), "the encoded call is not left behind as text")
	calls := resp.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "lookup", calls[0].Name)
	assert.JSONEq(t, `{"q":"x"}`, calls[0].Arguments)
	assert.NotEmpty(t, calls[0].CallID)
	assert.NoError(t, calls[0].Check())

	_, resp, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Empty(t, resp.Calls(), "an undeclared tool is never recovered")
	assert.Contains(t, resp.Text(), "launch_missiles")
}

func TestNativeCallsAreNeverDoubledByRecovery(t *testing.T) {
	s := serve(t, "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"{\"name\":\"lookup\",\"arguments\":{}}","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Len(t, resp.Calls(), 1)
}

func TestCallsWithoutIDsGetUniqueIDs(t *testing.T) {
	s := serve(t, "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"}},{"type":"function","function":{"name":"lookup","arguments":""}}]},"finish_reason":"tool_calls"}]}`)
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	calls := resp.Calls()
	require.Len(t, calls, 2)
	assert.NotEmpty(t, calls[0].CallID)
	assert.NotEqual(t, calls[0].CallID, calls[1].CallID)
	assert.JSONEq(t, `{}`, calls[1].Arguments, "empty arguments are an empty object")
}

func TestOptionsAndReasoningEffort(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.MaxTokens = 64
	req.Reasoning = "low"
	req.Options = map[string]json.RawMessage{
		"max_tokens":           json.RawMessage(`256`),
		"chat_template_kwargs": json.RawMessage(`{"enable_thinking":false}`),
	}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"test-model",
		"messages":[{"role":"user","content":"hi"}],
		"max_tokens":256,
		"reasoning_effort":"low",
		"chat_template_kwargs":{"enable_thinking":false}
	}`, s.body(0), "options are laid over the body, last wins")
}

// Cloudflare Workers AI's "@cf/" reasoning models spend the output budget
// on reasoning and return content: null when max_tokens is too small for
// both; a small requested max_tokens is raised to the floor for these
// models only.
func TestCFReasoningModelsGetAMaxTokensFloor(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Model = "@cf/openai/gpt-oss-120b"
	req.MaxTokens = 64
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	var body struct {
		MaxTokens int `json:"max_tokens"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &body))
	assert.Equal(t, 1024, body.MaxTokens, "raised to the floor for an @cf/ reasoning model")
}

func TestCFFloorLeavesARequestAlreadyAboveItUntouched(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Model = "@cf/openai/gpt-oss-120b"
	req.MaxTokens = 4096
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	var body struct {
		MaxTokens int `json:"max_tokens"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &body))
	assert.Equal(t, 4096, body.MaxTokens)
}

func TestNonCFModelsKeepTheirRequestedMaxTokens(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.MaxTokens = 64
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	var body struct {
		MaxTokens int `json:"max_tokens"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &body))
	assert.Equal(t, 64, body.MaxTokens, "the floor is specific to @cf/ models")
}

// An assistant message with no content and no tool calls is a model
// failure (observed from the same Cloudflare reasoning models), not an
// empty reply for the loop to accept.
func TestEmptyContentWithNoToolCallsIsAModelFailure(t *testing.T) {
	s := serve(t, "application/json", `{"id":"c1","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":null},"finish_reason":"stop"}]}`)
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.Error(t, err)
	assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
	assert.Contains(t, err.Error(), "no content")
}

// tool_choice: none (model.md §10.2): the exhausted-mode call still offers
// tools (providers reject tool history without tool definitions) but the
// model may not call one.
func TestToolChoiceNone(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Tools = []model.Tool{lookup}
	req.ToolChoice = model.ToolChoiceNone
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"tool_choice":"none"`)

	s = serve(t, "application/json", text("ok"))
	req.ToolChoice = model.ToolChoiceAuto
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"tool_choice":"auto"`)

	s = serve(t, "application/json", text("ok"))
	req.ToolChoice = "bogus"
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, s.bodies)
}

// format json (a mock tool's generated result, loop.GenerateResult) is the
// API's JSON mode, response_format json_object; an unknown format is
// refused before anything is sent.
func TestFormatJSONIsJSONMode(t *testing.T) {
	s := serve(t, "application/json", text(`{"ok":true}`))
	req := ask()
	req.Format = model.FormatJSON
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"response_format":{"type":"json_object"}`)

	s = serve(t, "application/json", text("ok"))
	req.Format = "yaml"
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, s.bodies)
}

func TestStreamingAsksForUsage(t *testing.T) {
	s := serve(t, "text/event-stream", sse(delta("ok"), `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`))
	req := ask()
	req.Stream = true
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"stream_options":{"include_usage":true}`)
}

func TestImagesBecomeContentParts(t *testing.T) {
	s := serve(t, "application/json", text("a cat"))
	item := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "what is this"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"https://example.com/cat.png"`), Detail: "low"},
	)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.NoError(t, err)
	var body struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &body))
	assert.JSONEq(t, `[{"type":"text","text":"what is this"},{"type":"image_url","image_url":{"url":"https://example.com/cat.png","detail":"low"}}]`,
		string(body.Messages[0].Content))
}

// What the API cannot carry is left out or refused, never guessed at:
// reasoning, compaction and unknown items are provider-opaque and skipped;
// a file part is refused before anything is sent.
func TestItemsTheAPICannotCarry(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	reasoning := domain.Reasoning("private")
	compaction := domain.Item{Type: domain.ItemCompaction, EncryptedContent: "abc"}
	_, _, err := model.Collect(s.provider().Generate(context.Background(),
		ask(domain.SystemText("a note"), reasoning, compaction, domain.UserText("hi"))))
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"test-model","messages":[{"role":"system","content":"a note"},{"role":"user","content":"hi"}]}`, s.body(0))

	file := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`{"url":"https://example.com/a.pdf"}`)})}
	_, _, err = model.Collect(s.provider().Generate(context.Background(), ask(file)))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

// An item another provider kept whole (Anthropic's server_tool_use, a
// Responses web_search_call) is left out and the rest is sent, so a
// fallback after a search is not refused; an item no provider stamped is
// refused as before.
func TestAnotherProvidersKeptItemIsLeftOut(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	for _, p := range []string{`{"provider":"anthropic","raw":{"type":"server_tool_use"}}`, `{"provider":"responses","raw":{"type":"web_search_call"}}`} {
		kept := domain.Item{Type: "server_tool_use", ProviderData: json.RawMessage(p)}
		_, _, err := model.Collect(s.provider().Generate(context.Background(),
			ask(domain.UserText("hi"), kept, domain.AssistantText("hello"), domain.UserText("again"))))
		require.NoError(t, err)
	}
	for i := 0; i < 2; i++ {
		assert.JSONEq(t, `{"model":"test-model","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"},{"role":"user","content":"again"}]}`, s.body(i))
	}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), domain.Item{Type: "server_tool_use"})))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestResultWithoutAMatchingCallIsInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	_, _, err := model.Collect(s.provider().Generate(context.Background(),
		ask(domain.UserText("hi"), domain.FunctionResult("ghost", "lookup", "x"))))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err), "no API accepts a result for a call it never saw")
}

func TestContentFilterFinishWithNothingToRead(t *testing.T) {
	s := serve(t, "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}]}`)
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, model.FinishContentFilter, resp.Finish)
	assert.Equal(t, "content_filter", resp.FinishDetail)
	assert.Empty(t, resp.Output)
}

func TestNoChoicesIsMalformed(t *testing.T) {
	s := serve(t, "application/json", `{"choices":[]}`)
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.Error(t, err)
	assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
}

// A stream that ends without [DONE] and without a finish reason was cut
// off: the connection broke, which is the provider's failure.
func TestTruncatedStreamIsTransient(t *testing.T) {
	s := serve(t, "text/event-stream", "data: "+delta("par")+"\n\n")
	req := ask()
	req.Stream = true
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, []string{"par"}, deltas, "what streamed before the break was delivered")
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
}

// Some servers close a stream with [DONE] and never name a finish reason.
// [DONE] is the server saying it finished: the response is complete.
func TestDoneWithoutAFinishReasonIsComplete(t *testing.T) {
	s := serve(t, "text/event-stream", sse(delta("all"), delta(" there is")))
	req := ask()
	req.Stream = true
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, []string{"all", " there is"}, deltas)
	assert.Equal(t, "all there is", resp.Text())
	assert.Equal(t, model.FinishStop, resp.Finish)
	assert.Empty(t, resp.FinishDetail, "the server gave no reason; none is invented")
}

// LiteLLM-style gateways return what the call cost in a header.
func TestProviderReturnedCost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-litellm-response-cost", "0.000425")
		io.WriteString(w, text("ok"))
	}))
	t.Cleanup(srv.Close)
	p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	_, resp, err := model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	require.NotNil(t, resp.CostMicros)
	assert.EqualValues(t, 425, *resp.CostMicros)
}

// The request shape a strict chat template accepts (tasks 30b): one system
// message, first (the instructions and any system items that open the
// history); the dynamic tail after the conversation as user-side text,
// joined to the user message it follows or its own user message after a
// tool result, so the prefix the prompt cache keys on (tools, instructions,
// the conversation so far) is the same from call to call; a history that
// opens with the assistant gets model.ConversationStart first.
func TestTheTailIsUserSideTextAndTheSystemMessageIsFirst(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask(domain.SystemText("Lead."), domain.AssistantText("Previously."), domain.UserText("hi"), domain.SystemText("Notes."), domain.SystemText("Skills."))
	req.Instructions = "Be brief."
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"test-model","messages":[
		{"role":"system","content":"Be brief.\n\nLead."},
		{"role":"user","content":"`+model.ConversationStart+`"},
		{"role":"assistant","content":"Previously."},
		{"role":"user","content":"hi\n\nNotes.\n\nSkills."}]}`, s.body(0))

	req = ask(domain.UserText("look"), domain.FunctionCall("c1", "lookup", `{}`), domain.FunctionResult("c1", "lookup", "found"), domain.SystemText("Notes."))
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"test-model","messages":[
		{"role":"user","content":"look"},
		{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"found"},
		{"role":"user","content":"Notes."}]}`, s.body(1))
}

// A provider that sends both fields (Workers AI: the same text under
// `reasoning` and `reasoning_content`, in every delta) has its reasoning
// once, not doubled (tasks 30d). When the two differ, the longer is kept:
// one is then a shortening of the other, and joining them would repeat it.
func TestReasoningSentUnderBothFieldsIsTakenOnce(t *testing.T) {
	for _, tc := range []struct {
		name, reasoning, content, want string
	}{
		{"equal", "Okay, the user wants", "Okay, the user wants", "Okay, the user wants"},
		{"content longer", "Okay", "Okay, the user wants", "Okay, the user wants"},
		{"reasoning longer", "Okay, the user wants", "Okay", "Okay, the user wants"},
	} {
		r, _ := json.Marshal(tc.reasoning)
		c, _ := json.Marshal(tc.content)
		s := serve(t, "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok","reasoning":`+string(r)+`,"reasoning_content":`+string(c)+`},"finish_reason":"stop"}]}`)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.NoError(t, err, tc.name)
		require.Len(t, resp.Output, 2, tc.name)
		assert.Equal(t, tc.want, resp.Output[0].RawContent[0].Text, tc.name)
	}

	chunk := func(delta string) string {
		return `{"id":"c1","model":"m","choices":[{"index":0,"delta":` + delta + `}]}`
	}
	s := serve(t, "text/event-stream", sse(
		chunk(`{"role":"assistant","content":""}`),
		chunk(`{"reasoning":"Okay","reasoning_content":"Okay"}`),
		chunk(`{"reasoning":", the user","reasoning_content":", the user"}`),
		chunk(`{"content":"Hello"}`),
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`))
	req := ask()
	req.Stream = true
	var reasoning []string
	var resp *model.Response
	for ev, err := range s.provider().Generate(context.Background(), req) {
		require.NoError(t, err)
		switch ev.Type {
		case model.EventReasoningDelta:
			reasoning = append(reasoning, ev.Delta)
		case model.EventDone:
			resp = ev.Response
		}
	}
	assert.Equal(t, []string{"Okay", ", the user"}, reasoning, "streamed once")
	require.NotNil(t, resp)
	assert.Equal(t, "Okay, the user", resp.Output[0].RawContent[0].Text)
}

// Chat Completions carries no image in a tool message: the tool's text is
// the message, and the images follow the run of tool messages as a user
// message of their own.
func TestAToolResultsImageFollowsAsAUserMessage(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	result := domain.FunctionResultParts("c1", "shot", []domain.Part{{Type: domain.PartInputText, Text: "the page"},
		{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0KGgo="`)}})
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("look"), domain.FunctionCall("c1", "shot", `{}`), result)))
	require.NoError(t, err)
	var body struct {
		Messages []json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &body))
	require.Len(t, body.Messages, 4)
	assert.Contains(t, string(body.Messages[2]), `"role":"tool"`)
	assert.Contains(t, string(body.Messages[2]), `the page`)
	assert.Contains(t, string(body.Messages[3]), `"role":"user"`)
	assert.Contains(t, string(body.Messages[3]), `data:image/png;base64,iVBORw0KGgo=`)
}

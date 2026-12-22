package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/loaapp/arbor/model/anthropic"
)

// raw is a server answering fixed bodies, for behaviors particular to the
// Messages API.
type raw struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	bodies  []string
	headers []http.Header
	paths   []string
}

// reply is one fixed answer; the zero status is 200.
type reply struct {
	status int
	header map[string]string
	body   string
}

func serveReplies(t *testing.T, contentType string, replies ...reply) *raw {
	t.Helper()
	r := &raw{t: t}
	i := 0
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.bodies = append(r.bodies, string(b))
		r.headers = append(r.headers, req.Header.Clone())
		r.paths = append(r.paths, req.URL.Path)
		rep := replies[min(i, len(replies)-1)]
		i++
		r.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		for k, v := range rep.header {
			w.Header().Set(k, v)
		}
		if rep.status != 0 {
			w.WriteHeader(rep.status)
		}
		io.WriteString(w, rep.body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func serve(t *testing.T, contentType string, bodies ...string) *raw {
	t.Helper()
	var replies []reply
	for _, b := range bodies {
		replies = append(replies, reply{body: b})
	}
	return serveReplies(t, contentType, replies...)
}

func (r *raw) provider(mod ...func(*model.Endpoint)) model.Provider {
	r.t.Helper()
	ep := model.Endpoint{BaseURL: r.srv.URL, HTTPClient: r.srv.Client()}
	for _, m := range mod {
		m(&ep)
	}
	p, err := anthropic.New(ep)
	require.NoError(r.t, err)
	return p
}

func (r *raw) body(i int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(r.t, len(r.bodies), i)
	return r.bodies[i]
}

func (r *raw) header(i int) http.Header {
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(r.t, len(r.headers), i)
	return r.headers[i]
}

func (r *raw) path(i int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(r.t, len(r.paths), i)
	return r.paths[i]
}

func (r *raw) sent() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

// field is one top-level field of the request body i.
func (r *raw) field(i int, name string) string {
	r.t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(r.t, json.Unmarshal([]byte(r.body(i)), &fields))
	return string(fields[name])
}

// has reports whether request body i carries the top-level field.
func (r *raw) has(i int, name string) bool {
	return r.field(i, name) != ""
}

// message is a blocking reply holding the content blocks, each a JSON object.
func message(stop string, blocks ...string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[` + strings.Join(blocks, ",") +
		`],"stop_reason":"` + stop + `","stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":2}}`
}

func text(s string) string {
	b, _ := json.Marshal(map[string]any{"type": "text", "text": s})
	return message("end_turn", string(b))
}

// sse frames events the way the API does: an event line naming the type
// the data also carries.
func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		var head struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &head)
		b.WriteString("event: " + head.Type + "\ndata: " + e + "\n\n")
	}
	return b.String()
}

const (
	started = `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":7,"cache_read_input_tokens":30,"cache_creation_input_tokens":4,"output_tokens":1}}}`
	ended   = `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":9}}`
	stopped = `{"type":"message_stop"}`
)

func textStart(index string) string {
	return `{"type":"content_block_start","index":` + index + `,"content_block":{"type":"text","text":""}}`
}

func textDelta(index, s string) string {
	b, _ := json.Marshal(s)
	return `{"type":"content_block_delta","index":` + index + `,"delta":{"type":"text_delta","text":` + string(b) + `}}`
}

func blockStop(index string) string {
	return `{"type":"content_block_stop","index":` + index + `}`
}

func ask(items ...domain.Item) model.Request {
	if len(items) == 0 {
		items = []domain.Item{domain.UserText("hi")}
	}
	return model.Request{Model: "test-model", Items: items}
}

func streamed(items ...domain.Item) model.Request {
	req := ask(items...)
	req.Stream = true
	return req
}

func generate(t *testing.T, p model.Provider, req model.Request) *model.Response {
	t.Helper()
	_, resp, err := model.Collect(p.Generate(context.Background(), req))
	require.NoError(t, err)
	require.NotNil(t, resp)
	return resp
}

func invalid(t *testing.T, s *raw, req model.Request) *model.Error {
	t.Helper()
	before := s.sent()
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Nil(t, resp)
	var me *model.Error
	require.True(t, errors.As(err, &me), "a *model.Error, got %T %v", err, err)
	assert.Equal(t, model.ClassInvalid, me.Class)
	assert.Equal(t, before, s.sent(), "an invalid request is never sent")
	return me
}

func userParts(parts ...domain.Part) domain.Item {
	return domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(parts...)}
}

var (
	lookup     = model.Tool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}
	breakpoint = &domain.PromptCacheBreakpoint{Mode: "explicit"}
)

func TestNewRequiresABaseURL(t *testing.T) {
	_, err := anthropic.New(model.Endpoint{})
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	p, err := anthropic.New(model.Endpoint{BaseURL: "https://api.anthropic.com/"})
	require.NoError(t, err)
	assert.Equal(t, "anthropic", p.Name())
	assert.Equal(t, model.Capabilities{Tools: true, Streaming: true, Reasoning: true, Images: true, Files: true, CacheControl: true, Schema: true}, p.Capabilities())
}

// A thinking block comes back as a reasoning item carrying its signature,
// and that item goes back as the same block, ahead of the turn's text and
// calls: the API verifies the signature and the position.
func TestThinkingRoundTrip(t *testing.T) {
	s := serve(t, "application/json", message("tool_use",
		`{"type":"thinking","thinking":"The user wants alpha.","signature":"sig-abc"}`,
		`{"type":"text","text":"Checking."}`,
		`{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"alpha"}}`), text("done"))
	req := ask()
	req.Tools = []model.Tool{lookup}
	resp := generate(t, s.provider(), req)
	require.Len(t, resp.Output, 3)
	r := resp.Output[0]
	assert.Equal(t, domain.ItemReasoning, r.Kind())
	assert.NoError(t, r.Check())
	assert.Empty(t, r.Content.Parts, "the API returns no summaries")
	require.Len(t, r.RawContent, 1)
	assert.Equal(t, domain.PartReasoningText, r.RawContent[0].Type)
	assert.Equal(t, "The user wants alpha.", r.RawContent[0].Text)
	assert.JSONEq(t, `{"provider":"anthropic","model":"m","type":"thinking","signature":"sig-abc"}`, string(r.ProviderData))
	assert.JSONEq(t, `{"provider":"anthropic","model":"m"}`, string(resp.Output[1].ProviderData))
	assert.JSONEq(t, `{"provider":"anthropic","model":"m"}`, string(resp.Output[2].ProviderData))

	// The journal round-trips items as JSON; so does this test.
	var history []domain.Item
	encoded, err := json.Marshal(resp.Output)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, &history))
	items := append([]domain.Item{domain.UserText("hi")}, history...)
	items = append(items, domain.FunctionResult("toolu_1", "lookup", "found"))
	req = ask(items...)
	req.Tools = []model.Tool{lookup}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[
			{"type":"thinking","thinking":"The user wants alpha.","signature":"sig-abc"},
			{"type":"text","text":"Checking."},
			{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"alpha"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"found","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(1, "messages"))
}

// Whatever order a journal holds them in, a turn's thinking is sent ahead
// of its text and calls.
func TestThinkingPrecedesTheTurnItBelongsTo(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	thinking := domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
		RawContent:   []domain.Part{{Type: domain.PartReasoningText, Text: "plan"}},
		ProviderData: json.RawMessage(`{"provider":"anthropic","type":"thinking","signature":"sig-1"}`)}
	generate(t, s.provider(), ask(domain.UserText("hi"), domain.AssistantText("Checking."), thinking,
		domain.FunctionCall("c1", "lookup", `{}`), domain.FunctionResult("c1", "lookup", "found")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[
			{"type":"thinking","thinking":"plan","signature":"sig-1"},
			{"type":"text","text":"Checking."},
			{"type":"tool_use","id":"c1","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"found","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
}

// An assistant turn that is thinking alone (an empty completion: the output
// limit cut the model while it thought, the soak of 2026-11-23) is not sent:
// the API refuses an assistant message whose final block is thinking ("The
// final block in an assistant message cannot be `thinking`", RAN live,
// TestLiveALengthCutsReAskIsAnswered). Ending the conversation (the loop's
// re-ask) or between two user turns (a later turn's history), it is left
// out, and the user turns around it are one message.
func TestAThinkingOnlyAssistantTurnIsNotSent(t *testing.T) {
	thinking := domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
		RawContent:   []domain.Part{{Type: domain.PartReasoningText, Text: "the refund needs approval"}},
		ProviderData: json.RawMessage(`{"provider":"anthropic","type":"thinking","signature":"sig-1"}`)}
	s := serve(t, "application/json", text("ok"), text("ok"))
	generate(t, s.provider(), ask(domain.UserText("a refund of $140"), thinking))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"a refund of $140","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
	generate(t, s.provider(), ask(domain.UserText("a refund of $140"), thinking, domain.UserText("hello?")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"a refund of $140"},{"type":"text","text":"hello?","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(1, "messages"))
}

// The drop above is safe only because that turn holds nothing but
// thinking: thinking ahead of a tool_use, with no text, is sent, signed, as
// the API requires of a turn whose call it verifies.
func TestThinkingBeforeACallWithNoTextIsSent(t *testing.T) {
	thinking := domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
		RawContent:   []domain.Part{{Type: domain.PartReasoningText, Text: "look it up"}},
		ProviderData: json.RawMessage(`{"provider":"anthropic","type":"thinking","signature":"sig-1"}`)}
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask(domain.UserText("is it in stock?"), thinking,
		domain.FunctionCall("c1", "lookup", `{}`), domain.FunctionResult("c1", "lookup", "25")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"is it in stock?"}]},
		{"role":"assistant","content":[
			{"type":"thinking","thinking":"look it up","signature":"sig-1"},
			{"type":"tool_use","id":"c1","name":"lookup","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"25","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
}

// Signatures are bound to the provider that made them: reasoning from
// anywhere else, or of no stated origin, is left out.
func TestForeignReasoningIsNotSent(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	foreign := domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
		RawContent:   []domain.Part{{Type: domain.PartReasoningText, Text: "elsewhere"}},
		ProviderData: json.RawMessage(`{"provider":"responses","type":"thinking","signature":"sig-x","encrypted_content":"abc"}`)}
	generate(t, s.provider(), ask(domain.UserText("hi"), foreign, domain.Reasoning("unstamped"),
		domain.AssistantText("hello"), domain.UserText("again")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[{"type":"text","text":"hello"}]},
		{"role":"user","content":[{"type":"text","text":"again","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
}

func TestRedactedThinkingRoundTrip(t *testing.T) {
	s := serve(t, "application/json", message("end_turn",
		`{"type":"redacted_thinking","data":"ENCRYPTED"}`, `{"type":"text","text":"Hello"}`), text("ok"))
	resp := generate(t, s.provider(), ask())
	require.Len(t, resp.Output, 2)
	r := resp.Output[0]
	assert.Equal(t, domain.ItemReasoning, r.Kind())
	assert.NoError(t, r.Check())
	assert.Empty(t, r.Content.Parts)
	assert.Empty(t, r.RawContent)
	assert.JSONEq(t, `{"provider":"anthropic","model":"m","type":"redacted_thinking","data":"ENCRYPTED"}`, string(r.ProviderData))

	generate(t, s.provider(), ask(domain.UserText("hi"), r, resp.Output[1], domain.UserText("again")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"hi"}]},
		{"role":"assistant","content":[{"type":"redacted_thinking","data":"ENCRYPTED"},{"type":"text","text":"Hello"}]},
		{"role":"user","content":[{"type":"text","text":"again","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(1, "messages"))
}

// A streamed signature arrives in pieces after the thinking it signs.
func TestStreamedSignatureIsAccumulated(t *testing.T) {
	s := serve(t, "text/event-stream", sse(started,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me "}}`,
		`{"type":"ping"}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think."}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"xyz"}}`,
		blockStop("0"),
		`{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"ENCRYPTED"}}`,
		blockStop("1"),
		textStart("2"), textDelta("2", "Hel"), textDelta("2", "lo"), blockStop("2"),
		ended, stopped))
	var reasoning, visible []string
	var resp *model.Response
	var types []model.EventType
	for ev, err := range s.provider().Generate(context.Background(), streamed()) {
		require.NoError(t, err)
		types = append(types, ev.Type)
		switch ev.Type {
		case model.EventReasoningDelta:
			reasoning = append(reasoning, ev.Delta)
		case model.EventTextDelta:
			visible = append(visible, ev.Delta)
		case model.EventDone:
			resp = ev.Response
		}
	}
	require.NotNil(t, resp)
	assert.Equal(t, model.EventStarted, types[0])
	assert.Equal(t, []string{"Let me ", "think."}, reasoning)
	assert.Equal(t, []string{"Hel", "lo"}, visible)
	require.Len(t, resp.Output, 3)
	assert.Equal(t, "Let me think.", resp.Output[0].RawContent[0].Text)
	assert.JSONEq(t, `{"provider":"anthropic","model":"m","type":"thinking","signature":"sig-xyz"}`, string(resp.Output[0].ProviderData))
	assert.JSONEq(t, `{"provider":"anthropic","model":"m","type":"redacted_thinking","data":"ENCRYPTED"}`, string(resp.Output[1].ProviderData))
	assert.Equal(t, "Hello", resp.Text())
	assert.Equal(t, "msg_1", resp.ID)
	assert.Equal(t, "m", resp.Model)
	assert.Equal(t, "end_turn", resp.FinishDetail)
	assert.Equal(t, domain.Usage{Input: 7, CacheRead: 30, CacheWrite: 4, Output: 9}, resp.Usage,
		"the input side is the start's, the output the last delta's")
}

// message_delta usage is cumulative and may restate the input side.
func TestStreamedUsageTakesTheLastCounts(t *testing.T) {
	s := serve(t, "text/event-stream", sse(started, textStart("0"), textDelta("0", "ok"), blockStop("0"),
		`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"input_tokens":8,"cache_read_input_tokens":31,"cache_creation_input_tokens":0,"output_tokens":12}}`,
		stopped))
	resp := generate(t, s.provider(), streamed())
	assert.Equal(t, domain.Usage{Input: 8, CacheRead: 31, CacheWrite: 0, Output: 12}, resp.Usage)
	assert.Equal(t, model.FinishLength, resp.Finish)
}

// The response is reasoning, then one message, then calls, however the
// blocks were interleaved.
func TestOutputOrder(t *testing.T) {
	s := serve(t, "application/json", message("tool_use",
		`{"type":"text","text":"One. "}`,
		`{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"a"}}`,
		`{"type":"thinking","thinking":"hm","signature":"s"}`,
		`{"type":"text","text":"Two."}`,
		`{"type":"tool_use","id":"toolu_2","name":"lookup","input":{}}`))
	resp := generate(t, s.provider(), ask())
	require.Len(t, resp.Output, 4)
	assert.Equal(t, domain.ItemReasoning, resp.Output[0].Kind())
	assert.Equal(t, "One. Two.", resp.Output[1].Text())
	require.Len(t, resp.Output[1].Content.Parts, 1)
	assert.Equal(t, "toolu_1", resp.Output[2].CallID)
	assert.JSONEq(t, `{"q":"a"}`, resp.Output[2].Arguments)
	assert.Equal(t, "toolu_2", resp.Output[3].CallID)
	assert.JSONEq(t, `{}`, resp.Output[3].Arguments)
	assert.Equal(t, model.FinishStop, resp.Finish)
	assert.Equal(t, "tool_use", resp.FinishDetail)
	for _, it := range resp.Output {
		assert.NoError(t, it.Check())
	}
}

func TestStopReasons(t *testing.T) {
	for reason, want := range map[string]model.Finish{
		"end_turn": model.FinishStop, "tool_use": model.FinishStop, "stop_sequence": model.FinishStop, "pause_turn": model.FinishPause,
		"max_tokens": model.FinishLength, "refusal": model.FinishContentFilter, "model_context_window_exceeded": model.FinishOther,
	} {
		s := serve(t, "application/json", message(reason, `{"type":"text","text":"x"}`))
		resp := generate(t, s.provider(), ask())
		assert.Equal(t, want, resp.Finish, reason)
		assert.Equal(t, reason, resp.FinishDetail, "the provider's word is kept")
	}
}

// A refusal is a 200 with nothing to read.
func TestRefusalIsAContentFilterFinish(t *testing.T) {
	s := serve(t, "application/json", message("refusal"))
	resp := generate(t, s.provider(), ask())
	assert.Equal(t, model.FinishContentFilter, resp.Finish)
	assert.Equal(t, "refusal", resp.FinishDetail)
	assert.Empty(t, resp.Output)
}

func TestToolInputThatIsNoObjectIsMalformed(t *testing.T) {
	for _, in := range []string{`"text"`, `[1]`, `null`, `7`} {
		s := serve(t, "application/json", message("tool_use", `{"type":"tool_use","id":"toolu_1","name":"lookup","input":`+in+`}`))
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.Error(t, err, in)
		assert.Nil(t, resp, in)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), in)
	}
}

// A call without parameters streams no input at all.
func TestStreamedCallWithoutInputIsAnEmptyObject(t *testing.T) {
	s := serve(t, "text/event-stream", sse(started,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}`,
		blockStop("0"),
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`, stopped))
	resp := generate(t, s.provider(), streamed())
	calls := resp.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "toolu_1", calls[0].CallID)
	assert.Equal(t, "lookup", calls[0].Name)
	assert.JSONEq(t, `{}`, calls[0].Arguments)
	assert.NoError(t, calls[0].Check())
}

func TestReplyThatIsNoMessageIsMalformed(t *testing.T) {
	s := serve(t, "application/json", `{"choices":[]}`)
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.Error(t, err)
	assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
}

func TestCacheBreakpointsBecomeCacheControl(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	system := domain.Item{Type: domain.ItemMessage, Role: domain.RoleSystem, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "Policy."},
		domain.Part{Type: domain.PartInputText, Text: "Catalog.", PromptCacheBreakpoint: breakpoint})}
	assistant := domain.Item{Type: domain.ItemMessage, Role: domain.RoleAssistant, Status: domain.StatusCompleted, Content: domain.Parts(
		domain.Part{Type: domain.PartOutputText, Text: "Noted.", PromptCacheBreakpoint: breakpoint})}
	req := ask(
		system,
		domain.SystemText("A note."),
		userParts(
			domain.Part{Type: domain.PartInputText, Text: "first"},
			domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"https://example.com/cat.png"`), PromptCacheBreakpoint: breakpoint},
			domain.Part{Type: domain.PartInputText, Text: "second"}),
		assistant,
		domain.UserText("again"),
	)
	req.Instructions = "Be brief."
	generate(t, s.provider(), req)
	assert.JSONEq(t, `[
		{"type":"text","text":"Be brief."},
		{"type":"text","text":"Policy."},
		{"type":"text","text":"Catalog.","cache_control":{"type":"ephemeral"}},
		{"type":"text","text":"A note."}
	]`, s.field(0, "system"), "instructions first, then the system items in order")
	assert.JSONEq(t, `[
		{"role":"user","content":[
			{"type":"text","text":"first"},
			{"type":"image","source":{"type":"url","url":"https://example.com/cat.png"},"cache_control":{"type":"ephemeral"}},
			{"type":"text","text":"second"}]},
		{"role":"assistant","content":[{"type":"text","text":"Noted.","cache_control":{"type":"ephemeral"}}]},
		{"role":"user","content":[{"type":"text","text":"again"}]}
	]`, s.field(0, "messages"))
}

// The API wants roles to alternate: what the journal holds as consecutive
// items of one role is one message.
func TestConsecutiveItemsOfOneRoleAreOneMessage(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	stringContent := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Text("two")}
	req := ask(
		domain.UserText("one"), stringContent,
		domain.FunctionCall("c1", "lookup", `{"q":"x"}`),
		domain.FunctionCall("c2", "lookup", ""),
		domain.FunctionResult("c1", "lookup", "found"),
		domain.FunctionResult("c2", "lookup", "missing"),
		domain.UserText("thanks"),
		domain.AssistantText("You are"), domain.AssistantText("welcome."),
	)
	req.Tools = []model.Tool{lookup, {Name: "bare", Description: "No parameters."}}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `{
		"model":"test-model",
		"max_tokens":16000,
		"tools":[
			{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}},
			{"name":"bare","description":"No parameters.","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral"}}],
		"messages":[
			{"role":"user","content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]},
			{"role":"assistant","content":[
				{"type":"tool_use","id":"c1","name":"lookup","input":{"q":"x"}},
				{"type":"tool_use","id":"c2","name":"lookup","input":{}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"c1","content":"found"},
				{"type":"tool_result","tool_use_id":"c2","content":"missing"},
				{"type":"text","text":"thanks"}]},
			{"role":"assistant","content":[{"type":"text","text":"You are"},{"type":"text","text":"welcome.","cache_control":{"type":"ephemeral"}}]}
		]}`, s.body(0))
}

// Contract change (tasks 28a): a history that opens with the assistant's
// turn, or holds nothing but system text, was refused as invalid and parked
// the agent; it now gets a minimal user turn ahead of it, and the
// assistant's opening stays its own. A system item after the conversation
// has begun is user-side text, so the system prompt stays the cached prefix.
func TestConversationStartingWithTheAssistantGetsAUserTurnFirst(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask(domain.AssistantText("hello"), domain.UserText("hi"), domain.SystemText("a note")))
	assert.JSONEq(t, `[
		{"role":"user","content":[{"type":"text","text":"`+model.ConversationStart+`"}]},
		{"role":"assistant","content":[{"type":"text","text":"hello"}]},
		{"role":"user","content":[{"type":"text","text":"hi"},{"type":"text","text":"a note","cache_control":{"type":"ephemeral"}}]}
	]`, s.field(0, "messages"))
	assert.Empty(t, s.field(0, "system"), "the tail is not system text")

	generate(t, s.provider(), ask(domain.SystemText("only a note")))
	assert.JSONEq(t, `[{"role":"user","content":[{"type":"text","text":"`+model.ConversationStart+`","cache_control":{"type":"ephemeral"}}]}]`, s.field(1, "messages"))
	assert.JSONEq(t, `[{"type":"text","text":"only a note","cache_control":{"type":"ephemeral"}}]`, s.field(1, "system"))
}

func TestResultWithoutAMatchingCallIsInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	invalid(t, s, ask(domain.UserText("hi"), domain.FunctionResult("ghost", "lookup", "x")))
	invalid(t, s, ask(domain.UserText("hi"), domain.FunctionResult("late", "lookup", "x"), domain.FunctionCall("late", "lookup", `{}`)))
}

// What the API cannot carry is left out or refused, never guessed at.
func TestItemsTheAPICannotCarry(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	compaction := domain.Item{Type: domain.ItemCompaction, EncryptedContent: "abc"}
	unknown := domain.Item{Type: domain.ItemUnknown}
	generate(t, s.provider(), ask(compaction, unknown, domain.UserText("hi")))
	assert.JSONEq(t, `{"model":"test-model","max_tokens":16000,"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`, s.body(0))

	invalid(t, s, ask(domain.Item{Type: "hosted_tool_call"}))
	invalid(t, s, ask(userParts(domain.Part{Type: domain.PartAudio, Audio: json.RawMessage(`"abc"`)})))
	invalid(t, s, ask(domain.UserText("hi"), domain.FunctionCall("c1", "lookup", `[1]`)))
	invalid(t, s, ask(domain.UserText("hi"), domain.FunctionCall("", "lookup", `{}`)))
	req := ask()
	req.Tools = []model.Tool{{Description: "nameless"}}
	invalid(t, s, req)
}

// tool_choice: none (model.md §10.2): the exhausted-mode call still offers
// tools (providers reject tool history without tool definitions) but the
// model may not call one.
func TestToolChoiceNone(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Tools = []model.Tool{lookup}
	req.ToolChoice = model.ToolChoiceNone
	generate(t, s.provider(), req)
	assert.JSONEq(t, `{"type":"none"}`, s.field(0, "tool_choice"))

	s = serve(t, "application/json", text("ok"))
	req.ToolChoice = model.ToolChoiceAuto
	generate(t, s.provider(), req)
	assert.JSONEq(t, `{"type":"auto"}`, s.field(0, "tool_choice"))

	s = serve(t, "application/json", text("ok"))
	req.ToolChoice = "bogus"
	me := invalid(t, s, req)
	assert.Equal(t, model.ClassInvalid, me.Class)
}

// format json has no JSON mode on the Messages API: the request goes as it
// is (the caller's instructions ask for JSON); an unknown format is refused.
func TestFormatJSONSendsNoMode(t *testing.T) {
	s := serve(t, "application/json", text(`{"ok":true}`))
	req := ask()
	req.Format = model.FormatJSON
	generate(t, s.provider(), req)
	assert.NotContains(t, s.body(0), "json_object")

	s = serve(t, "application/json", text("ok"))
	req.Format = "yaml"
	me := invalid(t, s, req)
	assert.Equal(t, model.ClassInvalid, me.Class)
}

func TestOptionsAreLaidOverTheBody(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Reasoning = "low"
	req.MaxTokens = 2000
	req.Options = map[string]json.RawMessage{
		"thinking":      json.RawMessage(`{"type":"adaptive","display":"summarized"}`),
		"output_config": json.RawMessage(`{"effort":"medium"}`),
		"max_tokens":    json.RawMessage(`16000`),
	}
	generate(t, s.provider(), req)
	assert.JSONEq(t, `{
		"model":"test-model",
		"max_tokens":16000,
		"thinking":{"type":"adaptive","display":"summarized"},
		"output_config":{"effort":"medium"},
		"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]
	}`, s.body(0), "options are laid over the body, last wins")
}

func TestImagesAndDocuments(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask(userParts(
		domain.Part{Type: domain.PartInputText, Text: "what are these"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"https://example.com/cat.png"`)},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0KGgo="`)},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`{"id":"file_img"}`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"https://example.com/a.pdf"`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`{"url":"https://example.com/b.pdf"}`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), PromptCacheBreakpoint: breakpoint},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`{"id":"file_doc"}`)},
	)))
	assert.JSONEq(t, `[{"role":"user","content":[
		{"type":"text","text":"what are these"},
		{"type":"image","source":{"type":"url","url":"https://example.com/cat.png"}},
		{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},
		{"type":"image","source":{"type":"file","file_id":"file_img"}},
		{"type":"document","source":{"type":"url","url":"https://example.com/a.pdf"}},
		{"type":"document","source":{"type":"url","url":"https://example.com/b.pdf"}},
		{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"JVBERi0="},"cache_control":{"type":"ephemeral"}},
		{"type":"document","source":{"type":"file","file_id":"file_doc"}}
	]}]`, s.field(0, "messages"))

	for _, image := range []string{`"ftp://example.com/cat.png"`, `"data:image/png,notbase64"`, `{}`, `""`, `7`} {
		invalid(t, s, ask(userParts(domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(image)})))
	}
	invalid(t, s, ask(userParts(domain.Part{Type: domain.PartInputImage})))
}

// A failure after the 200 arrives as an event, with the API's error type
// in place of a status.
func TestStreamErrorEventsAreClassified(t *testing.T) {
	for _, tc := range []struct {
		kind, message string
		class         model.Class
	}{
		{"overloaded_error", "Overloaded", model.ClassTransient},
		{"api_error", "Internal server error", model.ClassTransient},
		{"rate_limit_error", "Number of requests has exceeded your rate limit", model.ClassRateLimited},
		{"authentication_error", "invalid x-api-key", model.ClassAuth},
		{"permission_error", "not allowed", model.ClassAuth},
		{"invalid_request_error", "messages: roles must alternate", model.ClassInvalid},
		{"invalid_request_error", "prompt is too long: 215007 tokens > 200000 maximum", model.ClassContextLength},
		{"invalid_request_error", "Output blocked by content filtering policy", model.ClassContentFilter},
	} {
		s := serve(t, "text/event-stream", sse(started, textStart("0"), textDelta("0", "par"),
			`{"type":"error","error":{"type":"`+tc.kind+`","message":"`+tc.message+`"}}`))
		deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
		require.Error(t, err, tc.kind)
		assert.Nil(t, resp, tc.kind)
		assert.Equal(t, []string{"par"}, deltas, "what streamed before the failure was delivered")
		var me *model.Error
		require.True(t, errors.As(err, &me), "%s: a *model.Error, got %T %v", tc.kind, err, err)
		assert.Equal(t, tc.class, me.Class, "%s: %s", tc.kind, tc.message)
		assert.Equal(t, "anthropic", me.Provider)
		assert.Zero(t, me.Status, "the reply was a 200")
		assert.Contains(t, me.Message, tc.message)
	}
}

func TestErrorStatuses(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		class  model.Class
	}{
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, model.ClassTransient},
		{413, `{"type":"error","error":{"type":"request_too_large","message":"Request exceeds the maximum allowed number of bytes."}}`, model.ClassInvalid},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 215007 tokens > 200000 maximum"}}`, model.ClassContextLength},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"Output blocked by content filtering policy"}}`, model.ClassContentFilter},
	} {
		for _, stream := range []bool{false, true} {
			s := serveReplies(t, "application/json", reply{status: tc.status, body: tc.body, header: map[string]string{"Retry-After": "3"}})
			req := ask()
			req.Stream = stream
			_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
			require.Error(t, err)
			assert.Nil(t, resp)
			var me *model.Error
			require.True(t, errors.As(err, &me), "a *model.Error, got %T %v", err, err)
			assert.Equal(t, tc.class, me.Class, "HTTP %d", tc.status)
			assert.Equal(t, tc.status, me.Status)
			assert.EqualValues(t, 3e9, me.RetryAfter)
			assert.Equal(t, 1, s.sent(), "a provider never retries")
		}
	}
}

// A stream that ends without message_stop was cut off: the connection
// broke, which is the provider's failure.
func TestTruncatedStreamIsTransient(t *testing.T) {
	s := serve(t, "text/event-stream", sse(started, textStart("0"), textDelta("0", "par"), blockStop("0"), ended))
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, []string{"par"}, deltas, "what streamed before the break was delivered")
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
}

func TestUnreadableStreamEventIsMalformed(t *testing.T) {
	s := serve(t, "text/event-stream", "event: message_start\ndata: {not json\n\n")
	_, _, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.Error(t, err)
	assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
}

func TestBaseURL(t *testing.T) {
	for suffix, want := range map[string]string{
		"":                      "/v1/messages",
		"/":                     "/v1/messages",
		"/v1":                   "/v1/messages",
		"/v1/":                  "/v1/messages",
		"/v1/acct/gw/anthropic": "/v1/acct/gw/anthropic/v1/messages",
	} {
		s := serve(t, "application/json", text("ok"))
		generate(t, s.provider(func(ep *model.Endpoint) { ep.BaseURL += suffix }), ask())
		assert.Equal(t, want, s.path(0), "base URL ending in %q", suffix)
	}
}

func TestHeaders(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(func(ep *model.Endpoint) { ep.APIKey = "k-123" }), ask())
	h := s.header(0)
	assert.Equal(t, "2023-06-01", h.Get("anthropic-version"))
	assert.Equal(t, "k-123", h.Get("x-api-key"))
	assert.Equal(t, "application/json", h.Get("Content-Type"))
	assert.Equal(t, "application/json, text/event-stream", h.Get("Accept"))
	assert.Empty(t, h.Get("Authorization"))

	generate(t, s.provider(), ask())
	_, sent := s.header(1)["X-Api-Key"]
	assert.False(t, sent, "no key, no header")

	// A gateway holding the key authenticates its own way, and may pin betas.
	generate(t, s.provider(func(ep *model.Endpoint) {
		ep.APIKey = "k-123"
		ep.Headers = map[string]string{"x-api-key": "gateway-key", "anthropic-version": "2099-01-01", "anthropic-beta": "some-beta"}
	}), ask())
	h = s.header(2)
	assert.Equal(t, "gateway-key", h.Get("x-api-key"), "endpoint headers win")
	assert.Equal(t, "2099-01-01", h.Get("anthropic-version"))
	assert.Equal(t, "some-beta", h.Get("anthropic-beta"))
}

// LiteLLM-style gateways return what the call cost in a header.
func TestProviderReturnedCost(t *testing.T) {
	s := serveReplies(t, "application/json", reply{body: text("ok"), header: map[string]string{"x-litellm-response-cost": "0.000425"}}, reply{body: text("ok")})
	resp := generate(t, s.provider(), ask())
	require.NotNil(t, resp.CostMicros)
	assert.EqualValues(t, 425, *resp.CostMicros)
	resp = generate(t, s.provider(), ask())
	assert.Nil(t, resp.CostMicros, "no header, no cost")
}

func TestBlockingUsageKeepsCacheTokensOutOfInput(t *testing.T) {
	s := serve(t, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"cache_read_input_tokens":200,"cache_creation_input_tokens":50,"output_tokens":6}}`)
	resp := generate(t, s.provider(), ask())
	assert.Equal(t, domain.Usage{Input: 10, CacheRead: 200, CacheWrite: 50, Output: 6}, resp.Usage)
}

// A tool's result that carries an image goes out as the tool_result's
// blocks, the text and the image.
func TestAToolResultsImageIsAContentBlock(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	result := domain.FunctionResultParts("c1", "shot", []domain.Part{{Type: domain.PartInputText, Text: "the page"},
		{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0KGgo="`)}})
	generate(t, s.provider(), ask(domain.UserText("look"), domain.FunctionCall("c1", "shot", `{}`), result))
	assert.Contains(t, s.field(0, "messages"), `{"tool_use_id":"c1","cache_control":{"type":"ephemeral"},"content":[{"text":"the page","type":"text"},{"source":{"data":"iVBORw0KGgo=","media_type":"image/png","type":"base64"},"type":"image"}],"type":"tool_result"}`)
}

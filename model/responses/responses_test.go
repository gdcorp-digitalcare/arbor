package responses_test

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
	"github.com/loaapp/arbor/model/responses"
)

// raw is a server answering fixed bodies, for behaviors particular to the
// Responses API.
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
	p, err := responses.New(model.Endpoint{BaseURL: r.srv.URL, HTTPClient: r.srv.Client()})
	require.NoError(r.t, err)
	return p
}

func (r *raw) body(i int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(r.t, len(r.bodies), i)
	return r.bodies[i]
}

// input is the input array of request i, one raw document per item.
func (r *raw) input(i int) []json.RawMessage {
	r.t.Helper()
	var body struct {
		Input []json.RawMessage `json:"input"`
	}
	require.NoError(r.t, json.Unmarshal([]byte(r.body(i)), &body))
	return body.Input
}

// field is one top-level field of request i; nil when it was not sent.
func (r *raw) field(i int, name string) json.RawMessage {
	r.t.Helper()
	var body map[string]json.RawMessage
	require.NoError(r.t, json.Unmarshal([]byte(r.body(i)), &body))
	return body[name]
}

// completed is a finished response carrying the output items.
func completed(items ...string) string {
	return `{"id":"resp_1","object":"response","model":"m","status":"completed","error":null,"incomplete_details":null,` +
		`"output":[` + strings.Join(items, ",") + `],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`
}

func message(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "message", "id": "msg_1", "status": "completed", "role": "assistant",
		"content": []map[string]any{{"type": "output_text", "text": text, "annotations": []any{}}}})
	return string(b)
}

// sse frames events the way the API does: the type is both the event name
// and a field of the data.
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

func delta(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "output_index": 0, "delta": text})
	return string(b)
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

const userHi = `{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}`

var lookup = model.Tool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}

func TestNewRequiresABaseURL(t *testing.T) {
	_, err := responses.New(model.Endpoint{})
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	p, err := responses.New(model.Endpoint{BaseURL: "https://api.openai.com/v1/"})
	require.NoError(t, err)
	assert.Equal(t, "responses", p.Name())
	assert.Equal(t, model.Capabilities{Tools: true, Streaming: true, Reasoning: true, Images: true, Files: true, Schema: true}, p.Capabilities(),
		"the API caches on its own: breakpoints are ignored, not honored")
}

func TestATrailingSlashOnTheBaseURLIsTrimmed(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		io.WriteString(w, completed(message("ok")))
	}))
	t.Cleanup(srv.Close)
	p, err := responses.New(model.Endpoint{BaseURL: srv.URL + "/v1/", HTTPClient: srv.Client()})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "/v1/responses", path)
}

// Nothing is stored on the provider's side, so the encrypted reasoning is
// asked for on every call: it is the only way to hand reasoning back.
func TestRequestIsStatelessAndAsksForEncryptedReasoning(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.Instructions = "Be brief."
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"test-model",
		"instructions":"Be brief.",
		"input":[`+userHi+`],
		"store":false,
		"include":["reasoning.encrypted_content"]
	}`, s.body(0))
}

// tool_choice: none (model.md §10.2): the exhausted-mode call still offers
// tools (providers reject tool history without tool definitions) but the
// model may not call one.
func TestToolChoiceNone(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.Tools = []model.Tool{lookup}
	req.ToolChoice = model.ToolChoiceNone
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"tool_choice":"none"`)

	s = serve(t, "application/json", completed(message("ok")))
	req.ToolChoice = model.ToolChoiceAuto
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"tool_choice":"auto"`)

	s = serve(t, "application/json", completed(message("ok")))
	req.ToolChoice = "bogus"
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

// format json (a mock tool's generated result, loop.GenerateResult) is the
// API's JSON mode, text.format json_object; an unknown format is refused.
func TestFormatJSONIsJSONMode(t *testing.T) {
	s := serve(t, "application/json", completed(message(`{"ok":true}`)))
	req := ask()
	req.Format = model.FormatJSON
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.Contains(t, s.body(0), `"text":{"format":{"type":"json_object"}}`)

	s = serve(t, "application/json", completed(message("ok")))
	req.Format = "yaml"
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestOptionsAreLaidOverTheBody(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.MaxTokens = 64
	topP := 0.9
	req.TopP = &topP
	req.Options = map[string]json.RawMessage{
		"max_output_tokens": json.RawMessage(`256`),
		"truncation":        json.RawMessage(`"auto"`),
		"store":             json.RawMessage(`true`),
	}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"test-model",
		"input":[`+userHi+`],
		"top_p":0.9,
		"max_output_tokens":256,
		"truncation":"auto",
		"store":true,
		"include":["reasoning.encrypted_content"]
	}`, s.body(0), "options are laid over the body, last wins")
}

// An effort asks for summaries too, since they are all of the reasoning a
// client can be shown; "none" turns reasoning off and asks for none.
func TestReasoningEffort(t *testing.T) {
	for effort, want := range map[string]string{
		"":       ``,
		"none":   `{"effort":"none"}`,
		"low":    `{"effort":"low","summary":"auto"}`,
		"medium": `{"effort":"medium","summary":"auto"}`,
		"high":   `{"effort":"high","summary":"auto"}`,
	} {
		s := serve(t, "application/json", completed(message("ok")))
		req := ask()
		req.Reasoning = effort
		_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
		require.NoError(t, err, effort)
		got := s.field(0, "reasoning")
		if want == "" {
			assert.Nil(t, got, "no effort, no reasoning field")
			continue
		}
		assert.JSONEq(t, want, string(got), effort)
	}
}

func TestToolsAreFlatAndNotStrict(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask()
	req.Tools = []model.Tool{{Name: "lookup", Description: "Look something up.", Parameters: lookup.Parameters}, {Name: "now"}}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"type":"function","name":"lookup","description":"Look something up.","parameters":{"type":"object","properties":{"q":{"type":"string"}}},"strict":false},
		{"type":"function","name":"now","parameters":{"type":"object","properties":{}},"strict":false}
	]`, string(s.field(0, "tools")))

	req.Tools = []model.Tool{{Description: "nameless"}}
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
}

func TestConversationItemsOnTheWire(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	refusal := domain.Item{Type: domain.ItemMessage, Role: domain.RoleAssistant, Status: domain.StatusCompleted,
		Content: domain.Parts(domain.Part{Type: domain.PartRefusal, Refusal: "I cannot."})}
	plain := domain.Item{Role: domain.RoleUser, Content: domain.Text("plain")}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(
		domain.SystemText("a note"),
		plain,
		domain.AssistantText("checking"),
		domain.FunctionCall("c1", "lookup", ""),
		domain.Item{Type: domain.ItemFunctionCallResult, CallID: "c1", Name: "lookup", Status: domain.StatusCompleted,
			Output: json.RawMessage(`[{"type":"input_text","text":"found"},{"type":"input_text","text":"it"}]`)},
		refusal,
	)))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"type":"message","role":"system","content":[{"type":"input_text","text":"a note"}]},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"plain"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"checking"}]},
		{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"},
		{"type":"function_call_output","call_id":"c1","output":"found\nit"},
		{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"I cannot."}]}
	]`, string(s.field(0, "input")))
}

// Reasoning is opaque to every provider but the one that produced it: what
// this provider returned goes back sealed, anything else stays home.
func TestReasoningGoesBackOnlyToItsProvider(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	ours := domain.Item{Type: domain.ItemReasoning, ID: "rs_1",
		Content:      domain.Parts(domain.Part{Type: domain.PartInputText, Text: "first"}, domain.Part{Type: domain.PartInputText, Text: "second"}),
		ProviderData: json.RawMessage(`{"provider":"responses","encrypted_content":"gAAAA-sealed"}`)}
	unsealed := domain.Item{Type: domain.ItemReasoning, ID: "rs_2", Content: domain.Parts(domain.Part{Type: domain.PartInputText, Text: "open"}),
		ProviderData: json.RawMessage(`{"provider":"responses"}`)}
	foreign := domain.Item{Type: domain.ItemReasoning, ID: "rs_3", Content: domain.Parts(domain.Part{Type: domain.PartInputText, Text: "theirs"}),
		ProviderData: json.RawMessage(`{"provider":"anthropic","encrypted_content":"their-signature"}`)}
	unstamped := domain.Reasoning("whose?")
	_, _, err := model.Collect(s.provider().Generate(context.Background(),
		ask(domain.UserText("hi"), ours, unsealed, foreign, unstamped, domain.AssistantText("hello"))))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		`+userHi+`,
		{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"first"},{"type":"summary_text","text":"second"}],"encrypted_content":"gAAAA-sealed"},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}
	]`, string(s.field(0, "input")))
}

func TestReasoningRoundTrip(t *testing.T) {
	s := serve(t, "application/json",
		completed(`{"type":"reasoning","id":"rs_9","summary":[],"encrypted_content":"gAAAA-sealed"}`,
			`{"type":"function_call","id":"fc_9","call_id":"c9","name":"lookup","arguments":"{\"q\":\"x\"}","status":"completed"}`),
		completed(message("done")))
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, first, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	require.Len(t, first.Output, 2, "reasoning with no summary is kept for what it seals")
	for _, it := range first.Output {
		assert.NoError(t, it.Check())
	}

	// The journal stores items as JSON; what comes back out is what is sent.
	var journaled []domain.Item
	stored, err := json.Marshal(first.Output)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(stored, &journaled))

	req.Items = append(append(req.Items, journaled...), domain.FunctionResult("c9", "lookup", "found"))
	_, _, err = model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		`+userHi+`,
		{"type":"reasoning","id":"rs_9","summary":[],"encrypted_content":"gAAAA-sealed"},
		{"type":"function_call","call_id":"c9","name":"lookup","arguments":"{\"q\":\"x\"}"},
		{"type":"function_call_output","call_id":"c9","output":"found"}
	]`, string(s.field(1, "input")))
}

// A message id is never sent back. Calls are stateless (store: false), so
// the API cannot look an id up, and it rejects a message id that arrives
// without the reasoning item it was produced with, which is exactly what
// happens when that reasoning was left out (another provider's, or no
// encrypted content).
func TestMessageIDsAreNeverSentBack(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	ours := domain.AssistantText("ours")
	ours.ID, ours.ProviderData = "msg_1", json.RawMessage(`{"provider":"responses"}`)
	theirs := domain.AssistantText("theirs")
	theirs.ID, theirs.ProviderData = "msg_bdrk_2", json.RawMessage(`{"provider":"anthropic"}`)
	unstamped := domain.AssistantText("whose?")
	unstamped.ID = "a1"
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), ours, theirs, unstamped)))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		`+userHi+`,
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ours"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"theirs"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"whose?"}]}
	]`, string(s.field(0, "input")))
}

func TestImagesAndFilesBecomeContentParts(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	item := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "what are these"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`"https://example.com/cat.png"`), Detail: "low"},
		domain.Part{Type: domain.PartInputImage, Image: json.RawMessage(`{"id":"file-img"}`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`{"url":"https://example.com/a.pdf"}`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"https://example.com/b.pdf"`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`{"id":"file-doc"}`)},
		domain.Part{Type: domain.PartInputFile, File: json.RawMessage(`"data:application/pdf;base64,JVBERi0="`), Filename: "c.pdf"},
	)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"message","role":"user","content":[
		{"type":"input_text","text":"what are these"},
		{"type":"input_image","image_url":"https://example.com/cat.png","detail":"low"},
		{"type":"input_image","file_id":"file-img"},
		{"type":"input_file","file_url":"https://example.com/a.pdf"},
		{"type":"input_file","file_url":"https://example.com/b.pdf"},
		{"type":"input_file","file_id":"file-doc"},
		{"type":"input_file","file_data":"data:application/pdf;base64,JVBERi0=","filename":"c.pdf"}
	]}]`, string(s.field(0, "input")))
}

func TestPartsTheAPICannotCarryAreInvalid(t *testing.T) {
	for name, part := range map[string]domain.Part{
		"audio":                  {Type: domain.PartAudio, Audio: json.RawMessage(`"UklGRg=="`)},
		"image without a value":  {Type: domain.PartInputImage},
		"image of no known form": {Type: domain.PartInputImage, Image: json.RawMessage(`{"path":"/tmp/cat.png"}`)},
		"file without a value":   {Type: domain.PartInputFile, File: json.RawMessage(`{}`)},
	} {
		s := serve(t, "application/json", completed(message("ok")))
		_, _, err := model.Collect(s.provider().Generate(context.Background(),
			ask(domain.Item{Role: domain.RoleUser, Content: domain.Parts(part)})))
		require.Error(t, err, name)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err), name)
		assert.Empty(t, s.bodies, "%s: nothing is sent", name)
	}
}

// A breakpoint is a hint this API has no use for; it is dropped, never an
// error.
func TestCacheBreakpointsAreIgnored(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	item := domain.Item{Role: domain.RoleUser, Content: domain.Parts(
		domain.Part{Type: domain.PartInputText, Text: "hi", PromptCacheBreakpoint: &domain.PromptCacheBreakpoint{Mode: "explicit"}})}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(item)))
	require.NoError(t, err)
	assert.JSONEq(t, `[`+userHi+`]`, string(s.field(0, "input")))
}

func TestResultWithoutAMatchingCallIsInvalid(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	_, _, err := model.Collect(s.provider().Generate(context.Background(),
		ask(domain.UserText("hi"), domain.FunctionResult("ghost", "lookup", "x"))))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err), "no API accepts a result for a call it never saw")
	assert.Empty(t, s.bodies)
}

func TestCallWithoutAnIDOrANameIsInvalid(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	for _, call := range []domain.Item{domain.FunctionCall("", "lookup", "{}"), domain.FunctionCall("c1", "", "{}")} {
		_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), call)))
		require.Error(t, err)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	}
	assert.Empty(t, s.bodies)
}

// Compaction is sealed by the provider that made it, like reasoning. Items
// of a type nobody models are sent back whole to the provider they came
// from; one no provider stamped cannot be expressed, and is refused (another
// provider's own item is left out, TestAnotherProvidersKeptItemIsLeftOut).
func TestOpaqueItems(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	ours := domain.Item{Type: domain.ItemCompaction, ID: "cmp_1", EncryptedContent: "sealed",
		ProviderData: json.RawMessage(`{"provider":"responses"}`)}
	theirs := domain.Item{Type: domain.ItemCompaction, EncryptedContent: "theirs", ProviderData: json.RawMessage(`{"provider":"anthropic"}`)}
	unstamped := domain.Item{Type: domain.ItemCompaction, EncryptedContent: "whose?"}
	unknown := domain.Item{Type: domain.ItemUnknown, ProviderData: json.RawMessage(`{"provider":"responses"}`)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), ours, theirs, unstamped, unknown)))
	require.NoError(t, err)
	assert.JSONEq(t, `[`+userHi+`,{"type":"compaction","id":"cmp_1","encrypted_content":"sealed"}]`, string(s.field(0, "input")))

	for name, it := range map[string]domain.Item{
		"an unmodeled type": {Type: "computer_call"},
		"a role nobody has": {Type: domain.ItemMessage, Role: "developer", Content: domain.Text("x")},
	} {
		_, _, err = model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), it)))
		require.Error(t, err, name)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err), name)
	}
	assert.Len(t, s.bodies, 1, "an invalid request is never sent")
}

// An item another provider kept whole (Anthropic's server_tool_use) is left
// out of the input and the rest is sent: a Responses fallback after an
// Anthropic search is not refused, as foreign reasoning is left out. An item
// no provider stamped stays refused, and so does one of ours with no raw
// document to send.
func TestAnotherProvidersKeptItemIsLeftOut(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	foreign := domain.Item{Type: "server_tool_use", ID: "srvtoolu_1",
		ProviderData: json.RawMessage(`{"provider":"anthropic","raw":{"type":"server_tool_use","id":"srvtoolu_1"}}`)}
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), foreign, domain.UserText("again"))))
	require.NoError(t, err)
	assert.JSONEq(t, `[`+userHi+`,{"type":"message","role":"user","content":[{"type":"input_text","text":"again"}]}]`, string(s.field(0, "input")))

	for name, it := range map[string]domain.Item{
		"unstamped":                  {Type: "server_tool_use"},
		"ours with nothing to carry": {Type: "web_search_call", ProviderData: json.RawMessage(`{"provider":"responses"}`)},
	} {
		_, _, err = model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), it)))
		require.Error(t, err, name)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err), name)
	}
}

// Whatever leaves only opaque items behind has nothing to ask.
func TestRequestOfOnlySkippedItemsIsInvalid(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	req := ask(domain.Reasoning("private"))
	req.Instructions = "Be brief."
	_, _, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, s.bodies)
}

const searchCall = `{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"arbor"}}`

// Hosted tool calls and whatever the API grows next are kept whole, and go
// back to the API as they came.
func TestUnknownOutputItemsArePreserved(t *testing.T) {
	s := serve(t, "application/json", completed(searchCall, message("found it")), completed(message("ok")))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	require.Len(t, resp.Output, 2)
	kept := resp.Output[0]
	assert.Equal(t, domain.ItemType("web_search_call"), kept.Kind())
	assert.Equal(t, "ws_1", kept.ID)
	assert.NoError(t, kept.Check())
	var data struct {
		Provider string          `json:"provider"`
		Raw      json.RawMessage `json:"raw"`
	}
	require.NoError(t, json.Unmarshal(kept.ProviderData, &data))
	assert.Equal(t, "responses", data.Provider)
	assert.JSONEq(t, searchCall, string(data.Raw))
	assert.Equal(t, "found it", resp.Text())

	_, _, err = model.Collect(s.provider().Generate(context.Background(), ask(append([]domain.Item{domain.UserText("hi")}, resp.Output...)...)))
	require.NoError(t, err)
	in := s.input(1)
	require.Len(t, in, 3)
	assert.JSONEq(t, searchCall, string(in[1]))
}

// Output is ordered reasoning, message, calls, however the API ordered it;
// the text of every message item is one message.
func TestOutputIsOrderedAndStamped(t *testing.T) {
	s := serve(t, "application/json", completed(
		message("Let me "),
		`{"type":"function_call","id":"fc_1","call_id":"c1","name":"lookup","arguments":"{\"q\":\"x\"}","status":"completed"}`,
		`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"one"},{"type":"summary_text","text":"two"}],
			"content":[{"type":"reasoning_text","text":"raw thought"}],"encrypted_content":"gAAAA-sealed"}`,
		`{"type":"message","id":"msg_2","status":"completed","role":"assistant","content":[{"type":"output_text","text":"check."}]}`,
	))
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	require.Len(t, resp.Output, 3)

	r := resp.Output[0]
	assert.Equal(t, domain.ItemReasoning, r.Kind())
	assert.Equal(t, "rs_1", r.ID)
	assert.Equal(t, []domain.Part{{Type: domain.PartInputText, Text: "one"}, {Type: domain.PartInputText, Text: "two"}}, r.Content.Parts)
	assert.Equal(t, []domain.Part{{Type: domain.PartReasoningText, Text: "raw thought"}}, r.RawContent)
	assert.JSONEq(t, `{"provider":"responses","encrypted_content":"gAAAA-sealed"}`, string(r.ProviderData))

	m := resp.Output[1]
	assert.Equal(t, domain.RoleAssistant, m.Role)
	assert.Equal(t, "Let me check.", m.Text())
	assert.Equal(t, "msg_1", m.ID)
	assert.Equal(t, domain.StatusCompleted, m.Status)
	assert.JSONEq(t, `{"provider":"responses"}`, string(m.ProviderData))

	c := resp.Output[2]
	assert.Equal(t, domain.ItemFunctionCall, c.Kind())
	assert.Equal(t, "c1", c.CallID)
	assert.Equal(t, "fc_1", c.ID)
	assert.JSONEq(t, `{"provider":"responses"}`, string(c.ProviderData))
	for _, it := range resp.Output {
		assert.NoError(t, it.Check())
	}
	assert.Equal(t, domain.Usage{Input: 5, Output: 2}, resp.Usage)
}

func TestCompactionOutputIsACompactionItem(t *testing.T) {
	s := serve(t, "application/json", completed(`{"type":"compaction","id":"cmp_1","encrypted_content":"sealed"}`), completed(message("ok")))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	require.Len(t, resp.Output, 1)
	assert.Equal(t, domain.ItemCompaction, resp.Output[0].Kind())
	assert.Equal(t, "sealed", resp.Output[0].EncryptedContent)
	assert.NoError(t, resp.Output[0].Check())

	_, _, err = model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("hi"), resp.Output[0])))
	require.NoError(t, err)
	assert.JSONEq(t, `[`+userHi+`,{"type":"compaction","id":"cmp_1","encrypted_content":"sealed"}]`, string(s.field(1, "input")))
}

func TestReasoningWithNothingInItIsSkipped(t *testing.T) {
	s := serve(t, "application/json", completed(`{"type":"reasoning","id":"rs_1","summary":[]}`, message("ok")))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	require.Len(t, resp.Output, 1)
	assert.Equal(t, domain.ItemMessage, resp.Output[0].Kind())
}

func TestRefusalIsAMessage(t *testing.T) {
	s := serve(t, "application/json", completed(
		`{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"refusal","refusal":"I cannot help with that."}]}`))
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	require.Len(t, resp.Output, 1)
	assert.Equal(t, []domain.Part{{Type: domain.PartRefusal, Refusal: "I cannot help with that."}}, resp.Output[0].Content.Parts)
	assert.NoError(t, resp.Output[0].Check())
	assert.Equal(t, model.FinishStop, resp.Finish)
}

func TestCallsWithoutIDsGetUniqueIDs(t *testing.T) {
	s := serve(t, "application/json", completed(
		`{"type":"function_call","name":"lookup","arguments":"{}"}`,
		`{"type":"function_call","name":"lookup","arguments":""}`,
		`{"type":"function_call","call_id":"call_0","name":"lookup","arguments":"{}"}`))
	req := ask()
	req.Tools = []model.Tool{lookup}
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	calls := resp.Calls()
	require.Len(t, calls, 3)
	ids := map[string]bool{}
	for _, c := range calls {
		assert.NotEmpty(t, c.CallID)
		assert.NoError(t, c.Check())
		ids[c.CallID] = true
	}
	assert.Len(t, ids, 3, "a synthesized id never collides, not even with one the provider chose")
	assert.Equal(t, "call_0", calls[2].CallID, "the provider's id is kept")
	assert.JSONEq(t, `{}`, calls[1].Arguments, "empty arguments are an empty object")
}

func TestMalformedReplies(t *testing.T) {
	for name, body := range map[string]string{
		"not a response":             `{"choices":[]}`,
		"a call without a name":      completed(`{"type":"function_call","call_id":"c1","arguments":"{}"}`),
		"arguments not an object":    completed(`{"type":"function_call","call_id":"c1","name":"lookup","arguments":"[1]"}`),
		"an output item not an item": completed(`"text"`),
	} {
		s := serve(t, "application/json", body)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		require.Error(t, err, name)
		assert.Nil(t, resp, name)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), name)
	}
}

func TestIncompleteFinish(t *testing.T) {
	for _, tc := range []struct {
		status, details string
		finish          model.Finish
		detail          string
	}{
		{"incomplete", `{"reason":"max_output_tokens"}`, model.FinishLength, "max_output_tokens"},
		{"incomplete", `{"reason":"content_filter"}`, model.FinishContentFilter, "content_filter"},
		{"incomplete", `{"reason":"something_new"}`, model.FinishOther, "something_new"},
		{"incomplete", `null`, model.FinishOther, "incomplete"},
		{"cancelled", `null`, model.FinishOther, "cancelled"},
		{"completed", `null`, model.FinishStop, "completed"},
	} {
		body := `{"id":"resp_1","model":"m","status":"` + tc.status + `","incomplete_details":` + tc.details + `,"output":[` + message("cut sh") + `]}`
		for _, stream := range []bool{false, true} {
			reply, contentType := body, "application/json"
			if stream && tc.status == "cancelled" {
				continue // only a background response is cancelled, and those do not stream
			}
			if stream {
				reply, contentType = sse(delta("cut sh"), `{"type":"response.`+tc.status+`","response":`+body+`}`), "text/event-stream"
			}
			s := serve(t, contentType, reply)
			req := ask()
			req.Stream = stream
			_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
			require.NoError(t, err, tc.detail)
			assert.Equal(t, tc.finish, resp.Finish, tc.detail)
			assert.Equal(t, tc.detail, resp.FinishDetail, "the provider's own word")
			assert.Equal(t, "cut sh", resp.Text(), "what arrived is kept")
		}
	}
}

var failures = []struct {
	code, message string
	class         model.Class
}{
	{"rate_limit_exceeded", "Rate limit reached.", model.ClassRateLimited},
	{"insufficient_quota", "You exceeded your current quota.", model.ClassBudget},
	{"limit.budget", "The app's budget is spent.", model.ClassBudget},
	{"server_error", "The server had an error.", model.ClassTransient},
	{"context_length_exceeded", "Your input exceeds the context window of this model.", model.ClassContextLength},
	{"content_filter", "The response was filtered.", model.ClassContentFilter},
	{"content_policy_violation", "Your prompt was flagged.", model.ClassContentFilter},
	{"invalid_prompt", "Your input exceeds the context window of this model.", model.ClassContextLength},
	{"invalid_image", "The image could not be read.", model.ClassInvalid},
	{"", "No reason given.", model.ClassInvalid},
}

func failure(code, message string) string {
	b, _ := json.Marshal(map[string]any{"code": code, "message": message})
	return string(b)
}

func assertFailure(t *testing.T, err error, resp *model.Response, class model.Class, message string) {
	t.Helper()
	require.Error(t, err, message)
	assert.Nil(t, resp)
	var me *model.Error
	require.True(t, errors.As(err, &me), "a *model.Error, got %T %v", err, err)
	assert.Equal(t, class, me.Class, message)
	assert.Equal(t, "responses", me.Provider)
	assert.Contains(t, me.Message, message)
	assert.Zero(t, me.Status, "the reply was a 200: the failure is the response's, not HTTP's")
}

// A response that failed arrives as a 200. It is an error, not a turn.
func TestFailedResponseIsClassified(t *testing.T) {
	for _, f := range failures {
		s := serve(t, "application/json",
			`{"id":"resp_1","model":"m","status":"failed","output":[`+message("half")+`],"error":`+failure(f.code, f.message)+`}`)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
		assertFailure(t, err, resp, f.class, f.message)
	}
}

func TestStreamFailuresAreClassified(t *testing.T) {
	for _, f := range failures {
		for name, event := range map[string]string{
			"response.failed": `{"type":"response.failed","response":{"id":"resp_1","status":"failed","output":[],"error":` + failure(f.code, f.message) + `}}`,
			"error":           `{"type":"error","code":` + jsonString(f.code) + `,"message":` + jsonString(f.message) + `,"param":null}`,
			"nested error":    `{"type":"error","error":` + failure(f.code, f.message) + `}`,
		} {
			s := serve(t, "text/event-stream", sse(delta("par"), event, delta("never read")))
			deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
			assertFailure(t, err, resp, f.class, f.message)
			assert.Equal(t, []string{"par"}, deltas, "%s: nothing is yielded after the error", name)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestStreamEvents(t *testing.T) {
	s := serve(t, "text/event-stream", ": keep-alive\n\n"+sse(
		`{"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"think"}`,
		`{"type":"response.reasoning_text.delta","output_index":0,"delta":"ing"}`,
		`{"type":"response.reasoning_summary_text.done","output_index":0,"text":"thinking"}`,
		`{"type":"response.something_new.delta","delta":"ignored"}`,
		delta("Hel"), delta("lo"),
		`{"type":"response.output_text.done","output_index":1,"text":"Hello"}`,
		`{"type":"response.completed","response":`+completed(
			`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"thinking"}]}`, message("Hello"))+`}`,
		delta("after the end"),
	))
	var types []model.EventType
	var text, reasoning strings.Builder
	var resp *model.Response
	progress := 0
	for ev, err := range s.provider().Generate(context.Background(), streamed()) {
		require.NoError(t, err)
		if ev.Type == model.EventProgress {
			progress++ // a sign of life the gateway's idle bound resets on
			continue
		}
		types = append(types, ev.Type)
		switch ev.Type {
		case model.EventTextDelta:
			text.WriteString(ev.Delta)
		case model.EventReasoningDelta:
			reasoning.WriteString(ev.Delta)
		case model.EventDone:
			resp = ev.Response
		}
	}
	assert.Equal(t, []model.EventType{model.EventStarted, model.EventReasoningDelta, model.EventReasoningDelta,
		model.EventTextDelta, model.EventTextDelta, model.EventDone}, types)
	assert.Equal(t, 5, progress, "an event that shows nothing (created, an item, a done, one not known yet) is a progress sign")
	assert.Equal(t, "thinking", reasoning.String())
	assert.Equal(t, "Hello", text.String())
	require.NotNil(t, resp)
	assert.Equal(t, "resp_1", resp.ID)
	assert.Equal(t, "Hello", resp.Text())
	require.Len(t, resp.Output, 2)
	assert.Equal(t, "thinking", resp.Output[0].Text())
	assert.JSONEq(t, `true`, string(s.field(0, "stream")))
}

// Some servers leave the type out of the data and name the event only on
// its own line.
func TestStreamEventNamedOnlyByItsEventLine(t *testing.T) {
	s := serve(t, "text/event-stream",
		"event: response.output_text.delta\ndata: {\"delta\":\"ok\"}\n\n"+
			"event: response.completed\ndata: {\"response\":"+completed(message("ok"))+"}\n\n")
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.NoError(t, err)
	assert.Equal(t, []string{"ok"}, deltas)
	assert.Equal(t, "ok", resp.Text())
}

// A stream that ends without its closing event was cut off: the connection
// broke, which is the provider's failure.
func TestTruncatedStreamIsTransient(t *testing.T) {
	s := serve(t, "text/event-stream", sse(delta("par")))
	deltas, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, []string{"par"}, deltas, "what streamed before the break was delivered")
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
}

func TestUnreadableStreamEventIsMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"an event that is not JSON":     "event: response.output_text.delta\ndata: {not json\n\n",
		"a closing event with no reply": sse(`{"type":"response.completed"}`),
	} {
		s := serve(t, "text/event-stream", body)
		_, resp, err := model.Collect(s.provider().Generate(context.Background(), streamed()))
		require.Error(t, err, name)
		assert.Nil(t, resp, name)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err), name)
	}
}

func TestUsageWithMoreCachedThanInputIsFloored(t *testing.T) {
	s := serve(t, "application/json", `{"id":"resp_1","model":"m","status":"completed","output":[`+message("ok")+`],
		"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":12},"output_tokens":4,"output_tokens_details":{"reasoning_tokens":3}}}`)
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, domain.Usage{Input: 0, Output: 4, CacheRead: 12, Reasoning: 3}, resp.Usage)
}

// LiteLLM-style gateways return what the call cost in a header.
func TestProviderReturnedCost(t *testing.T) {
	for _, stream := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("x-litellm-response-cost", "0.000425")
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, sse(`{"type":"response.completed","response":`+completed(message("ok"))+`}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, completed(message("ok")))
		}))
		t.Cleanup(srv.Close)
		p, err := responses.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
		require.NoError(t, err)
		req := ask()
		req.Stream = stream
		_, resp, err := model.Collect(p.Generate(context.Background(), req))
		require.NoError(t, err)
		require.NotNil(t, resp.CostMicros)
		assert.EqualValues(t, 425, *resp.CostMicros)
	}
}

func TestRequestHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, completed(message("ok")))
	}))
	t.Cleanup(srv.Close)
	p, err := responses.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), ask()))
	require.NoError(t, err)
	assert.Equal(t, "application/json", got.Get("Content-Type"))
	assert.Equal(t, "application/json, text/event-stream", got.Get("Accept"))
	assert.Empty(t, got.Get("Authorization"), "no key, no credentials")
}

// A tool's result that carries an image (docs/2026-11-09-design-coding-tools.md §5)
// goes out as the call output's list of parts.
func TestAToolResultsImageIsAnOutputPart(t *testing.T) {
	s := serve(t, "application/json", completed(message("ok")))
	result := domain.FunctionResultParts("c1", "shot", []domain.Part{{Type: domain.PartInputText, Text: "the page"},
		{Type: domain.PartInputImage, Image: json.RawMessage(`"data:image/png;base64,iVBORw0KGgo="`)}})
	_, _, err := model.Collect(s.provider().Generate(context.Background(), ask(domain.UserText("look"), domain.FunctionCall("c1", "shot", `{}`), result)))
	require.NoError(t, err)
	assert.Contains(t, string(s.field(0, "input")), `"output":[{"text":"the page","type":"input_text"},{"image_url":"data:image/png;base64,iVBORw0KGgo=","type":"input_image"}],"call_id":"c1","type":"function_call_output"`)
}

// Package chat is the model.Provider over the OpenAI Chat Completions API
// (/chat/completions): what open-weight model servers implement (Ollama,
// llama.cpp, vLLM, mlx_lm) and what most gateways accept. It is built on the
// official OpenAI Go SDK (github.com/openai/openai-go/v3) for its request,
// response and chunk types.
//
// The client is constructed hermetically. The SDK's client constructor reads
// OPENAI_API_KEY, OPENAI_BASE_URL, OPENAI_ORG_ID, OPENAI_PROJECT_ID and
// OPENAI_CUSTOM_HEADERS from the environment; in Arbor an endpoint and its
// credentials come from settings alone, and a key meant for one endpoint
// must never reach another. So the provider never calls that constructor:
// it builds the SDK's chat completion service directly from options derived
// from the model.Endpoint, a path that reads nothing from the environment.
// The SDK's retries are turned off (the gateway retries) and no timeout is
// set (the context bounds the call).
//
// The servers this provider talks to are mostly not OpenAI's, and they
// stretch the format: thinking arrives in `reasoning` (llama.cpp, Ollama) or
// `reasoning_content` (DeepSeek, vLLM), neither of which the SDK models, so
// both are read from the raw JSON the SDK keeps beside each decoded message
// and delta. Qwen-family templates write their thinking inline in <think>
// tags, and small models write tool calls as text; the think filter and the
// recovery of text-encoded calls are this package's own (think.go,
// recover.go). The SDK decodes leniently, so a reply is checked for the
// shape the API promises before it is trusted; the SDK's stream accumulator
// is not used, because it would hide a malformed chunk.
package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/shared"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

const name = "chat"

// Provider speaks Chat Completions to one endpoint.
type Provider struct {
	service  openai.ChatCompletionService
	unusable error    // why the endpoint cannot be called, reported by Generate
	cfLogged sync.Map // model name -> struct{}{}, so the max_tokens floor is logged once per model
}

// cfReasoningMinTokens is the max_tokens floor applied to a Cloudflare
// Workers AI "@cf/" model. @cf/openai/gpt-oss-120b and
// @cf/qwen/qwen3-30b-a3b-fp8 spend the output budget on reasoning before
// any visible content, and return `content: null` when max_tokens is too
// small for both (observed on the Cloudflare AI Gateway example).
// domain.ModelConfig has no floor option of its own for max_tokens, so
// this is a package constant rather than something settings can tune.
const cfReasoningMinTokens = 1024

var _ model.Provider = (*Provider)(nil)

// New builds the provider. BaseURL is the API base, e.g.
// http://localhost:11434/v1; requests go to {BaseURL}/chat/completions.
func New(ep model.Endpoint) (*Provider, error) {
	if strings.TrimSpace(ep.BaseURL) == "" {
		return nil, model.Invalid(name, "the endpoint needs a base URL")
	}
	base := strings.TrimRight(ep.BaseURL, "/") + "/"
	if _, err := url.Parse(base); err != nil {
		return &Provider{unusable: model.Invalid(name, "the endpoint URL is not usable: "+err.Error())}, nil
	}
	client := ep.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	opts := []option.RequestOption{
		option.WithBaseURL(base),
		option.WithHTTPClient(client),
		option.WithMaxRetries(0),
		option.WithHeader("Accept", "application/json, text/event-stream"),
	}
	if ep.APIKey != "" {
		opts = append(opts, option.WithAPIKey(ep.APIKey))
	}
	for k, v := range ep.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	// Not openai.NewClient: that one reads the environment (see the package comment).
	return &Provider{service: openai.NewChatCompletionService(opts...)}, nil
}

func (p *Provider) Name() string { return name }

// Capabilities: a typed reply goes out prompted unless the candidate asks
// for native (Schema false): this is the API pointed at arbitrary
// upstreams, and an open-weights model behind a gateway does not honour a
// schema reliably.
func (p *Provider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true, Reasoning: true, Images: true}
}

// ---- what the servers add to the format -----------------------------------

// reply is one assistant message as received, whole or as a streaming
// delta, reduced to what this provider reads from it. It is what the
// accumulator consumes, built from the SDK's message or delta plus the
// fields the SDK does not model.
type reply struct {
	Content   string
	Reasoning string // `reasoning` (llama.cpp, Ollama) or `reasoning_content` (DeepSeek, vLLM); one of them (reasoningOf)
	ToolCalls []toolCall
}

type toolCall struct {
	Index     *int // streaming deltas only
	ID        string
	Name      string
	Arguments string
}

// extraString reads a field the SDK does not model, when it is a string.
// The SDK keeps such a field's raw JSON but marks it invalid (nothing
// decoded it), so its status says nothing about it; only the raw text does.
func extraString(extra map[string]respjson.Field, key string) string {
	f, ok := extra[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal([]byte(f.Raw()), &s) != nil {
		return ""
	}
	return s
}

// reasoningOf is a message's or a delta's reasoning text: `reasoning` or
// `reasoning_content`, never both added up (tasks 30d: Workers AI sends the
// same text under both keys, which doubled every token). With both present,
// `reasoning_content` when they are equal, else the longer of the two: the
// shorter is then a cut of the same thinking, and joining them repeats it.
func reasoningOf(extra map[string]respjson.Field) string {
	r, rc := extraString(extra, "reasoning"), extraString(extra, "reasoning_content")
	if len(r) > len(rc) {
		return r
	}
	return rc
}

// isText reports whether a decoded field was a string or absent: the SDK
// reads a number or an object into a string field without complaint.
func isText(f respjson.Field) bool {
	raw := f.Raw()
	return raw == "" || raw == respjson.Null || strings.HasPrefix(raw, `"`)
}

func fromMessage(m *openai.ChatCompletionMessage) (*reply, error) {
	if !isText(m.JSON.Content) {
		return nil, model.Malformed(name, "the message content is not text", nil)
	}
	r := &reply{Content: m.Content, Reasoning: reasoningOf(m.JSON.ExtraFields)}
	for _, tc := range m.ToolCalls {
		if !isText(tc.Function.JSON.Arguments) {
			return nil, model.Malformed(name, fmt.Sprintf("the arguments of call %q are not text", tc.ID), nil)
		}
		r.ToolCalls = append(r.ToolCalls, toolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
	}
	return r, nil
}

func fromDelta(d *openai.ChatCompletionChunkChoiceDelta) (*reply, error) {
	if !isText(d.JSON.Content) {
		return nil, model.Malformed(name, "a stream delta is not text", nil)
	}
	r := &reply{Content: d.Content, Reasoning: reasoningOf(d.JSON.ExtraFields)}
	for _, tc := range d.ToolCalls {
		if !isText(tc.Function.JSON.Arguments) {
			return nil, model.Malformed(name, fmt.Sprintf("the arguments of call %q are not text", tc.ID), nil)
		}
		call := toolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments}
		if tc.JSON.Index.Valid() {
			idx := int(tc.Index)
			call.Index = &idx
		}
		r.ToolCalls = append(r.ToolCalls, call)
	}
	return r, nil
}

// normalized splits the API's counts into the five buckets: prompt tokens
// include the cached ones, completion tokens include reasoning.
func normalized(u openai.CompletionUsage) domain.Usage {
	return domain.Usage{
		Input:     max(u.PromptTokens-u.PromptTokensDetails.CachedTokens, 0),
		Output:    u.CompletionTokens,
		CacheRead: u.PromptTokensDetails.CachedTokens,
		Reasoning: u.CompletionTokensDetails.ReasoningTokens,
	}
}

// ---- request mapping ------------------------------------------------------

func (p *Provider) buildRequest(ctx context.Context, req model.Request) (body openai.ChatCompletionNewParams, adjusted []string, err error) {
	if req.Model == "" {
		return body, nil, model.Invalid(name, "the request names no model")
	}
	body.Model = req.Model
	if req.Temperature != nil {
		body.Temperature = param.NewOpt(*req.Temperature)
	}
	if req.TopP != nil {
		body.TopP = param.NewOpt(*req.TopP)
	}
	if req.MaxTokens != 0 {
		mt := req.MaxTokens
		if strings.HasPrefix(req.Model, "@cf/") && mt < cfReasoningMinTokens {
			p.logCFFloorOnce(ctx, req.Model, mt)
			mt = cfReasoningMinTokens
		}
		body.MaxTokens = param.NewOpt(int64(mt))
	}
	if req.Reasoning != "" {
		level, note := model.AcceptedEffort(req.Model, req.Reasoning, req.Efforts)
		body.ReasoningEffort = shared.ReasoningEffort(level)
		if note != "" {
			adjusted = append(adjusted, note)
		}
	}
	if req.Stream {
		body.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: param.NewOpt(true)}
	}
	switch req.Format {
	case "":
	case model.FormatJSON:
		body.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONObject: &shared.ResponseFormatJSONObjectParam{}}
	case model.FormatSchema:
		// native (model.Structured sent a prompted one on without its
		// format): json_schema, strict where the schema meets the rules
		js := shared.ResponseFormatJSONSchemaJSONSchemaParam{Name: req.Schema.Name}
		if model.OpenAIStrict(req.Schema.Schema) {
			js.Strict = param.NewOpt(true)
		}
		// the schema goes out as it was written (the SDK's field would
		// round its numbers)
		js.SetExtraFields(map[string]any{"schema": json.RawMessage(req.Schema.Schema)})
		body.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{JSONSchema: js}}
	default:
		return body, nil, model.Invalid(name, fmt.Sprintf("unknown format %q", req.Format))
	}
	switch req.ToolChoice {
	case "":
	case model.ToolChoiceNone, model.ToolChoiceAuto:
		body.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: param.NewOpt(req.ToolChoice)}
	default:
		return body, nil, model.Invalid(name, fmt.Sprintf("unknown tool_choice %q", req.ToolChoice))
	}
	for _, t := range req.Tools {
		if t.Name == "" {
			return body, nil, model.Invalid(name, "a tool has no name")
		}
		fn := shared.FunctionDefinitionParam{Name: t.Name}
		if t.Description != "" {
			fn.Description = param.NewOpt(t.Description)
		}
		params := json.RawMessage(bytes.TrimSpace(t.Parameters))
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		} else if !json.Valid(params) {
			return body, nil, model.Invalid(name, fmt.Sprintf("the parameters of tool %q are not JSON", t.Name))
		}
		// The schema goes out as it was written: the SDK's field is a map,
		// which would round its numbers.
		fn.SetExtraFields(map[string]any{"parameters": params})
		body.Tools = append(body.Tools, openai.ChatCompletionToolUnionParam{OfFunction: &openai.ChatCompletionFunctionToolParam{Function: fn}})
	}
	if len(req.Items) == 0 {
		return body, nil, model.Invalid(name, "the request has no messages")
	}
	lead, msgs, err := messages(req.Items)
	if err != nil {
		return body, nil, err
	}
	// One system message, first: the instructions, then the system items
	// that open the history (stable text, part of the cached prefix).
	if s := strings.TrimSpace(req.Instructions); s != "" {
		lead = append([]string{s}, lead...)
	}
	if len(lead) > 0 {
		body.Messages = append(body.Messages, systemMessage(strings.Join(lead, "\n\n")))
	}
	if len(msgs) == 0 || msgs[0].OfUser == nil {
		msgs = append([]openai.ChatCompletionMessageParamUnion{userText(model.ConversationStart)}, msgs...)
	}
	body.Messages = append(body.Messages, msgs...)

	// What the SDK has no field for, then the request's options, laid over
	// the body key by key: the last word is the caller's.
	extra := map[string]any{}
	if req.Stream {
		extra["stream"] = true
	}
	for k, v := range req.Options {
		extra[k] = v
	}
	if len(extra) > 0 {
		body.SetExtraFields(extra)
	}
	return body, adjusted, nil
}

// logCFFloorOnce logs, at DEBUG and once per model name, that a request's
// max_tokens was raised to cfReasoningMinTokens for an "@cf/" model.
func (p *Provider) logCFFloorOnce(ctx context.Context, model string, requested int) {
	if _, logged := p.cfLogged.LoadOrStore(model, struct{}{}); logged {
		return
	}
	slog.DebugContext(ctx, "raising max_tokens for a Cloudflare reasoning model",
		slog.String("model", model), slog.Int("requested", requested), slog.Int("floor", cfReasoningMinTokens))
}

// knownTools is the declared tool names, for recovering text-encoded calls.
func knownTools(req model.Request) map[string]bool {
	m := map[string]bool{}
	for _, t := range req.Tools {
		m[t.Name] = true
	}
	return m
}

func systemMessage(text string) openai.ChatCompletionMessageParamUnion {
	return openai.ChatCompletionMessageParamUnion{OfSystem: &openai.ChatCompletionSystemMessageParam{
		Content: openai.ChatCompletionSystemMessageParamContentUnion{OfString: param.NewOpt(text)}}}
}

func userText(text string) openai.ChatCompletionMessageParamUnion {
	return openai.ChatCompletionMessageParamUnion{OfUser: &openai.ChatCompletionUserMessageParam{
		Content: openai.ChatCompletionUserMessageParamContentUnion{OfString: param.NewOpt(text)}}}
}

// messages maps items to chat messages, in the shape a strict chat
// template accepts (tasks 30b; model.md §17.1 "Request shape"): system
// items that open the history are returned as lead, for the one leading
// system message; a system item after the conversation has begun (the
// dynamic tail, §9) is user-side text at its place, joined to the user
// message it borders, so the cached prefix (tools, instructions, the
// conversation so far) never changes under it. Consecutive user texts are
// one user message and consecutive assistant texts one assistant message,
// so roles alternate. An assistant message and the function calls that
// follow it are one message carrying tool_calls; every result is its own
// tool message under the call's id. Reasoning, compaction and unknown
// items are provider-opaque and are not sent.
func messages(items []domain.Item) (lead []string, out []openai.ChatCompletionMessageParamUnion, err error) {
	var open *openai.ChatCompletionAssistantMessageParam // the assistant message function calls attach to
	called := map[string]bool{}
	begun := false
	flush := func() {
		if open != nil {
			out = append(out, openai.ChatCompletionMessageParamUnion{OfAssistant: open})
			open = nil
		}
	}
	// Content is always present: an assistant message that only calls tools sends "".
	assistant := func(text string) *openai.ChatCompletionAssistantMessageParam {
		return &openai.ChatCompletionAssistantMessageParam{
			Content: openai.ChatCompletionAssistantMessageParamContentUnion{OfString: param.NewOpt(text)}}
	}
	user := func(content openai.ChatCompletionUserMessageParamContentUnion) {
		flush()
		if n := len(out); n > 0 && out[n-1].OfUser != nil {
			out[n-1].OfUser.Content = joinUser(out[n-1].OfUser.Content, content)
			return
		}
		out = append(out, openai.ChatCompletionMessageParamUnion{OfUser: &openai.ChatCompletionUserMessageParam{Content: content}})
	}
	// a tool result's images: Chat Completions carries none in a tool
	// message, so they follow the run of tool messages as a user message
	var images []domain.Part
	flushImages := func() error {
		if len(images) == 0 {
			return nil
		}
		content, err := userContent(domain.Parts(append([]domain.Part{{Type: domain.PartInputText, Text: "[the images the tool results above returned]"}}, images...)...))
		images = nil
		if err != nil {
			return err
		}
		user(content)
		return nil
	}
	for n, it := range items {
		if model.ForeignKept(it, name) {
			continue // another provider's own item: only it can carry it back
		}
		if it.Kind() != domain.ItemFunctionCallResult {
			if err := flushImages(); err != nil {
				return nil, nil, err
			}
		}
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem && !begun {
			if text := it.Text(); text != "" {
				lead = append(lead, text)
			}
			continue
		}
		switch it.Kind() {
		case domain.ItemReasoning, domain.ItemCompaction, domain.ItemUnknown:
		default:
			begun = true
		}
		switch it.Kind() {
		case domain.ItemMessage:
			switch it.Role {
			case domain.RoleSystem:
				if text := it.Text(); text != "" {
					user(openai.ChatCompletionUserMessageParamContentUnion{OfString: param.NewOpt(text)})
				}
			case domain.RoleUser:
				content, err := userContent(it.Content)
				if err != nil {
					return nil, nil, err
				}
				user(content)
			case domain.RoleAssistant:
				text := it.Text()
				if open != nil && len(open.ToolCalls) == 0 {
					if prev := open.Content.OfString.Value; prev != "" && text != "" {
						text = prev + "\n\n" + text
					} else if text == "" {
						text = prev
					}
					open.Content.OfString = param.NewOpt(text)
					continue
				}
				flush()
				open = assistant(text)
			default:
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d has role %q", n, it.Role))
			}
		case domain.ItemFunctionCall:
			if it.CallID == "" || it.Name == "" {
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d is a function call without a call id or a name", n))
			}
			if open == nil {
				open = assistant("")
			}
			args := strings.TrimSpace(it.Arguments)
			if args == "" {
				args = "{}"
			}
			called[it.CallID] = true
			open.ToolCalls = append(open.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{ID: it.CallID,
					Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: it.Name, Arguments: args}}})
		case domain.ItemFunctionCallResult:
			flush()
			if !called[it.CallID] {
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d is a result for call %q, which the conversation never made", n, it.CallID))
			}
			out = append(out, openai.ChatCompletionMessageParamUnion{OfTool: &openai.ChatCompletionToolMessageParam{
				ToolCallID: it.CallID,
				Content:    openai.ChatCompletionToolMessageParamContentUnion{OfString: param.NewOpt(it.OutputText())}}})
			if parts, ok := it.OutputImages(); ok {
				for _, p := range parts {
					if p.Type == domain.PartInputImage {
						images = append(images, p)
					}
				}
			}
		case domain.ItemReasoning, domain.ItemCompaction, domain.ItemUnknown:
			// not carried by this API
		default:
			return nil, nil, model.Invalid(name, fmt.Sprintf("item %d has type %q, which Chat Completions cannot carry", n, it.Kind()))
		}
	}
	if err := flushImages(); err != nil {
		return nil, nil, err
	}
	flush()
	return lead, out, nil
}

// joinUser is two user contents as one: text joined by a blank line, or
// the parts of both when either carries more than text.
func joinUser(a, b openai.ChatCompletionUserMessageParamContentUnion) openai.ChatCompletionUserMessageParamContentUnion {
	if a.OfString.Valid() && b.OfString.Valid() {
		return openai.ChatCompletionUserMessageParamContentUnion{OfString: param.NewOpt(a.OfString.Value + "\n\n" + b.OfString.Value)}
	}
	parts := func(c openai.ChatCompletionUserMessageParamContentUnion) []openai.ChatCompletionContentPartUnionParam {
		if c.OfString.Valid() {
			return []openai.ChatCompletionContentPartUnionParam{{OfText: &openai.ChatCompletionContentPartTextParam{Text: c.OfString.Value}}}
		}
		return c.OfArrayOfContentParts
	}
	return openai.ChatCompletionUserMessageParamContentUnion{OfArrayOfContentParts: append(append([]openai.ChatCompletionContentPartUnionParam(nil), parts(a)...), parts(b)...)}
}

// userContent is a string when the message is only text, and an array of
// parts when it carries images.
func userContent(c domain.Content) (openai.ChatCompletionUserMessageParamContentUnion, error) {
	var content openai.ChatCompletionUserMessageParamContentUnion
	if c.IsString {
		content.OfString = param.NewOpt(c.Text)
		return content, nil
	}
	plain := true
	for _, p := range c.Parts {
		if p.Type != domain.PartInputText {
			plain = false
		}
	}
	if plain {
		content.OfString = param.NewOpt(c.String())
		return content, nil
	}
	var parts []openai.ChatCompletionContentPartUnionParam
	for _, p := range c.Parts {
		switch p.Type {
		case domain.PartInputText:
			parts = append(parts, openai.ChatCompletionContentPartUnionParam{OfText: &openai.ChatCompletionContentPartTextParam{Text: p.Text}})
		case domain.PartInputImage:
			var url string
			if json.Unmarshal(p.Image, &url) != nil || url == "" {
				return content, model.Invalid(name, "an image part must be a URL or a data URL; file ids are not carried by Chat Completions")
			}
			parts = append(parts, openai.ChatCompletionContentPartUnionParam{OfImageURL: &openai.ChatCompletionContentPartImageParam{
				ImageURL: openai.ChatCompletionContentPartImageImageURLParam{URL: url, Detail: p.Detail}}})
		default:
			return content, model.Invalid(name, fmt.Sprintf("a %q part is not carried by Chat Completions", p.Type))
		}
	}
	content.OfArrayOfContentParts = parts
	return content, nil
}

// ---- transport ------------------------------------------------------------

// Generate implements model.Provider. Tool names go out under their wire
// names and come back under Arbor's (model.WireNamed).
func (p *Provider) Generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return model.WireNamed(name, req, func(req model.Request) iter.Seq2[model.Event, error] {
		return model.Structured(name, req, p.Capabilities(), nil, func(req model.Request) iter.Seq2[model.Event, error] { return p.generate(ctx, req) })
	})
}

func (p *Provider) generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		if p.unusable != nil {
			yield(model.Event{}, p.unusable)
			return
		}
		body, adjusted, err := p.buildRequest(ctx, req)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		resp, err := p.post(ctx, body)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		defer resp.Body.Close()
		acc := &accumulator{known: knownTools(req), cost: model.CostFromHeaders(resp.Header), adjusted: adjusted}
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		if req.Stream {
			p.stream(ctx, resp, acc, yield)
			return
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			yield(model.Event{}, unreadable(ctx, "the reply is not a chat completion", err))
			return
		}
		var out openai.ChatCompletion
		if err := decode(raw, &out); err != nil {
			yield(model.Event{}, unreadable(ctx, "the reply is not a chat completion", err))
			return
		}
		if len(out.Choices) == 0 || !out.Choices[0].JSON.Message.Valid() {
			yield(model.Event{}, model.Malformed(name, "the reply has no choices", nil))
			return
		}
		msg, err := fromMessage(&out.Choices[0].Message)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		acc.add(msg)
		final, err := acc.final(out.ID, out.Model, out.Choices[0].FinishReason, out.Usage)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		yield(model.Event{Type: model.EventDone, Response: final}, nil)
	}
}

// decode reads a JSON object into an SDK type. The SDK's decoder is lenient
// about the shape of what it reads; the document is first required to be
// well-formed JSON and an object.
func decode(raw []byte, into any) error {
	raw = bytes.TrimSpace(raw)
	if !json.Valid(raw) {
		return errors.New("not JSON")
	}
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("not a JSON object")
	}
	return json.Unmarshal(raw, into)
}

// unreadable is a failure to read a 2xx reply: the caller's cancellation
// when the context ended, a malformed reply otherwise.
func unreadable(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return model.Malformed(name, what, err)
}

// post sends the request and returns the 2xx reply with its body unread.
// The SDK is asked for the raw reply rather than a decoded one: the headers
// carry the cost, a stream is read chunk by chunk, and the servers behind
// this API do not all label a JSON body as JSON, which the SDK insists on.
func (p *Provider) post(ctx context.Context, body openai.ChatCompletionNewParams) (*http.Response, error) {
	var (
		resp *http.Response
		sent bool
	)
	_, err := p.service.New(ctx, body,
		option.WithResponseBodyInto(&resp),
		option.WithMiddleware(func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			otel.GetTextMapPropagator().Inject(r.Context(), propagation.HeaderCarrier(r.Header))
			sent = true
			return next(r)
		}))
	var rejected *openai.Error
	switch {
	case errors.As(err, &rejected):
		return nil, refused(rejected.Response)
	case resp != nil && (resp.StatusCode < 200 || resp.StatusCode > 299):
		// A status the SDK does not count as an error, or an error reply it
		// could not read as one.
		return nil, refused(resp)
	case err != nil && !sent:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, model.Invalid(name, "the request cannot be built: "+err.Error())
	case err != nil:
		return nil, model.FromTransport(ctx, name, err)
	}
	return resp, nil
}

// refused classifies a non-2xx reply from its status, headers and body.
func refused(resp *http.Response) *model.Error {
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, model.MaxErrorBody))
	return model.FromStatus(name, resp.StatusCode, resp.Header, string(msg))
}

// stream reads the chunks with the SDK's decoder and chunk type rather than
// its Stream, which would swallow [DONE] and report a chunk it cannot read
// the way it reports a broken connection. The deltas are passed on as they
// arrive; the response is assembled by the accumulator.
func (p *Provider) stream(ctx context.Context, resp *http.Response, acc *accumulator, yield func(model.Event, error) bool) {
	var (
		id, mdl, finish string
		usg             openai.CompletionUsage
		done            bool
		events          = ssestream.NewDecoder(resp)
	)
	for events.Next() {
		data := bytes.TrimSpace(events.Event().Data)
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			done = true
			break
		}
		var chunk openai.ChatCompletionChunk
		if err := decode(data, &chunk); err != nil {
			yield(model.Event{}, model.Malformed(name, "a stream chunk is not a chat completion", err))
			return
		}
		if chunk.ID != "" {
			id = chunk.ID
		}
		if chunk.Model != "" {
			mdl = chunk.Model
		}
		if chunk.JSON.Usage.Valid() {
			usg = chunk.Usage
		}
		shown := false
		for _, c := range chunk.Choices {
			if c.Index != 0 {
				continue
			}
			if c.FinishReason != "" {
				finish = c.FinishReason
			}
			if !c.JSON.Delta.Valid() {
				continue
			}
			delta, err := fromDelta(&c.Delta)
			if err != nil {
				yield(model.Event{}, err)
				return
			}
			visible, reasoning := acc.add(delta)
			if reasoning != "" {
				shown = true
				if !yield(model.Event{Type: model.EventReasoningDelta, Delta: reasoning}, nil) {
					return
				}
			}
			if visible != "" {
				shown = true
				if !yield(model.Event{Type: model.EventTextDelta, Delta: visible}, nil) {
					return
				}
			}
		}
		if !shown && !yield(model.Event{Type: model.EventProgress}, nil) { // a call's argument fragment, a keep-alive chunk
			return
		}
	}
	if err := events.Err(); err != nil {
		yield(model.Event{}, model.FromTransport(ctx, name, err))
		return
	}
	if ctx.Err() != nil {
		yield(model.Event{}, ctx.Err())
		return
	}
	if !done && finish == "" {
		yield(model.Event{}, &model.Error{Provider: name, Class: model.ClassTransient, Message: "the stream ended before the response finished"})
		return
	}
	final, err := acc.final(id, mdl, finish, usg)
	if err != nil {
		yield(model.Event{}, err)
		return
	}
	yield(model.Event{Type: model.EventDone, Response: final}, nil)
}

// ---- response mapping -----------------------------------------------------

// accumulator assembles one assistant turn from a blocking message or from
// streaming deltas: text and reasoning concatenate; tool calls accumulate
// by index (the id and name arrive on the first fragment, the arguments in
// pieces).
type accumulator struct {
	text      strings.Builder
	reasoning strings.Builder
	think     thinkFilter
	trim      bool // a <think> block was removed; newlines leading the text after it are dropped
	calls     map[int]*toolCall
	order     []int
	known     map[string]bool // declared tool names, for recovering text-encoded calls
	cost      *int64
	adjusted  []string // what the request changed on the way out (Response.Adjusted)
}

// add takes a message or a delta and returns what it contributed: the text
// a client may see, and the reasoning.
func (a *accumulator) add(msg *reply) (visible, reasoning string) {
	vis, rsn := a.think.feed(msg.Content)
	if rsn != "" || a.think.inside {
		a.trim = true
	}
	if a.trim && a.text.Len() == 0 {
		vis = strings.TrimLeft(vis, "\n")
	}
	a.text.WriteString(vis)
	reasoning = rsn + msg.Reasoning
	a.reasoning.WriteString(reasoning)
	for i := range msg.ToolCalls {
		tc := msg.ToolCalls[i]
		idx := i
		if tc.Index != nil {
			idx = *tc.Index
		}
		if a.calls == nil {
			a.calls = map[int]*toolCall{}
		}
		cur, ok := a.calls[idx]
		if !ok {
			cur = &toolCall{}
			a.calls[idx] = cur
			a.order = append(a.order, idx)
		}
		if tc.ID != "" {
			cur.ID = tc.ID
		}
		if tc.Name != "" {
			cur.Name = tc.Name
		}
		cur.Arguments += tc.Arguments
	}
	return vis, reasoning
}

// final builds the response: a reasoning item, then the assistant message
// when there is text, then the function calls in index order.
func (a *accumulator) final(id, modelName, finish string, u openai.CompletionUsage) (*model.Response, error) {
	if vis, rsn := a.think.flush(); vis != "" || rsn != "" {
		a.text.WriteString(vis)
		a.reasoning.WriteString(rsn)
	}
	resp := &model.Response{ID: id, Model: modelName, Usage: normalized(u), Finish: finishOf(finish), FinishDetail: finish, CostMicros: a.cost, Adjusted: a.adjusted}
	if s := a.reasoning.String(); strings.TrimSpace(s) != "" {
		resp.Output = append(resp.Output, domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
			RawContent: []domain.Part{{Type: domain.PartReasoningText, Text: s}}})
	}
	text := a.text.String()
	// A model that wrote its tool call as text gets it honored as a call.
	var recovered []recoveredCall
	if len(a.order) == 0 {
		recovered, text = recoverToolCalls(text, a.known)
	}
	if text == "" && len(recovered) == 0 && len(a.order) == 0 && finishOf(finish) != model.FinishContentFilter {
		// An empty assistant message with no tool calls is not a reply to
		// hand the loop (seen on Cloudflare Workers AI reasoning models
		// that spend the whole budget on reasoning): a model failure, not
		// a vacuous turn. A content filter refusal is deliberately empty
		// and already carries its own finish reason; that one is not this
		// failure.
		return nil, model.Malformed(name, "the model returned no content", nil)
	}
	if text != "" {
		resp.Output = append(resp.Output, domain.AssistantText(text))
	}
	for i, rc := range recovered {
		resp.Output = append(resp.Output, domain.FunctionCall(fmt.Sprintf("recovered_%d", i), rc.Name, rc.Arguments))
	}
	sort.Ints(a.order)
	for _, idx := range a.order {
		tc := a.calls[idx]
		if tc.Name == "" {
			return nil, model.Malformed(name, fmt.Sprintf("function call %d has no name", idx), nil)
		}
		args := strings.TrimSpace(tc.Arguments)
		if args == "" {
			args = "{}"
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(args), &obj); err != nil {
			return nil, model.Malformed(name, fmt.Sprintf("the arguments of call %q to %q are not a JSON object", tc.ID, tc.Name), err)
		}
		callID := tc.ID
		if callID == "" {
			callID = fmt.Sprintf("call_%d", idx)
		}
		resp.Output = append(resp.Output, domain.FunctionCall(callID, tc.Name, args))
	}
	return resp, nil
}

// finishOf maps finish_reason. A turn that calls tools is a clean stop.
func finishOf(finish string) model.Finish {
	switch finish {
	case "", "stop", "tool_calls", "function_call":
		return model.FinishStop
	case "length":
		return model.FinishLength
	case "content_filter":
		return model.FinishContentFilter
	}
	return model.FinishOther
}

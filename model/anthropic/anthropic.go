// Package anthropic is the model.Provider over the Anthropic Messages API
// (/v1/messages), reached directly or through a gateway that forwards it.
// It is built on the official SDK (github.com/anthropics/anthropic-sdk-go)
// for its types: requests are the SDK's params, replies and stream events
// are the SDK's.
//
// The SDK's client is constructed hermetically. By default it reads
// credentials, a base URL and extra headers from ANTHROPIC_* environment
// variables and from profile files in the user's configuration directory;
// here an endpoint comes from settings alone (model.Endpoint), and a key
// found in the environment of whoever runs a node must never reach a
// gateway it was not meant for. The client is also told not to retry and
// not to time out: the model gateway retries, and the caller's context
// bounds a call.
//
// Two conventions hold across providers and are relied on here:
//
//   - Every item a provider returns is stamped with
//     providerData.provider, here "anthropic", so what produced an item is
//     known wherever the item travels.
//   - Thinking is returned only to the provider that produced it. A
//     thinking block carries a signature the API verifies, and a redacted
//     one carries data only the API can read; both are provider-bound. A
//     reasoning item goes back as its block when it is stamped
//     "anthropic", and is left out otherwise.
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
	"github.com/anthropics/anthropic-sdk-go/packages/respjson"
	"github.com/anthropics/anthropic-sdk-go/shared/constant"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

const (
	name = "anthropic"

	// unbounded stands in for "no timeout". Given none, the SDK times a
	// blocking call out after ten minutes and refuses one whose max_tokens
	// it expects to take longer.
	unbounded = time.Duration(math.MaxInt64)
)

// Provider speaks the Messages API to one endpoint.
type Provider struct {
	client sdk.Client
	// unusable is why the endpoint's URL cannot be requested; every call
	// reports it.
	unusable error
}

var _ model.Provider = (*Provider)(nil)

// New builds the provider. BaseURL is the API's origin or a gateway's
// prefix for it, e.g. https://api.anthropic.com; requests go to
// {BaseURL}/v1/messages, or to {BaseURL}/messages when BaseURL already ends
// in /v1.
func New(ep model.Endpoint) (*Provider, error) {
	if strings.TrimSpace(ep.BaseURL) == "" {
		return nil, model.Invalid(name, "the endpoint needs a base URL")
	}
	client := ep.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	// The SDK's paths start with v1/.
	base := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	base = strings.TrimSuffix(base, "/v1") + "/"
	_, unusable := url.Parse(base)

	opts := []option.RequestOption{
		// Nothing from the environment or from profile files: see the
		// package comment.
		option.WithoutEnvironmentDefaults(),
		option.WithBaseURL(base),
		option.WithHTTPClient(client),
		option.WithMaxRetries(0),
		option.WithHeader("Accept", "application/json, text/event-stream"),
	}
	if ep.APIKey != "" {
		opts = append(opts, option.WithAPIKey(ep.APIKey))
	}
	// Last, so that they win: a gateway holding the key authenticates its
	// own way.
	for k, v := range ep.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	opts = append(opts, option.WithMiddleware(propagate))
	return &Provider{client: sdk.NewClient(opts...), unusable: unusable}, nil
}

// propagate sends the trace the call belongs to.
func propagate(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	otel.GetTextMapPropagator().Inject(req.Context(), propagation.HeaderCarrier(req.Header))
	return next(req)
}

func (p *Provider) Name() string { return name }

// Capabilities: a typed reply is the API's structured output
// (output_config.format) unless the candidate asks for prompted, or the
// schema is one that output does not take (nativeSchema).
func (p *Provider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true, Reasoning: true, Images: true, Files: true, CacheControl: true, Schema: true}
}

// ---- request mapping ------------------------------------------------------

// block is one content block of a message as sent.
type block = sdk.ContentBlockParamUnion

// buildRequest maps the request, and returns what shape had to change.
func buildRequest(req model.Request) (body sdk.MessageNewParams, adjusted []string, err error) {
	if req.Model == "" {
		return body, nil, model.Invalid(name, "the request names no model")
	}
	body.Model = sdk.Model(req.Model)
	if adjusted, err = shape(&body, req); err != nil {
		return body, nil, err
	}
	switch req.Format {
	case "", model.FormatJSON: // no JSON mode on the Messages API: the instructions ask for it
	case model.FormatSchema:
		// native (model.Structured sent a prompted one on without its
		// format, and one nativeSchema refuses as prompted): the API's
		// structured output, beside the effort a reasoning level set; the
		// schema as written
		f := sdk.JSONOutputFormatParam{}
		f.SetExtraFields(map[string]any{"schema": json.RawMessage(req.Schema.Schema)})
		body.OutputConfig.Format = f
	default:
		return body, nil, model.Invalid(name, fmt.Sprintf("unknown format %q", req.Format))
	}
	switch req.ToolChoice {
	case "":
	case model.ToolChoiceNone:
		none := sdk.NewToolChoiceNoneParam()
		body.ToolChoice = sdk.ToolChoiceUnionParam{OfNone: &none}
	case model.ToolChoiceAuto:
		body.ToolChoice = sdk.ToolChoiceUnionParam{OfAuto: &sdk.ToolChoiceAutoParam{}}
	default:
		return body, nil, model.Invalid(name, fmt.Sprintf("unknown tool_choice %q", req.ToolChoice))
	}
	for _, t := range req.Tools {
		if t.Name == "" {
			return body, nil, model.Invalid(name, "a tool has no name")
		}
		schema := t.Parameters
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		if !json.Valid(schema) {
			return body, nil, model.Invalid(name, fmt.Sprintf("the request cannot be encoded: the parameters of tool %q are not JSON", t.Name))
		}
		// The schema is the caller's document and is sent as it is: the
		// SDK's type for it names only some of JSON Schema.
		tool := sdk.ToolParam{Name: t.Name, InputSchema: param.Override[sdk.ToolInputSchemaParam](schema)}
		if t.Description != "" {
			tool.Description = param.NewOpt(t.Description)
		}
		body.Tools = append(body.Tools, sdk.ToolUnionParam{OfTool: &tool})
	}
	// The provider's own tools follow the agent's, never replacing them.
	for i, raw := range req.ServerTools {
		tool, err := serverTool(raw, req.Model)
		if err != nil {
			return body, nil, model.Invalid(name, fmt.Sprintf("server tool %d: %v", i, err))
		}
		body.Tools = append(body.Tools, tool)
	}
	if s := strings.TrimSpace(req.Instructions); s != "" {
		body.System = append(body.System, textBlock(s, nil))
	}
	if len(req.Items) == 0 {
		return body, nil, model.Invalid(name, "the request has no messages")
	}
	system, msgs, err := messages(req.Items)
	if err != nil {
		return body, nil, err
	}
	body.System = append(body.System, system...)
	if len(msgs) == 0 || msgs[0].Role != sdk.MessageParamRoleUser {
		// The API wants the user's turn first; a history that opens with the
		// assistant's (a boot hook's reply, a window cut at a call) or has
		// nothing but system text gets a minimal one ahead of it (tasks 28a).
		start := sdk.MessageParam{Role: sdk.MessageParamRoleUser, Content: asBlocks([]sdk.TextBlockParam{textBlock(model.ConversationStart, nil)})}
		msgs = append([]sdk.MessageParam{start}, msgs...)
	}
	body.Messages = msgs
	if err := cacheDefault(&body); err != nil {
		return body, nil, err
	}

	// Options are laid over the body last, each replacing a whole
	// top-level field.
	if len(req.Options) > 0 {
		over := make(map[string]any, len(req.Options))
		for k, v := range req.Options {
			if !json.Valid(v) {
				return body, nil, model.Invalid(name, fmt.Sprintf("the request cannot be encoded: option %q is not JSON", k))
			}
			over[k] = v
		}
		body.SetExtraFields(over)
	}
	return body, adjusted, nil
}

func cacheControl(bp *domain.PromptCacheBreakpoint) sdk.CacheControlEphemeralParam {
	if bp == nil {
		return sdk.CacheControlEphemeralParam{}
	}
	return sdk.NewCacheControlEphemeralParam()
}

// maxBreakpoints is the most cache_control marks the API takes in one
// request (tools, system and messages together).
const maxBreakpoints = 4

// cacheDefault marks the prompt's stable prefix for the API's cache when the
// request marks none of its own: the end of the system blocks (the tools
// sit before them; the last tool when there is no system text) and the end
// of the newest message, so the next call of the turn, and the next turn,
// read the conversation so far from the cache. A request that carries its
// own breakpoints keeps them alone; more than the API takes is refused here,
// as the API would. The marks name no TTL: the API's five minutes.
// A prefix below the model's minimum is simply not cached.
func cacheDefault(body *sdk.MessageNewParams) error {
	marked := 0
	for _, t := range body.Tools {
		if cc := t.GetCacheControl(); cc != nil && cc.Type != "" {
			marked++
		}
	}
	for _, b := range body.System {
		if b.CacheControl.Type != "" {
			marked++
		}
	}
	for _, m := range body.Messages {
		for _, b := range m.Content {
			if cc := b.GetCacheControl(); cc != nil && cc.Type != "" {
				marked++
			}
		}
	}
	switch {
	case marked > maxBreakpoints:
		return model.Invalid(name, fmt.Sprintf("the request marks %d prompt cache breakpoints; the API takes at most %d", marked, maxBreakpoints))
	case marked > 0:
		return nil
	}
	if n := len(body.System); n > 0 {
		body.System[n-1].CacheControl = sdk.NewCacheControlEphemeralParam()
	} else if n := len(body.Tools); n > 0 {
		if cc := body.Tools[n-1].GetCacheControl(); cc != nil {
			*cc = sdk.NewCacheControlEphemeralParam()
		}
	}
	if n := len(body.Messages); n > 0 {
		content := body.Messages[n-1].Content
		for i := len(content) - 1; i >= 0; i-- {
			// a thinking block takes no mark; the block before it does
			if cc := content[i].GetCacheControl(); cc != nil {
				*cc = sdk.NewCacheControlEphemeralParam()
				break
			}
		}
	}
	return nil
}

func textBlock(text string, bp *domain.PromptCacheBreakpoint) sdk.TextBlockParam {
	return sdk.TextBlockParam{Text: text, CacheControl: cacheControl(bp)}
}

func isThinking(b block) bool {
	return b.OfThinking != nil || b.OfRedactedThinking != nil
}

// conversation collects blocks into messages of alternating roles:
// consecutive blocks of one role are one message.
type conversation struct {
	msgs []sdk.MessageParam
}

func (c *conversation) add(role sdk.MessageParamRole, blocks ...block) {
	if len(blocks) == 0 {
		return
	}
	if n := len(c.msgs); n > 0 && c.msgs[n-1].Role == role {
		c.msgs[n-1].Content = append(c.msgs[n-1].Content, blocks...)
		return
	}
	c.msgs = append(c.msgs, sdk.MessageParam{Role: role, Content: blocks})
}

// think adds a thinking block to the assistant's turn, ahead of the text
// and the calls already in it and after the thinking already there.
func (c *conversation) think(b block) {
	n := len(c.msgs)
	if n == 0 || c.msgs[n-1].Role != sdk.MessageParamRoleAssistant {
		c.add(sdk.MessageParamRoleAssistant, b)
		return
	}
	content := c.msgs[n-1].Content
	at := 0
	for at < len(content) && isThinking(content[at]) {
		at++
	}
	content = append(content, block{})
	copy(content[at+1:], content[at:])
	content[at] = b
	c.msgs[n-1].Content = content
}

// messages maps items to the system blocks and the messages. System items
// that open the history are system blocks; a system item after the
// conversation has begun (the dynamic tail, model.md §9) is text of the
// user's turn at its place, so the system prompt, which the prompt cache
// keys on ahead of the messages, never changes under the conversation
// (tasks 30b). An assistant message, its thinking and the function calls
// that follow it are one assistant message; results are tool_result blocks
// of a user message, which the user's next text joins. Compaction and
// unknown items, and reasoning this API did not produce, are
// provider-opaque and are not sent.
func messages(items []domain.Item) (system []sdk.TextBlockParam, msgs []sdk.MessageParam, err error) {
	var conv conversation
	called := map[string]bool{}
	begun := false
	for n, it := range items {
		if model.ForeignKept(it, name) {
			continue // another provider's own item: only it can carry it back
		}
		switch it.Kind() {
		case domain.ItemCompaction, domain.ItemUnknown, domain.ItemReasoning:
		case domain.ItemMessage:
			begun = begun || it.Role != domain.RoleSystem
		default:
			begun = true
		}
		switch it.Kind() {
		case domain.ItemMessage:
			switch it.Role {
			case domain.RoleSystem:
				if !begun {
					system = append(system, textBlocks(it.Content)...)
					continue
				}
				conv.add(sdk.MessageParamRoleUser, asBlocks(textBlocks(it.Content))...)
			case domain.RoleUser:
				blocks, err := userBlocks(n, it.Content)
				if err != nil {
					return nil, nil, err
				}
				conv.add(sdk.MessageParamRoleUser, blocks...)
			case domain.RoleAssistant:
				if cited := citedBlocks(it); cited != nil {
					conv.add(sdk.MessageParamRoleAssistant, cited...)
					continue
				}
				conv.add(sdk.MessageParamRoleAssistant, asBlocks(textBlocks(it.Content))...)
			default:
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d has role %q", n, it.Role))
			}
		case domain.ItemFunctionCall:
			if it.CallID == "" || it.Name == "" {
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d is a function call without a call id or a name", n))
			}
			input, err := object(it.Arguments)
			if err != nil {
				return nil, nil, model.Invalid(name, fmt.Sprintf("the arguments of call %q in item %d are not a JSON object", it.CallID, n))
			}
			called[it.CallID] = true
			conv.add(sdk.MessageParamRoleAssistant, block{OfToolUse: &sdk.ToolUseBlockParam{
				ID: it.CallID, Name: it.Name, Input: json.RawMessage(input)}})
		case domain.ItemFunctionCallResult:
			if !called[it.CallID] {
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d is a result for call %q, which the conversation never made", n, it.CallID))
			}
			// The output is sent as the string it is; the SDK's type has
			// only the form that is a list of blocks, which cannot carry an
			// empty output.
			result := sdk.ToolResultBlockParam{ToolUseID: it.CallID}
			if parts, ok := it.OutputImages(); ok {
				// a result that carries an image: its blocks, the text and the image
				for _, p := range parts {
					switch p.Type {
					case domain.PartInputText:
						if p.Text != "" {
							result.Content = append(result.Content, sdk.ToolResultBlockParamContentUnion{OfText: &sdk.TextBlockParam{Text: p.Text}})
						}
					case domain.PartInputImage:
						src, err := sourceOf(p.Image)
						if err != nil {
							return nil, nil, model.Invalid(name, fmt.Sprintf("item %d has an image that %s", n, err))
						}
						result.Content = append(result.Content, sdk.ToolResultBlockParamContentUnion{OfImage: &sdk.ImageBlockParam{Source: src.image()}})
					}
				}
			} else {
				result.SetExtraFields(map[string]any{"content": it.OutputText()})
			}
			conv.add(sdk.MessageParamRoleUser, block{OfToolResult: &result})
		case domain.ItemReasoning:
			if b, ok := thinkingBlock(it); ok {
				conv.think(b)
			}
		case domain.ItemCompaction, domain.ItemUnknown:
			// not carried by this API
		default:
			// a block the API ran itself (a server tool's use and its
			// result), kept whole: back as it came, at its place, since the
			// API verifies it
			raw, ok := keptBlock(it)
			if !ok {
				return nil, nil, model.Invalid(name, fmt.Sprintf("item %d has type %q, which the Messages API cannot carry", n, it.Kind()))
			}
			conv.add(sdk.MessageParamRoleAssistant, param.Override[block](raw))
		}
	}
	return system, withoutThinkingOnlyTurns(conv.msgs), nil
}

// withoutThinkingOnlyTurns leaves out an assistant message that is thinking
// alone, which the API refuses ("The final block in an assistant message
// cannot be `thinking`"): what an empty completion journals, a model the
// output limit cut while it thought. think puts thinking ahead of a turn's
// text and calls, so no other assistant message ends in it. The messages
// either side of one left out, both the user's, are joined.
func withoutThinkingOnlyTurns(msgs []sdk.MessageParam) []sdk.MessageParam {
	var conv conversation
	for _, m := range msgs {
		if m.Role == sdk.MessageParamRoleAssistant && len(m.Content) > 0 && slices.IndexFunc(m.Content, func(b block) bool { return !isThinking(b) }) < 0 {
			continue
		}
		conv.add(m.Role, m.Content...)
	}
	return conv.msgs
}

// object is a JSON document that must be an object, compacted; nothing at
// all is the empty object.
func object(doc string) (string, error) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return "{}", nil
	}
	if doc[0] != '{' {
		return "", fmt.Errorf("not an object: %.40s", doc)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(doc)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// textBlocks are the text of a system or an assistant message: one block
// for string content, one per part that has text otherwise. The API
// refuses empty text blocks, so they are left out.
func textBlocks(c domain.Content) []sdk.TextBlockParam {
	if c.IsString {
		if c.Text == "" {
			return nil
		}
		return []sdk.TextBlockParam{textBlock(c.Text, nil)}
	}
	var out []sdk.TextBlockParam
	for _, p := range c.Parts {
		text := p.Text
		if text == "" {
			text = p.Refusal
		}
		if text != "" {
			out = append(out, textBlock(text, p.PromptCacheBreakpoint))
		}
	}
	return out
}

func asBlocks(texts []sdk.TextBlockParam) []block {
	out := make([]block, len(texts))
	for i := range texts {
		out[i] = block{OfText: &texts[i]}
	}
	return out
}

func userBlocks(n int, c domain.Content) ([]block, error) {
	if c.IsString {
		return asBlocks(textBlocks(c)), nil
	}
	var out []block
	for _, p := range c.Parts {
		switch p.Type {
		case domain.PartInputText:
			if p.Text != "" {
				out = append(out, asBlocks([]sdk.TextBlockParam{textBlock(p.Text, p.PromptCacheBreakpoint)})...)
			}
		case domain.PartInputImage:
			src, err := sourceOf(p.Image)
			if err != nil {
				return nil, model.Invalid(name, fmt.Sprintf("item %d has an %s part that %s", n, p.Type, err))
			}
			out = append(out, block{OfImage: &sdk.ImageBlockParam{Source: src.image(), CacheControl: cacheControl(p.PromptCacheBreakpoint)}})
		case domain.PartInputFile:
			src, err := sourceOf(p.File)
			if err != nil {
				return nil, model.Invalid(name, fmt.Sprintf("item %d has an %s part that %s", n, p.Type, err))
			}
			out = append(out, block{OfDocument: &sdk.DocumentBlockParam{Source: src.document(), CacheControl: cacheControl(p.PromptCacheBreakpoint)}})
		default:
			return nil, model.Invalid(name, fmt.Sprintf("item %d has a %q part, which the Messages API cannot carry", n, p.Type))
		}
	}
	return out, nil
}

// source is where an image or a file is: exactly one of a URL, an uploaded
// file's id, or base64 data with its media type.
type source struct {
	url, fileID, media, data string
}

// sourceOf reads an image or a file reference: an http(s) URL, a base64
// data URL, or an object naming an uploaded file by id or a URL.
func sourceOf(ref json.RawMessage) (source, error) {
	var url string
	if json.Unmarshal(ref, &url) != nil {
		var obj struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		if json.Unmarshal(ref, &obj) != nil || (obj.ID == "" && obj.URL == "") {
			return source{}, fmt.Errorf("is not a URL, a data URL, or a file id")
		}
		if obj.ID != "" {
			return source{fileID: obj.ID}, nil
		}
		url = obj.URL
	}
	switch {
	case strings.HasPrefix(url, "http://"), strings.HasPrefix(url, "https://"):
		return source{url: url}, nil
	case strings.HasPrefix(url, "data:"):
		head, data, ok := strings.Cut(strings.TrimPrefix(url, "data:"), ",")
		media, encoded := strings.CutSuffix(head, ";base64")
		if !ok || !encoded || media == "" || data == "" {
			return source{}, fmt.Errorf("is a data URL without a media type or base64 data")
		}
		return source{media: media, data: data}, nil
	}
	return source{}, fmt.Errorf("is not a URL, a data URL, or a file id")
}

func (s source) image() sdk.ImageBlockParamSourceUnion {
	switch {
	case s.url != "":
		return sdk.ImageBlockParamSourceUnion{OfURL: &sdk.URLImageSourceParam{URL: s.url}}
	case s.fileID != "":
		return sdk.ImageBlockParamSourceUnion{OfFile: &sdk.FileImageSourceParam{FileID: s.fileID}}
	}
	return sdk.ImageBlockParamSourceUnion{OfBase64: &sdk.Base64ImageSourceParam{
		MediaType: sdk.Base64ImageSourceMediaType(s.media), Data: s.data}}
}

func (s source) document() sdk.DocumentBlockParamSourceUnion {
	switch {
	case s.url != "":
		return sdk.DocumentBlockParamSourceUnion{OfURL: &sdk.URLPDFSourceParam{URL: s.url}}
	case s.fileID != "":
		return sdk.DocumentBlockParamSourceUnion{OfFile: &sdk.FileDocumentSourceParam{FileID: s.fileID}}
	}
	// The media type is sent as the data URL states it; the API decides
	// what it accepts.
	return sdk.DocumentBlockParamSourceUnion{OfBase64: &sdk.Base64PDFSourceParam{
		MediaType: constant.ApplicationPDF(s.media), Data: s.data}}
}

// stamp is the providerData of what this provider returns.
type stamp struct {
	Provider string `json:"provider"`
	// Model is the model that produced the item. A thinking block is bound
	// to it: another model ignores the block.
	Model     string `json:"model,omitempty"`
	Type      string `json:"type,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
	// Raw is a block the API ran itself, whole (a server tool's use or
	// its result), and TextBlocks the text blocks of a message that carry
	// citations, whole (domain.Part has no field for a citation): both go
	// back unchanged.
	Raw        json.RawMessage   `json:"raw,omitempty"`
	TextBlocks []json.RawMessage `json:"text_blocks,omitempty"`
}

func (s stamp) raw() json.RawMessage {
	s.Provider = name
	raw, _ := json.Marshal(s)
	return raw
}

// thinkingBlock is the block a reasoning item came from; there is none
// when this API did not produce the item.
func thinkingBlock(it domain.Item) (block, bool) {
	var s stamp
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil || s.Provider != name {
		return block{}, false
	}
	switch s.Type {
	case "thinking":
		var text strings.Builder
		for _, p := range it.RawContent {
			text.WriteString(p.Text)
		}
		return block{OfThinking: &sdk.ThinkingBlockParam{Thinking: text.String(), Signature: s.Signature}}, true
	case "redacted_thinking":
		return block{OfRedactedThinking: &sdk.RedactedThinkingBlockParam{Data: s.Data}}, true
	}
	return block{}, false
}

// ---- transport ------------------------------------------------------------

// Generate implements model.Provider. Tool names go out under their wire
// names and come back under Arbor's (model.WireNamed).
func (p *Provider) Generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return model.WireNamed(name, req, func(req model.Request) iter.Seq2[model.Event, error] {
		return model.Structured(name, req, p.Capabilities(), nativeSchema, func(req model.Request) iter.Seq2[model.Event, error] { return p.generate(ctx, req) })
	})
}

func (p *Provider) generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		body, adjusted, err := buildRequest(req)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		if p.unusable != nil {
			yield(model.Event{}, model.Invalid(name, "the endpoint URL is not usable: "+p.unusable.Error()))
			return
		}
		acc := &accumulator{adjusted: adjusted}
		if req.Stream {
			p.stream(ctx, body, acc, yield)
			return
		}

		var reply *http.Response
		msg, err := p.client.Messages.New(ctx, body, option.WithResponseInto(&reply),
			option.WithRequestTimeout(unbounded), option.WithHeaderDel("X-Stainless-Timeout"))
		if !answered(reply) {
			yield(model.Event{}, unanswered(ctx, reply, err))
			return
		}
		acc.cost = model.CostFromHeaders(reply.Header)
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		if err != nil {
			yield(model.Event{}, unreadable(ctx, "the reply is not a message", err))
			return
		}
		if e, ok := reported(msg.JSON.ExtraFields["error"].Raw()); ok {
			yield(model.Event{}, e)
			return
		}
		if msg.Type != "message" && msg.Role == "" {
			yield(model.Event{}, model.Malformed(name, "the reply is not a message", nil))
			return
		}
		acc.start(*msg)
		for i, b := range msg.Content {
			acc.open(int64(i), b)
		}
		acc.finish = string(msg.StopReason)
		final, err := acc.final()
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		yield(model.Event{Type: model.EventDone, Response: final}, nil)
	}
}

// answered reports whether the API accepted the request: a 2xx arrived.
func answered(reply *http.Response) bool {
	return reply != nil && reply.StatusCode >= 200 && reply.StatusCode <= 299
}

// unanswered classifies a call the API did not accept: by the status it
// answered with, or as a failure to reach it.
func unanswered(ctx context.Context, reply *http.Response, err error) error {
	var refused *sdk.Error
	if errors.As(err, &refused) {
		var header http.Header
		if refused.Response != nil {
			header = refused.Response.Header
		}
		return refined(model.FromStatus(name, refused.StatusCode, header, bounded(refused.RawJSON())))
	}
	if reply != nil && ctx.Err() == nil {
		// A status the SDK does not count as an error, or an error body it
		// could not take in.
		var body bytes.Buffer
		if reply.Body != nil {
			_, _ = body.ReadFrom(http.MaxBytesReader(nil, reply.Body, model.MaxErrorBody))
		}
		return refined(model.FromStatus(name, reply.StatusCode, reply.Header, body.String()))
	}
	return model.FromTransport(ctx, name, err)
}

func bounded(body string) string {
	if len(body) > model.MaxErrorBody {
		return body[:model.MaxErrorBody]
	}
	return body
}

// unreadable is a failure to read a 2xx reply: the caller's cancellation
// when the context ended, a malformed reply otherwise.
func unreadable(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return model.Malformed(name, what, err)
}

// refined recognizes the API's own wording for output it withheld, which
// the shared classifier reads as an invalid request.
func refined(e *model.Error) *model.Error {
	if e.Class == model.ClassInvalid && strings.Contains(strings.ToLower(e.Message), "content filtering policy") {
		e.Class = model.ClassContentFilter
	}
	return e
}

// reported reads an error the API reported inside a 2xx reply, as the
// error object itself or as the event holding it; ok is false when raw is
// neither.
func reported(raw string) (e *model.Error, ok bool) {
	var doc struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if raw == "" || raw == "null" || json.Unmarshal([]byte(raw), &doc) != nil {
		return nil, false
	}
	if doc.Error != nil {
		return failure(doc.Error.Type, doc.Error.Message), true
	}
	return failure(doc.Type, doc.Message), true
}

// failure classifies an error the API reported inside a 2xx reply, where
// its error type stands in for the status.
func failure(kind, message string) *model.Error {
	out := &model.Error{Provider: name, Message: strings.TrimSpace(kind + ": " + message), Code: kind, Reason: strings.TrimSpace(message)}
	switch sdk.ErrorType(kind) {
	case sdk.ErrorTypeOverloadedError, sdk.ErrorTypeAPIError, sdk.ErrorTypeTimeoutError:
		out.Class = model.ClassTransient
	case sdk.ErrorTypeRateLimitError:
		out.Class = model.ClassRateLimited
	case sdk.ErrorTypeAuthenticationError, sdk.ErrorTypePermissionError:
		out.Class = model.ClassAuth
	default:
		// The wording tells a conversation that does not fit, or output
		// that was withheld, from a request that is wrong.
		out.Class = refined(model.FromStatus(name, http.StatusBadRequest, nil, message)).Class
	}
	return out
}

func (p *Provider) stream(ctx context.Context, body sdk.MessageNewParams, acc *accumulator, yield func(model.Event, error) bool) {
	var reply *http.Response
	events := p.client.Messages.NewStreaming(ctx, body, option.WithResponseInto(&reply))
	defer events.Close()
	if !answered(reply) {
		yield(model.Event{}, unanswered(ctx, reply, events.Err()))
		return
	}
	acc.cost = model.CostFromHeaders(reply.Header)
	if !yield(model.Event{Type: model.EventStarted}, nil) {
		return
	}
	done := false
	for !done && events.Next() {
		ev := events.Current()
		if misread(ev.JSON.Index) {
			yield(model.Event{}, model.Malformed(name, "a stream event is not what the API sends: "+bounded(ev.RawJSON()), nil))
			return
		}
		shown := false
		switch ev.Type {
		case "message_start":
			acc.start(ev.Message)
		case "content_block_start":
			var opened sdk.ContentBlockUnion
			if err := opened.UnmarshalJSON([]byte(ev.ContentBlock.RawJSON())); err != nil {
				yield(model.Event{}, model.Malformed(name, "a stream event is not a content block", err))
				return
			}
			acc.open(ev.Index, opened)
		case "content_block_delta":
			kind, text := acc.add(ev.Index, ev.Delta)
			if text != "" {
				shown = true
				if !yield(model.Event{Type: kind, Delta: text}, nil) {
					return
				}
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				acc.finish = string(ev.Delta.StopReason)
			}
			acc.restate(ev.Usage)
		case "message_stop":
			done = true
		}
		// content_block_stop and events added since carry nothing the
		// response needs.
		if !shown && !done && !yield(model.Event{Type: model.EventProgress}, nil) { // a call's argument fragment, a ping
			return
		}
	}
	if err := events.Err(); err != nil && !done {
		yield(model.Event{}, broken(ctx, err))
		return
	}
	if ctx.Err() != nil {
		yield(model.Event{}, ctx.Err())
		return
	}
	if !done {
		yield(model.Event{}, &model.Error{Provider: name, Class: model.ClassTransient, Message: "the stream ended before the response finished"})
		return
	}
	final, err := acc.final()
	if err != nil {
		yield(model.Event{}, err)
		return
	}
	yield(model.Event{Type: model.EventDone, Response: final}, nil)
}

// broken classifies what ended a stream early: an error event, an event
// that cannot be read, or the connection.
func broken(ctx context.Context, err error) error {
	var event *sdk.Error
	if errors.As(err, &event) {
		if e, ok := reported(event.RawJSON()); ok {
			return e
		}
		return failure("", bounded(event.RawJSON()))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return model.Malformed(name, "a stream event is not JSON", err)
	}
	return model.FromTransport(ctx, name, err)
}

// misread reports a field that arrived as something its type cannot hold.
// The SDK reads past such a field and leaves it zero, which would put a
// delta into the wrong block.
func misread(f respjson.Field) bool {
	return f.Raw() != "" && f.Raw() != respjson.Null && !f.Valid()
}

// ---- response mapping -----------------------------------------------------

// accumulator assembles one assistant turn from a blocking message or from
// stream events: blocks are kept by index, and each grows from its deltas
// (text, thinking and its signature, and a tool's input as JSON fragments).
// The SDK's own accumulator is not used: it replaces a tool input that is
// not JSON with an empty object, and a call must never run on arguments the
// model did not give.
type accumulator struct {
	id, model string
	finish    string
	usage     domain.Usage
	blocks    map[int64]*building
	cost      *int64
	adjusted  []string
}

// building is one content block being assembled.
type building struct {
	kind                             string
	id, name, data                   string
	text, thinking, signature, input strings.Builder
	whole                            string // the input a block arrived with
	raw                              string // the block as it arrived (a stream's has no text or input yet)
	citations                        []json.RawMessage
}

// start takes the message's identity and its usage. input_tokens already
// excludes cache reads and writes; thinking tokens are counted in the
// output and not reported apart from it.
func (a *accumulator) start(msg sdk.Message) {
	a.id, a.model = msg.ID, string(msg.Model)
	a.usage = domain.Usage{
		Input:      msg.Usage.InputTokens,
		Output:     msg.Usage.OutputTokens,
		CacheRead:  msg.Usage.CacheReadInputTokens,
		CacheWrite: msg.Usage.CacheCreationInputTokens,
	}
	a.takeServerTools(msg.Usage.ServerToolUse)
}

// takeServerTools sets the counts of the provider's own tools' uses from
// usage.server_tool_use, by the tool's versionless name. A count the API
// leaves out, or reports as 0, is not recorded; what is already recorded
// stays when the API says nothing of a tool.
func (a *accumulator) takeServerTools(u sdk.ServerToolUsage) {
	for name, f := range map[string]struct {
		valid bool
		n     int64
	}{
		"web_search": {u.JSON.WebSearchRequests.Valid(), u.WebSearchRequests},
		"web_fetch":  {u.JSON.WebFetchRequests.Valid(), u.WebFetchRequests},
	} {
		if !f.valid || f.n <= 0 {
			continue
		}
		if a.usage.ServerTools == nil {
			a.usage.ServerTools = map[string]int64{}
		}
		a.usage.ServerTools[name] = f.n
	}
}

// restate takes the counts a stream's end reports: cumulative ones, of
// whichever fields the API chooses to restate.
func (a *accumulator) restate(u sdk.MessageDeltaUsage) {
	if u.JSON.InputTokens.Valid() {
		a.usage.Input = u.InputTokens
	}
	if u.JSON.OutputTokens.Valid() {
		a.usage.Output = u.OutputTokens
	}
	if u.JSON.CacheReadInputTokens.Valid() {
		a.usage.CacheRead = u.CacheReadInputTokens
	}
	if u.JSON.CacheCreationInputTokens.Valid() {
		a.usage.CacheWrite = u.CacheCreationInputTokens
	}
	a.takeServerTools(u.ServerToolUse)
}

func (a *accumulator) at(index int64) *building {
	if a.blocks == nil {
		a.blocks = map[int64]*building{}
	}
	b, ok := a.blocks[index]
	if !ok {
		b = &building{}
		a.blocks[index] = b
	}
	return b
}

func (a *accumulator) open(index int64, cb sdk.ContentBlockUnion) {
	b := a.at(index)
	b.kind, b.id, b.name, b.data, b.whole = cb.Type, cb.ID, cb.Name, cb.Data, cb.JSON.Input.Raw()
	b.raw = cb.RawJSON()
	var cites []json.RawMessage
	if json.Unmarshal([]byte(cb.JSON.Citations.Raw()), &cites) == nil {
		b.citations = cites
	}
	b.text.WriteString(cb.Text)
	b.thinking.WriteString(cb.Thinking)
	b.signature.WriteString(cb.Signature)
}

// add takes a delta and returns what a client may be shown of it.
func (a *accumulator) add(index int64, d sdk.MessageStreamEventUnionDelta) (model.EventType, string) {
	b := a.at(index)
	switch d.Type {
	case "text_delta":
		b.text.WriteString(d.Text)
		return model.EventTextDelta, d.Text
	case "thinking_delta":
		b.thinking.WriteString(d.Thinking)
		return model.EventReasoningDelta, d.Thinking
	case "signature_delta":
		b.signature.WriteString(d.Signature)
	case "input_json_delta":
		b.input.WriteString(d.PartialJSON)
	case "citations_delta":
		if c := d.JSON.Citation.Raw(); c != "" {
			b.citations = append(b.citations, json.RawMessage(c))
		}
	}
	return "", ""
}

// final builds the response, each block in its order: the reasoning items,
// the assistant's text as messages, the blocks the API ran itself (a server
// tool's use and its result) as items of their own type, kept whole, and
// the function calls last. Text is one message until a server block
// intervenes; the text after it is the next message, so the order the API
// verifies is the order sent back. A text block that carries citations
// keeps them (textPart).
func (a *accumulator) final() (*model.Response, error) {
	resp := &model.Response{ID: a.id, Model: a.model, Usage: a.usage,
		Finish: finishOf(a.finish), FinishDetail: a.finish, CostMicros: a.cost, Adjusted: a.adjusted}
	order := make([]int64, 0, len(a.blocks))
	for index := range a.blocks {
		order = append(order, index)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	var (
		texts []textPart
		calls []domain.Item
	)
	flush := func() {
		if msg, ok := a.message(texts); ok {
			resp.Output = append(resp.Output, msg)
		}
		texts = nil
	}
	for _, index := range order {
		b := a.blocks[index]
		switch {
		case b.kind == "thinking":
			resp.Output = append(resp.Output, domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
				RawContent:   []domain.Part{{Type: domain.PartReasoningText, Text: b.thinking.String()}},
				ProviderData: stamp{Model: a.model, Type: "thinking", Signature: b.signature.String()}.raw()})
		case b.kind == "redacted_thinking":
			resp.Output = append(resp.Output, domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
				ProviderData: stamp{Model: a.model, Type: "redacted_thinking", Data: b.data}.raw()})
		case b.kind == "text":
			part := textPart{text: b.text.String()}
			if len(b.citations) > 0 {
				part.citations, _ = json.Marshal(b.citations)
			}
			texts = append(texts, part)
		case keptType(b.kind):
			raw, err := b.block()
			if err != nil {
				return nil, model.Malformed(name, fmt.Sprintf("the %s block %d is not a JSON object", b.kind, index), err)
			}
			flush()
			resp.Output = append(resp.Output, domain.Item{Type: domain.ItemType(b.kind), ID: b.id,
				ProviderData: stamp{Model: a.model, Raw: raw}.raw()})
		case b.kind == "tool_use":
			if b.name == "" {
				return nil, model.Malformed(name, fmt.Sprintf("function call %d has no name", index), nil)
			}
			// A stream opens the block with an empty input and sends the
			// real one in fragments.
			input := b.input.String()
			if strings.TrimSpace(input) == "" {
				input = b.whole
			}
			args, err := object(input)
			if err != nil {
				return nil, model.Malformed(name, fmt.Sprintf("the input of call %q to %q is not a JSON object", b.id, b.name), err)
			}
			callID := b.id
			if callID == "" {
				callID = fmt.Sprintf("call_%d", index)
			}
			call := domain.FunctionCall(callID, b.name, args)
			call.ProviderData = stamp{Model: a.model}.raw()
			calls = append(calls, call)
		}
	}
	flush()
	resp.Output = append(resp.Output, calls...)
	return resp, nil
}

// textPart is one text block of a turn: its text and its citations as the
// API gave them (a JSON array; none when it gave none).
type textPart struct {
	text      string
	citations json.RawMessage
}

// message is the assistant message of the text blocks between two server
// blocks: their text as one part, as ever. domain.Part has no field for a
// citation, so when a block carries them the text blocks go whole in the
// item's providerData (stamp.TextBlocks), which goes back in place of the
// text; the item's text is still the reader's. ok is false when there is no
// text.
func (a *accumulator) message(texts []textPart) (domain.Item, bool) {
	cited := false
	var joined strings.Builder
	for _, t := range texts {
		joined.WriteString(t.text)
		cited = cited || len(t.citations) > 0
	}
	if joined.Len() == 0 {
		return domain.Item{}, false
	}
	msg := domain.AssistantText(joined.String())
	st := stamp{Model: a.model}
	if cited {
		for _, t := range texts {
			if t.text == "" {
				continue
			}
			block := map[string]any{"type": "text", "text": t.text}
			if len(t.citations) > 0 {
				block["citations"] = t.citations
			}
			raw, _ := json.Marshal(block)
			st.TextBlocks = append(st.TextBlocks, raw)
		}
	}
	msg.ProviderData = st.raw()
	return msg, true
}

// keptType reports whether a content block is one the API ran itself, which
// is kept whole as an item of its own type: a server tool's use, and the
// result of one (web_search_tool_result, web_fetch_tool_result, and the
// provider's others).
func keptType(kind string) bool {
	return kind == "server_tool_use" || (strings.HasSuffix(kind, "_tool_result") && kind != "tool_result")
}

// block is the block as the API sent it, whole. A streamed server_tool_use
// opens with an empty input that arrives as fragments, so the assembled
// input is put in its place.
func (b *building) block() (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(b.raw), &fields); err != nil {
		return nil, err
	}
	if in := strings.TrimSpace(b.input.String()); in != "" {
		if !json.Valid([]byte(in)) {
			return nil, fmt.Errorf("the input is not JSON: %.40s", in)
		}
		fields["input"] = json.RawMessage(in)
	}
	return json.Marshal(fields)
}

// keptBlock is the block a kept item came from, whole; none when this API
// did not produce the item.
func keptBlock(it domain.Item) (json.RawMessage, bool) {
	var s stamp
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil || s.Provider != name || len(s.Raw) == 0 {
		return nil, false
	}
	return s.Raw, true
}

// citedBlocks is the text blocks, with their citations, an assistant
// message came from; none when it carries none or its text is no longer
// theirs (it was edited since: the text then goes as the item has it).
func citedBlocks(it domain.Item) []block {
	var s stamp
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil || s.Provider != name || len(s.TextBlocks) == 0 {
		return nil
	}
	var joined strings.Builder
	out := make([]block, 0, len(s.TextBlocks))
	for _, raw := range s.TextBlocks {
		var tb struct {
			Text      string          `json:"text"`
			Citations json.RawMessage `json:"citations"`
		}
		if json.Unmarshal(raw, &tb) != nil || tb.Text == "" {
			return nil
		}
		joined.WriteString(tb.Text)
		// a typed block, so that the cache mark can land on it
		text := textBlock(tb.Text, nil)
		if len(tb.Citations) > 0 {
			text.SetExtraFields(map[string]any{"citations": tb.Citations})
		}
		out = append(out, block{OfText: &text})
	}
	if joined.String() != it.Content.String() {
		return nil
	}
	return out
}

// finishOf maps stop_reason. A turn that calls tools is a clean stop; one a
// server tool paused is not (model.FinishPause).
func finishOf(reason string) model.Finish {
	switch sdk.StopReason(reason) {
	case sdk.StopReasonEndTurn, sdk.StopReasonToolUse, sdk.StopReasonStopSequence:
		return model.FinishStop
	case sdk.StopReasonPauseTurn:
		return model.FinishPause
	case sdk.StopReasonMaxTokens:
		return model.FinishLength
	case sdk.StopReasonRefusal:
		return model.FinishContentFilter
	}
	return model.FinishOther
}

// ---- the provider's own tools ---------------------------------------------

// serverToolVersions is every versionless server tool type and the version
// the API takes for it, by model: current for the models in
// currentServerToolModels (dynamic filtering), basic for every other, Haiku
// included. A later version is one line here. A type that names its version
// goes as written, and one this table does not know goes as written too.
var serverToolVersions = map[string]struct{ current, basic string }{
	"web_search": {current: "web_search_20260209", basic: "web_search_20250305"},
	"web_fetch":  {current: "web_fetch_20260209", basic: "web_fetch_20250910"},
}

// currentServerToolModels are the models that take the current versions,
// whole ids (a version-dated or vendor-prefixed spelling of one is read as
// it: serverToolModelID); claude-opus-4-5 and claude-sonnet-4-5 are not
// among them.
var currentServerToolModels = map[string]bool{
	"claude-opus-5-5": true, "claude-opus-5": true, "claude-opus-4-8": true, "claude-opus-4-7": true, "claude-opus-4-6": true,
	"claude-sonnet-5-5": true, "claude-sonnet-5": true, "claude-sonnet-4-6": true,
}

// currentServerToolFamily is the Fable and Mythos 5.x ids: claude-fable-5,
// claude-fable-5-<n>, claude-mythos-5, claude-mythos-5-<n>.
var currentServerToolFamily = regexp.MustCompile(`^claude-(fable|mythos)-5(-[0-9]+)?$`)

var datedSuffix = regexp.MustCompile(`-[0-9]{8}$`)

// serverToolModelID is the model id the version table is read with: a
// gateway's leading <vendor>/ and a trailing -YYYYMMDD date taken off, and
// nothing else (a prefix of an id is never the id).
func serverToolModelID(id string) string {
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
	}
	return datedSuffix.ReplaceAllString(id, "")
}

// serverToolType is the type to send for a tool declared with typ, for the
// model: the versioned type of the table, or typ as written.
func serverToolType(typ, modelID string) string {
	v, ok := serverToolVersions[typ]
	if !ok {
		return typ
	}
	id := serverToolModelID(modelID)
	if currentServerToolModels[id] || currentServerToolFamily.MatchString(id) {
		return v.current
	}
	return v.basic
}

// serverTool is one server tool object as a tool of the request: every
// field as written, the type versioned for the model.
func serverTool(raw json.RawMessage, modelID string) (sdk.ToolUnionParam, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return sdk.ToolUnionParam{}, errors.New("is not a JSON object")
	}
	var typ string
	if json.Unmarshal(fields["type"], &typ) != nil || typ == "" {
		return sdk.ToolUnionParam{}, errors.New("has no type")
	}
	fields["type"], _ = json.Marshal(serverToolType(typ, modelID))
	if _, named := fields["name"]; !named {
		// the API requires the tool's name beside its versioned type
		// (web_search, web_fetch): the type without its version
		fields["name"], _ = json.Marshal(domain.ServerToolName(typ))
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return sdk.ToolUnionParam{}, err
	}
	return param.Override[sdk.ToolUnionParam](json.RawMessage(out)), nil
}

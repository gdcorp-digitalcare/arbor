// Package responses is the model.Provider over the OpenAI Responses API
// (/responses): OpenAI's own models, and the servers and gateways that
// implement it (Ollama, LiteLLM). It is built on the official OpenAI Go SDK
// (github.com/openai/openai-go/v3) for its request, response and stream
// event types.
//
// The client is constructed hermetically. The SDK's client constructor reads
// OPENAI_API_KEY, OPENAI_BASE_URL, OPENAI_ORG_ID, OPENAI_PROJECT_ID and
// OPENAI_CUSTOM_HEADERS from the environment; in Arbor an endpoint and its
// credentials come from settings alone, and a key meant for one endpoint
// must never reach another. So the provider never calls that constructor:
// it builds the SDK's response service directly from options derived from
// the model.Endpoint, a path that reads nothing from the environment. The
// SDK's retries are turned off (the gateway retries) and no timeout is set
// (the context bounds the call).
//
// Every call is stateless (store: false) and asks for the encrypted
// reasoning, so a conversation can be replayed from the journal alone.
//
// Two conventions tie an item to the provider that produced it:
//
//   - Every item this provider returns carries providerData
//     {"provider":"responses"}, next to whatever else it has to keep (a
//     reasoning item's encrypted_content, an unmodeled item's raw document).
//     Message ids are kept on the item and never sent back: calls are
//     stateless, and the API rejects a message id that arrives without the
//     reasoning it was produced with.
//   - Reasoning is returned only to the provider that produced it. A
//     reasoning item goes back when it carries this provider's stamp and its
//     encrypted_content; reasoning from any other provider, or with no
//     stamp, is left out without an error.
package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/packages/ssestream"
	oai "github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

const name = "responses"

// Provider speaks the Responses API to one endpoint.
type Provider struct {
	service  oai.ResponseService
	unusable error // why the endpoint cannot be called, reported by Generate
}

var _ model.Provider = (*Provider)(nil)

// New builds the provider. BaseURL is the API base, e.g.
// https://api.openai.com/v1; requests go to {BaseURL}/responses.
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
	return &Provider{service: oai.NewResponseService(opts...)}, nil
}

func (p *Provider) Name() string { return name }

// Capabilities: the API caches prompts on its own, so a cache breakpoint is
// ignored rather than honored; a typed reply is its structured output
// (text.format json_schema) unless the candidate asks for prompted.
func (p *Provider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true, Reasoning: true, Images: true, Files: true, Schema: true}
}

// normalized splits the API's counts into the five buckets: input tokens
// include the cached ones, output tokens include reasoning.
func normalized(u oai.ResponseUsage) domain.Usage {
	return domain.Usage{
		Input:     max(u.InputTokens-u.InputTokensDetails.CachedTokens, 0),
		Output:    u.OutputTokens,
		CacheRead: u.InputTokensDetails.CachedTokens,
		Reasoning: u.OutputTokensDetails.ReasoningTokens,
	}
}

// costFromUsage reads a gateway's dollar cost from usage.cost, a field the
// API does not define but gateways in front of it (LiteLLM-shaped ones)
// add; a reported cost wins over any price sheet (model.md §17.2).
func costFromUsage(u oai.ResponseUsage) *int64 {
	raw := u.RawJSON()
	if raw == "" {
		return nil
	}
	var extra struct {
		Cost json.RawMessage `json:"cost"`
	}
	if json.Unmarshal([]byte(raw), &extra) != nil || len(extra.Cost) == 0 {
		return nil
	}
	usd, err := strconv.ParseFloat(strings.TrimSpace(string(extra.Cost)), 64)
	if err != nil || usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return nil
	}
	micros := int64(math.Round(usd * 1e6))
	return &micros
}

// stamp is the providerData this provider writes on the items it returns.
type stamp struct {
	Provider         string          `json:"provider"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	Raw              json.RawMessage `json:"raw,omitempty"` // an unmodeled item, whole
}

func (s stamp) encode() json.RawMessage {
	raw, _ := json.Marshal(s)
	return raw
}

// stampOf reads an item's providerData. ours reports whether this provider
// produced the item.
func stampOf(it domain.Item) (s stamp, ours bool) {
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil {
		return stamp{}, false
	}
	return s, s.Provider == name
}

// ---- request mapping ------------------------------------------------------

func buildRequest(req model.Request) (oai.ResponseNewParams, error) {
	var body oai.ResponseNewParams
	if req.Model == "" {
		return body, model.Invalid(name, "the request names no model")
	}
	body.Model = shared.ResponsesModel(req.Model)
	body.Store = param.NewOpt(false)
	body.Include = []oai.ResponseIncludable{oai.ResponseIncludableReasoningEncryptedContent}
	if s := strings.TrimSpace(req.Instructions); s != "" {
		body.Instructions = param.NewOpt(s)
	}
	if req.Temperature != nil {
		body.Temperature = param.NewOpt(*req.Temperature)
	}
	if req.TopP != nil {
		body.TopP = param.NewOpt(*req.TopP)
	}
	if req.MaxTokens != 0 {
		body.MaxOutputTokens = param.NewOpt(int64(req.MaxTokens))
	}
	switch req.Reasoning {
	case "":
	case "none":
		body.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffortNone}
	default:
		// Summaries are all of the reasoning the API shows; without asking, it shows none.
		body.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffort(req.Reasoning), Summary: shared.ReasoningSummaryAuto}
	}
	switch req.Format {
	case "":
	case model.FormatJSON:
		body.Text = oai.ResponseTextConfigParam{Format: oai.ResponseFormatTextConfigUnionParam{OfJSONObject: &shared.ResponseFormatJSONObjectParam{}}}
	case model.FormatSchema:
		// native (model.Structured sent a prompted one on without its
		// format): json_schema, strict where the schema meets the rules
		js := oai.ResponseFormatTextJSONSchemaConfigParam{Name: req.Schema.Name}
		if model.OpenAIStrict(req.Schema.Schema) {
			js.Strict = param.NewOpt(true)
		}
		// the schema goes out as it was written (the SDK's field is a map,
		// which would round its numbers)
		js.SetExtraFields(map[string]any{"schema": json.RawMessage(req.Schema.Schema)})
		body.Text = oai.ResponseTextConfigParam{Format: oai.ResponseFormatTextConfigUnionParam{OfJSONSchema: &js}}
	default:
		return body, model.Invalid(name, fmt.Sprintf("unknown format %q", req.Format))
	}
	switch req.ToolChoice {
	case "":
	case model.ToolChoiceNone:
		body.ToolChoice = oai.ResponseNewParamsToolChoiceUnion{OfToolChoiceMode: param.NewOpt(oai.ToolChoiceOptionsNone)}
	case model.ToolChoiceAuto:
		body.ToolChoice = oai.ResponseNewParamsToolChoiceUnion{OfToolChoiceMode: param.NewOpt(oai.ToolChoiceOptionsAuto)}
	default:
		return body, model.Invalid(name, fmt.Sprintf("unknown tool_choice %q", req.ToolChoice))
	}
	for _, t := range req.Tools {
		if t.Name == "" {
			return body, model.Invalid(name, "a tool has no name")
		}
		fn := oai.FunctionToolParam{Name: t.Name, Strict: param.NewOpt(false),
			Parameters: map[string]any{"type": "object", "properties": map[string]any{}}}
		if t.Description != "" {
			fn.Description = param.NewOpt(t.Description)
		}
		if len(bytes.TrimSpace(t.Parameters)) > 0 {
			if !json.Valid(t.Parameters) {
				return body, model.Invalid(name, fmt.Sprintf("the parameters of tool %q are not JSON", t.Name))
			}
			// The schema goes out as it was written: the SDK's field is a
			// map, which would round its numbers.
			fn.SetExtraFields(map[string]any{"parameters": t.Parameters})
		}
		body.Tools = append(body.Tools, oai.ToolUnionParam{OfFunction: &fn})
	}
	in, err := input(req.Items)
	if err != nil {
		return body, err
	}
	if len(in) == 0 {
		return body, model.Invalid(name, "the request has no input")
	}
	body.Input = oai.ResponseNewParamsInputUnion{OfInputItemList: in}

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
	return body, nil
}

// input maps items to input items, one for one. Reasoning and compaction go
// back only to the provider that sealed them; an item of a type this
// package does not model goes back whole to the provider it came from.
func input(items []domain.Item) (oai.ResponseInputParam, error) {
	var out oai.ResponseInputParam
	called := map[string]bool{}
	for n, it := range items {
		if model.ForeignKept(it, name) {
			continue // another provider's own item (Anthropic's server tool use): only it can carry it back
		}
		mark, ours := stampOf(it)
		switch it.Kind() {
		case domain.ItemMessage:
			msg, err := messageOf(n, it)
			if err != nil {
				return nil, err
			}
			if msg != nil {
				out = append(out, *msg)
			}
		case domain.ItemFunctionCall:
			if it.CallID == "" || it.Name == "" {
				return nil, model.Invalid(name, fmt.Sprintf("item %d is a function call without a call id or a name", n))
			}
			args := strings.TrimSpace(it.Arguments)
			if args == "" {
				args = "{}"
			}
			called[it.CallID] = true
			out = append(out, oai.ResponseInputItemUnionParam{OfFunctionCall: &oai.ResponseFunctionToolCallParam{
				CallID: it.CallID, Name: it.Name, Arguments: args}})
		case domain.ItemFunctionCallResult:
			if !called[it.CallID] {
				return nil, model.Invalid(name, fmt.Sprintf("item %d is a result for call %q, which the conversation never made", n, it.CallID))
			}
			output := oai.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: param.NewOpt(it.OutputText())}
			if parts, ok := it.OutputImages(); ok {
				list := oai.ResponseFunctionCallOutputItemListParam{}
				for _, p := range parts {
					switch p.Type {
					case domain.PartInputText:
						list = append(list, oai.ResponseFunctionCallOutputItemUnionParam{OfInputText: &oai.ResponseInputTextContentParam{Text: p.Text}})
					case domain.PartInputImage:
						img := oai.ResponseInputImageContentParam{}
						switch ref := referenceOf(p.Image); {
						case ref.Inline != "":
							img.ImageURL = param.NewOpt(ref.Inline)
						case ref.ID != "":
							img.FileID = param.NewOpt(ref.ID)
						case ref.URL != "":
							img.ImageURL = param.NewOpt(ref.URL)
						default:
							return nil, model.Invalid(name, fmt.Sprintf("item %d's image must be a URL, a data URL, or a file id", n))
						}
						list = append(list, oai.ResponseFunctionCallOutputItemUnionParam{OfInputImage: &img})
					}
				}
				output = oai.ResponseInputItemFunctionCallOutputOutputUnionParam{OfResponseFunctionCallOutputItemArray: list}
			}
			out = append(out, oai.ResponseInputItemUnionParam{OfFunctionCallOutput: &oai.ResponseInputItemFunctionCallOutputParam{
				CallID: param.NewOpt(it.CallID), Output: output}})
		case domain.ItemReasoning:
			if !ours || mark.EncryptedContent == "" {
				continue
			}
			// The summary is required by the API, even when empty.
			r := oai.ResponseReasoningItemParam{ID: it.ID, Summary: []oai.ResponseReasoningItemSummaryParam{},
				EncryptedContent: param.NewOpt(mark.EncryptedContent)}
			if it.ID == "" {
				r.SetExtraFields(map[string]any{"id": param.Omit})
			}
			for _, p := range it.Content.Parts {
				if p.Text != "" {
					r.Summary = append(r.Summary, oai.ResponseReasoningItemSummaryParam{Text: p.Text})
				}
			}
			out = append(out, oai.ResponseInputItemUnionParam{OfReasoning: &r})
		case domain.ItemCompaction:
			if !ours || it.EncryptedContent == "" {
				continue
			}
			c := oai.ResponseCompactionItemParam{EncryptedContent: it.EncryptedContent}
			if it.ID != "" {
				c.ID = param.NewOpt(it.ID)
			}
			out = append(out, oai.ResponseInputItemUnionParam{OfCompaction: &c})
		case domain.ItemUnknown:
			// not carried by this API
		default:
			if !ours || len(mark.Raw) == 0 {
				return nil, model.Invalid(name, fmt.Sprintf("item %d has type %q, which the Responses API cannot carry", n, it.Kind()))
			}
			out = append(out, param.Override[oai.ResponseInputItemUnionParam](mark.Raw))
		}
	}
	return out, nil
}

// messageOf maps a message item; nil when it has nothing to carry. An
// assistant message goes without its id and status (see the package comment).
func messageOf(n int, it domain.Item) (*oai.ResponseInputItemUnionParam, error) {
	switch it.Role {
	case domain.RoleSystem:
		content := oai.ResponseInputMessageContentListParam{{OfInputText: &oai.ResponseInputTextParam{Text: it.Text()}}}
		return inputMessage(it.Role, content), nil
	case domain.RoleUser:
		content, err := userContent(it.Content)
		if err != nil {
			return nil, err
		}
		return inputMessage(it.Role, content), nil
	case domain.RoleAssistant:
		content, err := assistantContent(it.Content)
		if err != nil || len(content) == 0 {
			return nil, err
		}
		return &oai.ResponseInputItemUnionParam{OfOutputMessage: &oai.ResponseOutputMessageParam{Content: content}}, nil
	}
	return nil, model.Invalid(name, fmt.Sprintf("item %d has role %q", n, it.Role))
}

func inputMessage(role domain.Role, content oai.ResponseInputMessageContentListParam) *oai.ResponseInputItemUnionParam {
	return &oai.ResponseInputItemUnionParam{OfInputMessage: &oai.ResponseInputItemMessageParam{
		Type: "message", Role: string(role), Content: content}}
}

func outputText(text string) oai.ResponseOutputMessageContentUnionParam {
	return oai.ResponseOutputMessageContentUnionParam{OfOutputText: &oai.ResponseOutputTextParam{Text: text}}
}

func assistantContent(c domain.Content) ([]oai.ResponseOutputMessageContentUnionParam, error) {
	if c.IsString {
		return []oai.ResponseOutputMessageContentUnionParam{outputText(c.Text)}, nil
	}
	var parts []oai.ResponseOutputMessageContentUnionParam
	for _, p := range c.Parts {
		switch p.Type {
		case domain.PartOutputText, domain.PartInputText, domain.PartText:
			parts = append(parts, outputText(p.Text))
		case domain.PartRefusal:
			parts = append(parts, oai.ResponseOutputMessageContentUnionParam{OfRefusal: &oai.ResponseOutputRefusalParam{Refusal: p.Refusal}})
		default:
			return nil, model.Invalid(name, fmt.Sprintf("a %q part is not carried in an assistant message by the Responses API", p.Type))
		}
	}
	return parts, nil
}

func userContent(c domain.Content) (oai.ResponseInputMessageContentListParam, error) {
	if c.IsString {
		return oai.ResponseInputMessageContentListParam{{OfInputText: &oai.ResponseInputTextParam{Text: c.Text}}}, nil
	}
	parts := oai.ResponseInputMessageContentListParam{}
	for _, p := range c.Parts {
		switch p.Type {
		case domain.PartInputText:
			parts = append(parts, oai.ResponseInputContentUnionParam{OfInputText: &oai.ResponseInputTextParam{Text: p.Text}})
		case domain.PartInputImage:
			part := oai.ResponseInputImageParam{Detail: oai.ResponseInputImageDetail(p.Detail)}
			switch ref := referenceOf(p.Image); {
			case ref.Inline != "":
				part.ImageURL = param.NewOpt(ref.Inline)
			case ref.ID != "":
				part.FileID = param.NewOpt(ref.ID)
			case ref.URL != "":
				part.ImageURL = param.NewOpt(ref.URL)
			default:
				return nil, model.Invalid(name, "an image part must be a URL, a data URL, or a file id")
			}
			parts = append(parts, oai.ResponseInputContentUnionParam{OfInputImage: &part})
		case domain.PartInputFile:
			var part oai.ResponseInputFileParam
			switch ref := referenceOf(p.File); {
			case strings.HasPrefix(ref.Inline, "http://"), strings.HasPrefix(ref.Inline, "https://"):
				part.FileURL = param.NewOpt(ref.Inline)
			case ref.Inline != "":
				part.FileData = param.NewOpt(ref.Inline)
			case ref.ID != "":
				part.FileID = param.NewOpt(ref.ID)
			case ref.URL != "":
				part.FileURL = param.NewOpt(ref.URL)
			default:
				return nil, model.Invalid(name, "a file part must be a URL, file data, or a file id")
			}
			if p.Filename != "" {
				part.Filename = param.NewOpt(p.Filename)
			}
			parts = append(parts, oai.ResponseInputContentUnionParam{OfInputFile: &part})
		default:
			return nil, model.Invalid(name, fmt.Sprintf("a %q part is not carried by the Responses API", p.Type))
		}
	}
	return parts, nil
}

// reference is an image or a file as an item names it: a string (a URL, a
// data URL, or the data), or an object holding a file id or a URL.
type reference struct {
	Inline string `json:"-"`
	ID     string `json:"id"`
	URL    string `json:"url"`
}

func referenceOf(raw json.RawMessage) reference {
	var ref reference
	if json.Unmarshal(raw, &ref.Inline) == nil {
		return ref
	}
	_ = json.Unmarshal(raw, &ref)
	return ref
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
		body, err := buildRequest(req)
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
		cost := model.CostFromHeaders(resp.Header)
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		if req.Stream {
			p.stream(ctx, resp, cost, yield)
			return
		}
		var out oai.Response
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			yield(model.Event{}, unreadable(ctx, "the reply is not a response", err))
			return
		}
		final, err := build(&out, cost)
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		yield(model.Event{Type: model.EventDone, Response: final}, nil)
	}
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
// carry the cost, a stream is read event by event, and the servers behind
// this API do not all label a JSON body as JSON, which the SDK insists on.
func (p *Provider) post(ctx context.Context, body oai.ResponseNewParams) (*http.Response, error) {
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
	var rejected *oai.Error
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

// stream reads the events. The deltas are passed on as they arrive; the
// response is built from the closing event, which carries all of it.
//
// The events are read with the SDK's decoder and event types rather than its
// Stream, which drops the name on the event: line (some servers name an
// event only there) and reports an event it cannot read the way it reports
// a broken connection.
func (p *Provider) stream(ctx context.Context, resp *http.Response, cost *int64, yield func(model.Event, error) bool) {
	events := ssestream.NewDecoder(resp)
	for events.Next() {
		data := bytes.TrimSpace(events.Event().Data)
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		var ev oai.ResponseStreamEventUnion
		if err := json.Unmarshal(data, &ev); err != nil {
			yield(model.Event{}, model.Malformed(name, "a stream event is not readable", err))
			return
		}
		if ev.Type == "" {
			ev.Type = events.Event().Type
		}
		shown := false
		switch ev.Type {
		case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			// The SDK reads a number as text; only a string is a delta.
			if raw := ev.JSON.Delta.Raw(); raw != "" && !strings.HasPrefix(raw, `"`) {
				yield(model.Event{}, model.Malformed(name, "a stream delta is not text", nil))
				return
			}
			kind := model.EventReasoningDelta
			if ev.Type == "response.output_text.delta" {
				kind = model.EventTextDelta
			}
			if ev.Delta != "" {
				shown = true
				if !yield(model.Event{Type: kind, Delta: ev.Delta}, nil) {
					return
				}
			}
		case "response.completed", "response.incomplete":
			if !ev.JSON.Response.Valid() {
				yield(model.Event{}, model.Malformed(name, "the closing stream event carries no response", nil))
				return
			}
			final, err := build(&ev.Response, cost)
			if err != nil {
				yield(model.Event{}, err)
				return
			}
			yield(model.Event{Type: model.EventDone, Response: final}, nil)
			return
		case "response.failed":
			yield(model.Event{}, failed(string(ev.Response.Error.Code), ev.Response.Error.Message))
			return
		case "error":
			// The event carries its code and message flat; some servers nest them.
			var nested struct {
				Error *struct{ Code, Message string } `json:"error"`
			}
			if json.Unmarshal(data, &nested) == nil && nested.Error != nil {
				ev.Code, ev.Message = nested.Error.Code, nested.Error.Message
			}
			yield(model.Event{}, failed(ev.Code, ev.Message))
			return
		}
		if !shown && !yield(model.Event{Type: model.EventProgress}, nil) { // a call's argument fragment, a keep-alive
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
	yield(model.Event{}, &model.Error{Provider: name, Class: model.ClassTransient, Message: "the stream ended before the response finished"})
}

// ---- response mapping -----------------------------------------------------

// failed classifies a response the API reports as failed. It arrives under
// a 200, so the error carries no HTTP status.
func failed(code, message string) *model.Error {
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = code
	}
	if msg == "" {
		msg = "the response failed"
	}
	e := &model.Error{Provider: name, Message: msg, Code: code, Reason: strings.TrimSpace(message)}
	if class, ok := model.ClassOfCode(code); ok {
		// the provider's own code, read the way a refused reply's is
		e.Class = class
		return e
	}
	switch code {
	case "server_error":
		e.Class = model.ClassTransient
	default:
		// The phrases that tell a context overflow and a refusal apart from
		// any other bad request are the ones an HTTP 400 is searched for.
		e.Class = model.FromStatus(name, http.StatusBadRequest, nil, code+" "+message).Class
	}
	return e
}

// build maps a response. Output is ordered reasoning, then the items this
// package does not model (hosted tool calls, which precede the answer they
// inform), then one assistant message holding the text of every message
// item, then the function calls.
func build(r *oai.Response, cost *int64) (*model.Response, error) {
	if r.Status == "failed" || r.JSON.Error.Valid() {
		return nil, failed(string(r.Error.Code), r.Error.Message)
	}
	if r.Status == "" && !r.JSON.Output.Valid() {
		return nil, model.Malformed(name, "the reply is not a response", nil)
	}
	// The SDK drops an output it cannot read in full, without an error.
	if raw := r.JSON.Output.Raw(); !r.JSON.Output.Valid() && raw != "" && raw != "null" {
		return nil, model.Malformed(name, "the output is not a list of items", nil)
	}
	if cost == nil {
		cost = costFromUsage(r.Usage)
	}
	resp := &model.Response{ID: r.ID, Model: string(r.Model), Usage: normalized(r.Usage), CostMicros: cost}
	resp.Finish, resp.FinishDetail = finishOf(r)

	var (
		reasonings, others []domain.Item
		calls              []oai.ResponseOutputItemUnion
		msgID              string
		text               strings.Builder
		refusals           []domain.Part
		taken              = map[string]bool{}
	)
	for n, it := range r.Output {
		switch it.Type {
		case "reasoning":
			item := domain.Item{Type: domain.ItemReasoning, ID: it.ID, Content: domain.Parts(),
				ProviderData: stamp{Provider: name, EncryptedContent: it.EncryptedContent}.encode()}
			for _, s := range it.Summary {
				if s.Text != "" {
					item.Content.Parts = append(item.Content.Parts, domain.Part{Type: domain.PartInputText, Text: s.Text})
				}
			}
			for _, c := range it.Content {
				if c.Text != "" {
					item.RawContent = append(item.RawContent, domain.Part{Type: domain.PartReasoningText, Text: c.Text})
				}
			}
			if len(item.Content.Parts) == 0 && len(item.RawContent) == 0 && it.EncryptedContent == "" {
				continue
			}
			reasonings = append(reasonings, item)
		case "message":
			if msgID == "" {
				msgID = it.ID
			}
			for _, c := range it.Content {
				switch {
				case c.Type == "refusal" && c.Refusal != "":
					refusals = append(refusals, domain.Part{Type: domain.PartRefusal, Refusal: c.Refusal})
				case c.Type == "output_text":
					text.WriteString(c.Text)
				}
			}
		case "function_call":
			if it.Name == "" {
				return nil, model.Malformed(name, fmt.Sprintf("function call %d has no name", n), nil)
			}
			if args := it.JSON.Arguments.Raw(); args != "" && args != "null" && !strings.HasPrefix(args, `"`) {
				return nil, model.Malformed(name, fmt.Sprintf("output item %d is not readable", n), nil)
			}
			taken[it.CallID] = true
			calls = append(calls, it)
		case "compaction":
			others = append(others, domain.Item{Type: domain.ItemCompaction, ID: it.ID, EncryptedContent: it.EncryptedContent,
				CreatedBy: it.CreatedBy, ProviderData: stamp{Provider: name}.encode()})
		default:
			if it.Type == "" {
				return nil, model.Malformed(name, fmt.Sprintf("output item %d has no type", n), nil)
			}
			others = append(others, domain.Item{Type: domain.ItemType(it.Type), ID: it.ID,
				ProviderData: stamp{Provider: name, Raw: json.RawMessage(it.RawJSON())}.encode()})
		}
	}

	resp.Output = append(reasonings, others...)
	if text.Len() > 0 || len(refusals) > 0 {
		msg := domain.Item{Type: domain.ItemMessage, ID: msgID, Role: domain.RoleAssistant, Status: domain.StatusCompleted,
			Content: domain.Parts(), ProviderData: stamp{Provider: name}.encode()}
		if text.Len() > 0 {
			msg.Content.Parts = append(msg.Content.Parts, domain.Part{Type: domain.PartOutputText, Text: text.String()})
		}
		msg.Content.Parts = append(msg.Content.Parts, refusals...)
		resp.Output = append(resp.Output, msg)
	}
	next := 0
	for _, c := range calls {
		args := strings.TrimSpace(c.Arguments.OfString)
		if args == "" {
			args = "{}"
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(args), &obj); err != nil {
			return nil, model.Malformed(name, fmt.Sprintf("the arguments of call %q to %q are not a JSON object", c.CallID, c.Name), err)
		}
		callID := c.CallID
		for callID == "" {
			if id := fmt.Sprintf("call_%d", next); !taken[id] {
				callID, taken[id] = id, true
			}
			next++
		}
		call := domain.FunctionCall(callID, c.Name, args)
		call.ID, call.ProviderData = c.ID, stamp{Provider: name}.encode()
		resp.Output = append(resp.Output, call)
	}
	return resp, nil
}

// finishOf maps the status; the detail is the provider's own word, the
// reason when it gave one. A turn that calls tools is a clean stop.
func finishOf(r *oai.Response) (model.Finish, string) {
	status := string(r.Status)
	switch status {
	case "", "completed":
		return model.FinishStop, status
	case "incomplete":
		switch reason := r.IncompleteDetails.Reason; reason {
		case "":
			return model.FinishOther, status
		case "max_output_tokens":
			return model.FinishLength, reason
		case "content_filter":
			return model.FinishContentFilter, reason
		default:
			return model.FinishOther, reason
		}
	}
	return model.FinishOther, status
}

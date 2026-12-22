// Package model is the provider layer under the loop: one interface over
// the item model (domain.Item), implemented per API (chat, responses,
// anthropic). A provider does one thing: turn a Request into a stream of
// Events ending in a Response. It never retries, breaks circuits, falls
// back, or prices a call; the model gateway does (model.md §17), so failure
// behavior is identical across providers.
package model

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Provider generates over items. Generate yields zero or more delta events
// and then exactly one EventDone, or an error (a *Error for anything the
// provider or the transport reported; the context's error when the caller
// cancelled). Nothing is yielded after an error or after EventDone.
type Provider interface {
	// Name is the API this provider speaks: "chat", "responses", "anthropic".
	Name() string
	Capabilities() Capabilities
	Generate(ctx context.Context, req Request) iter.Seq2[Event, error]
}

// Capabilities is what a provider can carry. The gateway validates a
// policy's candidates against an agent's needs with it (model.md §17.3).
type Capabilities struct {
	Tools        bool // function calling
	Streaming    bool
	Reasoning    bool // returns reasoning, as summaries or raw text
	Images       bool // input_image parts
	Files        bool // input_file parts
	CacheControl bool // honors promptCacheBreakpoint
	// Schema says the API's own structured output is how a typed reply
	// (FormatSchema) goes out by default, a candidate's structured left
	// unset (Structured): native when true, prompted when false. A
	// provider that maps FormatSchema natively may still be asked to with
	// structured: native whatever this says.
	Schema bool
}

// Endpoint is where a provider sends requests. One endpoint serves many
// models; the model is named per request.
type Endpoint struct {
	BaseURL    string            // required
	APIKey     string            // optional; sent the way the API expects
	Headers    map[string]string // extra headers: gateways authenticate with them
	HTTPClient *http.Client      // optional; the context bounds every call
}

// Request is one model call.
type Request struct {
	Model        string        // the model to ask for
	Instructions string        // the system prompt
	Items        []domain.Item // the conversation, oldest first
	Tools        []Tool
	Stream       bool

	// Generation options, provider-neutral. Zero values are not sent.
	Temperature *float64
	TopP        *float64
	MaxTokens   int
	Reasoning   string // none | low | medium | high | xhigh | max; a provider maps a level its model lacks to the nearest
	// Efforts are the reasoning levels the served model accepts, when its
	// profile is known (the price sheet's efforts, set by the gateway); nil
	// is unknown, and the level goes out as it is. A provider that sends the
	// level to the model rounds one not listed down to the nearest listed
	// below it (AcceptedEffort) and reports the change in Response.Adjusted.
	Efforts []string
	// ToolChoice constrains whether the model may call a tool this request:
	// "" (unset) leaves the provider's default (ordinarily "auto"), and
	// ToolChoiceNone forbids a call even though Tools is still offered
	// (providers reject tool history without tool definitions). The loop
	// sets it for the one call an exhausted budget allows (model.md §10.2),
	// so the "answer now" directive cannot be undermined by a tool call.
	ToolChoice string
	// Format asks for the reply's shape: "" (text, the default) or
	// FormatJSON, one JSON object (a provider's JSON mode where it has one:
	// chat's response_format, responses' text.format; Anthropic has none,
	// and the instructions say it). A mock tool's generated result asks for
	// it (loop.GenerateResult). FormatSchema asks for one JSON object
	// that matches Schema: an agent's typed reply (structured.go).
	Format string
	// Schema is the JSON Schema a FormatSchema request's reply is held
	// to; nil for any other format.
	Schema *Schema
	// Structured is how a FormatSchema request goes out
	// (domain.ModelConfig.Structured, the candidate's, set by the
	// gateway): StructuredNative, StructuredPrompted, or "" for the
	// provider's default (Capabilities.Schema).
	Structured string
	// Options are merged into the provider's request body verbatim, last
	// wins: the escape hatch for provider-specific knobs.
	Options map[string]json.RawMessage
	// ServerTools are the provider's own tools, as the candidate's config
	// declares them for this API (domain.ModelConfig.ServerTools): each a
	// tool object, a type without a version taking the one the model
	// supports. A provider appends them to the agent's tools and never
	// replaces those.
	ServerTools []json.RawMessage
	// Credentials is whose secrets the call is made with: the session's app
	// and partition (docs/configuration-model.md §7), which the registry
	// resolves the candidate's references in. Never sent to a provider.
	Credentials domain.SecretContext
}

// FormatJSON asks for one JSON object as the reply (Request.Format).
const FormatJSON = "json"

// FormatSchema asks for one JSON object that matches Request.Schema.
const FormatSchema = "json_schema"

// Schema is a typed reply's JSON Schema as a request carries it: a name
// the APIs that want one are sent (1-64 of a-z, A-Z, 0-9, '_', '-'), and
// the schema as the author wrote it.
type Schema struct {
	Name   string
	Schema json.RawMessage
}

// ToolChoice values (model.md §10.2).
const (
	ToolChoiceAuto = "auto"
	ToolChoiceNone = "none"
)

// Tool is a function the model may call.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage // a JSON Schema object; empty means no parameters
}

// EventType discriminates stream events. The names follow the Agents SDK's.
type EventType string

const (
	EventStarted        EventType = "response_started"
	EventTextDelta      EventType = "output_text_delta"
	EventReasoningDelta EventType = "reasoning_delta"
	EventDone           EventType = "response_done"
	// EventProgress is a sign of life with nothing to show: bytes arrived
	// (a tool call's argument fragment, a keep-alive, a signature) that
	// are neither text nor reasoning. The gateway's idle bound resets on
	// it and forwards it to no one.
	EventProgress EventType = "progress"

	// The gateway's own events (model.md §17.3). A provider never emits them.
	EventFallback EventType = "model_fallback" // a candidate was passed over or gave up; the next one is tried
	EventRetract  EventType = "reply_retract"  // what streamed so far is withdrawn; a replacement follows
)

// Event is one step of a generation.
type Event struct {
	Type     EventType
	Delta    string    // EventTextDelta, EventReasoningDelta
	Response *Response // EventDone
	Fallback *Fallback // EventFallback
	Retract  *Retract  // EventRetract
}

// Fallback says a candidate did not serve the call and why.
type Fallback struct {
	From   domain.Served // the candidate passed over
	Reason string        // open | throttled | half_open | saturated | failed | refused
	Class  Class         // the failure's class, when it failed
	Detail string        // the failure in the provider's words
	// Usage and Cost are what the candidate spent before it was passed
	// over: a refusal is a reply, and it is billed.
	Usage *domain.Usage
	Cost  *domain.Cost
}

// Retract says output that already streamed is withdrawn: the candidate
// that produced it failed or refused, and a replacement follows. The
// record keeps what the user saw.
type Retract struct {
	From   domain.Served // the candidate whose output is withdrawn
	Text   string        // the text that had streamed
	Reason string        // failed | refused
	Class  Class
}

// Finish is why a generation ended.
type Finish string

const (
	FinishStop          Finish = "stop"           // the model finished, with text or with tool calls
	FinishLength        Finish = "length"         // the output token limit cut it short
	FinishContentFilter Finish = "content_filter" // the provider withheld output
	FinishOther         Finish = "other"
	// FinishPause says the provider paused a turn that runs its own tools
	// (Anthropic's pause_turn): the conversation is to be sent back as it is,
	// with this response appended, to let the model continue. A response
	// with it is not an answer; the loop calls again (MaxPauseContinues).
	FinishPause Finish = "pause"
)

// MaxPauseContinues is how many times in one model call the loop sends a
// paused turn (FinishPause) back to continue it, after which the last
// response stands as the turn's stop. A provider's server tools can pause a
// long turn more than once, but a turn that never finishes must end.
const MaxPauseContinues = 5

// ForeignKept reports whether it is an item of a type the item model does
// not name that another provider than own kept whole (its providerData's
// provider is a different one, such as Anthropic's server_tool_use or the
// Responses API's web_search_call). Only the provider that produced such an
// item can carry it back; any other leaves it out of the request, as it
// leaves out reasoning it did not produce, and sends the rest. An item with
// no stamp at all is not foreign: it is refused, as nothing can carry it.
func ForeignKept(it domain.Item, own string) bool {
	switch it.Kind() {
	case domain.ItemMessage, domain.ItemFunctionCall, domain.ItemFunctionCallResult,
		domain.ItemReasoning, domain.ItemCompaction, domain.ItemUnknown:
		return false
	}
	var s struct {
		Provider string `json:"provider"`
	}
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil {
		return false
	}
	return s.Provider != "" && s.Provider != own
}

// Response is a finished generation.
type Response struct {
	ID    string // the provider's response id
	Model string // the model the provider says answered
	// Output is what the model produced, in order: reasoning items, then an
	// assistant message when there is text, then function calls. Call ids
	// are the provider's; a call the provider gave no id has a synthesized
	// one that is unique within the response.
	Output []domain.Item
	Usage  domain.Usage
	Finish Finish
	// FinishDetail is the provider's own word for Finish.
	FinishDetail string
	// CostMicros is the cost the provider or a gateway in front of it
	// returned, in micro-dollars; nil when it returned none.
	CostMicros *int64
	// Served is the candidate that answered. Set by the gateway: what ran
	// is recorded, never assumed from the policy.
	Served domain.Served
	// Attempts is how many calls the serving candidate took.
	Attempts int
	// Cost is what the call cost: the provider's own figure when it
	// returned one, a price sheet's otherwise, unpriced when neither.
	Cost domain.Cost
	// Fallbacks are the candidates passed over before Served, in order;
	// Retractions is output withdrawn along the way.
	Fallbacks   []Fallback
	Retractions []Retract

	// Adjusted lists what the provider changed in the request to make it
	// acceptable to the model (a sampling parameter the model rejects, a
	// reasoning level it does not have). The call ran without what was
	// asked for, which the record must be able to show.
	Adjusted []string

	// Replayed is the recorded exchange this response was served from (a
	// replay fork, model.md §2.12 "Intercepts" (recorded)): no provider answered and it
	// cost nothing. "" for every response a provider gave.
	Replayed string
	// Intercepted is the intercept mode that answered in a provider's
	// place (model.md §2.12 "Intercepts": recorded, stub); "" for every
	// response a provider gave.
	Intercepted string
}

// Text is the response's assistant text.
func (r Response) Text() string {
	for _, it := range r.Output {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
			return it.Text()
		}
	}
	return ""
}

// Calls are the response's function calls, in order.
func (r Response) Calls() []domain.Item {
	var out []domain.Item
	for _, it := range r.Output {
		if it.Kind() == domain.ItemFunctionCall {
			out = append(out, it)
		}
	}
	return out
}

// Collect drains a generation: the text deltas in order, and the response.
func Collect(seq iter.Seq2[Event, error]) (deltas []string, resp *Response, err error) {
	for ev, e := range seq {
		if e != nil {
			return deltas, nil, e
		}
		switch ev.Type {
		case EventTextDelta:
			deltas = append(deltas, ev.Delta)
		case EventDone:
			resp = ev.Response
		}
	}
	return deltas, resp, nil
}

// ConversationStart is the user turn an adapter puts first when its API
// (or a strict chat template) wants the conversation to open with the
// user's turn and the history opens with the assistant's instead: a boot
// hook's reply before anyone spoke, a window cut at a call, or nothing yet
// but the dynamic tail (tasks 28a). It says only that nothing came before,
// so the assistant's own opening stays its own and is not rewritten.
const ConversationStart = "(The conversation begins.)"

// AcceptedEffort is the reasoning level to send a model that accepts only
// the levels in accepted (Request.Efforts), and the note for
// Response.Adjusted when it differs from the level asked for ("" when it
// does not, or when accepted is unknown: nil, or no level Arbor knows). The
// level goes down to the nearest accepted one below it, the lowest accepted
// when none is, never up past it (domain.NearestEffort).
func AcceptedEffort(modelName, level string, accepted []string) (send, note string) {
	to, ok := domain.NearestEffort(level, accepted)
	if !ok || to == level {
		return level, ""
	}
	return to, fmt.Sprintf("reasoning %s sent as %s: %s accepts %s", level, to, modelName, strings.Join(accepted, ", "))
}

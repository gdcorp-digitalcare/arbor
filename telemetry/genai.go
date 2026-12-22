package telemetry

import (
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
)

// GenAIMode is how much of a model call the call span carries under the
// OpenTelemetry GenAI conventions (model.md §11).
type GenAIMode string

const (
	// GenAIOff stamps nothing.
	GenAIOff GenAIMode = "off"
	// GenAIMetadata (the default) stamps model, parameters, usage, cost,
	// finish and error: no prompt or response text.
	GenAIMetadata GenAIMode = "metadata"
	// GenAIContent adds the instructions, the input and output messages and
	// withdrawn text, each attribute cut to GenAICall.ContentCap.
	GenAIContent GenAIMode = "content"
)

// DefaultGenAIContentCap bounds one content attribute, in bytes.
const DefaultGenAIContentCap = 32 << 10

// ParseGenAIMode reads a mode; empty is GenAIMetadata.
func ParseGenAIMode(s string) (GenAIMode, error) {
	switch m := GenAIMode(s); m {
	case "":
		return GenAIMetadata, nil
	case GenAIOff, GenAIMetadata, GenAIContent:
		return m, nil
	}
	return "", fmt.Errorf("gen_ai telemetry mode %q: want content, metadata or off", s)
}

// GenAICall is one model call in the GenAI conventions' terms. The loop
// builds it from the call's exchange; telemetry knows nothing of the
// domain, so the call arrives already in these terms.
type GenAICall struct {
	Operation     string // "" is chat
	Provider      string
	RequestModel  string
	ResponseModel string
	ResponseID    string
	Temperature   *float64
	TopP          *float64
	MaxTokens     int
	Reasoning     string
	Stream        bool
	FinishReasons []string
	Usage         *GenAIUsage // nil when nothing answered
	CostMicros    *int64      // nil when unpriced: unknown is not zero
	CostSource    string

	ErrorType    string // the failure's code; empty when the call succeeded
	ErrorMessage string

	ConversationID string // the session
	TraceName      string // set by the session's root agent only
	UserID         string
	Metadata       map[string]string

	// Content, carried in GenAIContent mode only.
	SystemInstructions string
	Input              []GenAIMessage
	Output             []GenAIMessage
	ContentCap         int // bytes per content attribute; 0 is DefaultGenAIContentCap

	Fallbacks   []GenAIDetour
	Retractions []GenAIDetour
}

// GenAIUsage is the call's tokens. Input excludes the cache buckets, as
// domain.Usage does; gen_ai.usage.input_tokens adds them back.
type GenAIUsage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning int64
}

// GenAIMessage is one chat message of gen_ai.input.messages /
// gen_ai.output.messages (model/gen-ai/gen-ai-input-messages.json).
type GenAIMessage struct {
	Role  string      `json:"role"`
	Parts []GenAIPart `json:"parts"`
}

// GenAIPart is one message part: text, reasoning, tool_call (ID, Name,
// Arguments) or tool_call_response (ID, Response). Arguments and Response
// are carried as the JSON text they were, so truncation keeps the
// document valid.
type GenAIPart struct {
	Type      string `json:"type"`
	Content   string `json:"content,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Response  string `json:"response,omitempty"`
}

// GenAIDetour is a fallback or a retraction the gateway made in the call.
type GenAIDetour struct {
	Provider, Model, Reason, Class string
	Text                           string // a retraction's withdrawn text
}

// GenAIEvent is a span event: a name and its attributes.
type GenAIEvent struct {
	Name       string
	Attributes []attribute.KeyValue
}

// ContentAttributes are the attributes that carry a model call's content
// (the instructions, the input and output messages, a retraction's
// withdrawn text, and the mark that one was cut), which only GenAIContent
// mode stamps, on the call span or on its events. One list: the renderers
// below stamp nothing in content mode that is not on it
// (TestContentAttributesNameEveryContentAttribute), and a shared trace
// store drops it at its write (WithoutContent, fleet.Traces), so the data
// rules' "no personal data through shared telemetry" holds for a new
// content attribute too.
func ContentAttributes() []attribute.Key {
	return []attribute.Key{KeyGenAISystemInstructions, KeyGenAIInputMessages, KeyGenAIOutputMessages,
		KeyLangfuseInput, KeyLangfuseOutput, KeyLLMRetractedText, KeyGenAIContentTruncated}
}

// WithoutContent is the span without the ContentAttributes (its
// attributes a copy; the span given is untouched).
func WithoutContent(sp Span) Span {
	sp.Attributes = withoutContent(sp.Attributes)
	return sp
}

// LogWithoutContent is WithoutContent for a log record.
func LogWithoutContent(l Log) Log {
	l.Attributes = withoutContent(l.Attributes)
	return l
}

func withoutContent(attrs map[attribute.Key]string) map[attribute.Key]string {
	if attrs == nil {
		return nil
	}
	out := make(map[attribute.Key]string, len(attrs))
	for k, v := range attrs {
		out[k] = v
	}
	for _, k := range ContentAttributes() {
		delete(out, k)
	}
	return out
}

// GenAIAttributes renders the call as GenAI semantic-convention attributes
// plus Langfuse's own, for the mode. Zero values are omitted.
func GenAIAttributes(c GenAICall, mode GenAIMode) []attribute.KeyValue {
	if mode != GenAIMetadata && mode != GenAIContent {
		return nil
	}
	var out []attribute.KeyValue
	str := func(k attribute.Key, v string) {
		if v != "" {
			out = append(out, k.String(v))
		}
	}
	op := c.Operation
	if op == "" {
		op = GenAIOperationChat
	}
	str(KeyGenAIOperation, op)
	str(KeyGenAIProvider, c.Provider)
	str(KeyGenAIRequestModel, c.RequestModel)
	str(KeyGenAIResponseModel, c.ResponseModel)
	str(KeyGenAIResponseID, c.ResponseID)
	if c.Temperature != nil {
		out = append(out, KeyGenAITemperature.Float64(*c.Temperature))
	}
	if c.TopP != nil {
		out = append(out, KeyGenAITopP.Float64(*c.TopP))
	}
	if c.MaxTokens > 0 {
		out = append(out, KeyGenAIMaxTokens.Int(c.MaxTokens))
	}
	str(KeyGenAIReasoningLevel, c.Reasoning)
	if c.Stream {
		out = append(out, KeyGenAIStream.Bool(true))
	}
	if len(c.FinishReasons) > 0 {
		out = append(out, KeyGenAIFinishReasons.StringSlice(c.FinishReasons))
	}
	if u := c.Usage; u != nil {
		out = append(out, KeyGenAIInputTokens.Int64(u.Input+u.CacheRead+u.CacheWrite), KeyGenAIOutputTokens.Int64(u.Output))
		if u.CacheRead > 0 {
			out = append(out, KeyGenAICacheReadTokens.Int64(u.CacheRead))
		}
		if u.CacheWrite > 0 {
			out = append(out, KeyGenAICacheWriteTokens.Int64(u.CacheWrite))
		}
		if u.Reasoning > 0 {
			out = append(out, KeyGenAIReasoningTokens.Int64(u.Reasoning))
		}
	}
	str(KeyGenAIConversationID, c.ConversationID)
	if c.CostMicros != nil {
		out = append(out, KeyCostMicros.Int64(*c.CostMicros),
			KeyLangfuseCostDetails.String(mustMarshal(map[string]float64{"total": float64(*c.CostMicros) / 1e6})))
	}
	str(KeyCostSource, c.CostSource)
	if c.ErrorType != "" {
		out = append(out, KeyErrorType.String(c.ErrorType), KeyLangfuseLevel.String("ERROR"))
		str(KeyLangfuseStatusMessage, c.ErrorMessage)
	}

	out = append(out, KeyLangfuseObservationType.String(LangfuseGeneration))
	str(KeyLangfuseSessionID, c.ConversationID)
	str(KeyLangfuseTraceName, c.TraceName)
	str(KeyLangfuseUserID, c.UserID)
	keys := make([]string, 0, len(c.Metadata))
	for k, v := range c.Metadata {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, LangfuseMetadataKey(k).String(c.Metadata[k]))
	}

	if mode == GenAIContent {
		out = append(out, contentAttributes(c)...)
	}
	return out
}

// GenAIEvents renders the gateway's detours as span events. A retraction's
// withdrawn text is content: it rides only in GenAIContent mode.
func GenAIEvents(c GenAICall, mode GenAIMode) []GenAIEvent {
	if mode != GenAIMetadata && mode != GenAIContent {
		return nil
	}
	var out []GenAIEvent
	detour := func(name string, d GenAIDetour) GenAIEvent {
		attrs := []attribute.KeyValue{KeyLLMProvider.String(d.Provider), KeyLLMModel.String(d.Model), KeyLLMDetourReason.String(d.Reason)}
		if d.Class != "" {
			attrs = append(attrs, KeyLLMErrorClass.String(d.Class))
		}
		if mode == GenAIContent && d.Text != "" {
			attrs = append(attrs, KeyLLMRetractedText.String(cut(d.Text, contentCap(c))))
		}
		return GenAIEvent{Name: name, Attributes: attrs}
	}
	for _, f := range c.Fallbacks {
		out = append(out, detour(EventLLMFallback, f))
	}
	for _, r := range c.Retractions {
		out = append(out, detour(EventLLMRetract, r))
	}
	return out
}

func contentCap(c GenAICall) int {
	if c.ContentCap > 0 {
		return c.ContentCap
	}
	return DefaultGenAIContentCap
}

// contentAttributes are the opt-in content attributes. Spans take no
// structured values yet, so each is a JSON string (as the convention says
// to do then), cut to the cap as valid JSON: the oldest input messages
// go first, then every text is shortened alike.
func contentAttributes(c GenAICall) []attribute.KeyValue {
	limit := contentCap(c)
	truncated := false
	var out []attribute.KeyValue
	if c.SystemInstructions != "" {
		v, t := fitMessages([]GenAIMessage{{Parts: []GenAIPart{{Type: "text", Content: c.SystemInstructions}}}}, limit, false)
		truncated = truncated || t
		parts := []GenAIPart{}
		if len(v) > 0 {
			parts = v[0].Parts
		}
		out = append(out, KeyGenAISystemInstructions.String(mustMarshal(parts)))
	}
	in, t1 := fitMessages(c.Input, limit, true)
	outMsgs, t2 := fitMessages(c.Output, limit, false)
	truncated = truncated || t1 || t2
	inJSON, outJSON := mustMarshal(in), mustMarshal(outMsgs)
	out = append(out, KeyGenAIInputMessages.String(inJSON), KeyGenAIOutputMessages.String(outJSON))

	// Langfuse shows one input: the system prompt, then the conversation.
	lf := in
	if c.SystemInstructions != "" {
		lf = append([]GenAIMessage{{Role: "system", Parts: []GenAIPart{{Type: "text", Content: c.SystemInstructions}}}}, c.Input...)
		var t bool
		lf, t = fitMessages(lf, limit, true)
		truncated = truncated || t
	}
	out = append(out, KeyLangfuseInput.String(mustMarshal(lf)), KeyLangfuseOutput.String(outJSON))
	if truncated {
		out = append(out, KeyGenAIContentTruncated.Bool(true))
	}
	return out
}

// fitMessages returns msgs whose JSON fits limit and whether anything was
// cut. dropOldest lets whole messages go from the front first (an input's
// history); the last message always stays, its texts shortened.
func fitMessages(msgs []GenAIMessage, limit int, dropOldest bool) ([]GenAIMessage, bool) {
	if msgs == nil {
		msgs = []GenAIMessage{}
	}
	if len(mustMarshal(msgs)) <= limit {
		return msgs, false
	}
	if dropOldest {
		for len(msgs) > 1 && len(mustMarshal(msgs)) > limit {
			msgs = msgs[1:]
		}
		if len(mustMarshal(msgs)) <= limit {
			return msgs, true
		}
	}
	// shorten every string alike until the document fits
	msgs = cloneMessages(msgs)
	strs := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			for _, s := range []string{p.Content, p.Arguments, p.Response} {
				if s != "" {
					strs++
				}
			}
		}
	}
	if strs == 0 {
		return []GenAIMessage{}, true
	}
	for per := limit / strs; per >= 0; per = per*3/4 - 1 {
		for i := range msgs {
			for j := range msgs[i].Parts {
				p := &msgs[i].Parts[j]
				p.Content, p.Arguments, p.Response = cut(p.Content, per), cut(p.Arguments, per), cut(p.Response, per)
			}
		}
		if len(mustMarshal(msgs)) <= limit {
			return msgs, true
		}
		if per == 0 {
			break
		}
	}
	return []GenAIMessage{}, true
}

func cloneMessages(msgs []GenAIMessage) []GenAIMessage {
	out := make([]GenAIMessage, len(msgs))
	for i, m := range msgs {
		out[i] = GenAIMessage{Role: m.Role, Parts: append([]GenAIPart(nil), m.Parts...)}
	}
	return out
}

// truncMark ends a cut string.
const truncMark = "…"

// cut shortens s to at most n bytes of JSON-escaped text on a rune boundary,
// marking the cut.
func cut(s string, n int) string {
	if len(mustMarshal(s)) <= n+2 {
		return s
	}
	if n <= len(truncMark) {
		return ""
	}
	b := []byte(s)
	end := n - len(truncMark)
	if end > len(b) {
		end = len(b)
	}
	for end > 0 {
		for end > 0 && end < len(b) && !utf8.RuneStart(b[end]) {
			end--
		}
		v := string(b[:end]) + truncMark
		over := len(mustMarshal(v)) - (n + 2)
		if over <= 0 {
			return v
		}
		end -= over // escaping grew the text: give back what it grew by
	}
	return ""
}

func mustMarshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

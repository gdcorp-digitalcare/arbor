package loop

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// DefaultMaxExchangeBytes bounds the request of one recorded exchange.
const DefaultMaxExchangeBytes = 4 << 20

// RedactedHeader replaces a header's value in a recorded policy.
const RedactedHeader = "[redacted]"

// exchangeRequest is model.Request as recorded: what the gateway was handed.
// Truncated says the oldest items were dropped to fit MaxExchangeBytes;
// DroppedItems says how many.
type exchangeRequest struct {
	Model        string                     `json:"model,omitempty"`
	Instructions string                     `json:"instructions"`
	Items        []json.RawMessage          `json:"items"`
	Tools        []exchangeTool             `json:"tools,omitempty"`
	Stream       bool                       `json:"stream"`
	Temperature  *float64                   `json:"temperature,omitempty"`
	TopP         *float64                   `json:"top_p,omitempty"`
	MaxTokens    int                        `json:"max_tokens,omitempty"`
	Reasoning    string                     `json:"reasoning,omitempty"`
	Format       string                     `json:"format,omitempty"`
	Schema       *exchangeSchema            `json:"schema,omitempty"` // a typed reply's (format json_schema)
	Options      map[string]json.RawMessage `json:"options,omitempty"`
	Truncated    bool                       `json:"truncated,omitempty"`
	DroppedItems int                        `json:"dropped_items,omitempty"`
}

// exchangeSchema is a typed reply's schema as the call asked for it; how
// each candidate was asked (native or prompted) is the candidate's
// structured, on the recorded policy.
type exchangeSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
}

// exchangeTool is a tool as offered: Arbor's name, and the name providers
// were sent (model.WireName; model.md §6).
type exchangeTool struct {
	Name        string          `json:"name"`
	WireName    string          `json:"wire_name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// exchangeResponse is model.Response as recorded, with what the gateway
// did on the way: the candidates passed over and the output withdrawn.
type exchangeResponse struct {
	ID           string             `json:"id,omitempty"`
	Model        string             `json:"model,omitempty"`
	Items        []domain.Item      `json:"items"`
	Text         string             `json:"text,omitempty"`
	Finish       string             `json:"finish,omitempty"`
	FinishDetail string             `json:"finish_detail,omitempty"`
	Usage        domain.Usage       `json:"usage"`
	Cost         domain.Cost        `json:"cost"`
	CostMicros   *int64             `json:"cost_micros,omitempty"` // the provider's own figure
	Served       domain.Served      `json:"served"`
	Attempts     int                `json:"attempts,omitempty"`
	Fallbacks    []exchangeFallback `json:"fallbacks,omitempty"`
	Retractions  []exchangeRetract  `json:"retractions,omitempty"`
	Adjusted     []string           `json:"adjusted,omitempty"`
}

type exchangeFallback struct {
	From   domain.Served `json:"from"`
	Reason string        `json:"reason"`
	Class  string        `json:"class,omitempty"`
	Detail string        `json:"detail,omitempty"`
	Usage  *domain.Usage `json:"usage,omitempty"`
	Cost   *domain.Cost  `json:"cost,omitempty"`
}

type exchangeRetract struct {
	From   domain.Served `json:"from"`
	Text   string        `json:"text"`
	Reason string        `json:"reason"`
	Class  string        `json:"class,omitempty"`
}

// exchangePolicy is the policy as pinned, credentials removed: no API key,
// header names without their values.
type exchangePolicy struct {
	Candidates []domain.ModelConfig `json:"candidates"`
	Strategy   exchangeStrategy     `json:"strategy"`
}

type exchangeStrategy struct {
	Retries           int   `json:"retries"`
	BackoffMS         int64 `json:"backoff_ms"`
	MaxBackoffMS      int64 `json:"max_backoff_ms"`
	IdleTimeoutMS     int64 `json:"idle_timeout_ms"`
	Retract           bool  `json:"retract"`
	FallbackOnRefusal bool  `json:"fallback_on_refusal"`
}

// gatewayEvents is what the gateway reported along the way of one call;
// a failed call has no response to carry it.
type gatewayEvents struct {
	fallbacks   []model.Fallback
	retractions []model.Retract
}

// purposeOf is what a call was for, from its span name: the last segment,
// with the loop's own names spelled as the record spells them.
func purposeOf(span string) string {
	seg := span[strings.LastIndex(span, ".")+1:]
	switch seg {
	case "call":
		return "generate"
	case "compact":
		return "compaction"
	case "text":
		return "llm_text" // a hook's ctx.llm.text (text.go)
	}
	return seg
}

// recordExchange builds the call's exchange, hands it to the sinks and
// stamps it on the call span (ctx's) under the OpenTelemetry GenAI
// conventions (Config.ExchangesOTel). It returns the record's ref, "" when
// there is none. A sink failure is logged (once per activation) and never
// fails the turn.
func (r *run) recordExchange(ctx context.Context, span string, policy domain.ModelPolicy, req model.Request, resp *model.Response,
	events gatewayEvents, callErr error, started time.Time, call int) string {
	sink, mode := r.e.cfg.Exchanges, r.e.cfg.ExchangesOTel
	if sink == nil && mode == telemetry.GenAIOff {
		return ""
	}
	a := r.agent
	x := &domain.Exchange{V: domain.ExchangeVersion, At: started, SessionID: a.SessionID, AgentID: a.ID, DefinitionURN: a.DefinitionURN,
		Epoch: a.Epoch, Call: call, Purpose: purposeOf(span), Streamed: req.Stream,
		LatencyMS: r.e.cfg.Clock.Now().Sub(started).Milliseconds()}
	if resp != nil {
		served, usage, cost := resp.Served, resp.Usage, resp.Cost
		x.Served, x.Usage, x.Cost = &served, &usage, &cost
		x.Replayed, x.ReplayOf = resp.Replayed != "", resp.Replayed
		x.Intercepted = resp.Intercepted
	}
	if x.Intercepted == "" {
		x.Intercepted = r.gen.intercepted
	}
	if callErr != nil {
		x.Error = exchangeError(callErr)
	}
	if sink != nil {
		x.Policy, x.Request = mustJSON(policyView(policy)), requestViewOf(req, r.wire.lookup(req.Items), r.e.cfg.MaxExchangeBytes)
		if resp != nil {
			x.Response = mustJSON(responseView(resp, events))
		} else if len(events.fallbacks) > 0 || len(events.retractions) > 0 {
			x.Response = mustJSON(responseView(&model.Response{}, events))
		}
		// recorded even when the call failed because the turn was cancelled
		if err := sink.Record(context.WithoutCancel(ctx), x); err != nil {
			if !r.gen.warned {
				r.gen.warned = true
				r.log.WarnContext(ctx, "model exchange not recorded", slog.String("purpose", x.Purpose),
					slog.String(string(telemetry.KeyModelProvider), r.gen.provider), slog.Any("error", err))
			}
		}
	}
	if mode != telemetry.GenAIOff {
		c := r.genAICall(x, policy, req, resp, events, mode)
		sp := trace.SpanFromContext(ctx)
		sp.SetAttributes(telemetry.GenAIAttributes(c, mode)...)
		for _, ev := range telemetry.GenAIEvents(c, mode) {
			sp.AddEvent(ev.Name, trace.WithAttributes(ev.Attributes...))
		}
	}
	return x.Ref
}

// genAICall is the exchange in the GenAI conventions' terms. What was
// asked for is the request's, else the policy's primary; what answered is
// the response's. Content is converted only when the mode carries it.
func (r *run) genAICall(x *domain.Exchange, policy domain.ModelPolicy, req model.Request, resp *model.Response,
	events gatewayEvents, mode telemetry.GenAIMode) telemetry.GenAICall {
	var primary domain.ModelConfig
	if len(policy.Candidates) > 0 {
		primary = policy.Candidates[0]
	}
	c := telemetry.GenAICall{Provider: primary.API, RequestModel: req.Model, Temperature: req.Temperature, TopP: req.TopP,
		MaxTokens: req.MaxTokens, Reasoning: req.Reasoning, Stream: req.Stream, ConversationID: x.SessionID,
		UserID: r.req.Turn.Identity.Subject,
		Metadata: map[string]string{"purpose": x.Purpose, "call": strconv.Itoa(x.Call), "agent_id": x.AgentID,
			"definition_urn": x.DefinitionURN, "epoch": strconv.FormatInt(x.Epoch, 10), "exchange": x.Ref}}
	if c.RequestModel == "" {
		c.RequestModel = primary.Model
	}
	if c.Temperature == nil {
		c.Temperature = primary.Temperature
	}
	if c.TopP == nil {
		c.TopP = primary.TopP
	}
	if c.MaxTokens == 0 {
		c.MaxTokens = primary.MaxTokens
	}
	if c.Reasoning == "" {
		c.Reasoning = primary.Reasoning
	}
	if r.agent.ParentID == "" {
		// trace attributes apply to the whole session's trace: only the
		// root agent names it
		c.TraceName = x.DefinitionURN
	}
	fallbacks, retractions := events.fallbacks, events.retractions
	if resp != nil {
		c.Provider, c.ResponseModel, c.ResponseID = resp.Served.Provider, resp.Model, resp.ID
		if c.ResponseModel == "" {
			c.ResponseModel = resp.Served.Model
		}
		if f := finishReason(resp); f != "" {
			c.FinishReasons = []string{f}
		}
		u := resp.Usage
		c.Usage = &telemetry.GenAIUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Reasoning: u.Reasoning}
		if resp.Cost.Priced {
			total := resp.Cost.Total
			c.CostMicros = &total
		}
		c.CostSource = resp.Cost.Source
		if len(resp.Fallbacks) > 0 {
			fallbacks = resp.Fallbacks
		}
		if len(resp.Retractions) > 0 {
			retractions = resp.Retractions
		}
	}
	if x.Error != nil {
		c.ErrorType, c.ErrorMessage = x.Error.Code, x.Error.Reason
	}
	for _, f := range fallbacks {
		c.Fallbacks = append(c.Fallbacks, telemetry.GenAIDetour{Provider: f.From.Provider, Model: f.From.Model, Reason: f.Reason, Class: string(f.Class)})
	}
	for _, rt := range retractions {
		c.Retractions = append(c.Retractions, telemetry.GenAIDetour{Provider: rt.From.Provider, Model: rt.From.Model, Reason: rt.Reason,
			Class: string(rt.Class), Text: rt.Text})
	}
	if mode == telemetry.GenAIContent {
		c.SystemInstructions = req.Instructions
		c.Input = genAIMessages(req.Items)
		if resp != nil {
			c.Output = genAIMessages(resp.Output)
		}
	}
	return c
}

// finishReason is the response's finish in the conventions' words: a stop
// that called tools is tool_call.
func finishReason(resp *model.Response) string {
	if resp.Finish == model.FinishStop {
		for _, it := range resp.Output {
			if it.Kind() == domain.ItemFunctionCall {
				return "tool_call"
			}
		}
	}
	if resp.Finish == model.FinishOther && resp.FinishDetail != "" {
		return resp.FinishDetail
	}
	return string(resp.Finish)
}

// genAIMessages renders items as gen_ai.input.messages /
// gen_ai.output.messages: a message is its role and text, a function call
// an assistant tool_call part, its result a tool message, reasoning an
// assistant reasoning part. Compaction markers and unknown items carry no
// text and are left out.
func genAIMessages(items []domain.Item) []telemetry.GenAIMessage {
	out := make([]telemetry.GenAIMessage, 0, len(items))
	for _, it := range items {
		switch it.Kind() {
		case domain.ItemMessage:
			role := string(it.Role)
			if role == "" {
				role = string(domain.RoleUser)
			}
			out = append(out, telemetry.GenAIMessage{Role: role, Parts: []telemetry.GenAIPart{{Type: "text", Content: it.Text()}}})
		case domain.ItemFunctionCall:
			out = append(out, telemetry.GenAIMessage{Role: string(domain.RoleAssistant), Parts: []telemetry.GenAIPart{
				{Type: "tool_call", ID: it.CallID, Name: it.Name, Arguments: it.Arguments}}})
		case domain.ItemFunctionCallResult:
			out = append(out, telemetry.GenAIMessage{Role: "tool", Parts: []telemetry.GenAIPart{
				{Type: "tool_call_response", ID: it.CallID, Response: it.OutputText()}}})
		case domain.ItemReasoning:
			if t := it.Text(); t != "" {
				out = append(out, telemetry.GenAIMessage{Role: string(domain.RoleAssistant), Parts: []telemetry.GenAIPart{{Type: "reasoning", Content: t}}})
			}
		}
	}
	return out
}

func requestView(req model.Request, limit int) json.RawMessage {
	return requestViewOf(req, nil, limit)
}

// requestViewOf is requestView given the JSON of req's items (itemWire.lookup),
// nil to marshal them here.
func requestViewOf(req model.Request, raws []json.RawMessage, limit int) json.RawMessage {
	v := exchangeRequest{Model: req.Model, Instructions: req.Instructions, Stream: req.Stream, Temperature: req.Temperature,
		TopP: req.TopP, MaxTokens: req.MaxTokens, Reasoning: req.Reasoning, Format: req.Format, Options: req.Options,
		Items: make([]json.RawMessage, 0, len(req.Items))}
	for _, t := range req.Tools {
		v.Tools = append(v.Tools, exchangeTool{Name: t.Name, WireName: model.WireName(t.Name), Description: t.Description, Parameters: t.Parameters})
	}
	if req.Schema != nil {
		v.Schema = &exchangeSchema{Name: req.Schema.Name, Schema: req.Schema.Schema}
	}
	// the document's bytes beside its items, measured before they are in: a
	// full array holds a comma fewer than its items count, and the empty one
	// none
	base := len(mustJSON(v))
	if len(req.Items) > 0 {
		base--
	}
	size := 0
	for i, it := range req.Items {
		var raw json.RawMessage
		if raws != nil {
			raw = raws[i]
		} else {
			raw = mustJSON(it)
		}
		v.Items = append(v.Items, raw)
		size += len(raw) + 1
	}
	if limit <= 0 {
		limit = DefaultMaxExchangeBytes
	}
	if base+size > limit {
		// the oldest items go first; instructions and tools stay
		v.Truncated = true
		for len(v.Items) > 0 && base+size > limit {
			size -= len(v.Items[0]) + 1
			v.Items = v.Items[1:]
			v.DroppedItems++
		}
	}
	return mustJSON(v)
}

func responseView(resp *model.Response, events gatewayEvents) exchangeResponse {
	v := exchangeResponse{ID: resp.ID, Model: resp.Model, Items: resp.Output, Text: resp.Text(), Finish: string(resp.Finish),
		FinishDetail: resp.FinishDetail, Usage: resp.Usage, Cost: resp.Cost, CostMicros: resp.CostMicros, Served: resp.Served,
		Attempts: resp.Attempts, Adjusted: resp.Adjusted}
	if v.Items == nil {
		v.Items = []domain.Item{}
	}
	fallbacks, retractions := resp.Fallbacks, resp.Retractions
	if len(fallbacks) == 0 {
		fallbacks = events.fallbacks
	}
	if len(retractions) == 0 {
		retractions = events.retractions
	}
	for _, f := range fallbacks {
		v.Fallbacks = append(v.Fallbacks, exchangeFallback{From: f.From, Reason: f.Reason, Class: string(f.Class), Detail: f.Detail, Usage: f.Usage, Cost: f.Cost})
	}
	for _, rt := range retractions {
		v.Retractions = append(v.Retractions, exchangeRetract{From: rt.From, Text: rt.Text, Reason: rt.Reason, Class: string(rt.Class)})
	}
	return v
}

func policyView(p domain.ModelPolicy) exchangePolicy {
	v := exchangePolicy{Candidates: make([]domain.ModelConfig, 0, len(p.Candidates)), Strategy: exchangeStrategy{
		Retries: p.Strategy.Retries, BackoffMS: p.Strategy.Backoff.Milliseconds(), MaxBackoffMS: p.Strategy.MaxBackoff.Milliseconds(),
		IdleTimeoutMS: p.Strategy.IdleTimeout.Milliseconds(), Retract: p.Strategy.Retract, FallbackOnRefusal: p.Strategy.FallbackOnRefusal}}
	for _, c := range p.Candidates {
		c.APIKey = ""
		if len(c.Headers) > 0 {
			h := make(map[string]string, len(c.Headers))
			for k := range c.Headers {
				h[k] = RedactedHeader
			}
			c.Headers = h
		}
		c.Fallbacks = nil // the candidates are the flattened fallbacks
		v.Candidates = append(v.Candidates, c)
	}
	return v
}

// exchangeError is a failed call in the wire envelope's terms: a domain
// error's own code, a provider error's class under model.*, the context's
// end as cancelled, anything else internal.
func exchangeError(err error) *domain.ExchangeError {
	if de := domain.As(err); de != nil {
		return &domain.ExchangeError{Code: de.Code, Reason: de.Reason, Retryable: de.Retryable}
	}
	var me *model.Error
	if errors.As(err, &me) {
		return &domain.ExchangeError{Code: "model." + string(me.Class), Reason: me.Error(), Retryable: me.Retryable()}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &domain.ExchangeError{Code: "cancelled", Reason: err.Error()}
	}
	return &domain.ExchangeError{Code: domain.CodeInternal, Reason: err.Error()}
}

// llmCost is what one model call adds to the meter (domain.ModelMeter);
// its exchange ref rides on the response's item (stamp).
func (r *run) llmCost(resp *model.Response) domain.Meter {
	return domain.ModelMeter(resp.Usage, resp.Cost)
}

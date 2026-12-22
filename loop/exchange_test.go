package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/exchange"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tools"
)

// Exchanges: every model call is recorded as made (domain.Exchange), and
// the record's ref rides the call's cost record.

type exchanges struct {
	mu   sync.Mutex
	got  []domain.Exchange
	err  error
	next int
}

func (s *exchanges) Record(_ context.Context, x *domain.Exchange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	if s.err == nil {
		x.Ref = "art_x" + string(rune('0'+s.next))
	}
	s.got = append(s.got, *x)
	return s.err
}

type exchangeRequestJSON struct {
	Instructions string            `json:"instructions"`
	Items        []json.RawMessage `json:"items"`
	Tools        []struct {
		Name string `json:"name"`
	} `json:"tools"`
	Stream       bool `json:"stream"`
	Truncated    bool `json:"truncated"`
	DroppedItems int  `json:"dropped_items"`
}

type exchangeResponseJSON struct {
	Items     []domain.Item `json:"items"`
	Text      string        `json:"text"`
	Usage     domain.Usage  `json:"usage"`
	Served    domain.Served `json:"served"`
	Fallbacks []struct {
		From   domain.Served `json:"from"`
		Reason string        `json:"reason"`
	} `json:"fallbacks"`
	Retractions []struct {
		Text string `json:"text"`
	} `json:"retractions"`
}

func TestEveryModelCallIsRecordedAndItsCostNamesTheRecord(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}, usage: domain.Usage{Input: 5, Output: 1}},
		{text: "done", usage: domain.Usage{Input: 9, Output: 2}, cost: domain.Cost{Priced: true, Total: 30, Source: domain.CostFromSheet},
			served: domain.Served{Provider: "anthropic", Model: "claude-x"}},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.Equal(t, "done", res.Reply)

	require.Len(t, sink.got, 2, "one record per model call")
	first, second := sink.got[0], sink.got[1]
	assert.Equal(t, domain.ExchangeVersion, first.V)
	assert.Equal(t, "s1", first.SessionID)
	assert.Equal(t, "a1", first.AgentID)
	assert.Equal(t, "care:front:1", first.DefinitionURN)
	assert.EqualValues(t, 3, first.Epoch)
	assert.Equal(t, []int{1, 2}, []int{first.Call, second.Call})
	assert.Equal(t, "generate", first.Purpose)
	assert.Equal(t, t0, first.At)
	assert.True(t, first.Streamed, "the turn streams to an exposed client")
	assert.Nil(t, first.Error)

	var req exchangeRequestJSON
	require.NoError(t, json.Unmarshal(first.Request, &req), string(first.Request))
	assert.Equal(t, "Be brief.\n\n"+loop.NoMemoryDisclaimer, req.Instructions, "no memory module")
	require.NotEmpty(t, req.Items)
	assert.Contains(t, string(req.Items[0]), "hi", "the batch, as sent")
	var tools []string
	for _, tl := range req.Tools {
		tools = append(tools, tl.Name)
	}
	assert.Contains(t, tools, "echo")
	assert.False(t, req.Truncated)

	var resp exchangeResponseJSON
	require.NoError(t, json.Unmarshal(second.Response, &resp), string(second.Response))
	assert.Equal(t, "done", resp.Text)
	assert.Equal(t, domain.Usage{Input: 9, Output: 2}, resp.Usage)
	assert.Equal(t, "claude-x", resp.Served.Model)
	require.NotNil(t, second.Served)
	assert.Equal(t, "claude-x", second.Served.Model)
	require.NotNil(t, second.Cost)
	assert.EqualValues(t, 30, second.Cost.Total)

	// the responses' items name the records
	var refs []string
	for _, c := range h.checkpoints {
		for _, cc := range c.calls() {
			if cc.Kind == domain.CostKindLLM {
				refs = append(refs, cc.Exchange)
			}
		}
	}
	assert.Equal(t, []string{"art_x1", "art_x2"}, refs)
}

// The record keeps Arbor's tool names and shows beside each the name the
// providers see (model.md §6): the loop and the gateway deal only in
// Arbor's; the mapping is the provider's, at the wire.
func TestTheRecordShowsEachToolsWireName(t *testing.T) {
	sink := &exchanges{}
	counter := tools.Static{{Name: "x.count", Description: "counts", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"n":1}`), nil
		}}}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink; c.Sources = []loop.ToolSource{counter} })
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "x.count", `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}))
	req.ToolSelectors = []string{"x.*"}
	res := h.run(req)
	assert.Equal(t, "done", res.Reply)
	assert.Contains(t, h.toolNames(0), "x.count", "the gateway is handed Arbor's name")

	require.NotEmpty(t, sink.got)
	var recorded struct {
		Tools []struct {
			Name     string `json:"name"`
			WireName string `json:"wire_name"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(sink.got[0].Request, &recorded), string(sink.got[0].Request))
	wire := map[string]string{}
	for _, tl := range recorded.Tools {
		wire[tl.Name] = tl.WireName
	}
	assert.Equal(t, "x__count", wire["x.count"], "the record names the tool as Arbor does, and as the provider saw it")
	assert.Equal(t, "echo", wire["echo"], "a name already in the providers' rule is its own wire name")
}

func TestTheRecordKeepsTheGatewaysDetours(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	fb := &model.Fallback{From: domain.Served{Provider: "chat", Model: "base-model"}, Reason: "failed", Class: model.ClassTransient}
	rt := &model.Retract{From: domain.Served{Provider: "chat", Model: "base-model"}, Text: "The ans", Reason: "failed"}
	h.gw.plan = []reply{{events: []model.Event{{Type: model.EventRetract, Retract: rt}, {Type: model.EventFallback, Fallback: fb}}, text: "42",
		served: domain.Served{Provider: "chat", Model: "backup", Rank: 1}}}
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"q"}`)})))
	require.Len(t, sink.got, 1)
	var resp exchangeResponseJSON
	require.NoError(t, json.Unmarshal(sink.got[0].Response, &resp))
	require.Len(t, resp.Fallbacks, 1)
	assert.Equal(t, "base-model", resp.Fallbacks[0].From.Model)
	assert.Equal(t, "failed", resp.Fallbacks[0].Reason)
	require.Len(t, resp.Retractions, 1)
	assert.Equal(t, "The ans", resp.Retractions[0].Text)
}

func TestAFailedCallIsRecordedWithItsError(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	h.gw.plan = []reply{{err: &model.Error{Provider: "chat", Class: model.ClassRateLimited, Status: 429, Message: "slow down"}}}
	_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"q"}`)})))
	require.Error(t, err)
	require.Len(t, sink.got, 1)
	x := sink.got[0]
	require.NotNil(t, x.Error)
	assert.Equal(t, "model.rate_limited", x.Error.Code)
	assert.True(t, x.Error.Retryable)
	assert.Contains(t, x.Error.Reason, "slow down")
	assert.Nil(t, x.Served, "nothing answered")
	assert.NotEmpty(t, x.Request, "what was sent is kept")
}

func TestASinkFailureNeverFailsTheTurn(t *testing.T) {
	sink := &exchanges{err: errors.New("store down")}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	res := h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"q"}`)})))
	assert.Equal(t, "ok", res.Reply)
	require.Len(t, h.checkpoints, 1)
	require.NotEmpty(t, h.checkpoints[0].calls())
	assert.Empty(t, h.checkpoints[0].calls()[0].Exchange, "no record, no ref")
}

func TestAnOversizeRequestIsRecordedTruncatedOldestFirst(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink; c.MaxExchangeBytes = 6000 })
	for i := 1; i <= 3; i++ {
		h.commit(`[{"type":"message","role":"user","content":"`+strings.Repeat("old", 1500)+`"}]`, true)
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"newest"}`)})))
	require.Len(t, sink.got, 1)
	raw := sink.got[0].Request
	assert.LessOrEqual(t, len(raw), 6000)
	var req exchangeRequestJSON
	require.NoError(t, json.Unmarshal(raw, &req))
	assert.True(t, req.Truncated)
	assert.Positive(t, req.DroppedItems)
	assert.Equal(t, "Be brief.\n\n"+loop.NoMemoryDisclaimer, req.Instructions, "instructions stay (no memory module)")
	assert.NotEmpty(t, req.Tools, "tools stay")
	require.NotEmpty(t, req.Items)
	assert.Contains(t, string(req.Items[len(req.Items)-1]), "newest", "the newest items stay")
}

func TestTheRecordedPolicyCarriesNoCredentials(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) {
		c.Exchanges = sink
		c.Base = domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1", APIKey: "sk-secret",
			Headers: map[string]string{"X-Gateway-Key": "gw-secret"}}
	})
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"q"}`)})))
	require.Len(t, sink.got, 1)
	policy := string(sink.got[0].Policy)
	assert.Contains(t, policy, "base-model")
	assert.Contains(t, policy, "X-Gateway-Key", "which headers were sent is kept")
	assert.NotContains(t, policy, "sk-secret")
	assert.NotContains(t, policy, "gw-secret")
}

func TestCompactionIsRecordedWithItsPurposeIntoTheArtifactStore(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) {
		c.Window = 4
		c.Artifacts = arts
		c.Exchanges = exchange.NewArtifactSink(arts, c.Clock)
	})
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4,"maintenance":"cheap-model"}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "summary"}, {text: "answer"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))

	require.GreaterOrEqual(t, len(h.checkpoints), 2)
	ref := h.checkpoints[0].calls()[0].Exchange
	require.NotEmpty(t, ref, "the compaction call names its record")
	art, data, err := arts.Get(context.Background(), "s1", ref)
	require.NoError(t, err)
	x, err := domain.DecodeExchange(art, data)
	require.NoError(t, err)
	assert.Equal(t, "compaction", x.Purpose)
	assert.Contains(t, string(x.Policy), "cheap-model", "the policy as pinned for the call")
	assert.False(t, x.Streamed)
}

// GenAI telemetry: the call span carries the call under the OpenTelemetry
// GenAI conventions (and Langfuse's), so an OTLP export is the Langfuse
// path; prompt text only when asked for.

type spans struct {
	store *telemetry.Store
	rec   *tracetest.SpanRecorder
}

func tracing(c *loop.Config) *spans {
	s := &spans{store: telemetry.NewStore(100), rec: tracetest.NewSpanRecorder()}
	c.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSyncer(s.store), sdktrace.WithSpanProcessor(s.rec)).Tracer("test")
	return s
}

func (s *spans) calls(t *testing.T) []telemetry.Span {
	t.Helper()
	return s.store.Spans(telemetry.Query{NamePrefix: "arbor.loop.call"})
}

func TestTheCallSpanCarriesTheGenAIConventions(t *testing.T) {
	var sp *spans
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = sink; sp = tracing(c) })
	h.gw.plan = []reply{{text: "done", usage: domain.Usage{Input: 9, Output: 2, CacheRead: 4}, cost: domain.Cost{Priced: true, Total: 30, Source: domain.CostFromSheet},
		served: domain.Served{Provider: "anthropic", Model: "claude-x"}}}
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))

	got := sp.calls(t)
	require.Len(t, got, 1)
	s := got[0]
	assert.Equal(t, "chat", s.Attr(telemetry.KeyGenAIOperation))
	assert.Equal(t, "anthropic", s.Attr(telemetry.KeyGenAIProvider))
	assert.Equal(t, "base-model", s.Attr(telemetry.KeyGenAIRequestModel), "as the policy asked")
	assert.Equal(t, "claude-x", s.Attr(telemetry.KeyGenAIResponseModel), "as served")
	assert.Equal(t, "13", s.Attr(telemetry.KeyGenAIInputTokens))
	assert.Equal(t, "2", s.Attr(telemetry.KeyGenAIOutputTokens))
	assert.Equal(t, `["stop"]`, s.Attr(telemetry.KeyGenAIFinishReasons))
	assert.Equal(t, "true", s.Attr(telemetry.KeyGenAIStream))
	assert.Equal(t, "s1", s.Attr(telemetry.KeyGenAIConversationID))
	assert.Equal(t, "30", s.Attr(telemetry.KeyCostMicros))
	assert.Equal(t, "generation", s.Attr(telemetry.KeyLangfuseObservationType))
	assert.Equal(t, "s1", s.Attr(telemetry.KeyLangfuseSessionID))
	assert.Equal(t, "care:front:1", s.Attr(telemetry.KeyLangfuseTraceName), "the root agent names the session's trace")
	assert.Equal(t, "cust-1", s.Attr(telemetry.KeyLangfuseUserID))
	assert.Equal(t, "generate", s.Attr(telemetry.LangfuseMetadataKey("purpose")))
	assert.Equal(t, "art_x1", s.Attr(telemetry.LangfuseMetadataKey("exchange")), "the record the span stands for")
	// the Arbor facets stay
	assert.Equal(t, "s1", s.Attr(telemetry.KeySessionID))
	assert.Equal(t, "a1", s.Attr(telemetry.KeyAgentID))
	assert.Equal(t, "care:front:1", s.Attr(telemetry.KeyDefinitionURN))
	assert.Equal(t, "3", s.Attr(telemetry.KeyTurnEpoch))
	assert.Empty(t, s.Attr(telemetry.KeyGenAIInputMessages), "metadata is the default: no prompt text")
	assert.Empty(t, s.Attr(telemetry.KeyLangfuseInput))
}

func TestGenAIAttributesNeedNoExchangeSink(t *testing.T) {
	var sp *spans
	h := newHarness(t, func(c *loop.Config) { sp = tracing(c) })
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))
	got := sp.calls(t)
	require.Len(t, got, 1)
	assert.Equal(t, "chat", got[0].Attr(telemetry.KeyGenAIOperation))
	assert.Empty(t, got[0].Attr(telemetry.LangfuseMetadataKey("exchange")))
}

func TestAFailedCallSpanCarriesTheErrorType(t *testing.T) {
	var sp *spans
	h := newHarness(t, func(c *loop.Config) { sp = tracing(c) })
	h.gw.plan = []reply{{err: &model.Error{Provider: "chat", Class: model.ClassRateLimited, Status: 429, Message: "slow down"}}}
	_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"q"}`)})))
	require.Error(t, err)
	got := sp.calls(t)
	require.Len(t, got, 1)
	s := got[0]
	assert.Equal(t, "model.rate_limited", s.Attr(telemetry.KeyErrorType))
	assert.Equal(t, "ERROR", s.Attr(telemetry.KeyLangfuseLevel))
	assert.Contains(t, s.Attr(telemetry.KeyLangfuseStatusMessage), "slow down")
	assert.Equal(t, "chat", s.Attr(telemetry.KeyGenAIProvider), "the policy's primary, when nothing answered")
	assert.Equal(t, "base-model", s.Attr(telemetry.KeyGenAIRequestModel))
	assert.Empty(t, s.Attr(telemetry.KeyGenAIResponseModel))
}

func TestContentModeCarriesThePromptAndTheReply(t *testing.T) {
	var sp *spans
	h := newHarness(t, func(c *loop.Config) { sp = tracing(c); c.ExchangesOTel = telemetry.GenAIContent })
	fb := &model.Fallback{From: domain.Served{Provider: "chat", Model: "base-model"}, Reason: "failed", Class: model.ClassTransient}
	rt := &model.Retract{From: domain.Served{Provider: "chat", Model: "base-model"}, Text: "The ans", Reason: "failed"}
	h.gw.plan = []reply{{events: []model.Event{{Type: model.EventRetract, Retract: rt}, {Type: model.EventFallback, Fallback: fb}}, text: "42",
		served: domain.Served{Provider: "chat", Model: "backup", Rank: 1}}}
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"what is it"}`)})))

	got := sp.calls(t)
	require.Len(t, got, 1)
	s := got[0]
	var sys []telemetry.GenAIPart
	require.NoError(t, json.Unmarshal([]byte(s.Attr(telemetry.KeyGenAISystemInstructions)), &sys))
	assert.Equal(t, "Be brief.\n\n"+loop.NoMemoryDisclaimer, sys[0].Content, "no memory module")
	assert.Contains(t, s.Attr(telemetry.KeyGenAIInputMessages), "what is it")
	var out []telemetry.GenAIMessage
	require.NoError(t, json.Unmarshal([]byte(s.Attr(telemetry.KeyGenAIOutputMessages)), &out))
	require.Len(t, out, 1)
	assert.Equal(t, "assistant", out[0].Role)
	assert.Equal(t, []telemetry.GenAIPart{{Type: "text", Content: "42"}}, out[0].Parts)
	assert.Contains(t, s.Attr(telemetry.KeyLangfuseInput), "Be brief.")

	var names []string
	for _, ro := range sp.rec.Ended() {
		if ro.Name() != "arbor.loop.call" {
			continue
		}
		for _, ev := range ro.Events() {
			names = append(names, ev.Name)
			if ev.Name == telemetry.EventLLMRetract {
				for _, kv := range ev.Attributes {
					if kv.Key == telemetry.KeyLLMRetractedText {
						assert.Equal(t, "The ans", kv.Value.AsString())
					}
				}
			}
		}
	}
	assert.Equal(t, []string{telemetry.EventLLMFallback, telemetry.EventLLMRetract}, names)
}

func TestGenAIOffLeavesTheSpanAsItWas(t *testing.T) {
	var sp *spans
	h := newHarness(t, func(c *loop.Config) { sp = tracing(c); c.ExchangesOTel = telemetry.GenAIOff })
	h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))
	got := sp.calls(t)
	require.Len(t, got, 1)
	assert.Empty(t, got[0].Attr(telemetry.KeyGenAIOperation))
	assert.Equal(t, "s1", got[0].Attr(telemetry.KeySessionID), "the facets stay")
}

package telemetry_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/telemetry"
)

func attrMap(kvs []attribute.KeyValue) map[attribute.Key]attribute.Value {
	m := make(map[attribute.Key]attribute.Value, len(kvs))
	for _, kv := range kvs {
		m[kv.Key] = kv.Value
	}
	return m
}

func ptr[T any](v T) *T { return &v }

func servedCall() telemetry.GenAICall {
	return telemetry.GenAICall{
		Provider: "anthropic", RequestModel: "claude-x", ResponseModel: "claude-x-2026", ResponseID: "msg_1",
		Temperature: ptr(0.2), TopP: ptr(0.9), MaxTokens: 512, Reasoning: "low", Stream: true,
		FinishReasons: []string{"stop"},
		Usage:         &telemetry.GenAIUsage{Input: 100, Output: 20, CacheRead: 30, CacheWrite: 5, Reasoning: 7},
		CostMicros:    ptr(int64(1_500)), CostSource: "sheet",
		ConversationID: "s1", TraceName: "care:front:1", UserID: "cust-1",
		Metadata:           map[string]string{"purpose": "generate", "call": "2"},
		SystemInstructions: "Be brief.",
		Input:              []telemetry.GenAIMessage{{Role: "user", Parts: []telemetry.GenAIPart{{Type: "text", Content: "hi"}}}},
		Output: []telemetry.GenAIMessage{{Role: "assistant", Parts: []telemetry.GenAIPart{
			{Type: "text", Content: "hello"}, {Type: "tool_call", ID: "c1", Name: "echo", Arguments: `{"text":"x"}`}}}},
	}
}

func TestGenAIModesParse(t *testing.T) {
	for in, want := range map[string]telemetry.GenAIMode{"": telemetry.GenAIMetadata, "metadata": telemetry.GenAIMetadata,
		"content": telemetry.GenAIContent, "off": telemetry.GenAIOff} {
		got, err := telemetry.ParseGenAIMode(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := telemetry.ParseGenAIMode("everything")
	assert.Error(t, err)
}

func TestGenAIAttributesOfAServedCallInMetadataMode(t *testing.T) {
	m := attrMap(telemetry.GenAIAttributes(servedCall(), telemetry.GenAIMetadata))

	assert.Equal(t, "chat", m[telemetry.KeyGenAIOperation].AsString())
	assert.Equal(t, "anthropic", m[telemetry.KeyGenAIProvider].AsString())
	assert.Equal(t, "claude-x", m[telemetry.KeyGenAIRequestModel].AsString())
	assert.Equal(t, "claude-x-2026", m[telemetry.KeyGenAIResponseModel].AsString())
	assert.Equal(t, "msg_1", m[telemetry.KeyGenAIResponseID].AsString())
	assert.InDelta(t, 0.2, m[telemetry.KeyGenAITemperature].AsFloat64(), 1e-9)
	assert.InDelta(t, 0.9, m[telemetry.KeyGenAITopP].AsFloat64(), 1e-9)
	assert.EqualValues(t, 512, m[telemetry.KeyGenAIMaxTokens].AsInt64())
	assert.Equal(t, "low", m[telemetry.KeyGenAIReasoningLevel].AsString())
	assert.True(t, m[telemetry.KeyGenAIStream].AsBool())
	assert.Equal(t, []string{"stop"}, m[telemetry.KeyGenAIFinishReasons].AsStringSlice())
	assert.EqualValues(t, 135, m[telemetry.KeyGenAIInputTokens].AsInt64(), "input counts cached tokens too (semconv)")
	assert.EqualValues(t, 20, m[telemetry.KeyGenAIOutputTokens].AsInt64())
	assert.EqualValues(t, 30, m[telemetry.KeyGenAICacheReadTokens].AsInt64())
	assert.EqualValues(t, 5, m[telemetry.KeyGenAICacheWriteTokens].AsInt64())
	assert.EqualValues(t, 7, m[telemetry.KeyGenAIReasoningTokens].AsInt64())
	assert.Equal(t, "s1", m[telemetry.KeyGenAIConversationID].AsString())
	assert.EqualValues(t, 1500, m[telemetry.KeyCostMicros].AsInt64())
	assert.Equal(t, "sheet", m[telemetry.KeyCostSource].AsString())

	assert.Equal(t, "generation", m[telemetry.KeyLangfuseObservationType].AsString())
	assert.Equal(t, "s1", m[telemetry.KeyLangfuseSessionID].AsString())
	assert.Equal(t, "care:front:1", m[telemetry.KeyLangfuseTraceName].AsString())
	assert.Equal(t, "cust-1", m[telemetry.KeyLangfuseUserID].AsString())
	assert.Equal(t, "generate", m[telemetry.LangfuseMetadataKey("purpose")].AsString())
	assert.Equal(t, "2", m[telemetry.LangfuseMetadataKey("call")].AsString())
	var cost map[string]float64
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyLangfuseCostDetails].AsString()), &cost))
	assert.InDelta(t, 0.0015, cost["total"], 1e-12, "Langfuse takes dollars")

	for _, k := range []attribute.Key{telemetry.KeyGenAIInputMessages, telemetry.KeyGenAIOutputMessages, telemetry.KeyGenAISystemInstructions,
		telemetry.KeyLangfuseInput, telemetry.KeyLangfuseOutput, telemetry.KeyErrorType, telemetry.KeyLangfuseLevel} {
		_, ok := m[k]
		assert.False(t, ok, "metadata mode carries no %s", k)
	}
}

func TestGenAIAttributesOfAnUnpricedCallCarryNoCost(t *testing.T) {
	c := servedCall()
	c.CostMicros, c.CostSource = nil, "unpriced"
	m := attrMap(telemetry.GenAIAttributes(c, telemetry.GenAIMetadata))
	_, ok := m[telemetry.KeyCostMicros]
	assert.False(t, ok, "unknown is not zero")
	_, ok = m[telemetry.KeyLangfuseCostDetails]
	assert.False(t, ok)
}

func TestGenAIAttributesOfAFailedCall(t *testing.T) {
	c := telemetry.GenAICall{Provider: "chat", RequestModel: "base-model", ConversationID: "s1",
		ErrorType: "model.rate_limited", ErrorMessage: "slow down"}
	m := attrMap(telemetry.GenAIAttributes(c, telemetry.GenAIMetadata))
	assert.Equal(t, "chat", m[telemetry.KeyGenAIOperation].AsString())
	assert.Equal(t, "chat", m[telemetry.KeyGenAIProvider].AsString())
	assert.Equal(t, "base-model", m[telemetry.KeyGenAIRequestModel].AsString())
	assert.Equal(t, "model.rate_limited", m[telemetry.KeyErrorType].AsString())
	assert.Equal(t, "ERROR", m[telemetry.KeyLangfuseLevel].AsString())
	assert.Equal(t, "slow down", m[telemetry.KeyLangfuseStatusMessage].AsString())
	for _, k := range []attribute.Key{telemetry.KeyGenAIResponseModel, telemetry.KeyGenAIInputTokens, telemetry.KeyGenAIFinishReasons, telemetry.KeyCostMicros} {
		_, ok := m[k]
		assert.False(t, ok, "nothing answered: no %s", k)
	}
}

func TestGenAIOffStampsNothing(t *testing.T) {
	assert.Empty(t, telemetry.GenAIAttributes(servedCall(), telemetry.GenAIOff))
	assert.Empty(t, telemetry.GenAIEvents(servedCall(), telemetry.GenAIOff))
}

func TestGenAIContentModeCarriesTheMessages(t *testing.T) {
	m := attrMap(telemetry.GenAIAttributes(servedCall(), telemetry.GenAIContent))

	var sys []telemetry.GenAIPart
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyGenAISystemInstructions].AsString()), &sys))
	assert.Equal(t, []telemetry.GenAIPart{{Type: "text", Content: "Be brief."}}, sys)

	var in, out []telemetry.GenAIMessage
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyGenAIInputMessages].AsString()), &in))
	assert.Equal(t, servedCall().Input, in)
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyGenAIOutputMessages].AsString()), &out))
	assert.Equal(t, servedCall().Output, out)

	var lin []telemetry.GenAIMessage
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyLangfuseInput].AsString()), &lin))
	require.Len(t, lin, 2, "Langfuse's input shows the system prompt first")
	assert.Equal(t, "system", lin[0].Role)
	assert.Equal(t, m[telemetry.KeyGenAIOutputMessages].AsString(), m[telemetry.KeyLangfuseOutput].AsString())
	_, truncated := m[telemetry.KeyGenAIContentTruncated]
	assert.False(t, truncated)
}

func TestGenAIContentIsTruncatedToTheCapAsValidJSON(t *testing.T) {
	c := servedCall()
	c.ContentCap = 600
	c.SystemInstructions = strings.Repeat("s", 2000)
	c.Input = nil
	for i := 0; i < 5; i++ {
		c.Input = append(c.Input, telemetry.GenAIMessage{Role: "user", Parts: []telemetry.GenAIPart{{Type: "text", Content: strings.Repeat("old", 300)}}})
	}
	c.Input = append(c.Input, telemetry.GenAIMessage{Role: "user", Parts: []telemetry.GenAIPart{{Type: "text", Content: "newest " + strings.Repeat("é", 400)}}})
	c.Output = []telemetry.GenAIMessage{{Role: "assistant", Parts: []telemetry.GenAIPart{{Type: "text", Content: strings.Repeat("o", 3000)}}}}

	m := attrMap(telemetry.GenAIAttributes(c, telemetry.GenAIContent))
	assert.True(t, m[telemetry.KeyGenAIContentTruncated].AsBool())
	for _, k := range []attribute.Key{telemetry.KeyGenAISystemInstructions, telemetry.KeyGenAIInputMessages, telemetry.KeyGenAIOutputMessages,
		telemetry.KeyLangfuseInput, telemetry.KeyLangfuseOutput} {
		v := m[k].AsString()
		assert.LessOrEqual(t, len(v), 600, k)
		assert.True(t, json.Valid([]byte(v)), "%s stays valid JSON: %s", k, v)
	}
	var in []telemetry.GenAIMessage
	require.NoError(t, json.Unmarshal([]byte(m[telemetry.KeyGenAIInputMessages].AsString()), &in))
	require.NotEmpty(t, in)
	assert.Less(t, len(in), 6, "the oldest messages go first")
	assert.True(t, strings.HasPrefix(in[len(in)-1].Parts[0].Content, "newest"), "the newest message stays")
}

func TestGenAIEventsAreTheGatewaysDetours(t *testing.T) {
	c := servedCall()
	c.Fallbacks = []telemetry.GenAIDetour{{Provider: "chat", Model: "base-model", Reason: "failed", Class: "transient"}}
	c.Retractions = []telemetry.GenAIDetour{{Provider: "chat", Model: "base-model", Reason: "failed", Text: "The ans"}}

	meta := telemetry.GenAIEvents(c, telemetry.GenAIMetadata)
	require.Len(t, meta, 2)
	assert.Equal(t, telemetry.EventLLMFallback, meta[0].Name)
	fb := attrMap(meta[0].Attributes)
	assert.Equal(t, "base-model", fb[telemetry.KeyLLMModel].AsString())
	assert.Equal(t, "chat", fb[telemetry.KeyLLMProvider].AsString())
	assert.Equal(t, "failed", fb[telemetry.KeyLLMDetourReason].AsString())
	assert.Equal(t, "transient", fb[telemetry.KeyLLMErrorClass].AsString())
	assert.Equal(t, telemetry.EventLLMRetract, meta[1].Name)
	_, ok := attrMap(meta[1].Attributes)[telemetry.KeyLLMRetractedText]
	assert.False(t, ok, "the withdrawn text is content")

	content := telemetry.GenAIEvents(c, telemetry.GenAIContent)
	require.Len(t, content, 2)
	assert.Equal(t, "The ans", attrMap(content[1].Attributes)[telemetry.KeyLLMRetractedText].AsString())
}

// ContentAttributes names every attribute content mode adds over metadata
// mode, on the call span and on its events: a new content attribute that
// is not on the list fails here, so the stores that drop the list cannot
// forget it.
func TestContentAttributesNameEveryContentAttribute(t *testing.T) {
	c := telemetry.GenAICall{Provider: "p", RequestModel: "m", ConversationID: "s1",
		SystemInstructions: "be brief",
		Input:              []telemetry.GenAIMessage{{Role: "user", Parts: []telemetry.GenAIPart{{Type: "text", Content: strings.Repeat("a private question ", 20)}}}},
		Output:             []telemetry.GenAIMessage{{Role: "assistant", Parts: []telemetry.GenAIPart{{Type: "text", Content: "a private answer"}}}},
		Retractions:        []telemetry.GenAIDetour{{Provider: "p", Model: "m", Reason: "filtered", Text: "withdrawn words"}},
		Fallbacks:          []telemetry.GenAIDetour{{Provider: "q", Model: "n", Reason: "down"}},
		ContentCap:         64}
	listed := map[attribute.Key]bool{}
	for _, k := range telemetry.ContentAttributes() {
		listed[k] = true
	}
	meta := map[attribute.Key]bool{}
	for _, kv := range telemetry.GenAIAttributes(c, telemetry.GenAIMetadata) {
		meta[kv.Key] = true
	}
	for _, ev := range telemetry.GenAIEvents(c, telemetry.GenAIMetadata) {
		for _, kv := range ev.Attributes {
			meta[kv.Key] = true
		}
	}
	added := 0
	check := func(kvs []attribute.KeyValue) {
		for _, kv := range kvs {
			if !meta[kv.Key] {
				added++
				assert.True(t, listed[kv.Key], "%s rides content mode alone and is not in telemetry.ContentAttributes", kv.Key)
			}
			if meta[kv.Key] {
				assert.False(t, listed[kv.Key], "%s rides metadata mode too: it is structure, not content", kv.Key)
			}
		}
	}
	check(telemetry.GenAIAttributes(c, telemetry.GenAIContent))
	for _, ev := range telemetry.GenAIEvents(c, telemetry.GenAIContent) {
		check(ev.Attributes)
	}
	assert.Positive(t, added, "the call carried content")

	sp := telemetry.Span{Attributes: map[attribute.Key]string{telemetry.KeySessionID: "s1", telemetry.KeyGenAIInputMessages: "[...]", telemetry.KeyLangfuseOutput: "[...]"}}
	assert.Equal(t, map[attribute.Key]string{telemetry.KeySessionID: "s1"}, telemetry.WithoutContent(sp).Attributes, "the structure stays")
	assert.Len(t, sp.Attributes, 3, "the span itself is untouched")
}

package domain_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func loadItems(t *testing.T, name string) ([]json.RawMessage, []domain.Item) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "items", name))
	require.NoError(t, err)
	var docs []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &docs))
	var items []domain.Item
	require.NoError(t, json.Unmarshal(raw, &items))
	require.Len(t, items, len(docs))
	return docs, items
}

// The journal and the wire carry the Agents SDK item model. Whatever a v1
// history document or a provider hands us must come back out the same:
// known fields typed, everything else preserved, nothing invented.
func TestItemsRoundTripGoldenFixtures(t *testing.T) {
	for _, file := range []string{"v1_history.json", "protocol_shapes.json"} {
		docs, items := loadItems(t, file)
		for i, item := range items {
			out, err := json.Marshal(item)
			require.NoError(t, err, "%s[%d]", file, i)
			assert.JSONEq(t, string(docs[i]), string(out), "%s[%d] (%s)", file, i, item.Kind())
			assert.NoError(t, item.Check(), "%s[%d] is a valid item", file, i)
		}
	}
}

func TestItemsTypedAccess(t *testing.T) {
	_, v1 := loadItems(t, "v1_history.json")

	assistant := v1[0]
	assert.Equal(t, domain.ItemMessage, assistant.Kind())
	assert.Equal(t, domain.RoleAssistant, assistant.Role)
	assert.Equal(t, "completed", assistant.Status)
	assert.Equal(t, "Hello, how can I help you?", assistant.Text())
	assert.JSONEq(t, `{}`, string(assistant.ProviderData))

	untyped := v1[1]
	assert.Equal(t, domain.ItemType(""), untyped.Type, "the wire value is kept")
	assert.Equal(t, domain.ItemMessage, untyped.Kind(), "an item without a type is a message")

	image := v1[3]
	require.Len(t, image.Content.Parts, 1)
	assert.Equal(t, "input_image", image.Content.Parts[0].Type)
	assert.JSONEq(t, `"https://example.com/image.png"`, string(image.Content.Parts[0].Image))

	plain := v1[4]
	assert.True(t, plain.Content.IsString)
	assert.Equal(t, "plain string content", plain.Text())

	breadcrumb := v1[5]
	assert.Equal(t, domain.RoleSystem, breadcrumb.Role)
	assert.JSONEq(t, `"breadcrumb"`, string(breadcrumb.Extra["_internalKind"]), "v1 extensions are preserved, not interpreted")

	call := v1[6]
	assert.Equal(t, domain.ItemFunctionCall, call.Kind())
	assert.Equal(t, "action-001", call.CallID)
	assert.Equal(t, "get_weather", call.Name)
	assert.JSONEq(t, `{"location":"San Francisco"}`, call.Arguments)

	result := v1[7]
	assert.Equal(t, domain.ItemFunctionCallResult, result.Kind())
	assert.Equal(t, "tool-001", result.CallID)
	assert.Equal(t, `{"answer":3}`, result.OutputText(), "the legacy single-object output reads as its text")

	_, shapes := loadItems(t, "protocol_shapes.json")
	assert.Equal(t, "plain string output", shapes[0].OutputText())
	assert.Equal(t, "structured", shapes[1].OutputText(), "structured output reads as its text parts joined")
	reasoning := shapes[3]
	assert.Equal(t, domain.ItemReasoning, reasoning.Kind())
	assert.Equal(t, "summary of thinking", reasoning.Text())
	require.Len(t, reasoning.RawContent, 1)
	assert.Equal(t, "raw chain", reasoning.RawContent[0].Text)
	assert.Equal(t, "abc123", shapes[4].EncryptedContent)
	assert.Equal(t, domain.ItemType("shell_call"), shapes[6].Kind(), "an item type we do not model keeps its type and fields")
	cached := shapes[8]
	require.NotNil(t, cached.Content.Parts[0].PromptCacheBreakpoint)
	assert.Equal(t, "explicit", cached.Content.Parts[0].PromptCacheBreakpoint.Mode)

	served := shapes[10]
	require.NotNil(t, served.Arbor)
	require.NotNil(t, served.Arbor.Served)
	assert.Equal(t, domain.Served{Provider: "anthropic", Model: "claude-sonnet-5", Rank: 1}, *served.Arbor.Served)
	assert.Equal(t, domain.Usage{Input: 120, Output: 30, CacheRead: 100, Reasoning: 12}, *served.Arbor.Usage)
}

func TestItemConstructors(t *testing.T) {
	for name, tc := range map[string]struct {
		item domain.Item
		want string
	}{
		"user text":       {domain.UserText("hi"), `{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}`},
		"assistant text":  {domain.AssistantText("hello"), `{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"hello"}]}`},
		"system text":     {domain.SystemText("note"), `{"type":"message","role":"system","content":"note"}`},
		"function call":   {domain.FunctionCall("c1", "lookup", `{"q":"x"}`), `{"type":"function_call","callId":"c1","name":"lookup","status":"completed","arguments":"{\"q\":\"x\"}"}`},
		"function result": {domain.FunctionResult("c1", "lookup", "ok"), `{"type":"function_call_result","callId":"c1","name":"lookup","status":"completed","output":"ok"}`},
		"reasoning":       {domain.Reasoning("because"), `{"type":"reasoning","content":[{"type":"input_text","text":"because"}]}`},
	} {
		out, err := json.Marshal(tc.item)
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(out), name)
		assert.NoError(t, tc.item.Check(), name)
	}
}

// Check reports every violation of the protocol's required fields as a
// req.invalid.params detail bound to the field.
func TestItemCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		doc   string
		field string
	}{
		"message without role":          {`{"type":"message","content":"x"}`, "role"},
		"assistant without status":      {`{"role":"assistant","content":[{"type":"output_text","text":"x"}]}`, "status"},
		"assistant with string content": {`{"role":"assistant","status":"completed","content":"x"}`, "content"},
		"system with array content":     {`{"role":"system","content":[{"type":"input_text","text":"x"}]}`, "content"},
		"unknown role":                  {`{"role":"tool","content":"x"}`, "role"},
		"call without callId":           {`{"type":"function_call","name":"n","arguments":"{}"}`, "callId"},
		"call without name":             {`{"type":"function_call","callId":"c","arguments":"{}"}`, "name"},
		"call with non-JSON arguments":  {`{"type":"function_call","callId":"c","name":"n","arguments":"{oops"}`, "arguments"},
		"result without output":         {`{"type":"function_call_result","callId":"c","name":"n","status":"completed"}`, "output"},
		"result without status":         {`{"type":"function_call_result","callId":"c","name":"n","output":"x"}`, "status"},
		"compaction without content":    {`{"type":"compaction"}`, "encrypted_content"},
		"part without type":             {`{"role":"user","content":[{"text":"x"}]}`, "content[0].type"},
	} {
		var item domain.Item
		require.NoError(t, json.Unmarshal([]byte(tc.doc), &item), name)
		err := item.Check()
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid.params"), "%s: code %s", name, domain.CodeOf(err))
		var fields []string
		if de := domain.As(err); de != nil {
			for _, d := range de.Details {
				fields = append(fields, d.Field)
			}
		}
		assert.Contains(t, fields, tc.field, name)
	}
}

func TestItemUnmarshalRejectsNonObjects(t *testing.T) {
	var item domain.Item
	assert.Error(t, json.Unmarshal([]byte(`"text"`), &item))
	assert.Error(t, json.Unmarshal([]byte(`{"role":"user","content":42}`), &item), "content is a string or an array")
}

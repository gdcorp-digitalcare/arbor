package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// serverItem is a server tool item as the Anthropic provider keeps it.
func serverItem(typ, raw string) domain.Item {
	pd, _ := json.Marshal(map[string]any{"provider": "anthropic", "model": "m", "raw": json.RawMessage(raw)})
	return domain.Item{Type: domain.ItemType(typ), ProviderData: pd}
}

func facing(t *testing.T, items ...domain.Item) []string {
	t.Helper()
	raw, err := json.Marshal(items)
	require.NoError(t, err)
	var back []domain.Item
	require.NoError(t, json.Unmarshal(domain.ModelFacingEntries(raw), &back))
	var out []string
	for _, it := range back {
		out = append(out, it.Text())
	}
	return out
}

func TestServerToolItemsReadAsASentence(t *testing.T) {
	items := []domain.Item{
		serverItem("server_tool_use", `{"type":"server_tool_use","id":"s1","name":"web_search","input":{"query":"market hours \"Saturday\""}}`),
		serverItem("web_search_tool_result", `{"type":"web_search_tool_result","tool_use_id":"s1","content":[{"type":"web_search_result","url":"https://a.test","encrypted_content":"ENC"},{"type":"web_search_result","url":"https://b.test","encrypted_content":"ENC"}]}`),
		serverItem("web_search_tool_result", `{"type":"web_search_tool_result","tool_use_id":"s2","content":{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}}`),
		serverItem("server_tool_use", `{"type":"server_tool_use","id":"f1","name":"web_fetch","input":{"url":"https://a.test/x"}}`),
		serverItem("web_fetch_tool_result", `{"type":"web_fetch_tool_result","tool_use_id":"f1","content":{"type":"web_fetch_result","url":"https://a.test/x","content":{"type":"document"}}}`),
		serverItem("server_tool_use", `{"type":"server_tool_use","id":"f2","name":"web_fetch","input":{"url":"https://b.test/y"}}`),
		serverItem("web_fetch_tool_result", `{"type":"web_fetch_tool_result","tool_use_id":"f2","content":{"type":"web_fetch_tool_error","error_code":"url_not_accessible"}}`),
		serverItem("server_tool_use", `{"type":"server_tool_use","id":"c1","name":"code_execution","input":{"code":"print(1)"}}`),
		serverItem("code_execution_tool_result", `{"type":"code_execution_tool_result","tool_use_id":"c1","content":{"stdout":"1"}}`),
	}
	assert.Equal(t, []string{
		`searched the web for "market hours 'Saturday'"`,
		`2 results`,
		`the search failed: max_uses_exceeded`,
		`fetched https://a.test/x`,
		`fetched https://a.test/x: ok`,
		`fetched https://b.test/y`,
		`fetched https://b.test/y: failed (url_not_accessible)`,
		`used the provider's code_execution tool`,
		`used the provider's code_execution_tool_result tool`,
	}, facing(t, items...))
}

func TestAServerToolBlockNeverReachesAReaderRaw(t *testing.T) {
	item := serverItem("web_search_tool_result", `{"type":"web_search_tool_result","tool_use_id":"s1","content":[{"type":"web_search_result","url":"https://a.test","encrypted_content":"SECRETBLOB"}]}`)
	raw, err := json.Marshal([]domain.Item{item, domain.AssistantText("done")})
	require.NoError(t, err)
	got := string(domain.ModelFacingEntries(raw))
	assert.NotContains(t, got, "SECRETBLOB")
	assert.NotContains(t, got, "encrypted_content")
	assert.Contains(t, got, "1 results")
	assert.Contains(t, got, "done", "other items stay")
}

// A block that does not parse, or has no raw, fails closed to the generic
// sentence.
func TestAMalformedServerBlockFailsClosed(t *testing.T) {
	for name, it := range map[string]domain.Item{
		"no provider data":     {Type: "server_tool_use"},
		"raw not an object":    serverItem("server_tool_use", `"nonsense"`),
		"search without query": serverItem("server_tool_use", `{"type":"server_tool_use","name":"web_search","input":{}}`),
		"search input broken":  serverItem("server_tool_use", `{"type":"server_tool_use","name":"web_search","input":"x"}`),
		"fetch without url":    serverItem("server_tool_use", `{"type":"server_tool_use","name":"web_fetch","input":{"url":""}}`),
		"result content odd":   serverItem("web_search_tool_result", `{"type":"web_search_tool_result","content":"oops"}`),
		"fetch result no url":  serverItem("web_fetch_tool_result", `{"type":"web_fetch_tool_result","tool_use_id":"nope","content":{"type":"web_fetch_result"}}`),
	} {
		got := facing(t, it)
		require.Len(t, got, 1, name)
		assert.True(t, strings.HasPrefix(got[0], "used the provider's "), "%s: %q", name, got[0])
		assert.NotContains(t, got[0], "{", name)
	}
}

func TestAQueryIsOneShortLine(t *testing.T) {
	long := strings.Repeat("a", 500)
	got := facing(t, serverItem("server_tool_use", `{"type":"server_tool_use","name":"web_search","input":{"query":"x\ny `+long+`"}}`))
	require.Len(t, got, 1)
	assert.NotContains(t, got[0], "\n")
	assert.Less(t, len(got[0]), 260)
}

// Function items and every other kind are not touched.
func TestFunctionResultsAreNotServerToolItems(t *testing.T) {
	assert.False(t, domain.IsServerToolItem(domain.Item{Type: domain.ItemFunctionCallResult}))
	assert.False(t, domain.IsServerToolItem(domain.Item{Type: "tool_result"}))
	assert.True(t, domain.IsServerToolItem(domain.Item{Type: "web_fetch_tool_result"}))
}

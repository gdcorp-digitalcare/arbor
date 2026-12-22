package match_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/quality/match"
)

// A provider's own tool's blocks reach the judge as one plain sentence each,
// never as the raw block (its encrypted content included).
func TestTheTranscriptTellsAServerToolInASentence(t *testing.T) {
	l := newLedger().actor("r", "support", "")
	data := func(raw string) map[string]any {
		return map[string]any{"provider": "anthropic", "model": "m", "raw": json.RawMessage(raw)}
	}
	l.commit(step{agent: "r", reply: "Here it is.", final: true, items: []map[string]any{
		{"type": "server_tool_use", "id": "s1", "providerData": data(`{"type":"server_tool_use","id":"s1","name":"web_search","input":{"query":"market hours"}}`)},
		{"type": "web_search_tool_result", "providerData": data(`{"type":"web_search_tool_result","tool_use_id":"s1","content":[{"type":"web_search_result","url":"https://a.test","encrypted_content":"ENCRYPTEDBLOB"},{"type":"web_search_result","url":"https://b.test","encrypted_content":"ENCRYPTEDBLOB"}]}`)},
		{"type": "web_search_tool_result", "providerData": data(`{"type":"web_search_tool_result","tool_use_id":"s2","content":{"type":"web_search_tool_result_error","error_code":"unavailable"}}`)},
		{"type": "web_fetch_tool_result", "providerData": "not an object"},
	}})
	text := match.Transcript(l.agents, l.entries, nil, slice(1, 100, 0, "r"), match.Context{})
	assert.Contains(t, text, `server_tool searched the web for "market hours"`)
	assert.Contains(t, text, "2 results")
	assert.Contains(t, text, "the search failed: unavailable")
	assert.Contains(t, text, "used the provider's web_fetch_tool_result tool", "a malformed block fails closed")
	assert.Contains(t, text, "Here it is.")
	assert.NotContains(t, text, "ENCRYPTEDBLOB")
	assert.NotContains(t, text, "encrypted_content")
	assert.NotContains(t, text, "providerData")
}

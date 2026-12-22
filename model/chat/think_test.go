package chat

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestThinkFilterStripsBlocksAcrossChunks(t *testing.T) {
	var f thinkFilter
	var vis, rsn string
	for _, c := range []string{"<thi", "nk>\nplan", "ning</th", "ink>\n\nHello", " world"} {
		v, r := f.feed(c)
		vis += v
		rsn += r
	}
	v, r := f.flush()
	vis += v
	rsn += r
	assert.Equal(t, "\n\nHello world", vis)
	assert.Equal(t, "\nplanning", rsn)
}

func TestThinkFilterPassesPlainTextAndAngleBrackets(t *testing.T) {
	var f thinkFilter
	v, r := f.feed("a < b and <b>bold</b>")
	v2, _ := f.flush()
	assert.Equal(t, "a < b and <b>bold</b>", v+v2)
	assert.Empty(t, r)
}

var known = map[string]bool{"note_write": true, "get_time": true}

func TestRecoverBareJSON(t *testing.T) {
	calls, rest := recoverToolCalls(`{"name": "note_write", "arguments": {"key": "tone", "text": "be kind"}}`, known)
	require.Len(t, calls, 1)
	assert.Equal(t, "note_write", calls[0].Name)
	assert.JSONEq(t, `{"key":"tone","text":"be kind"}`, calls[0].Arguments)
	assert.Empty(t, rest)
}

func TestRecoverWrappedAndTwoCalls(t *testing.T) {
	text := "Checking now.\n<tool_call>\n{\"name\":\"get_time\",\"arguments\":{}}\n</tool_call>\n```json\n{\"name\":\"note_write\",\"parameters\":{\"key\":\"tone\",\"text\":\"x\"}}\n```"
	calls, rest := recoverToolCalls(text, known)
	require.Len(t, calls, 2)
	assert.Equal(t, "get_time", calls[0].Name)
	assert.Equal(t, "note_write", calls[1].Name)
	assert.JSONEq(t, `{"key":"tone","text":"x"}`, calls[1].Arguments)
	assert.Equal(t, "Checking now.", rest)
}

func TestRecoverLeavesUnknownAndPlainJSON(t *testing.T) {
	calls, rest := recoverToolCalls(`{"name": "launch_missiles", "arguments": {}}`, known)
	assert.Nil(t, calls)
	assert.Equal(t, `{"name": "launch_missiles", "arguments": {}}`, rest)
	calls, rest = recoverToolCalls(`Here is data: {"count": 3, "name": "get_time"} and more`, map[string]bool{"other": true})
	assert.Nil(t, calls)
	assert.Contains(t, rest, `"count": 3`)
	calls, _ = recoverToolCalls("plain prose without braces", known)
	assert.Nil(t, calls)
}

func TestRecoverArgumentsAsString(t *testing.T) {
	calls, _ := recoverToolCalls(`{"name":"note_write","arguments":"{\"key\":\"tone\",\"text\":\"calm\"}"}`, known)
	require.Len(t, calls, 1)
	assert.JSONEq(t, `{"key":"tone","text":"calm"}`, calls[0].Arguments)
}

package loop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/loop"
)

// A tool call printed as text (tasks 29c; the live RPG evening, session
// 181f76f6 pos 1643–1650: a whisper ended with <secrets>{"key": "secrets",
// "text": "…"}</secrets> instead of a note_write call). Detected: an
// XML-ish tag named for a declared tool, a declared note key, tool_call or
// function_call, wrapping a JSON object (a note key's tag wrapping text too:
// leaked_described_test.go); a fenced or bare JSON object that names a
// declared tool with its arguments. Everything else passes.
func TestLeakedCallsAreFound(t *testing.T) {
	names := loop.LeakNames([]string{"roll", "note_write", "artifact_patch"}, []string{"secrets", "scene"})
	found := func(text string) []string {
		var out []string
		for _, l := range loop.FindLeakedCalls(text, names) {
			out = append(out, l.Name+":"+text[l.Start:l.End])
		}
		return out
	}
	cases := map[string]struct {
		text string
		want []string
	}{
		"the RPG whisper": {
			"The blade finds its mark. Keep this to yourself.\n<secrets>{\"key\": \"secrets\", \"text\": \"the duke is the cultist\"}</secrets>",
			[]string{`secrets:<secrets>{"key": "secrets", "text": "the duke is the cultist"}</secrets>`}},
		"a tool's tag mid-line": {
			"You swing. <roll>{\"dice\": \"2d6+1\"}</roll> and wait.",
			[]string{`roll:<roll>{"dice": "2d6+1"}</roll>`}},
		"tool_call wrapping a named call": {
			"Let me check.\n<tool_call>\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d20\"}}\n</tool_call>",
			[]string{"tool_call:<tool_call>\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d20\"}}\n</tool_call>"}},
		"function_call, unclosed at the end": {
			"Rolling now <function_call>{\"name\":\"roll\",\"arguments\":{}}",
			[]string{`function_call:<function_call>{"name":"roll","arguments":{}}`}},
		"a fenced named call": {
			"Sure:\n```json\n{\"name\": \"artifact_patch\", \"arguments\": {\"harm\": 1}}\n```\nDone.",
			[]string{"artifact_patch:```json\n{\"name\": \"artifact_patch\", \"arguments\": {\"harm\": 1}}\n```"}},
		"a bare named call (tool/parameters)": {
			"{\"tool\": \"note_write\", \"parameters\": {\"key\": \"scene\", \"text\": \"x\"}}",
			[]string{`note_write:{"tool": "note_write", "parameters": {"key": "scene", "text": "x"}}`}},
		"an OpenAI-shaped function object": {
			`{"type": "function", "function": {"name": "roll", "arguments": "{\"dice\":\"1d6\"}"}}`,
			[]string{`roll:{"type": "function", "function": {"name": "roll", "arguments": "{\"dice\":\"1d6\"}"}}`}},
		"two leaks": {
			"<roll>{\"dice\":\"1d6\"}</roll> then <scene>{\"text\":\"dark\"}</scene>",
			[]string{`roll:<roll>{"dice":"1d6"}</roll>`, `scene:<scene>{"text":"dark"}</scene>`}},

		// what must pass untouched
		"prose with braces":                 {"Use {name} and {place} as placeholders; a set is {1, 2, 3}.", nil},
		"a comparison in prose":             {"If a < b and b > c, then roll < 10 means a miss.", nil},
		"a tag that names nothing declared": {"<thinking>{\"plan\": 1}</thinking> fine", nil},
		// contract change (live RPG rerun N1): a declared note key's tag
		// wrapping prose is a leak now; a tool's tag wrapping prose is not
		"a declared key's tag wrapping prose":    {"<scene>The tavern is dark.</scene>", []string{"scene:<scene>The tavern is dark.</scene>"}},
		"a tool's tag wrapping prose":            {"<roll>a d6, then add sharp</roll>", nil},
		"JSON the user asked for":                {"Here is the character as JSON:\n```json\n{\"name\": \"Wren\", \"class\": \"rogue\", \"harm\": 0}\n```", nil},
		"a bare object naming no tool":           {"{\"name\": \"Wren\", \"arguments\": [\"she is right\"]}", nil},
		"a code sample naming another tool":      {"An example call:\n```json\n{\"name\": \"get_weather\", \"arguments\": {\"city\": \"Oslo\"}}\n```", nil},
		"a Go code sample":                       {"```go\nfunc roll() map[string]int { return map[string]int{\"d\": 6} }\n```", nil},
		"a declared name without arguments":      {"{\"name\": \"roll\"}", nil},
		"html in a coding answer":                {"Wrap it as <div>{props.children}</div> in JSX.", nil},
		"a tag inside a code sample is a sample": {"```xml\n<tool_call>{\"name\": \"lookup\", \"arguments\": {}}</tool_call>\n```", nil},
	}
	for name, c := range cases {
		assert.Equal(t, c.want, found(c.text), name)
	}
}

func TestStripLeakedCallsKeepsTheRest(t *testing.T) {
	names := loop.LeakNames([]string{"roll"}, []string{"secrets"})
	text := "The blade finds its mark.\n\n<secrets>{\"key\": \"secrets\", \"text\": \"x\"}</secrets>\n\nWhat do you do?"
	assert.Equal(t, "The blade finds its mark.\n\nWhat do you do?", loop.StripLeakedCalls(text, names))
	only := "<roll>{\"dice\":\"1d6\"}</roll>"
	assert.Equal(t, "", loop.StripLeakedCalls(only, names))
}

// The streaming hold-back forwards every byte of a reply without a leak,
// whatever the chunking, and never a byte of a leaked block.
func TestTheStreamingHoldBack(t *testing.T) {
	names := loop.LeakNames([]string{"roll", "note_write"}, []string{"secrets"})
	clean := []string{
		"Use {name} and {place} as placeholders; a set is {1, 2, 3}.",
		"If a < b and b > c, then roll < 10 means a miss. <roll> alone is prose.",
		"<thinking>{\"plan\": 1}</thinking> fine",
		"Here is the sheet:\n```json\n{\"name\": \"Wren\", \"harm\": 0}\n```\nand `inline` code, ``two``.",
		"```go\nfunc roll() map[string]int { return map[string]int{\"d\": 6} }\n```\n",
		"An unclosed { brace at the end",
		"An unclosed <roll>{\"dice\": 1} that goes on in prose",
		"Wrap it as <div>{props.children}</div> in JSX.",
	}
	for _, text := range clean {
		for _, size := range []int{1, 2, 3, 7, 1000} {
			assert.Equal(t, text, loop.StreamThroughLeakFilter(text, names, size), "%q in chunks of %d", text, size)
		}
	}
	leaky := map[string]string{
		"The blade.\n<secrets>{\"key\": \"secrets\", \"text\": \"the duke\"}</secrets>\nWhat now?": "The blade.\n\nWhat now?",
		"Rolling <tool_call>{\"name\":\"roll\",\"arguments\":{\"the duke\":1}}</tool_call>":        "Rolling ",
		"Ok:\n```json\n{\"name\": \"note_write\", \"arguments\": {\"text\": \"the duke\"}}\n```":   "Ok:\n",
		"{\"tool\": \"roll\", \"parameters\": {\"x\": \"the duke\"}} then prose":                   " then prose",
		"Unclosed at the end <roll>{\"dice\": \"the duke\"}":                                       "Unclosed at the end ",
	}
	for text, want := range leaky {
		for _, size := range []int{1, 2, 5, 1000} {
			assert.Equal(t, want, loop.StreamThroughLeakFilter(text, names, size), "%q in chunks of %d", text, size)
		}
	}
}

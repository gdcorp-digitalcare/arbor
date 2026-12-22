package chat

import (
	"bytes"
	"encoding/json"
	"strings"
)

// recoveredCall is a tool call a small model wrote as text instead of
// emitting natively: a bare JSON object {"name": ..., "arguments": {...}}
// (optionally wrapped in <tool_call> tags or a ```json fence), naming a tool
// the request declared. 1-bit and other heavily quantized models do this
// often enough that treating it as a real call is the difference between
// an agent that uses its tools and one that narrates them.
type recoveredCall struct {
	Name      string
	Arguments string // a JSON object
}

// recoverToolCalls returns the calls encoded as text, in order, and the
// visible text that remains once they are removed. It only recovers objects
// whose name is in known; anything else is left as text. Returns nil when
// nothing was recovered.
func recoverToolCalls(text string, known map[string]bool) ([]recoveredCall, string) {
	if len(known) == 0 || !strings.Contains(text, "\"name\"") {
		return nil, text
	}
	var calls []recoveredCall
	var rest strings.Builder
	s := text
	for s != "" {
		start := strings.IndexByte(s, '{')
		if start < 0 {
			rest.WriteString(s)
			break
		}
		end := matchBrace(s, start)
		if end < 0 {
			rest.WriteString(s)
			break
		}
		obj := s[start : end+1]
		var c struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Params    json.RawMessage `json:"parameters"`
		}
		if json.Unmarshal([]byte(obj), &c) == nil && c.Name != "" && known[c.Name] {
			raw := c.Arguments
			if len(raw) == 0 {
				raw = c.Params
			}
			calls = append(calls, recoveredCall{Name: c.Name, Arguments: objectOf(raw)})
			rest.WriteString(stripWrappers(s[:start]))
			s = s[end+1:]
			continue
		}
		rest.WriteString(s[:end+1])
		s = s[end+1:]
	}
	if len(calls) == 0 {
		return nil, text
	}
	return calls, strings.TrimSpace(stripWrappers(rest.String()))
}

// objectOf returns raw as a JSON object: itself when it is one, the object
// inside when it is a JSON string holding one, {} otherwise.
func objectOf(raw json.RawMessage) string {
	s := bytes.TrimSpace(raw)
	if len(s) > 0 && s[0] == '"' {
		var inner string
		if json.Unmarshal(s, &inner) == nil {
			s = bytes.TrimSpace([]byte(inner))
		}
	}
	var obj map[string]json.RawMessage
	if len(s) == 0 || json.Unmarshal(s, &obj) != nil || obj == nil {
		return "{}"
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return "{}"
	}
	return string(out)
}

// matchBrace returns the index of the brace closing the one at start,
// honoring JSON strings, or -1.
func matchBrace(s string, start int) int {
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		ch := s[i]
		switch {
		case esc:
			esc = false
		case inStr && ch == '\\':
			esc = true
		case ch == '"':
			inStr = !inStr
		case inStr:
		case ch == '{':
			depth++
		case ch == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// stripWrappers removes the tags and fences models put around text calls.
func stripWrappers(s string) string {
	for _, w := range []string{"<tool_call>", "</tool_call>", "<|tool_call|>", "```json", "```"} {
		s = strings.ReplaceAll(s, w, "")
	}
	return s
}

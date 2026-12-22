package anthropic_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/anthropic"
	"github.com/loaapp/arbor/model/modeltest"
)

func TestConformance(t *testing.T) {
	modeltest.Run(t, func(ep model.Endpoint) (model.Provider, error) { return anthropic.New(ep) }, wire{})
}

// wire speaks the Messages API for the conformance suite's fake server.
type wire struct{}

type wireBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

type wireMessage struct {
	Role    string      `json:"role"`
	Content []wireBlock `json:"content"`
}

// resultText reads a tool_result's content: a string, or text blocks.
func resultText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []wireBlock
	require.NoError(t, json.Unmarshal(raw, &blocks), "tool_result content is a string or an array of blocks: %s", raw)
	var out []string
	for _, b := range blocks {
		if b.Type == "text" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

func (wire) Decode(t *testing.T, r *http.Request, body []byte) modeltest.Seen {
	t.Helper()
	require.Equal(t, http.MethodPost, r.Method)
	require.Equal(t, "/v1/messages", r.URL.Path)
	require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
	var req struct {
		Model       string        `json:"model"`
		System      []wireBlock   `json:"system"`
		Messages    []wireMessage `json:"messages"`
		Stream      bool          `json:"stream"`
		MaxTokens   int           `json:"max_tokens"`
		Temperature *float64      `json:"temperature"`
		Tools       []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(body, &req), "request body: %s", body)
	seen := modeltest.Seen{Model: req.Model, Stream: req.Stream, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	require.NoError(t, json.Unmarshal(body, &seen.Body))
	for _, tool := range req.Tools {
		require.NotEmpty(t, tool.InputSchema, "every tool carries an input schema")
		seen.Tools = append(seen.Tools, tool.Name)
	}
	var system []string
	for _, b := range req.System {
		require.Equal(t, "text", b.Type)
		system = append(system, b.Text)
	}
	seen.Instructions = strings.Join(system, "\n")
	for n, m := range req.Messages {
		if n > 0 {
			require.NotEqual(t, req.Messages[n-1].Role, m.Role, "roles alternate")
		}
		require.NotEmpty(t, m.Content, "a message has content")
		switch m.Role {
		case "assistant":
			turn := modeltest.Turn{Role: "assistant"}
			var text []string
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					text = append(text, b.Text)
				case "tool_use":
					turn.Calls = append(turn.Calls, modeltest.SeenCall{ID: b.ID, Name: b.Name, Arguments: string(b.Input)})
				}
			}
			turn.Text = strings.Join(text, "\n")
			seen.Turns = append(seen.Turns, turn)
		case "user":
			// Results are their own turns; the text around them is the user's.
			var text []string
			flush := func() {
				if text != nil {
					seen.Turns = append(seen.Turns, modeltest.Turn{Role: "user", Text: strings.Join(text, "\n")})
					text = nil
				}
			}
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					text = append(text, b.Text)
				case "tool_result":
					flush()
					seen.Turns = append(seen.Turns, modeltest.Turn{Role: "tool", CallID: b.ToolUseID, Output: resultText(t, b.Content)})
				}
			}
			flush()
		default:
			t.Fatalf("unexpected role %q", m.Role)
		}
	}
	return seen
}

func stopReason(reply modeltest.Reply) string {
	switch {
	case reply.Finish == "length":
		return "max_tokens"
	case reply.Finish == "content_filter":
		return "refusal"
	case reply.Finish == "tool_calls", reply.Finish == "" && len(reply.Calls) > 0:
		return "tool_use"
	}
	return "end_turn"
}

// input is a call's arguments as the API's `input`: the object, or, for
// arguments that are no object, a JSON string holding them (a blocking
// reply is one JSON document and cannot carry anything unparsable).
func input(c modeltest.Call) json.RawMessage {
	args := strings.Join(c.Args, "")
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &obj) == nil && obj != nil {
		return json.RawMessage(args)
	}
	raw, _ := json.Marshal(args)
	return raw
}

func (wire) Render(w http.ResponseWriter, reply modeltest.Reply, stream bool) {
	u := reply.Usage
	if !stream {
		content := []map[string]any{}
		if len(reply.Reasoning) > 0 {
			content = append(content, map[string]any{"type": "thinking", "thinking": strings.Join(reply.Reasoning, ""), "signature": "sig-1"})
		}
		if len(reply.Text) > 0 {
			content = append(content, map[string]any{"type": "text", "text": strings.Join(reply.Text, "")})
		}
		for _, c := range reply.Calls {
			content = append(content, map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": input(c)})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": reply.ID, "type": "message", "role": "assistant", "model": reply.Model, "content": content,
			"stop_reason": stopReason(reply), "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": u.Input, "output_tokens": u.Output,
				"cache_read_input_tokens": u.CacheRead, "cache_creation_input_tokens": u.CacheWrite},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		raw, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	event("message_start", map[string]any{"message": map[string]any{
		"id": reply.ID, "type": "message", "role": "assistant", "model": reply.Model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": u.Input, "output_tokens": 1,
			"cache_read_input_tokens": u.CacheRead, "cache_creation_input_tokens": u.CacheWrite},
	}})
	event("ping", map[string]any{})
	index := 0
	block := func(start map[string]any, deltas ...map[string]any) {
		event("content_block_start", map[string]any{"index": index, "content_block": start})
		for _, d := range deltas {
			event("content_block_delta", map[string]any{"index": index, "delta": d})
		}
		event("content_block_stop", map[string]any{"index": index})
		index++
	}
	if len(reply.Reasoning) > 0 {
		var deltas []map[string]any
		for _, r := range reply.Reasoning {
			deltas = append(deltas, map[string]any{"type": "thinking_delta", "thinking": r})
		}
		deltas = append(deltas, map[string]any{"type": "signature_delta", "signature": "sig-1"})
		block(map[string]any{"type": "thinking", "thinking": "", "signature": ""}, deltas...)
	}
	if len(reply.Text) > 0 {
		var deltas []map[string]any
		for _, s := range reply.Text {
			deltas = append(deltas, map[string]any{"type": "text_delta", "text": s})
		}
		block(map[string]any{"type": "text", "text": ""}, deltas...)
	}
	for _, c := range reply.Calls {
		var deltas []map[string]any
		for _, frag := range c.Args {
			deltas = append(deltas, map[string]any{"type": "input_json_delta", "partial_json": frag})
		}
		block(map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": map[string]any{}}, deltas...)
	}
	event("message_delta", map[string]any{
		"delta": map[string]any{"stop_reason": stopReason(reply), "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": u.Output},
	})
	event("message_stop", map[string]any{})
}

func (wire) Authorized(h http.Header, key string) bool {
	return h.Get("x-api-key") == key
}

func (wire) ErrorBody(kind string) string {
	switch kind {
	case "context_length":
		return `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 215007 tokens > 200000 maximum"},"request_id":"req_1"}`
	case "content_filter":
		return `{"type":"error","error":{"type":"invalid_request_error","message":"Output blocked by content filtering policy"},"request_id":"req_1"}`
	}
	return `{"type":"error","error":{"type":"api_error","message":"boom"},"request_id":"req_1"}`
}

// The Messages API reports cache reads and cache writes; it has no bucket
// for thinking tokens, which are part of the output.
func (wire) Expressible(u domain.Usage) domain.Usage {
	u.Reasoning = 0
	return u
}

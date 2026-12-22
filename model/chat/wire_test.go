package chat_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
	"github.com/loaapp/arbor/model/modeltest"
)

func TestConformance(t *testing.T) {
	modeltest.Run(t, func(ep model.Endpoint) (model.Provider, error) { return chat.New(ep) }, wire{})
}

// wire speaks Chat Completions for the conformance suite's fake server.
type wire struct{}

type wireMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

func contentText(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(raw, &parts), "content is a string or an array of parts: %s", raw)
	var out []string
	for _, p := range parts {
		if p.Type == "text" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

func (wire) Decode(t *testing.T, r *http.Request, body []byte) modeltest.Seen {
	t.Helper()
	require.Equal(t, http.MethodPost, r.Method)
	require.Equal(t, "/chat/completions", r.URL.Path)
	var req struct {
		Model       string        `json:"model"`
		Messages    []wireMessage `json:"messages"`
		Stream      bool          `json:"stream"`
		MaxTokens   int           `json:"max_tokens"`
		Temperature *float64      `json:"temperature"`
		Tools       []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(body, &req), "request body: %s", body)
	seen := modeltest.Seen{Model: req.Model, Stream: req.Stream, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	require.NoError(t, json.Unmarshal(body, &seen.Body))
	for _, tool := range req.Tools {
		require.Equal(t, "function", tool.Type)
		seen.Tools = append(seen.Tools, tool.Function.Name)
	}
	var system []string
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			system = append(system, contentText(t, m.Content))
		case "user":
			seen.Turns = append(seen.Turns, modeltest.Turn{Role: "user", Text: contentText(t, m.Content)})
		case "assistant":
			turn := modeltest.Turn{Role: "assistant", Text: contentText(t, m.Content)}
			for _, c := range m.ToolCalls {
				turn.Calls = append(turn.Calls, modeltest.SeenCall{ID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments})
			}
			seen.Turns = append(seen.Turns, turn)
		case "tool":
			seen.Turns = append(seen.Turns, modeltest.Turn{Role: "tool", CallID: m.ToolCallID, Output: contentText(t, m.Content)})
		default:
			t.Fatalf("unexpected role %q", m.Role)
		}
	}
	seen.Instructions = strings.Join(system, "\n")
	return seen
}

func finish(reply modeltest.Reply) string {
	switch {
	case reply.Finish != "":
		return reply.Finish
	case len(reply.Calls) > 0:
		return "tool_calls"
	}
	return "stop"
}

func usage(u domain.Usage) map[string]any {
	prompt := u.Input + u.CacheRead
	return map[string]any{
		"prompt_tokens": prompt, "completion_tokens": u.Output, "total_tokens": prompt + u.Output,
		"prompt_tokens_details":     map[string]any{"cached_tokens": u.CacheRead},
		"completion_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning},
	}
}

func (wire) Render(w http.ResponseWriter, reply modeltest.Reply, stream bool) {
	if !stream {
		msg := map[string]any{"role": "assistant", "content": strings.Join(reply.Text, "")}
		if len(reply.Reasoning) > 0 {
			msg["reasoning_content"] = strings.Join(reply.Reasoning, "")
		}
		var calls []map[string]any
		for _, c := range reply.Calls {
			calls = append(calls, map[string]any{"id": c.ID, "type": "function",
				"function": map[string]any{"name": c.Name, "arguments": strings.Join(c.Args, "")}})
		}
		if calls != nil {
			msg["tool_calls"] = calls
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": reply.ID, "model": reply.Model, "usage": usage(reply.Usage),
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish(reply)}},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, fin string) {
		choice := map[string]any{"index": 0, "delta": delta}
		if fin != "" {
			choice["finish_reason"] = fin
		}
		raw, _ := json.Marshal(map[string]any{"id": reply.ID, "model": reply.Model, "choices": []map[string]any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	chunk(map[string]any{"role": "assistant", "content": ""}, "")
	for _, r := range reply.Reasoning {
		chunk(map[string]any{"reasoning_content": r}, "")
	}
	for _, s := range reply.Text {
		chunk(map[string]any{"content": s}, "")
	}
	for i, c := range reply.Calls {
		for n, frag := range c.Args {
			fn := map[string]any{"arguments": frag}
			call := map[string]any{"index": i, "function": fn}
			if n == 0 {
				call["id"], call["type"] = c.ID, "function"
				fn["name"] = c.Name
			}
			chunk(map[string]any{"tool_calls": []map[string]any{call}}, "")
		}
	}
	chunk(map[string]any{}, finish(reply))
	raw, _ := json.Marshal(map[string]any{"id": reply.ID, "model": reply.Model, "choices": []any{}, "usage": usage(reply.Usage)})
	fmt.Fprintf(w, "data: %s\n\n", raw)
	io.WriteString(w, "data: [DONE]\n\n")
}

func (wire) Authorized(h http.Header, key string) bool {
	return h.Get("Authorization") == "Bearer "+key
}

func (wire) ErrorBody(kind string) string {
	switch kind {
	case "context_length":
		return `{"error":{"message":"This model's maximum context length is 8192 tokens. However, your messages resulted in 9000 tokens.","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`
	case "content_filter":
		return `{"error":{"message":"The response was filtered due to the prompt triggering the content management policy.","type":"invalid_request_error","code":"content_filter"}}`
	}
	return `{"error":{"message":"boom","type":"server_error"}}`
}

// Chat Completions reports cached prompt tokens and reasoning tokens; it
// has no cache writes.
func (wire) Expressible(u domain.Usage) domain.Usage {
	u.CacheWrite = 0
	return u
}

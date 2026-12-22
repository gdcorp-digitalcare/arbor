package responses_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/modeltest"
	"github.com/loaapp/arbor/model/responses"
)

func TestConformance(t *testing.T) {
	modeltest.Run(t, func(ep model.Endpoint) (model.Provider, error) { return responses.New(ep) }, wire{})
}

// wire speaks the Responses API for the conformance suite's fake server.
type wire struct{}

type wireItem struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Output    string `json:"output"`
}

func (i wireItem) text(partType string) string {
	var out []string
	for _, p := range i.Content {
		if p.Type == partType {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

func (wire) Decode(t *testing.T, r *http.Request, body []byte) modeltest.Seen {
	t.Helper()
	require.Equal(t, http.MethodPost, r.Method)
	require.Equal(t, "/responses", r.URL.Path)
	var req struct {
		Model        string     `json:"model"`
		Instructions string     `json:"instructions"`
		Input        []wireItem `json:"input"`
		Stream       bool       `json:"stream"`
		MaxTokens    int        `json:"max_output_tokens"`
		Temperature  *float64   `json:"temperature"`
		Tools        []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(body, &req), "request body: %s", body)
	seen := modeltest.Seen{Model: req.Model, Stream: req.Stream, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	require.NoError(t, json.Unmarshal(body, &seen.Body))
	for _, tool := range req.Tools {
		require.Equal(t, "function", tool.Type)
		seen.Tools = append(seen.Tools, tool.Name)
	}
	var system []string
	if req.Instructions != "" {
		system = append(system, req.Instructions)
	}
	// The API has no assistant turn: a message and the calls after it are
	// separate items, which the neutral view shows as one turn.
	open := false
	for _, it := range req.Input {
		switch {
		case it.Type == "message" && it.Role == "system":
			open = false
			system = append(system, it.text("input_text"))
		case it.Type == "message" && it.Role == "user":
			open = false
			seen.Turns = append(seen.Turns, modeltest.Turn{Role: "user", Text: it.text("input_text")})
		case it.Type == "message" && it.Role == "assistant":
			open = true
			seen.Turns = append(seen.Turns, modeltest.Turn{Role: "assistant", Text: it.text("output_text")})
		case it.Type == "function_call":
			if !open {
				open = true
				seen.Turns = append(seen.Turns, modeltest.Turn{Role: "assistant"})
			}
			turn := &seen.Turns[len(seen.Turns)-1]
			turn.Calls = append(turn.Calls, modeltest.SeenCall{ID: it.CallID, Name: it.Name, Arguments: it.Arguments})
		case it.Type == "function_call_output":
			open = false
			seen.Turns = append(seen.Turns, modeltest.Turn{Role: "tool", CallID: it.CallID, Output: it.Output})
		default:
			t.Fatalf("unexpected input item %q with role %q", it.Type, it.Role)
		}
	}
	seen.Instructions = strings.Join(system, "\n")
	return seen
}

func usage(u domain.Usage) map[string]any {
	input := u.Input + u.CacheRead
	return map[string]any{
		"input_tokens": input, "output_tokens": u.Output, "total_tokens": input + u.Output,
		"input_tokens_details":  map[string]any{"cached_tokens": u.CacheRead},
		"output_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning},
	}
}

// outputItems are the reply's output items as the API orders them:
// reasoning, the message, the function calls.
func outputItems(reply modeltest.Reply) []map[string]any {
	items := []map[string]any{}
	if len(reply.Reasoning) > 0 {
		items = append(items, map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "gAAAA-sealed",
			"summary": []map[string]any{{"type": "summary_text", "text": strings.Join(reply.Reasoning, "")}}})
	}
	if len(reply.Text) > 0 {
		items = append(items, map[string]any{"type": "message", "id": "msg_1", "status": "completed", "role": "assistant",
			"content": []map[string]any{{"type": "output_text", "text": strings.Join(reply.Text, ""), "annotations": []any{}}}})
	}
	for i, c := range reply.Calls {
		items = append(items, map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", i), "status": "completed",
			"call_id": c.ID, "name": c.Name, "arguments": strings.Join(c.Args, "")})
	}
	return items
}

func response(reply modeltest.Reply, status string, output []map[string]any) map[string]any {
	resp := map[string]any{"id": reply.ID, "object": "response", "model": reply.Model, "status": status, "output": output,
		"error": nil, "incomplete_details": nil, "usage": nil}
	if status == "in_progress" {
		return resp
	}
	resp["usage"] = usage(reply.Usage)
	switch reply.Finish {
	case "length":
		resp["status"] = "incomplete"
		resp["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	case "content_filter":
		resp["status"] = "incomplete"
		resp["incomplete_details"] = map[string]any{"reason": "content_filter"}
	}
	return resp
}

func (wire) Render(w http.ResponseWriter, reply modeltest.Reply, stream bool) {
	items := outputItems(reply)
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response(reply, "completed", items))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	seq := 0
	event := func(name string, fields map[string]any) {
		fields["type"] = name
		fields["sequence_number"] = seq
		seq++
		raw, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	event("response.created", map[string]any{"response": response(reply, "in_progress", []map[string]any{})})
	event("response.in_progress", map[string]any{"response": response(reply, "in_progress", []map[string]any{})})
	for n, item := range items {
		opened := map[string]any{"type": item["type"], "id": item["id"], "status": "in_progress"}
		var fragments []string
		var deltaEvent string
		switch item["type"] {
		case "reasoning":
			opened["summary"] = []any{}
			fragments, deltaEvent = reply.Reasoning, "response.reasoning_summary_text.delta"
		case "message":
			opened["role"], opened["content"] = "assistant", []any{}
			fragments, deltaEvent = reply.Text, "response.output_text.delta"
		case "function_call":
			call := reply.Calls[n-(len(items)-len(reply.Calls))]
			opened["call_id"], opened["name"], opened["arguments"] = call.ID, call.Name, ""
			fragments, deltaEvent = call.Args, "response.function_call_arguments.delta"
		}
		event("response.output_item.added", map[string]any{"output_index": n, "item": opened})
		for _, f := range fragments {
			event(deltaEvent, map[string]any{"output_index": n, "item_id": item["id"], "delta": f})
		}
		event("response.output_item.done", map[string]any{"output_index": n, "item": item})
	}
	final := response(reply, "completed", items)
	name := "response.completed"
	if final["status"] == "incomplete" {
		name = "response.incomplete"
	}
	event(name, map[string]any{"response": final})
}

func (wire) Authorized(h http.Header, key string) bool {
	return h.Get("Authorization") == "Bearer "+key
}

func (wire) ErrorBody(kind string) string {
	switch kind {
	case "context_length":
		return `{"error":{"message":"Your input exceeds the context window of this model. Please adjust your input and try again.","type":"invalid_request_error","param":"input","code":"context_length_exceeded"}}`
	case "content_filter":
		return `{"error":{"message":"Invalid prompt: your prompt was flagged as potentially violating our usage policy. Please try again with a different prompt.","type":"invalid_request_error","param":null,"code":"content_policy_violation"}}`
	}
	return `{"error":{"message":"boom","type":"server_error","param":null,"code":null}}`
}

// The Responses API reports cached input tokens and reasoning tokens; it
// caches on its own and has no cache writes.
func (wire) Expressible(u domain.Usage) domain.Usage {
	u.CacheWrite = 0
	return u
}

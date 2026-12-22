package chat_test

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/model/modeltest"
)

// Accepts is what a strict chat template refuses (llama.cpp --jinja with a
// Qwen-family template, which raises "System message must be at the
// beginning" and "No user query found in messages"; Gemma- and
// Mistral-family templates, which raise "Conversation roles must
// alternate"): one system message and it is first, then the user's turn,
// then roles alternate, every tool message answering the assistant turn
// before it.
func (wire) Accepts(seen modeltest.Seen) error {
	var msgs []struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"tool_call_id"`
		ToolCalls  []struct {
			ID string `json:"id"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(seen.Body["messages"], &msgs); err != nil {
		return err
	}
	if len(msgs) == 0 {
		return errors.New("no messages")
	}
	i := 0
	if msgs[0].Role == "system" {
		i = 1
	}
	if i >= len(msgs) || msgs[i].Role != "user" {
		return errors.New("the first message after the system message must be the user's")
	}
	users := 0
	var open map[string]bool // the calls of the last assistant turn
	prev := ""
	for n, m := range msgs[i:] {
		switch m.Role {
		case "system":
			return fmt.Errorf("message %d: System message must be at the beginning", n+i)
		case "user":
			users++
			if prev == "user" {
				return fmt.Errorf("message %d: Conversation roles must alternate", n+i)
			}
		case "assistant":
			if prev == "assistant" {
				return fmt.Errorf("message %d: Conversation roles must alternate", n+i)
			}
			open = map[string]bool{}
			for _, c := range m.ToolCalls {
				open[c.ID] = true
			}
		case "tool":
			if prev != "assistant" && prev != "tool" {
				return fmt.Errorf("message %d: a tool message must follow the assistant's calls", n+i)
			}
			if !open[m.ToolCallID] {
				return fmt.Errorf("message %d: a result for call %q the assistant did not make", n+i, m.ToolCallID)
			}
		default:
			return fmt.Errorf("message %d: role %q", n+i, m.Role)
		}
		if len(m.Content) == 0 || string(m.Content) == "null" {
			if m.Role != "assistant" || len(m.ToolCalls) == 0 {
				return fmt.Errorf("message %d: no content", n+i)
			}
		}
		prev = m.Role
	}
	if users == 0 {
		return errors.New("No user query found in messages")
	}
	return nil
}

package anthropic_test

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/model/modeltest"
)

// Accepts is what the Messages API refuses: no messages, a first message
// that is not the user's, two consecutive messages of one role, an empty
// content list or an empty text block, and a tool_result that does not
// answer a tool_use of the assistant message right before it.
func (wire) Accepts(seen modeltest.Seen) error {
	var msgs []struct {
		Role    string `json:"role"`
		Content []struct {
			Type      string  `json:"type"`
			Text      *string `json:"text"`
			ID        string  `json:"id"`
			ToolUseID string  `json:"tool_use_id"`
		} `json:"content"`
	}
	if err := json.Unmarshal(seen.Body["messages"], &msgs); err != nil {
		return err
	}
	if len(msgs) == 0 {
		return errors.New("messages: at least one message is required")
	}
	if msgs[0].Role != "user" {
		return errors.New("messages: the first message must use the user role")
	}
	var calls map[string]bool
	for n, m := range msgs {
		if n > 0 && msgs[n-1].Role == m.Role {
			return fmt.Errorf("messages.%d: roles must alternate between user and assistant", n)
		}
		if len(m.Content) == 0 {
			return fmt.Errorf("messages.%d: content must be non-empty", n)
		}
		answered := map[string]bool{}
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				if b.Text == nil || *b.Text == "" {
					return fmt.Errorf("messages.%d: text content blocks must be non-empty", n)
				}
			case "tool_result":
				if m.Role != "user" || !calls[b.ToolUseID] {
					return fmt.Errorf("messages.%d: tool_result %q has no tool_use in the previous message", n, b.ToolUseID)
				}
				answered[b.ToolUseID] = true
			}
		}
		if m.Role == "user" && n > 0 {
			for id := range calls {
				if !answered[id] {
					return fmt.Errorf("messages.%d: tool_use %q has no tool_result right after it", n, id)
				}
			}
		}
		calls = map[string]bool{}
		if m.Role == "assistant" {
			for _, b := range m.Content {
				if b.Type == "tool_use" {
					calls[b.ID] = true
				}
			}
		}
	}
	return nil
}

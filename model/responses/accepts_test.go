package responses_test

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/model/modeltest"
)

// Accepts is what the Responses API refuses: an empty input, and a
// function_call_output with no function_call before it. It has no
// assistant-first or alternation rule, and a system or developer message
// may stand anywhere in the input.
func (wire) Accepts(seen modeltest.Seen) error {
	var in []struct {
		Type   string `json:"type"`
		Role   string `json:"role"`
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(seen.Body["input"], &in); err != nil {
		return err
	}
	if len(in) == 0 {
		return errors.New("input: at least one item is required")
	}
	called := map[string]bool{}
	for n, it := range in {
		switch it.Type {
		case "function_call":
			called[it.CallID] = true
		case "function_call_output":
			if !called[it.CallID] {
				return fmt.Errorf("input.%d: no tool call found for function call output with call_id %s", n, it.CallID)
			}
		}
	}
	return nil
}

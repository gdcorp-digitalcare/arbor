package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A tool runs on a goroutine of its own, out of reach of the runtime's
// recover around the behavior (review of 9703aa0, finding 2): its panic is
// the turn's failure (the runtime ends the turn as a crash), never the
// node's death.
func TestAToolPanicIsTheTurnsFailure(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "boom", `{}`)}}, {text: "never asked"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)}))
	req.Tools = append(req.Tools, domain.LoopTool{Name: "boom", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			var m map[string]int
			m["x"]++ // a nil map: the tool's bug
			return nil, nil
		}})
	_, err := h.engine.Run(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "panicked")
	assert.Contains(t, err.Error(), "boom")
}

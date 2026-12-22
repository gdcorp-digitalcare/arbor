package loop_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// Config.Knob (the node's live settings) overrides MaxCalls for the turns
// that start after it changes; a knob that answers nothing usable leaves
// the config's value.
func TestKnobOverridesMaxCalls(t *testing.T) {
	knob := map[string]string{domain.TunableMaxCalls: "3"}
	var mu sync.Mutex
	h := newHarness(t, func(c *loop.Config) {
		c.MaxCalls = 25
		c.Knob = func(k string) string { mu.Lock(); defer mu.Unlock(); return knob[k] }
	})
	for range 5 {
		h.gw.plan = append(h.gw.plan, reply{calls: []domain.Item{call("c", "echo", `{"text":"again"}`)}})
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	assert.Equal(t, 4, res.Calls, "3 with tools, then the closing call (TestMaxCallsEndsTheTurn)")

	mu.Lock()
	knob[domain.TunableMaxCalls] = "nope"
	mu.Unlock()
	h2 := newHarness(t, func(c *loop.Config) {
		c.MaxCalls = 2
		c.Knob = func(k string) string { mu.Lock(); defer mu.Unlock(); return knob[k] }
	})
	for range 5 {
		h2.gw.plan = append(h2.gw.plan, reply{calls: []domain.Item{call("c", "echo", `{"text":"again"}`)}})
	}
	res = h2.run(h2.request(h2.turn([]domain.Message{h2.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, 3, res.Calls, "an unusable knob falls back to the config: 2, and the closing call")
}

// Config.Knob overrides MaxParallelTools: at one, calls run in order.
func TestKnobOverridesMaxParallelTools(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) {
		c.MaxParallelTools = 8
		c.Knob = func(k string) string {
			if k == domain.TunableMaxParallelTool {
				return "1"
			}
			return ""
		}
	})
	var mu sync.Mutex
	var trace []string
	mark := func(s string) {
		mu.Lock()
		trace = append(trace, s)
		mu.Unlock()
	}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "step", `{"n":"1"}`), call("c2", "step", `{"n":"2"}`), call("c3", "step", `{"n":"3"}`)}},
		{text: "done"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "step", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				N string `json:"n"`
			}
			_ = json.Unmarshal(args, &in)
			mark("start " + in.N)
			mark("end " + in.N)
			return args, nil
		}}}
	h.run(req)
	assert.Equal(t, []string{"start 1", "end 1", "start 2", "end 2", "start 3", "end 3"}, trace)
}

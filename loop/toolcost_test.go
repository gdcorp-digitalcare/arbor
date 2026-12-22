package loop_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model/price"
)

type toolPricerFunc func(ctx context.Context, req price.ToolRequest) (domain.Cost, error)

func (f toolPricerFunc) PriceTool(ctx context.Context, req price.ToolRequest) (domain.Cost, error) {
	return f(ctx, req)
}

// Every tool call is a cost record (§10.5). A tool that knows what it cost
// reports it through its call's handle and that wins; a tool that does not is
// priced by name from the sheet; the rest are recorded unpriced. Tool spend
// rolls into the step's tool_micros beside the model's.
func TestToolCostsComeFromTheToolOrTheSheet(t *testing.T) {
	pricer := toolPricerFunc(func(_ context.Context, req price.ToolRequest) (domain.Cost, error) {
		if req.Tool == "lookup" {
			return domain.Priced(40, domain.CostFromSheet, "sheet-v1"), nil
		}
		return domain.Unpriced(), nil
	})
	h := newHarness(t, func(c *loop.Config) { c.ToolPricer = pricer })
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "meter", `{}`), call("c2", "lookup", `{}`), call("c3", "echo", `{"text":"x"}`)}},
		{text: "done"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	obj := json.RawMessage(`{"type":"object"}`)
	req.Tools = []domain.LoopTool{
		{Name: "meter", Parameters: obj, Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			call.ReportCost(domain.Priced(200, domain.CostFromProvider, ""))
			call.ReportCost(domain.Priced(50, domain.CostFromProvider, "")) // a second report adds to the first
			return json.RawMessage(`{"ok":true}`), nil
		}},
		{Name: "lookup", Parameters: obj, Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"ip":"1.2.3.4"}`), nil
		}},
	}
	res := h.run(req)
	assert.Equal(t, "done", res.Reply)
	require.Len(t, h.checkpoints, 5, "the model response, three tool results, the reply")

	meter := h.checkpoints[1]
	require.Len(t, meter.calls(), 1)
	assert.Equal(t, domain.CostCall{Kind: domain.CostKindTool, Name: "meter", Cost: domain.Cost{Priced: true, Total: 250, Source: domain.CostFromProvider}}, meter.calls()[0])
	assert.EqualValues(t, 250, meter.meter.Get(domain.CounterToolMicros))

	lookup := h.checkpoints[2]
	require.Len(t, lookup.calls(), 1)
	assert.Equal(t, domain.Cost{Priced: true, Total: 40, Source: domain.CostFromSheet, SheetVersion: "sheet-v1"}, lookup.calls()[0].Cost, "priced by name from the sheet")
	assert.EqualValues(t, 40, lookup.meter.Get(domain.CounterToolMicros))

	echo := h.checkpoints[3]
	require.Len(t, echo.calls(), 1)
	assert.Equal(t, domain.Unpriced(), echo.calls()[0].Cost, "nothing knew: unpriced, never zero")
	assert.EqualValues(t, 0, echo.meter.Get(domain.CounterToolMicros))
	assert.EqualValues(t, 1, echo.meter.Get(domain.CounterUnpricedCalls))

	assert.EqualValues(t, 290, res.Meter.Get(domain.CounterToolMicros), "the turn's tool spend")
	assert.EqualValues(t, 5, res.Meter.Get(domain.CounterModelCalls)+res.Meter.Get(domain.CounterToolCalls))
}

package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestUsageAddSumsServerTools(t *testing.T) {
	a := domain.Usage{Input: 1, ServerTools: map[string]int64{"web_search": 2}}
	b := domain.Usage{Output: 3, ServerTools: map[string]int64{"web_search": 1, "web_fetch": 4}}
	sum := a.Add(b)
	assert.Equal(t, domain.Usage{Input: 1, Output: 3, ServerTools: map[string]int64{"web_search": 3, "web_fetch": 4}}, sum)
	assert.Equal(t, map[string]int64{"web_search": 2}, a.ServerTools, "a sum leaves its operands alone")
	assert.Nil(t, domain.Usage{Input: 1}.Add(domain.Usage{Input: 2}).ServerTools)
	assert.True(t, domain.Usage{}.IsZero())
	assert.False(t, domain.Usage{ServerTools: map[string]int64{"web_search": 1}}.IsZero())
}

func TestUsageServerToolsAreOmittedWhenEmpty(t *testing.T) {
	raw, err := json.Marshal(domain.Usage{Input: 1})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "server_tools")
	raw, err = json.Marshal(domain.Usage{ServerTools: map[string]int64{"web_search": 2}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"server_tools":{"web_search":2}`)
}

// A tool's uses are a counter of the meter, one per tool, summed into the
// session's and the actor's like any other; the price is in cost_micros, so
// a cap on it (limit.budget) counts a search like tokens.
func TestTheMeterCountsServerToolsAndTheirCostCountsAgainstTheBudget(t *testing.T) {
	usage := domain.Usage{Input: 10, ServerTools: map[string]int64{"web_search": 2, "web_fetch": 1}}
	m := domain.ModelMeter(usage, domain.Cost{Priced: true, Total: 20_000, Tools: 20_000})
	assert.EqualValues(t, 2, m["server_tool_web_search"])
	assert.EqualValues(t, 1, m["server_tool_web_fetch"])
	assert.EqualValues(t, 20_000, m[domain.CounterCostMicros], "a search's price is in the cost the budget caps")
	assert.Equal(t, "server_tool_web_search", domain.ServerToolCounter("web_search"))
	assert.EqualValues(t, 4, m.Plus(m)["server_tool_web_search"])

	// the budget's cap is on cost_micros: a priced search crosses it
	ses := domain.Session{Caps: []domain.Cap{{Counter: domain.CounterCostMicros, Scope: domain.CapSession,
		Thresholds: []domain.Threshold{{At: 15_000, Action: domain.CapStop}}}}}
	_, stops := domain.Crossings(domain.MeterScopes(domain.Agent{ID: "a", Path: "/a"}, nil, ses), m)
	require.Len(t, stops, 1)
	assert.Equal(t, domain.CounterCostMicros, stops[0].Counter)

	// an unpriced call counts its uses and is flagged, never free
	m = domain.ModelMeter(usage, domain.Unpriced())
	assert.EqualValues(t, 2, m["server_tool_web_search"])
	assert.EqualValues(t, 1, m[domain.CounterUnpricedCalls])
	assert.Zero(t, m[domain.CounterCostMicros])
}

func TestServerToolMicros(t *testing.T) {
	prices := map[string]float64{"web_search": 10, "web_fetch": 0}
	got, ok := domain.ServerToolMicros(map[string]int64{"web_search": 1}, prices)
	assert.True(t, ok)
	assert.EqualValues(t, 10_000, got, "one search at $10 per 1,000")
	got, ok = domain.ServerToolMicros(map[string]int64{"web_search": 3, "web_fetch": 5}, prices)
	assert.True(t, ok)
	assert.EqualValues(t, 30_000, got, "a fetch is priced, at 0")
	_, ok = domain.ServerToolMicros(map[string]int64{"web_search": 1, "code_execution": 1}, prices)
	assert.False(t, ok, "a tool with no price leaves the call unpriced")
	got, ok = domain.ServerToolMicros(nil, nil)
	assert.True(t, ok)
	assert.Zero(t, got)
	_, ok = domain.ServerToolMicros(map[string]int64{"web_search": 0}, nil)
	assert.True(t, ok, "no use needs no price")
}

func TestCostCarriesItsToolsShare(t *testing.T) {
	raw, err := json.Marshal(domain.Cost{Priced: true, Total: 12, Input: 2, Tools: 10, Source: "sheet"})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"tools_micros":10`)
	var back domain.Cost
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.EqualValues(t, 10, back.Tools)
	raw, _ = json.Marshal(domain.Cost{Priced: true, Total: 2, Input: 2, Source: "sheet"})
	assert.NotContains(t, string(raw), "tools_micros")
}

func TestAToolPriceBelowZeroIsRefused(t *testing.T) {
	in, out, neg := 1.0, 1.0, -1.0
	p := domain.ModelPrice{Input: &in, Output: &out, Tools: map[string]float64{"web_search": neg}}
	cfg := domain.ModelConfig{Model: "m", Price: &p}
	err := cfg.Validate("model", "chat")
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	var fields []string
	for _, d := range de.Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "model.price.tools.web_search")
}

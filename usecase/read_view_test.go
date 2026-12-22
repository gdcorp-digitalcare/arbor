package usecase_test

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// fakeMetrics is a node's metric store with synthetic samples and series.
type fakeMetrics struct {
	samples []telemetry.MetricSample
	series  map[string][]telemetry.ViewSeries
	asked   time.Duration
}

func (f *fakeMetrics) Window(_ context.Context, d time.Duration) ([]telemetry.MetricSample, error) {
	f.asked = d
	return f.samples, nil
}

func (f *fakeMetrics) Series(_ context.Context, name string, _ time.Time) ([]telemetry.ViewSeries, error) {
	return f.series[name], nil
}

type fakeFleet []usecase.NodeStatus

func (f fakeFleet) Do(context.Context) ([]usecase.NodeStatus, error) { return f, nil }

func counter(name string, v float64, attrs ...string) telemetry.MetricSample {
	return telemetry.MetricSample{Name: name, Kind: telemetry.MetricCounter, Value: v, Attrs: pairs(attrs)}
}

func gauge(name string, v float64, attrs ...string) telemetry.MetricSample {
	return telemetry.MetricSample{Name: name, Kind: telemetry.MetricGauge, Value: v, Attrs: pairs(attrs)}
}

func histogram(name string, buckets []float64, attrs ...string) telemetry.MetricSample {
	var n float64
	for _, c := range buckets {
		n += c
	}
	return telemetry.MetricSample{Name: name, Kind: telemetry.MetricHistogram, Value: n, Bounds: []float64{1, 2, 4}, Buckets: buckets, Attrs: pairs(attrs)}
}

func pairs(kv []string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func rowBy(t *testing.T, rows []usecase.ViewRow, dim, value string) usecase.ViewRow {
	t.Helper()
	for _, r := range rows {
		if r.Key[dim] == value {
			return r
		}
	}
	t.Fatalf("no row %s=%s in %v", dim, value, rows)
	return usecase.ViewRow{}
}

func llmSamples(node string) []telemetry.MetricSample {
	return []telemetry.MetricSample{
		counter("arbor.llm.calls", 8, "llm.provider", "anthropic", "llm.request_model", "m1", "llm.outcome", "served", "bundle.app", "shop", "node.id", node),
		counter("arbor.llm.calls", 2, "llm.provider", "anthropic", "llm.request_model", "m1", "llm.outcome", "failed", "bundle.app", "shop", "node.id", node),
		counter("arbor.llm.calls", 5, "llm.provider", "openai", "llm.request_model", "m2", "llm.outcome", "served", "bundle.app", "desk", "node.id", node),
		counter("arbor.llm.cost_micros", 1200, "llm.provider", "anthropic", "llm.model", "m1", "bundle.app", "shop", "node.id", node),
		counter("arbor.llm.tokens", 1000, "llm.model", "m1", "llm.token.direction", "input", "bundle.app", "shop", "node.id", node),
		counter("arbor.llm.tokens", 200, "llm.model", "m1", "llm.token.direction", "output", "bundle.app", "shop", "node.id", node),
		counter("arbor.llm.tokens", 400, "llm.model", "m1", "llm.token.direction", "cache_read", "bundle.app", "shop", "node.id", node),
		histogram("arbor.llm.latency_seconds", []float64{4, 4, 2, 0}, "llm.model", "m1", "llm.outcome", "served", "bundle.app", "shop", "node.id", node),
	}
}

// The llm view groups by model (the gateway's attempts by the model asked
// for, the rest by the model that served), adds counters, rates them over
// the window and reads quantiles from the merged buckets.
func TestReadViewLLMByModel(t *testing.T) {
	clock := memory.NewClock(T0)
	store := &fakeMetrics{samples: llmSamples("")}
	u := usecase.ReadView{Store: store, Clock: clock, Node: "n1"}
	res, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", Window: "5m"})
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, store.asked)
	assert.Equal(t, "model", res.By, "the view's first dimension")
	assert.Equal(t, "node", res.Scope)
	assert.True(t, T0.Equal(res.AsOf))
	require.Len(t, res.Rows, 2)
	assert.Equal(t, "m1", res.Rows[0].Key["model"], "most calls first")
	m1 := res.Rows[0].Values
	assert.Equal(t, 10.0, m1["calls"])
	assert.Equal(t, 2.0, m1["errors"])
	assert.InDelta(t, 0.2, m1["error_rate"], 1e-9)
	assert.InDelta(t, 10.0/300, m1["calls_per_s"], 1e-9)
	assert.Equal(t, 1200.0, m1["cost_micros"])
	assert.Equal(t, 1000.0, m1["tokens_in"])
	assert.Equal(t, 200.0, m1["tokens_out"])
	assert.Equal(t, 400.0, m1["tokens_cache_read"])
	assert.InDelta(t, 1.25, m1["latency_p50"], 1e-9)
	assert.InDelta(t, 3.5, m1["latency_p95"], 1e-9, "rank 9.5 of 10 sits 3/4 into (2,4]")

	byApp, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", By: "app", App: "desk"})
	require.NoError(t, err)
	require.Len(t, byApp.Rows, 1, "the app filter")
	assert.Equal(t, 5.0, rowBy(t, byApp.Rows, "app", "desk").Values["calls"])
	assert.Equal(t, "15m", byApp.Window)

	byNode, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", By: "node"})
	require.NoError(t, err)
	assert.Equal(t, 15.0, rowBy(t, byNode.Rows, "node", "n1").Values["calls"], "a series naming no node is this node's")
}

// The fleet scope sums every fresh node's published account; a stale
// node is left out; quantiles are the largest of the nodes' and say so.
func TestReadViewFleetSumsFreshNodes(t *testing.T) {
	clock := memory.NewClock(T0)
	publish := func(id string, stale bool, samples []telemetry.MetricSample) usecase.NodeStatus {
		m := map[string]float64{}
		telemetry.EncodeMetricSamples("15m", samples, m)
		return usecase.NodeStatus{NodeReflection: domain.NodeReflection{ID: id, Metrics: m}, Stale: stale}
	}
	slow := llmSamples("")
	slow[len(slow)-1] = histogram("arbor.llm.latency_seconds", []float64{0, 0, 10, 0}, "llm.model", "m1", "bundle.app", "shop")
	runtime := []telemetry.MetricSample{
		counter("arbor.runtime.turns", 3, "turn.exit", "final", "agent.definition_urn", "shop:main:1"),
		counter("arbor.runtime.turns", 1, "turn.exit", "parked", "agent.definition_urn", "shop:main:1"),
		counter("arbor.runtime.parks", 1, "park.reason", "crash", "agent.definition_urn", "shop:main:1"),
		counter("arbor.runtime.claims", 2, "agent.definition_urn", "shop:main:1"),
		gauge("arbor.runtime.residents", 2, "agent.definition_urn", "shop:main:1"),
	}
	fleet := fakeFleet{
		publish("n1", false, append(llmSamples(""), runtime...)),
		publish("n2", false, append(slow, runtime...)),
		publish("n3", true, llmSamples("")),
	}
	u := usecase.ReadView{Fleet: fleet, Clock: clock}
	res, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", Scope: "fleet"})
	require.NoError(t, err)
	m1 := rowBy(t, res.Rows, "model", "m1").Values
	assert.Equal(t, 20.0, m1["calls"], "two fresh nodes add; the stale one is out")
	assert.Equal(t, 2400.0, m1["cost_micros"])
	assert.InDelta(t, 3.0, m1["latency_p50_max"], 1e-9, "the slower node's median (halfway into (2,4])")
	assert.NotContains(t, m1, "latency_p50", "an approximation is named as one")
	assert.Nil(t, res.Series, "no sparklines across the fleet")

	byNode, err := u.Do(context.Background(), usecase.ViewQuery{View: "llm", Scope: "fleet", By: "node"})
	require.NoError(t, err)
	assert.Len(t, byNode.Rows, 2)
	assert.Equal(t, 15.0, rowBy(t, byNode.Rows, "node", "n2").Values["calls"])

	rt, err := u.Do(context.Background(), usecase.ViewQuery{View: "runtime", Scope: "fleet"})
	require.NoError(t, err)
	main := rowBy(t, rt.Rows, "definition", "shop:main:1").Values
	assert.Equal(t, 8.0, main["turns"])
	assert.Equal(t, 6.0, main["turns.final"])
	assert.Equal(t, 2.0, main["parks.crash"])
	assert.Equal(t, 4.0, main["claims"])
	assert.Equal(t, 4.0, main["residents"], "gauges add across nodes")
	assert.InDelta(t, 8.0/900, main["turns_per_s"], 1e-9)
}

// The process view reads CPU and GC pause as a share of the window, the
// rest as levels, and draws each as a sparkline from the node's points.
func TestReadViewProcessWithSeries(t *testing.T) {
	clock := memory.NewClock(T0)
	pts := func(vs ...float64) []telemetry.ViewPoint {
		out := make([]telemetry.ViewPoint, len(vs))
		for i, v := range vs {
			out[i] = telemetry.ViewPoint{At: T0.Add(time.Duration(i-len(vs)+1) * 10 * time.Second), Value: v}
		}
		return out
	}
	store := &fakeMetrics{
		samples: []telemetry.MetricSample{
			counter("arbor.process.cpu.seconds", 150), gauge("arbor.process.memory.rss_bytes", 1<<20), gauge("arbor.process.goroutines", 42),
		},
		series: map[string][]telemetry.ViewSeries{
			"arbor.process.cpu.seconds": {{Name: "arbor.process.cpu.seconds", Kind: telemetry.MetricCounter, Points: pts(10, 15, 17)}},
			"arbor.process.goroutines":  {{Name: "arbor.process.goroutines", Kind: telemetry.MetricGauge, Points: pts(40, 42)}},
		},
	}
	u := usecase.ReadView{Store: store, Clock: clock, Node: "n1"}
	res, err := u.Do(context.Background(), usecase.ViewQuery{View: "process", Window: "5m"})
	require.NoError(t, err)
	row := rowBy(t, res.Rows, "node", "n1").Values
	assert.InDelta(t, 50.0, row["cpu_pct"], 1e-9, "150 CPU-seconds over 300s")
	assert.Equal(t, float64(1<<20), row["rss_bytes"])
	assert.Equal(t, 42.0, row["goroutines"])
	series := map[string]usecase.ViewSeries{}
	for _, s := range res.Series {
		series[s.Name] = s
	}
	require.Contains(t, series, "cpu_pct")
	cpu := series["cpu_pct"].Points
	require.Len(t, cpu, 2, "a rate needs an interval: the first point has none")
	assert.InDelta(t, 50.0, cpu[0].Value, 1e-9, "5 CPU-seconds over 10s")
	assert.InDelta(t, 20.0, cpu[1].Value, 1e-9)
	assert.Len(t, series["goroutines"].Points, 2)
	assert.Empty(t, series["rss_bytes"].Points, "no points: an empty line, not a missing one")
}

// The tools view rates outcomes against all calls.
func TestReadViewToolsOutcomes(t *testing.T) {
	store := &fakeMetrics{samples: []telemetry.MetricSample{
		counter("arbor.tool.calls", 6, "gen_ai.tool.name", "search", "tool.outcome", "ok"),
		counter("arbor.tool.calls", 2, "gen_ai.tool.name", "search", "tool.outcome", "error"),
		counter("arbor.tool.calls", 2, "gen_ai.tool.name", "search", "tool.outcome", "blocked"),
		histogram("arbor.tool.latency_seconds", []float64{8, 0, 0, 0}, "gen_ai.tool.name", "search", "tool.outcome", "ok"),
	}}
	res, err := usecase.ReadView{Store: store, Clock: memory.NewClock(T0)}.Do(context.Background(), usecase.ViewQuery{View: "tools"})
	require.NoError(t, err)
	v := rowBy(t, res.Rows, "tool", "search").Values
	assert.Equal(t, 10.0, v["calls"])
	assert.InDelta(t, 0.6, v["ok_rate"], 1e-9)
	assert.InDelta(t, 0.2, v["error_rate"], 1e-9)
	assert.InDelta(t, 0.2, v["blocked_rate"], 1e-9)
	assert.InDelta(t, 0.5, v["latency_p50"], 1e-9)
}

// The sessions view reads the coordination store: sessions with steps in
// the window, what they spent and used in it from the steps' cost records.
func TestReadViewSessionsFromTheLedger(t *testing.T) {
	ctx := context.Background()
	clock := memory.NewClock(T0)
	coord := memory.NewCoordinationStore()
	at := T0.Add(-time.Hour)
	mk := func(id, app string) {
		ses := domain.Session{ID: id, Definition: domain.Definition{App: app, Release: "1.0.0", Params: []byte(`{"budget":{"session_micros":10000}}`)}, Status: domain.SessionRunning, CreatedAt: at, Caps: domain.BudgetConfig{}.Caps(10_000)}
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: app + ":front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	}
	commit := func(agent string, step int, when time.Time, cost domain.Meter) {
		c, _, err := coord.ClaimAgent(ctx, agent, "n", time.Minute, when)
		require.NoError(t, err)
		require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: step, Out: domain.Step{Recorded: []byte(`[]`), Done: true, Meter: cost}}, when))
		require.NoError(t, coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
	}
	priced := func(m int64) domain.Cost { return domain.Cost{Priced: true, Total: m, Source: domain.CostFromSheet} }
	mk("s1", "shop")
	mk("s2", "shop")
	mk("s3", "desk")
	old := domain.ModelMeter(domain.Usage{Input: 1}, priced(5000))
	commit("s1-root", 1, at, old) // before the window
	recent := domain.ModelMeter(domain.Usage{Input: 100, Output: 10, CacheRead: 50}, priced(300)).Plus(domain.ToolMeter(priced(20)))
	commit("s1-root", 1, T0.Add(-2*time.Minute), recent)
	other := domain.ModelMeter(domain.Usage{Input: 7}, priced(900))
	commit("s3-root", 1, T0.Add(-time.Minute), other)

	u := usecase.ReadView{Coord: coord, Clock: clock}
	res, err := u.Do(ctx, usecase.ViewQuery{View: "sessions", Window: "5m"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 2, "s2 did nothing in the window")
	assert.Equal(t, "s3", res.Rows[0].Key["session"], "most spent first")
	s1 := rowBy(t, res.Rows, "session", "s1")
	assert.Equal(t, "shop", s1.Key["app"])
	assert.Equal(t, "running", s1.Key["status"])
	assert.Equal(t, "normal", s1.Key["mode"])
	assert.Equal(t, 320.0, s1.Values["spent_micros"], "the window's spend")
	assert.Equal(t, 5320.0, s1.Values["spent_total_micros"])
	assert.Equal(t, 2.0, s1.Values["calls"])
	assert.Equal(t, 1.0, s1.Values["llm_calls"])
	assert.Equal(t, 1.0, s1.Values["tool_calls"])
	assert.Equal(t, 100.0, s1.Values["tokens_in"])
	assert.Equal(t, 10.0, s1.Values["tokens_out"])
	assert.Equal(t, 50.0, s1.Values["tokens_cached"])
	assert.Equal(t, float64(T0.Add(-2*time.Minute).UnixMilli()), s1.Values["last_active_ms"])

	desk, err := u.Do(ctx, usecase.ViewQuery{View: "sessions", App: "desk", Window: "5m"})
	require.NoError(t, err)
	require.Len(t, desk.Rows, 1)
	assert.Equal(t, "s3", desk.Rows[0].Key["session"])
}

// A session with more steps in the window than the view's limit is read at
// its newest steps: what the rows sum and when it was last active are the
// latest ones', never the first ones'.
func TestReadViewSessionsKeepTheNewestStepsPastTheLimit(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	at := T0.Add(-time.Hour)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "shop", Release: "1.0.0", Params: []byte(`{"budget":{"session_micros":10000}}`)}, Status: domain.SessionRunning, CreatedAt: at, Caps: domain.BudgetConfig{}.Caps(10_000)}
	root := domain.Agent{ID: "s1-root", SessionID: "s1", DefinitionURN: "shop:front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
	// five steps in the window, costing 1, 2, 3, 4 and 5 micros, a minute apart
	for i := 1; i <= 5; i++ {
		when := T0.Add(-time.Duration(6-i) * time.Minute)
		c, _, err := coord.ClaimAgent(ctx, "s1-root", "n", time.Minute, when)
		require.NoError(t, err)
		m := domain.ToolMeter(domain.Cost{Priced: true, Total: int64(i), Source: domain.CostFromSheet})
		require.NoError(t, coord.CommitStep(ctx, domain.StepCommit{AgentID: "s1-root", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: []byte(`[]`), Done: true, Meter: m}}, when))
		require.NoError(t, coord.ReleaseLease(ctx, "s1-root", c.Agent.Epoch))
	}
	u := usecase.ReadView{Coord: coord, Clock: memory.NewClock(T0), MaxSteps: 3}
	res, err := u.Do(ctx, usecase.ViewQuery{View: "sessions", Window: "15m"})
	require.NoError(t, err)
	require.Len(t, res.Rows, 1)
	v := res.Rows[0].Values
	assert.Equal(t, 3.0, v["steps"], "at most the limit")
	assert.Equal(t, 12.0, v["spent_micros"], "the newest three: 3 + 4 + 5")
	assert.Equal(t, float64(T0.Add(-time.Minute).UnixMilli()), v["last_active_ms"], "the latest step's time")
}

// The query is validated in one place: unknown view, window, dimension or
// scope; a scope the node cannot answer is unavailable.
func TestReadViewRejectsBadQueries(t *testing.T) {
	u := usecase.ReadView{Store: &fakeMetrics{}, Clock: memory.NewClock(T0)}
	ctx := context.Background()
	_, err := u.Do(ctx, usecase.ViewQuery{View: "nope"})
	assert.True(t, domain.HasCode(err, "not_found.view"), "%v", err)
	for _, q := range []usecase.ViewQuery{
		{View: "llm", Window: "2h"}, {View: "llm", By: "tool"}, {View: "llm", Scope: "galaxy"},
	} {
		_, err := u.Do(ctx, q)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%+v: %v", q, err)
	}
	_, err = u.Do(ctx, usecase.ViewQuery{View: "llm", Scope: "fleet"})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	_, err = usecase.ReadView{Clock: memory.NewClock(T0)}.Do(ctx, usecase.ViewQuery{View: "process"})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
}

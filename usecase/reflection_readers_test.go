package usecase_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The node's reflection carries only the series some reader decodes
// (telemetry.ReflectedSeries). This guard is the other half: every reader
// runs over a node's whole account (every series the telemetry package names,
// the meter's counters, each as a counter, a gauge and a histogram, with the
// histogram's sum) and again over what the reflection carries, and the two
// answers must be the same. A reader that asks for a series the encoder
// leaves out answers differently here and fails, so the allow list cannot
// starve a reader by being forgotten.

// rawEncode is EncodeMetricSamples without the allow list: the same keys, and
// the histograms' sum.
func rawEncode(window string, samples []telemetry.MetricSample, into map[string]float64) {
	for _, s := range samples {
		keys := make([]string, 0, len(s.Attrs))
		for k := range s.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(s.Attrs[k]))
		}
		key := func(w, stat string) string { return s.Name + "{" + strings.Join(parts, ",") + "}@" + w + "#" + stat }
		switch s.Kind {
		case telemetry.MetricGauge:
			into[key("now", "v")] = s.Value
		case telemetry.MetricHistogram:
			into[key(window, "count")] = s.Value
			into[key(window, "sum")] = s.Sum
			into[key(window, "p50")] = s.Quantile(0.5)
			into[key(window, "p95")] = s.Quantile(0.95)
			into[key(window, "p99")] = s.Quantile(0.99)
		default:
			into[key(window, "v")] = s.Value
		}
	}
}

// everyMetricName is each instrument name telemetry/facets.go declares (a
// Metric… constant whose value starts "arbor."), the meter's counters and the
// reflection's own names.
func everyMetricName(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../telemetry/facets.go", nil, 0)
	require.NoError(t, err)
	set := map[string]bool{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, sp := range gd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, n := range vs.Names {
				if !strings.HasPrefix(n.Name, "Metric") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				if strings.HasPrefix(v, "arbor.") && !strings.HasSuffix(v, ".") {
					set[v] = true
				}
			}
		}
	}
	for _, c := range []string{domain.CounterCostMicros, domain.CounterModelMicros, domain.CounterToolMicros, domain.CounterModelCalls, domain.CounterToolCalls,
		domain.CounterUnpricedCalls, domain.CounterTokensIn, domain.CounterTokensOut, domain.CounterTokensCacheRead, domain.CounterTokensCacheWrite,
		domain.CounterSteps, domain.CounterHTTPCalls, domain.CounterNodeCalls} {
		set[telemetry.MetricMeterPrefix+c] = true
	}
	for _, n := range telemetry.ReflectedSeries() {
		set[n] = true
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	require.Greater(t, len(out), 40, "the facets file's metric names were found")
	return out
}

// wholeAccount is a series of every name in every kind and two attribute
// variants (the ordinary one, and the failing one: a crash, a failed call, a
// blocked tool, an output token).
func wholeAccount(names []string) []telemetry.MetricSample {
	var out []telemetry.MetricSample
	for i, n := range names {
		for _, kind := range []string{telemetry.MetricCounter, telemetry.MetricGauge, telemetry.MetricHistogram} {
			for v := 0; v < 2; v++ {
				attrs := map[string]string{
					"bundle.app": "shop", "agent.definition_urn": "shop:main:1.0.0", "llm.provider": "cf", "llm.model": "m1",
					"gen_ai.tool.name": "lookup", "node.id": "n1", "t": kind + strconv.Itoa(v),
					"turn.exit": "final", "llm.outcome": "served", "tool.outcome": "ok", "llm.token.direction": "input", "park.reason": "wait",
				}
				if v == 1 {
					attrs["turn.exit"], attrs["llm.outcome"], attrs["tool.outcome"] = domain.TurnEndCrash, "failed", telemetry.ToolBlocked
					attrs["llm.token.direction"], attrs["park.reason"] = "output", "crash"
				}
				out = append(out, telemetry.MetricSample{Name: n, Kind: kind, Attrs: attrs, Value: float64(10 + i + v), Sum: float64(100 + i), Bounds: []float64{1, 2, 4}, Buckets: []float64{float64(4 + v), 4, 2, 0}})
			}
		}
	}
	return out
}

func TestEveryReaderOfTheReflectionAnswersAsItWouldFromTheWholeAccount(t *testing.T) {
	ctx := context.Background()
	account := wholeAccount(everyMetricName(t))
	full, carried := map[string]float64{}, map[string]float64{}
	for _, w := range telemetry.MetricWindows() {
		rawEncode(w.Name, account, full)
		telemetry.EncodeMetricSamples(w.Name, account, carried)
	}
	require.Less(t, len(carried), len(full), "the reflection leaves series out")
	for k := range carried {
		assert.NotContains(t, k, "#sum")
	}
	reflect := func(m map[string]float64) []usecase.NodeStatus {
		return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "n1", Seen: T0, Metrics: m}}}
	}

	// the generic views at fleet scope
	view := func(m map[string]float64, q usecase.ViewQuery) any {
		res, err := usecase.ReadView{Fleet: fakeFleet(reflect(m)), Clock: memory.NewClock(T0)}.Do(ctx, q)
		if err != nil {
			return err.Error()
		}
		return res
	}
	answered := 0
	for _, v := range []string{"process", "runtime", "llm", "tools"} {
		for _, w := range telemetry.MetricWindows() {
			for _, by := range []string{"", "node", "app", "definition", "model", "tool", "provider"} {
				q := usecase.ViewQuery{View: v, Scope: "fleet", Window: w.Name, By: by}
				want, got := view(full, q), view(carried, q)
				assert.Equal(t, want, got, "view %s by %q at %s", v, by, w.Name)
				if res, ok := want.(usecase.ViewResult); ok && len(res.Rows) > 0 {
					answered++
				}
			}
		}
	}
	assert.Positive(t, answered, "the views read something from the account")

	// the Nodes view: process figures, steps, leases lost
	nodes := func(m map[string]float64) any {
		res, err := usecase.EnvViews{Nodes: func(context.Context) ([]usecase.NodeStatus, error) { return reflect(m), nil }, Clock: fixedClock{T0}}.NodesList(ctx, usecase.EnvNodesQuery{})
		require.NoError(t, err)
		return res
	}
	assert.Equal(t, nodes(full), nodes(carried), "the Nodes page's process figures, steps and leases lost")
	if res, ok := nodes(full).(usecase.EnvNodes); ok {
		require.Len(t, res.Nodes, 1)
		assert.NotZero(t, res.Nodes[0].Process.CPU, "the Nodes page reads something from the account")
	}

	// the nodes listing's storage
	listing := func(m map[string]float64) []usecase.NodeStatus {
		eph := memory.NewEphemeralStore()
		raw, err := json.Marshal(domain.NodeReflection{ID: "n1", Seen: T0, Metrics: m})
		require.NoError(t, err)
		require.NoError(t, eph.HashSet(ctx, domain.FleetKey(), "n1", string(raw), time.Minute, T0))
		out, err := usecase.ListNodes{Store: eph, Clock: memory.NewClock(T0), Interval: 2 * time.Second}.Do(ctx)
		require.NoError(t, err)
		for i := range out {
			out[i].Metrics = nil
		}
		return out
	}
	assert.Equal(t, listing(full), listing(carried), "the nodes listing's storage")
	assert.NotEmpty(t, listing(full)[0].Storage)

	// the stats by actor and by model, fleet source
	for _, by := range []string{usecase.StatsByActor, usecase.StatsByModel} {
		for _, w := range []string{"1h", "24h", "7d"} {
			stats := func(m map[string]float64) any {
				u, _, _, _ := statsFixture(t)
				u.Fleet = fakeFleet(reflect(m))
				res, err := u.Do(ctx, usecase.StatsQuery{App: "shop", By: by, Window: w})
				if err != nil {
					return err.Error()
				}
				return res
			}
			assert.Equal(t, stats(full), stats(carried), "stats by %s at %s", by, w)
		}
	}
}

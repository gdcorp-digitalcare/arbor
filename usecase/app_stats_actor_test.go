package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// spendSamples are what the meter's and the model gateway's instruments
// record for two of shop's actors and one of desk's: the meter's counters
// by agent.definition_urn, the gateway's by llm.provider and llm.model.
func spendSamples() []telemetry.MetricSample {
	narrator := []string{"bundle.app", "shop", "agent.definition_urn", "shop:narrator:1.0.0"}
	scribe := []string{"bundle.app", "shop", "agent.definition_urn", "shop:scribe:1.0.0"}
	desk := []string{"bundle.app", "desk", "agent.definition_urn", "desk:front:1.0.0"}
	with := func(base []string, kv ...string) []string { return append(append([]string(nil), base...), kv...) }
	return []telemetry.MetricSample{
		counter("arbor.meter.cost_micros", 400, narrator...),
		counter("arbor.meter.model_micros", 380, narrator...),
		counter("arbor.meter.tool_micros", 20, narrator...),
		counter("arbor.meter.model_calls", 4, narrator...),
		counter("arbor.meter.tool_calls", 2, narrator...),
		counter("arbor.meter.tokens_in", 1000, narrator...),
		counter("arbor.meter.tokens_out", 200, narrator...),
		counter("arbor.meter.steps", 9, narrator...),
		counter("arbor.runtime.turns", 3, with(narrator, "turn.exit", "completed")...),
		counter("arbor.runtime.parks", 1, with(narrator, "park.reason", "cap_reached")...),

		counter("arbor.meter.cost_micros", 600, scribe...),
		counter("arbor.meter.model_micros", 600, scribe...),
		counter("arbor.meter.model_calls", 6, scribe...),
		counter("arbor.meter.tokens_in", 3000, scribe...),
		counter("arbor.meter.tokens_out", 100, scribe...),
		counter("arbor.meter.steps", 5, scribe...),

		counter("arbor.meter.cost_micros", 50, desk...),
		counter("arbor.meter.model_micros", 50, desk...),

		counter("arbor.llm.cost_micros", 700, with(narrator, "llm.provider", "cf", "llm.model", "llama-3.3")...),
		counter("arbor.llm.calls", 7, with(narrator, "llm.provider", "cf", "llm.model", "llama-3.3", "llm.outcome", "served")...),
		counter("arbor.llm.tokens", 3500, with(narrator, "llm.provider", "cf", "llm.model", "llama-3.3", "llm.token.direction", "input")...),
		counter("arbor.llm.tokens", 250, with(narrator, "llm.provider", "cf", "llm.model", "llama-3.3", "llm.token.direction", "output")...),
		{Name: "arbor.llm.latency_seconds", Kind: telemetry.MetricHistogram, Value: 2, Attrs: pairs(with(narrator, "llm.provider", "cf", "llm.model", "llama-3.3", "llm.outcome", "failed"))},
		counter("arbor.llm.cost_micros", 300, with(scribe, "llm.provider", "openai", "llm.model", "gpt-4.1-mini-2025-04-14")...),
		counter("arbor.llm.calls", 3, with(scribe, "llm.provider", "openai", "llm.model", "gpt-4.1-mini-2025-04-14", "llm.outcome", "served")...),
		counter("arbor.llm.tokens", 500, with(scribe, "llm.provider", "openai", "llm.model", "gpt-4.1-mini-2025-04-14", "llm.token.direction", "input")...),
		counter("arbor.llm.cost_micros", 50, with(desk, "llm.provider", "cf", "llm.model", "llama-3.3")...),
		counter("arbor.llm.calls", 1, with(desk, "llm.provider", "cf", "llm.model", "llama-3.3", "llm.outcome", "served")...),
	}
}

// By actor: the meter's counters by the actor's definition name, each
// row's share of the app's spend in the window, and its spend per session
// (the sessions the app opened in the window); the rows rank by spend.
func TestAppStatsByActor(t *testing.T) {
	u, m, _, _ := statsFixture(t)
	m.samples = append(m.samples, spendSamples()...)
	res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByActor, Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, usecase.StatsSourceMetrics, res.Source)
	assert.Equal(t, "24h", res.MetricWindow)
	assert.Equal(t, 4, res.Sessions, "a, b, c and x opened in the day")
	assert.Equal(t, int64(1000), res.TotalMicros)
	require.Len(t, res.Rows, 2, "desk's actor is another app's")
	assert.Equal(t, []string{"scribe", "narrator"}, []string{res.Rows[0].Key, res.Rows[1].Key}, "ranked by spend")
	n := rowsByKey(res)["narrator"]
	assert.Equal(t, usecase.StatsSpend{ModelMicros: 380, ToolMicros: 20, TotalMicros: 400, PerSessionMicros: 100}, n.Spend)
	assert.Equal(t, usecase.StatsCalls{Model: 4, Tool: 2}, n.Calls)
	assert.Equal(t, usecase.StatsTokens{In: 1000, Out: 200}, n.Tokens)
	assert.Equal(t, int64(9), n.Steps)
	assert.Equal(t, int64(3), n.Turns)
	assert.Equal(t, usecase.StatsErrors{Parks: 1, ModelFailures: 2}, n.Errors)
	assert.InDelta(t, 0.4, n.Share, 1e-9, "the narrator is 40% of the app's spend")
	assert.Equal(t, usecase.StatsSessions{}, n.Sessions, "a metric knows no session")
	s := rowsByKey(res)["scribe"]
	assert.Equal(t, int64(150), s.Spend.PerSessionMicros)
	assert.InDelta(t, 0.6, s.Share, 1e-9)

	hour, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByActor, Window: "1h"})
	require.NoError(t, err)
	assert.Equal(t, time.Hour, m.asked, "the metrics are read over the window")
	assert.Equal(t, 3, hour.Sessions, "b opened 3h ago is out of the hour")
}

// By model: the gateway's spend, calls and tokens by provider/model (a
// dated snapshot groups with its family); without an app, every app's.
func TestAppStatsByModel(t *testing.T) {
	u, m, _, _ := statsFixture(t)
	m.samples = append(m.samples, spendSamples()...)
	res, err := u.Do(context.Background(), usecase.StatsQuery{By: usecase.StatsByModel, Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, usecase.StatsSourceMetrics, res.Source)
	require.Len(t, res.Rows, 2)
	assert.Equal(t, "cf/llama-3.3", res.Rows[0].Key)
	cf := res.Rows[0]
	assert.Equal(t, usecase.StatsSpend{ModelMicros: 750, TotalMicros: 750, PerSessionMicros: 125}, cf.Spend, "six sessions opened across the apps")
	assert.Equal(t, usecase.StatsCalls{Model: 8}, cf.Calls)
	assert.Equal(t, usecase.StatsTokens{In: 3500, Out: 250}, cf.Tokens)
	assert.Equal(t, int64(2), cf.Errors.ModelFailures)
	assert.InDelta(t, 750.0/1050.0, cf.Share, 1e-9)
	oa := rowsByKey(res)["openai/gpt-4.1-mini"]
	assert.Equal(t, int64(300), oa.Spend.TotalMicros)
	assert.Equal(t, usecase.StatsTokens{In: 500}, oa.Tokens)

	shop, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByModel, Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, int64(700), rowsByKey(shop)["cf/llama-3.3"].Spend.TotalMicros, "desk's call is another app's")
	assert.InDelta(t, 0.7, rowsByKey(shop)["cf/llama-3.3"].Share, 1e-9)
}

// A replay's series (session.kind=replay, model.md §2.12 "Replays") count in
// no stats: not by actor, not by model, not in the store-backed rows'
// activity; a live session's series and one no session stamped still count.
func TestAppStatsLeaveAReplaysMetricsOut(t *testing.T) {
	u, m, _, _ := statsFixture(t)
	m.samples = append(m.samples, spendSamples()...)
	before := map[string]usecase.StatsResult{}
	for _, by := range []string{usecase.StatsByActor, usecase.StatsByModel, usecase.StatsByRevision} {
		res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: by, Window: "24h"})
		require.NoError(t, err)
		before[by] = res
	}
	replay := []string{"bundle.app", "shop", "bundle.revision", "1", "agent.definition_urn", "shop:narrator:1.0.0", "session.kind", "replay"}
	with := func(kv ...string) []string { return append(append([]string(nil), replay...), kv...) }
	m.samples = append(m.samples,
		counter("arbor.meter.cost_micros", 9000, replay...),
		counter("arbor.meter.model_micros", 9000, replay...),
		counter("arbor.meter.steps", 90, replay...),
		counter("arbor.runtime.turns", 30, with("turn.exit", "completed")...),
		counter("arbor.llm.cost_micros", 9000, with("llm.provider", "cf", "llm.model", "llama-3.3")...),
		counter("arbor.llm.calls", 70, with("llm.provider", "cf", "llm.model", "llama-3.3", "llm.outcome", "served")...),
	)
	for by, want := range before {
		got, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: by, Window: "24h"})
		require.NoError(t, err)
		assert.Equal(t, want, got, "%s: a replay's metrics are left out", by)
	}

	// the same series stamped live count
	for i := range replay {
		if replay[i] == "replay" {
			replay[i] = "live"
		}
	}
	m.samples = append(m.samples, counter("arbor.meter.cost_micros", 9000, replay...), counter("arbor.meter.model_micros", 9000, replay...))
	got, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByActor, Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, before[usecase.StatsByActor].TotalMicros+9000, got.TotalMicros, "a live session's series counts")
}

// Across the fleet: with the nodes' reflections, the metric-backed rows sum
// every fresh node's account (a stale node's is left out), read at the
// widest window a node reflects when the stats window is wider; the session
// count is over the window the metrics cover.
func TestAppStatsByActorAcrossTheFleet(t *testing.T) {
	u, m, _, _ := statsFixture(t)
	reflect := func(samples ...telemetry.MetricSample) map[string]float64 {
		out := map[string]float64{}
		for _, w := range []string{"1h", "24h"} {
			telemetry.EncodeMetricSamples(w, samples, out)
		}
		return out
	}
	narrator := []string{"bundle.app", "shop", "agent.definition_urn", "shop:narrator:1.0.0"}
	u.Fleet = fakeFleet{
		{NodeReflection: domain.NodeReflection{ID: "n1", Metrics: reflect(counter("arbor.meter.cost_micros", 30, narrator...), counter("arbor.meter.steps", 2, narrator...))}},
		{NodeReflection: domain.NodeReflection{ID: "n2", Metrics: reflect(counter("arbor.meter.cost_micros", 70, narrator...))}},
		{NodeReflection: domain.NodeReflection{ID: "n3", Metrics: reflect(counter("arbor.meter.cost_micros", 999, narrator...))}, Stale: true},
	}
	res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByActor, Window: "7d"})
	require.NoError(t, err)
	assert.Zero(t, m.asked, "the fleet's reflections, not this node's store")
	assert.Equal(t, "24h", res.MetricWindow, "a node reflects a day at most")
	assert.Equal(t, 4, res.Sessions, "the sessions of the day the metrics cover")
	require.Len(t, res.Rows, 1)
	assert.Equal(t, int64(100), res.Rows[0].Spend.TotalMicros)
	assert.Equal(t, int64(2), res.Rows[0].Steps)
	assert.Equal(t, 1.0, res.Rows[0].Share)
}

// The store-backed groupings say so, and carry their share of the spend.
func TestAppStatsStoreBackedShare(t *testing.T) {
	u, _, _, _ := statsFixture(t)
	res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: "revision", Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, usecase.StatsSourceStore, res.Source)
	assert.Empty(t, res.MetricWindow)
	assert.Equal(t, int64(1670), res.TotalMicros)
	assert.InDelta(t, 1660.0/1670.0, rowsByKey(res)["r1"].Share, 1e-9)

	_, err = u.Do(context.Background(), usecase.StatsQuery{By: usecase.StatsByActor, Window: "24h"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "an actor's name is an app's: %v", err)
}

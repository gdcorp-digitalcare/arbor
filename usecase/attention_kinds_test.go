package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// views/attention lists a tunable the fleet has drifted on (console ask
// E2): one item per drifting key, as config.read decides drift (a node
// running other than the fleet's value, or with nothing set the nodes
// disagreeing), naming the nodes that differ and every node's value; one
// read of the fleet's values, the nodes read once.
func TestEnvAttention_TunableDrift(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	reg := domain.TunableKeys().All()
	require.GreaterOrEqual(t, len(reg), 3)
	set, agreed, split := reg[0], reg[1], reg[2]
	value, err := set.Canonical(set.Default)
	require.NoError(t, err)
	updated := now.Add(-time.Hour)
	nodeReads, tunableReads := 0, 0
	node := func(id string, started time.Time, config map[string]string) usecase.NodeStatus {
		return usecase.NodeStatus{NodeReflection: domain.NodeReflection{ID: id, Seen: now, StartedAt: started, Config: config}}
	}
	views := usecase.EnvViews{
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			nodeReads++
			return []usecase.NodeStatus{
				node("n1", now.Add(-5*time.Hour), map[string]string{set.Key: value, agreed.Key: "a", split.Key: "x"}),
				node("n2", now.Add(-3*time.Hour), map[string]string{set.Key: value + "-old", agreed.Key: "a", split.Key: "y"}),
				{NodeReflection: domain.NodeReflection{ID: "n3", Config: map[string]string{agreed.Key: "z"}}, Stale: true},
			}, nil
		},
		Tunables: func(context.Context) (map[string]domain.TunableValue, error) {
			tunableReads++
			return map[string]domain.TunableValue{set.Key: {Value: value, UpdatedAt: updated, By: "ops"}}, nil
		},
		Clock: fixedClock{now},
	}
	got, err := views.Attention(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, nodeReads, "the nodes are read once")
	assert.Equal(t, 1, tunableReads, "the fleet's values are read once")
	var drift []usecase.AttentionItem
	for _, it := range got.Items {
		if it.Kind == "tunable_drift" {
			drift = append(drift, it)
		}
	}
	require.Len(t, drift, 2, "the agreed key does not drift; the stale node says nothing")
	assert.Equal(t, usecase.AttentionItem{Kind: "tunable_drift", Since: now.Add(-3 * time.Hour), Key: split.Key,
		Nodes: []string{"n1", "n2"}, Values: map[string]string{"n1": "x", "n2": "y"}}, drift[0], "nothing set: the nodes disagree, since the newer of them started")
	assert.Equal(t, usecase.AttentionItem{Kind: "tunable_drift", Since: updated, Key: set.Key, Value: value, Set: true, By: "ops",
		Nodes: []string{"n2"}, Values: map[string]string{"n1": value, "n2": value + "-old"}}, drift[1], "set: the node running another value, since the put")

	views.Tunables = func(context.Context) (map[string]domain.TunableValue, error) { return nil, errors.New("down") }
	views.Schedules = func(context.Context) ([]usecase.FailingSchedule, error) {
		return []usecase.FailingSchedule{{App: "care", Name: "digest", Streak: 2, Since: now.Add(-time.Hour), LastAt: now}}, nil
	}
	got, err = views.Attention(context.Background())
	require.NoError(t, err, "the fleet's values unreadable do not fail the view")
	require.Len(t, got.Items, 1, "no tunable_drift item; the schedule still served")
	assert.Equal(t, "schedule", got.Items[0].Kind)
}

// views/attention lists the calls nothing priced (console ask E1), from
// the metric arbor.llm.unpriced over UnpricedWindow by provider record and
// model: counted, an item; none counted, no item; the metrics component
// unavailable, no item and the rest of the view still served.
func TestEnvAttention_Unpriced(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	m := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	unpriced := func(app, provider, model string, v float64) telemetry.MetricSeries {
		return telemetry.MetricSeries{Name: telemetry.MetricLLMUnpriced, Kind: telemetry.KindCounter, Unit: "{call}",
			Attributes: map[string]string{"node.id": "n1", "bundle.app": app, "model.provider": provider, "llm.provider": "chat", "llm.model": model},
			Points:     []telemetry.MetricPoint{{Value: v}}}
	}
	t0 := now.Add(-2 * time.Hour)
	record := func(at time.Time, s ...telemetry.MetricSeries) {
		require.NoError(t, m.RecordSeries(context.Background(), at, s))
	}
	record(t0, unpriced("care", "local", "qwen", 2), unpriced("care", "local", "gemma", 0))
	record(t0.Add(time.Minute), unpriced("care", "local", "qwen", 2), unpriced("care", "local", "gemma", 0))
	record(now.Add(-30*time.Minute), unpriced("care", "local", "qwen", 5), unpriced("care", "local", "gemma", 0))
	views := usecase.EnvViews{
		Schedules: func(context.Context) ([]usecase.FailingSchedule, error) {
			return []usecase.FailingSchedule{{App: "care", Name: "digest", Streak: 2, Since: now.Add(-time.Hour), LastAt: now}}, nil
		},
		Series: m, Clock: fixedClock{now},
	}
	got, err := views.Attention(context.Background())
	require.NoError(t, err)
	var items []usecase.AttentionItem
	for _, it := range got.Items {
		if it.Kind == "unpriced" {
			items = append(items, it)
		}
	}
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, now.Add(-usecase.UnpricedWindow), it.Since, "the window's start")
	assert.EqualValues(t, 5, it.Count, "two at the series' first sample, three later")
	assert.Equal(t, "care", it.App, "one app alone")
	assert.Equal(t, []usecase.AttentionModel{{Provider: "local", Model: "qwen", Count: 5}}, it.Models, "a model with none counted is left out")
	require.NotNil(t, it.LastAt)
	assert.True(t, !it.LastAt.Before(now.Add(-30*time.Minute)) && !it.LastAt.After(now), "the end of the last step that counted")

	zero := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	require.NoError(t, zero.RecordSeries(context.Background(), now.Add(-time.Hour), []telemetry.MetricSeries{unpriced("care", "local", "qwen", 0)}))
	views.Series = zero
	got, err = views.Attention(context.Background())
	require.NoError(t, err)
	for _, it := range got.Items {
		assert.NotEqual(t, "unpriced", it.Kind, "none counted: no item")
	}

	views.Series = telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	got, err = views.Attention(context.Background())
	require.NoError(t, err, "a metric no node recorded")
	for _, it := range got.Items {
		assert.NotEqual(t, "unpriced", it.Kind)
	}

	down := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "")
	down.Down(domain.Unavailable("the ephemeral store is down", nil))
	views.Series = down
	got, err = views.Attention(context.Background())
	require.NoError(t, err, "the metrics component unavailable does not fail the view")
	require.Len(t, got.Items, 1, "no unpriced item, never a zero one; the schedule still served")
	assert.Equal(t, "schedule", got.Items[0].Kind)
}

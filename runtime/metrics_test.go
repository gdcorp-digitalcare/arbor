package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

func metricsHarness(t *testing.T, mod func(*Config)) (*harness, *telemetry.Telemetry) {
	t.Helper()
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	h := newHarnessDeps(t, mod, func(d *Deps) { d.Metrics = tel.Instruments() })
	return h, tel
}

// sum adds the window's value of every series of name whose attributes
// include match.
func sum(t *testing.T, tel *telemetry.Telemetry, now time.Time, name string, match map[string]string) float64 {
	t.Helper()
	m := tel.Instruments()
	require.NoError(t, m.Sample(context.Background(), now))
	var total float64
next:
	for _, w := range m.Window(now.Add(-time.Hour)) {
		if w.Name != name {
			continue
		}
		for k, v := range match {
			if w.Attributes[k] != v {
				continue next
			}
		}
		total += w.Value
	}
	return total
}

// A turn counts a claim and a turn by exit, with its duration; the idle
// resident's hibernation counts too. Every series carries the node, the
// app and the definition, never the session or the agent.
func TestMetricsCountClaimsTurnsAndHibernations(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")

	dims := map[string]string{"node.id": nodeA, "bundle.app": "care", "agent.definition_urn": "care:root:1"}
	now := h.clock.Now()
	assert.Equal(t, 1.0, sum(t, tel, now, telemetry.MetricRuntimeClaims, dims))
	assert.Equal(t, 1.0, sum(t, tel, now, telemetry.MetricRuntimeTurns, map[string]string{"turn.exit": "final", "agent.definition_urn": "care:root:1"}))
	assert.Equal(t, 1.0, sum(t, tel, now, telemetry.MetricRuntimeTurnTime, map[string]string{"turn.exit": "final"}), "one turn observed")

	h.clock.Advance(3 * time.Minute)
	h.timers.Fire()
	recv(t, h.hibernates, "hibernated")
	assert.Equal(t, 1.0, sum(t, tel, h.clock.Now(), telemetry.MetricRuntimeHibernates, dims))

	for _, w := range tel.Instruments().Window(time.Time{}) {
		assert.NotContains(t, w.Attributes, string(telemetry.KeySessionID), w.Name)
		assert.NotContains(t, w.Attributes, string(telemetry.KeyAgentID), w.Name)
	}
}

// A park counts by reason; the turn, a final step, counts as final.
func TestMetricsCountParksByReason(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	now := h.clock.Now()
	assert.Equal(t, 1.0, sum(t, tel, now, telemetry.MetricRuntimeParks, map[string]string{"park.reason": "crash", "node.id": nodeA}))
	assert.Equal(t, 1.0, sum(t, tel, now, telemetry.MetricRuntimeTurns, map[string]string{"turn.exit": "final"}))
}

// Every reflect tick samples the residents gauge and the store, and the
// reflection carries the node's account of each window.
func TestReflectionCarriesTheNodesMetrics(t *testing.T) {
	h, _ := metricsHarness(t, func(c *Config) { c.ReflectInterval = 2 * time.Second })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	recv(t, h.reflections, "first reflection")
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")

	h.clock.Advance(2 * time.Second)
	h.timers.Fire()
	recv(t, h.reflections, "reflection after the turn")

	fields, err := h.eph.HashGetAll(context.Background(), domain.FleetKey(), h.clock.Now())
	require.NoError(t, err)
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(fields[nodeA]), &r))
	require.NotEmpty(t, r.Metrics)
	five := map[string]telemetry.MetricSample{}
	for _, s := range telemetry.DecodeMetricSamples(r.Metrics, "5m") {
		if s.Attrs["agent.definition_urn"] == "care:root:1" || s.Kind == telemetry.MetricGauge {
			five[s.Name] = s
		}
	}
	assert.Equal(t, 1.0, five[telemetry.MetricRuntimeClaims].Value)
	assert.Equal(t, 1.0, five[telemetry.MetricRuntimeResidents].Value, "the idle resident")
	assert.Equal(t, telemetry.MetricGauge, five[telemetry.MetricProcessGoroutines].Kind)
	assert.Positive(t, five[telemetry.MetricProcessGoroutines].Value)
}

// Each meter counter a commit added is a metric (arbor.meter.<counter>,
// docs/2026-10-04-design-kernel.md §8), with the usual dimensions: telemetry reads
// the meter, never the reverse.
func TestMetricsExportTheMeter(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{domain.CounterCostMicros: 70, "api_calls": 2}, Done: true})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
	dims := map[string]string{string(telemetry.KeyDefinitionURN): "care:root:1"}
	assert.Equal(t, 70.0, sum(t, tel, h.clock.Now(), telemetry.MetricMeterPrefix+domain.CounterCostMicros, dims))
	assert.Equal(t, 2.0, sum(t, tel, h.clock.Now(), telemetry.MetricMeterPrefix+"api_calls", dims), "a counter the kernel does not know is exported all the same")
	assert.Equal(t, 1.0, sum(t, tel, h.clock.Now(), telemetry.MetricMeterPrefix+domain.CounterSteps, dims), "the kernel's own counter")
}

// slowCommits is the harness's store with each commit taking d on the
// injected clock, so a commit's duration is known exactly.
type slowCommits struct {
	Store
	clock interface{ Advance(time.Duration) }
	d     time.Duration
}

func (s slowCommits) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	s.clock.Advance(s.d)
	return coordtest.CommitStamped(ctx, s.Store, nil, c, now)
}

// A committed step's wall time, its commit included, and each commit's own
// are histograms on the node's clock (the load test's per-step latency,
// docs/model.md §2.4), with the usual dims.
func TestMetricsTimeEachStepAndCommit(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Metrics = tel.Instruments()
		d.Coord = slowCommits{Store: d.Coord, clock: d.Clock.(interface{ Advance(time.Duration) }), d: 2 * time.Millisecond}
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(context.Context, domain.Activation, int) error {
			h.clock.Advance(7 * time.Millisecond)
			return nil
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)}, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	recv(t, h.turnEnds, "turn end")

	m := tel.Instruments()
	now := h.clock.Now()
	require.NoError(t, m.Sample(context.Background(), now))
	var step, commit telemetry.WindowStat
	for _, w := range m.Window(now.Add(-time.Hour)) {
		if w.Attributes[string(telemetry.KeyDefinitionURN)] != "care:root:1" {
			continue
		}
		switch w.Name {
		case telemetry.MetricRuntimeStepTime:
			step = w
		case telemetry.MetricRuntimeCommitTime:
			commit = w
		}
	}
	assert.Equal(t, 2.0, step.Value, "two committed steps")
	assert.InDelta(t, 0.018, step.Sum, 1e-9, "each 7ms in the behavior and 2ms in its commit")
	assert.Equal(t, 2.0, commit.Value)
	assert.InDelta(t, 0.004, commit.Sum, 1e-9, "the store's call alone")
	assert.Equal(t, nodeA, step.Attributes[string(telemetry.KeyNodeID)])
	assert.NotContains(t, step.Attributes, string(telemetry.KeySessionID))
}

package arbor_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/usecase"
)

// What the eleven series add to the places metrics are stored: one node's
// reflection in the fleet hash (the flat Metrics map over every window of
// telemetry.MetricWindows) and one snapshot of the fleet's series (what a
// minute's RecordSeries appends). Both are measured in the bytes written, as
// the difference between the same instruments before and after all eleven
// operations were observed with varied durations (a float's digits are the
// worst case, as real durations are).
func TestEphemeralSeriesSize(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "size", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(ctx) })
	m := tel.Instruments().WithNode("node-arbortest")
	// a node's ordinary series: what a turn and the process make
	d := telemetry.Dims{App: "shop", Definition: "shop:main:1"}
	m.Claimed(ctx, d)
	m.TurnEnded(ctx, d, "final", 2*time.Second)
	m.LLMCalled(ctx, d, telemetry.LLMCall{Provider: "anthropic", Model: "m1", Outcome: "served", Input: 100, Output: 7, Latency: 3 * time.Second})
	require.NoError(t, m.Sample(ctx, t0))

	reflection := func(now time.Time) int {
		out := map[string]float64{}
		for _, w := range telemetry.MetricWindows() {
			samples := runtime.MetricSamples(m.Window(now.Add(-w.D)))
			if len(samples) > 0 {
				telemetry.EncodeMetricSamples(w.Name, samples, out)
			}
		}
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		return len(raw)
	}
	snapshot := func(at time.Time) (bytes, series int) {
		eph := memory.NewEphemeralStore()
		s := fleet.NewSeries(eph, memory.NewClock(at), "node-arbortest")
		require.NoError(t, s.RecordSeries(ctx, at, tel.MetricStore().Latest()))
		got, err := eph.ReadStreams(ctx, []domain.StreamRead{{Key: fleet.SeriesKey("node-arbortest")}}, 10, false, at)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Len(t, got[0].Entries, 1)
		var all []json.RawMessage
		raw := got[0].Entries[0].Fields["v"]
		require.NoError(t, json.Unmarshal([]byte(raw), &all))
		return len(raw), len(all)
	}

	at1 := t0.Add(time.Minute)
	require.NoError(t, m.Sample(ctx, at1))
	reflBefore := reflection(at1)
	snapBefore, seriesBefore := snapshot(at1)

	for i, op := range telemetry.EphemeralOps() {
		for j := 1; j <= 7; j++ {
			m.EphemeralCall(ctx, op, time.Duration(137*(i+1)*j*j)*time.Microsecond+time.Duration(j*13)*time.Nanosecond)
		}
	}
	at2 := at1.Add(time.Minute)
	require.NoError(t, m.Sample(ctx, at2))
	reflAfter := reflection(at2)
	snapAfter, seriesAfter := snapshot(at2)

	t.Logf("reflection: %d -> %d bytes, +%d (%.0f per operation); snapshot: %d -> %d bytes, +%d (%.0f per operation, %d -> %d series)",
		reflBefore, reflAfter, reflAfter-reflBefore, float64(reflAfter-reflBefore)/11,
		snapBefore, snapAfter, snapAfter-snapBefore, float64(snapAfter-snapBefore)/11, seriesBefore, seriesAfter)
	assert.Equal(t, seriesBefore+11, seriesAfter, "one series an operation")
	assert.InDelta(t, reflBefore, reflAfter, 64, "the reflection (its other series' digits move a few bytes) does not carry the series (telemetry.OmittedFromReflection)")
}

// One node's whole reflection as the fleet hash holds it, on a node that ran
// turns, measured: total bytes, the metrics' bytes, the histograms' among
// them, and how many entries. A figure, nothing asserted but that the node's
// own series stay out of it.
func TestReflectionSizeFigure(t *testing.T) {
	a, _ := twoNodes(t, "")
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	a.WaitQuiet(ses.Session.ID)
	a.Clock.Advance(time.Minute)
	a.ReflectNow()
	raw, ok, err := a.App.Opened.Ephemeral.HashGet(a.Ctx, domain.FleetKey(), "node-a", a.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(raw), &r))
	mraw, err := json.Marshal(r.Metrics)
	require.NoError(t, err)
	hist, histBytes, series := 0, 0, map[string]bool{}
	for k, v := range r.Metrics {
		assert.NotContains(t, k, "arbor.ephemeral.")
		if strings.HasSuffix(k, "#count") || strings.HasSuffix(k, "#sum") || strings.HasSuffix(k, "#p50") || strings.HasSuffix(k, "#p95") || strings.HasSuffix(k, "#p99") {
			hist++
			b, _ := json.Marshal(map[string]float64{k: v})
			histBytes += len(b) - 2
			series[k[:strings.LastIndex(k, "#")]] = true
		}
	}
	t.Logf("reflection %d bytes; metrics %d bytes in %d entries; histograms %d bytes in %d entries (%d series-windows)", len(raw), len(mraw), len(r.Metrics), histBytes, hist, len(series))
}

// The series carries all eleven operations on a node that made every call
// while its reflection carries none of them.
func TestEveryEphemeralOperationIsInTheSeriesAndNotTheReflection(t *testing.T) {
	a, b := twoNodes(t, "")
	ctx, now := a.Ctx, a.Clock.Now()
	s, k := a.App.Stores.Ephemeral, domain.KVKey("s1", "a1")
	stream := domain.OutboxStreamKey("s1", "a1")
	_, err := s.AppendStream(ctx, stream, nil, map[string]string{"k": "v"}, domain.AppendOpts{}, now)
	require.NoError(t, err)
	_, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: stream}}, 10, false, now)
	require.NoError(t, err)
	_, err = s.StreamInfo(ctx, stream, now)
	require.NoError(t, err)
	_, err = s.StreamExpiry(ctx, stream, now)
	require.NoError(t, err)
	require.NoError(t, s.HashSet(ctx, k, "f", "v", 0, now))
	_, _, err = s.HashGet(ctx, k, "f", now)
	require.NoError(t, err)
	_, err = s.HashGetAll(ctx, k, now)
	require.NoError(t, err)
	require.NoError(t, s.HashDel(ctx, k, "f", now))
	require.NoError(t, s.Set(ctx, k, []byte("x"), 0, now))
	_, _, err = s.Get(ctx, k, now)
	require.NoError(t, err)
	require.NoError(t, s.Del(ctx, k))
	a.Clock.Advance(2 * time.Minute)
	a.ReflectNow()
	a.Clock.Advance(2 * time.Minute)
	a.ReflectNow()

	raw, ok, err := a.App.Opened.Ephemeral.HashGet(ctx, domain.FleetKey(), "node-a", a.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(raw), &r))
	for key := range r.Metrics {
		assert.NotContains(t, key, "arbor.ephemeral.", "the reflection carries no series of this metric")
	}
	for _, op := range telemetry.EphemeralOps() {
		res, err := b.ReadMetricSeries.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricEphemeralCallTime, Window: "10m", Step: "1m",
			Dims: map[string]string{string(telemetry.KeyEphemeralOp): op, string(telemetry.KeyNodeID): "node-a"}})
		require.NoError(t, err, op)
		assert.Len(t, res.Series, 1, "the metrics read carries %s", op)
	}
}

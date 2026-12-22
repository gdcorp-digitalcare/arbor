package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// statsFixture is a coordination store with live sessions, a spend record
// and metric samples, the three sources the stats read.
func statsFixture(t *testing.T) (usecase.AppStats, *fakeMetrics, *catmem.Store, *memory.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	cat := catmem.New()
	// a session opened through ingress prod; the others were explicit
	// opens (no ingress)
	mk := func(id, app string, rev int, ingress string, status domain.SessionStatus, opened time.Time, model, tool int64) {
		labels := map[string]string{}
		if ingress != "" {
			labels[usecase.StatsIngressLabel] = ingress
		}
		ses := domain.Session{ID: id, Definition: domain.Definition{App: app, Release: "1.0.0", Revision: rev, Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: opened,
			Labels: labels, Meter: domain.Meter{domain.CounterModelMicros: model, domain.CounterToolMicros: tool}}
		root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: app + ":front:1", Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: opened.Add(24 * time.Hour), CreatedAt: opened}
		require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
		_ = status
	}
	// running sessions: one inside the 1h window, one older
	mk("a", "shop", 1, "prod", domain.SessionRunning, T0.Add(-10*time.Minute), 100, 10)
	mk("b", "shop", 1, "prod", domain.SessionRunning, T0.Add(-3*time.Hour), 500, 0)
	mk("c", "shop", 2, "", domain.SessionRunning, T0.Add(-time.Minute), 7, 3)
	mk("d", "desk", 1, "", domain.SessionRunning, T0.Add(-time.Minute), 1, 1)
	// ended sessions are in the spend record only (purged)
	for _, r := range []catalog.SpendRecord{
		{Session: "x", App: "shop", Revision: 1, Ingress: "prod", Opened: T0.Add(-20 * time.Minute), ModelMicros: 1000, ToolMicros: 50},
		{Session: "y", App: "shop", Revision: 2, Ingress: "prod", Opened: T0.Add(-48 * time.Hour), ModelMicros: 2000},
		{Session: "z", App: "desk", Revision: 1, Opened: T0.Add(-30 * time.Minute), ToolMicros: 9},
	} {
		_, err := cat.RecordSpend(ctx, r)
		require.NoError(t, err)
	}
	m := &fakeMetrics{samples: []telemetry.MetricSample{
		counter("arbor.runtime.turns", 4, "bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "turn.exit", "completed"),
		counter("arbor.runtime.turns", 1, "bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "turn.exit", "crash"),
		counter("arbor.runtime.turns", 2, "bundle.app", "shop", "bundle.revision", "2", "turn.exit", "completed"),
		counter("arbor.runtime.turns", 3, "bundle.app", "desk", "bundle.revision", "1", "turn.exit", "completed"),
		counter("arbor.meter.steps", 6, "bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod"),
		counter("arbor.runtime.parks", 2, "bundle.app", "shop", "bundle.revision", "2", "park.reason", "approval"),
		{Name: "arbor.llm.latency_seconds", Kind: telemetry.MetricHistogram, Value: 3, Attrs: pairs([]string{"bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "llm.outcome", "failed"})},
		{Name: "arbor.llm.latency_seconds", Kind: telemetry.MetricHistogram, Value: 8, Attrs: pairs([]string{"bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "llm.outcome", "served"})},
		counter("arbor.tool.calls", 5, "bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "tool.outcome", "blocked"),
		counter("arbor.tool.calls", 7, "bundle.app", "shop", "bundle.revision", "1", "session.ingress", "prod", "tool.outcome", "ok"),
	}}
	return usecase.AppStats{Coord: coord, Spend: cat, Metrics: m, Clock: memory.NewClock(T0)}, m, cat, coord
}

func rowsByKey(r usecase.StatsResult) map[string]usecase.StatsRow {
	out := map[string]usecase.StatsRow{}
	for _, row := range r.Rows {
		out[row.Key] = row
	}
	return out
}

// By revision: live running sessions and the spend record's ended ones add
// up per revision; the metrics' turns, steps and errors join by the
// revision facet; the window bounds what opened.
func TestAppStatsByRevision(t *testing.T) {
	u, m, _, _ := statsFixture(t)
	res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: "revision", Window: "24h"})
	require.NoError(t, err)
	assert.Equal(t, "24h", res.Window)
	assert.Equal(t, 24*time.Hour, m.asked, "the metrics are read over the window")
	require.Len(t, res.Rows, 2)
	assert.Equal(t, []string{"r1", "r2"}, []string{res.Rows[0].Key, res.Rows[1].Key})
	r1, r2 := res.Rows[0], res.Rows[1]
	// r1: a is running in the window (b opened 3h ago is running but also
	// inside 24h), x ended in the window
	assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 2, Closed: 1}, r1.Sessions)
	assert.Equal(t, usecase.StatsSpend{ModelMicros: 1600, ToolMicros: 60, TotalMicros: 1660, PerSessionMicros: 553}, r1.Spend)
	assert.Equal(t, int64(5), r1.Turns)
	assert.Equal(t, int64(6), r1.Steps)
	assert.Equal(t, usecase.StatsErrors{Crashes: 1, ModelFailures: 3, GuardrailDenials: 5}, r1.Errors)
	// r2: c running; y opened two days ago is out of the window
	assert.Equal(t, usecase.StatsSessions{Opened: 1, Running: 1}, r2.Sessions)
	assert.Equal(t, int64(10), r2.Spend.TotalMicros)
	assert.Equal(t, int64(2), r2.Turns)
	assert.Equal(t, int64(2), r2.Errors.Parks)

	all, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: "revision", Window: "all"})
	require.NoError(t, err)
	assert.Equal(t, usecase.StatsSessions{Opened: 2, Running: 1, Closed: 1}, rowsByKey(all)["r2"].Sessions, "all counts y")
	assert.Equal(t, int64(2010), rowsByKey(all)["r2"].Spend.TotalMicros)

	hour, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: "revision", Window: "1h"})
	require.NoError(t, err)
	assert.Equal(t, usecase.StatsSessions{Opened: 2, Running: 2, Closed: 1}, rowsByKey(hour)["r1"].Sessions, "b opened 3h ago is out of 1h (it is still running)")
}

// No stats by gateway (docs/2026-11-06-design-exposure.md: there is none); by app,
// every app.
func TestAppStatsByApp(t *testing.T) {
	u, _, _, _ := statsFixture(t)
	_, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: "gateway", Window: "24h"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	apps, err := u.Do(context.Background(), usecase.StatsQuery{By: "app", Window: "24h"})
	require.NoError(t, err)
	byApp := rowsByKey(apps)
	require.Len(t, byApp, 2)
	assert.Equal(t, int64(1660+10), byApp["shop"].Spend.TotalMicros)
	assert.Equal(t, int64(11), byApp["desk"].Spend.TotalMicros, "d is running, z is in the record")
	assert.Equal(t, int64(3), byApp["desk"].Turns)
}

// By ingress: the metrics' turns and steps join by the session.ingress
// facet; a session no ingress opened (an explicit
// open) is "(none)".
func TestAppStatsByIngressCountsTurnsAndSteps(t *testing.T) {
	u, _, _, _ := statsFixture(t)
	res, err := u.Do(context.Background(), usecase.StatsQuery{App: "shop", By: usecase.StatsByIngress, Window: "24h"})
	require.NoError(t, err)
	byKey := rowsByKey(res)
	require.Len(t, byKey, 2)
	assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 2, Closed: 1}, byKey["prod"].Sessions)
	assert.Equal(t, int64(5), byKey["prod"].Turns)
	assert.Equal(t, int64(6), byKey["prod"].Steps)
	assert.Equal(t, usecase.StatsErrors{Crashes: 1, ModelFailures: 3, GuardrailDenials: 5}, byKey["prod"].Errors)
	assert.Equal(t, usecase.StatsSessions{Opened: 1, Running: 1}, byKey[usecase.StatsNoIngress].Sessions)
	assert.Equal(t, int64(2), byKey[usecase.StatsNoIngress].Turns, "turns of a session no ingress opened")
}

// A closed session still in the kernel is counted by the spend record, not
// twice; a closed session the record has not caught up with still counts
// as a session.
func TestAppStatsClosedSessionCountedOnce(t *testing.T) {
	ctx := context.Background()
	u, _, cat, coord := statsFixture(t)
	// the root ends: the session closes
	_, err := coord.KillSubtree(ctx, "a-root", T0)
	require.NoError(t, err)
	closed, err := coord.GetSession(ctx, "a")
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, closed.Status)
	res, err := u.Do(ctx, usecase.StatsQuery{App: "shop", By: "revision", Window: "24h"})
	require.NoError(t, err)
	r1 := rowsByKey(res)["r1"]
	assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 1, Closed: 2}, r1.Sessions, "a is closed (not yet recorded); x is purged")
	assert.Equal(t, int64(500+1050+110), r1.Spend.TotalMicros, "a is counted from its row until it is recorded")

	_, err = cat.RecordSpend(ctx, catalog.SpendRecord{Session: "a", App: "shop", Revision: 1, Ingress: "prod", Opened: T0.Add(-10 * time.Minute), ModelMicros: 100, ToolMicros: 10})
	require.NoError(t, err)
	res, err = u.Do(ctx, usecase.StatsQuery{App: "shop", By: "revision", Window: "24h"})
	require.NoError(t, err)
	r1 = rowsByKey(res)["r1"]
	assert.Equal(t, usecase.StatsSessions{Opened: 3, Running: 1, Closed: 2}, r1.Sessions, "recorded: still two ended")
	assert.Equal(t, int64(500+1050+110), r1.Spend.TotalMicros, "b live, x and a from the record")
}

// A bad window, grouping or a missing app is req.invalid; a failing source
// fails the query; no metrics leaves the activity at zero.
func TestAppStatsRefusals(t *testing.T) {
	ctx := context.Background()
	u, _, cat, _ := statsFixture(t)
	for _, q := range []usecase.StatsQuery{
		{App: "shop", By: "revision", Window: "2h"},
		{App: "shop", By: "colour", Window: "1h"},
		{By: "revision", Window: "1h"},
		{By: "gateway"},
	} {
		_, err := u.Do(ctx, q)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%+v: %v", q, err)
	}
	cat.FailNext("ReadSpend", nil)
	_, err := u.Do(ctx, usecase.StatsQuery{App: "shop", By: "revision"})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)

	u.Metrics = nil
	res, err := u.Do(ctx, usecase.StatsQuery{App: "shop", By: "revision"})
	require.NoError(t, err)
	assert.Equal(t, "24h", res.Window, "the default window")
	assert.Zero(t, rowsByKey(res)["r1"].Turns)
}

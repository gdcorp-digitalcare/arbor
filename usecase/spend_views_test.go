package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// spendFixture: care spent 100 an hour ago (a model call served by p),
// 200 fifty hours ago and 50 thirty-five days ago; desk spent 30 an hour ago with
// an unpriced call.
func spendFixture(now time.Time) *fakeActivity {
	model := func(m string, micros int64) json.RawMessage {
		b, _ := json.Marshal([]domain.Item{{Type: domain.ItemMessage, Arbor: &domain.ItemMeta{Served: &domain.Served{Provider: "chat", Record: "p", Model: m}, Usage: &domain.Usage{Input: 10, Output: 2}, Cost: &domain.Cost{Priced: true, Total: micros}}}})
		return b
	}
	step := func(agent string, at time.Time, cost int64, entries json.RawMessage, m domain.Meter) domain.TurnStep {
		if m == nil {
			m = domain.Meter{}
		}
		m[domain.CounterCostMicros] = cost
		return domain.TurnStep{AgentID: agent, CommittedAt: at, Final: true, Meter: m, Entries: entries}
	}
	care := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Revision: 2}, Status: domain.SessionRunning, CreatedAt: now.Add(-50 * 24 * time.Hour),
		Labels: map[string]string{domain.LabelIngress: "latest"}}
	desk := domain.Session{ID: "s2", Definition: domain.Definition{App: "desk"}, Status: domain.SessionRunning, CreatedAt: now.Add(-2 * time.Hour)}
	return &fakeActivity{sessions: []domain.Session{care, desk}, snaps: map[string]domain.SessionSnapshot{
		"s1": {Session: care, Agents: []domain.Agent{{ID: "a1", DefinitionURN: "care:front:1", Status: domain.AgentRunning}}, Steps: []domain.TurnStep{
			step("a1", now.Add(-35*24*time.Hour), 50, nil, nil),
			step("a1", now.Add(-50*time.Hour), 200, nil, nil),
			step("a1", now.Add(-time.Hour), 100, model("m1", 100), domain.Meter{domain.CounterModelMicros: 100, domain.CounterTokensIn: 10}),
		}},
		"s2": {Session: desk, Agents: []domain.Agent{{ID: "a2", DefinitionURN: "desk:front:1", Status: domain.AgentRunning}}, Steps: []domain.TurnStep{
			step("a2", now.Add(-time.Hour), 30, nil, domain.Meter{domain.CounterUnpricedCalls: 1, domain.CounterToolMicros: 30}),
		}},
	}}
}

// views/spend: the five windows each with its prior span, the burn, the
// chosen window's chart by app from the operator's midnight, the apps and
// models with their priors, the unpriced calls.
func TestEnvSpend_TheWindowsTheBurnTheChart(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	views := usecase.EnvViews{Coord: spendFixture(now), Clock: fixedClock{now}}
	v, err := views.Spend(context.Background(), usecase.SpendQuery{})
	require.NoError(t, err)
	assert.Equal(t, "24h", v.Window)
	assert.Equal(t, []usecase.SpendStrip{
		{Window: "24h", SpentMicros: 130}, {Window: "72h", SpentMicros: 330}, {Window: "7d", SpentMicros: 330},
		{Window: "14d", SpentMicros: 330}, {Window: "1m", SpentMicros: 330, PriorMicros: 50}}, v.Strip)
	assert.EqualValues(t, 1, v.Unpriced)
	assert.Equal(t, []usecase.SpendKeyed{{Name: "care", SpentMicros: 100}, {Name: "desk", SpentMicros: 30}}, v.Apps)
	assert.Equal(t, []usecase.SpendModel{{Provider: "p", API: "chat", Model: "m1", SpentMicros: 100}}, v.Models, "the provider record, the API beside it")
	// the chart: hours from today's midnight, the last still filling
	assert.Equal(t, time.Date(2026, 11, 8, 4, 0, 0, 0, time.UTC), v.Chart.Start)
	assert.EqualValues(t, time.Hour.Milliseconds(), v.Chart.BucketMS)
	require.Len(t, v.Chart.Series, 2)
	assert.Equal(t, "care", v.Chart.Series[0].Key)
	assert.Len(t, v.Chart.Series[0].Buckets, 24)
	assert.EqualValues(t, 100, v.Chart.Series[0].Buckets[22], "02:10 falls in the 02:00 hour")
	// the burn: the last three whole hours, the month so far and last month
	assert.EqualValues(t, 130/3, v.Rate.PerHourMicros)
	assert.EqualValues(t, 330, v.Rate.MonthToDateMicros)
	assert.EqualValues(t, 50, v.Rate.LastMonthMicros)
	assert.Greater(t, v.Rate.MonthProjectedMicros, v.Rate.MonthToDateMicros)

	w, err := views.Spend(context.Background(), usecase.SpendQuery{Window: "7d"})
	require.NoError(t, err)
	assert.Len(t, w.Chart.Series[0].Buckets, 28)
	_, err = views.Spend(context.Background(), usecase.SpendQuery{Window: "14h"})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

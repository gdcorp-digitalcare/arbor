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

// An app's view/spend: the engine scoped to the app, cut by actor or by
// model, with the split, the unit economics, the quality components, the
// costliest sessions with their per-step spend.
func TestAppSpend_TheCutsAndTheUnits(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	act := spendFixture(now)
	views := usecase.AppViews{Env: usecase.EnvViews{Coord: act, Clock: fixedClock{now},
		Apps: func(context.Context) ([]usecase.AppSummary, error) {
			return []usecase.AppSummary{{App: "care"}, {App: "desk"}}, nil
		}},
		QualitySpend: func(context.Context, string, string) ([]usecase.QualityComponentSpend, error) {
			return []usecase.QualityComponentSpend{{Name: "monitors", SpentMicros: 7, PriorMicros: 3}}, nil
		}}
	ctx := context.Background()
	v, err := views.Spend(ctx, "care", usecase.AppSpendQuery{})
	require.NoError(t, err)
	assert.Equal(t, "actor", v.Cut)
	assert.Equal(t, []usecase.AppSpendRow{{Key: "front", Label: "front", SpentMicros: 100, TokensIn: 10, Calls: 1}}, v.Rows, "the prior span's 200 is fifty hours back, past 48")
	assert.Equal(t, usecase.AppSpendSplit{ModelMicros: 100}, v.Split)
	assert.EqualValues(t, 100, v.Strip[0].SpentMicros, "desk's spend is not care's")
	assert.Equal(t, usecase.AppSpendQuality{BesideMicros: 7, BesidePriorMicros: 3, Components: []usecase.QualityComponentSpend{{Name: "monitors", SpentMicros: 7, PriorMicros: 3}}}, v.Quality)
	assert.Equal(t, usecase.SpendValue{Value: 100}, v.Unit.Median)
	assert.Equal(t, usecase.SpendValue{Value: 1}, v.Unit.Sessions)
	assert.Equal(t, usecase.SpendValue{Value: 100}, v.Unit.PerTurn)
	require.Len(t, v.Top, 1)
	assert.Equal(t, usecase.AppSpendTop{ID: "s1", Revision: 2, Actors: 1, Steps: 1, Spent: 100, Live: true, PerStep: []int64{100},
		Labels: []usecase.SessionLabel{{Key: domain.LabelIngress, Value: "latest"}}}, v.Top[0], "the session's labels as the list's row has them")

	m, err := views.Spend(ctx, "care", usecase.AppSpendQuery{Cut: "model", SpendQuery: usecase.SpendQuery{Window: "7d"}})
	require.NoError(t, err)
	assert.Equal(t, []usecase.AppSpendRow{{Key: "m1", Label: "m1", SpentMicros: 100, TokensIn: 10, TokensOut: 2, Calls: 1}}, m.Rows)
	require.Len(t, m.Chart.Series, 1)
	qv, err := views.Spend(ctx, "care", usecase.AppSpendQuery{Cut: "quality"})
	require.NoError(t, err)
	assert.Equal(t, []usecase.AppSpendRow{{Key: "monitors", Label: "monitors", SpentMicros: 7, PriorMicros: 3}}, qv.Rows)
	_, err = views.Spend(ctx, "care", usecase.AppSpendQuery{Cut: "colour"})
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = views.Spend(ctx, "nope", usecase.AppSpendQuery{})
	assert.True(t, domain.HasCode(err, "not_found"))
}

// The quality figure on an app's view/spend is beside the total, never in
// it: the app's total (the strip, the rate, the rows) is what its live
// sessions spent, and the quality module spends in sessions of its own
// (the judges in arbor-quality's, the runs in replays), so the field says
// beside (quality.beside_micros), and no spent_micros on it reads as a
// part of the total.
func TestAppSpend_TheQualityFigureIsBesideTheTotal(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	views := usecase.AppViews{Env: usecase.EnvViews{Coord: spendFixture(now), Clock: fixedClock{now},
		Apps: func(context.Context) ([]usecase.AppSummary, error) { return []usecase.AppSummary{{App: "care"}}, nil }},
		QualitySpend: func(context.Context, string, string) ([]usecase.QualityComponentSpend, error) {
			return []usecase.QualityComponentSpend{{Name: "experiment_runs", SpentMicros: 772, PriorMicros: 0}}, nil
		}}
	v, err := views.Spend(context.Background(), "care", usecase.AppSpendQuery{})
	require.NoError(t, err)
	assert.EqualValues(t, 100, v.Strip[0].SpentMicros, "the total is the app's live sessions'")
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var body struct {
		Quality map[string]json.RawMessage `json:"quality"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.JSONEq(t, `772`, string(body.Quality["beside_micros"]))
	assert.NotContains(t, body.Quality, "spent_micros", "a figure beside the total is never named as a part of it")
}

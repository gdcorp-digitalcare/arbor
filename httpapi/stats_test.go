package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type appStatsFn func(context.Context, usecase.StatsQuery) (usecase.StatsResult, error)

func (f appStatsFn) Do(ctx context.Context, q usecase.StatsQuery) (usecase.StatsResult, error) {
	return f(ctx, q)
}

// The stats routes pass the query through, render the rows in the agreed
// wire shape, map the use case's verdicts, and are an operator's.
func TestStatsWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.StatsQuery
	e.deps.AppStats = appStatsFn(func(_ context.Context, q usecase.StatsQuery) (usecase.StatsResult, error) {
		got = q
		if q.Window == "2h" {
			return usecase.StatsResult{}, domain.Invalid("unknown window", domain.FieldDetail("window", "enum", "2h (1h|24h|7d|all)"))
		}
		if q.By == "actor" || q.By == "model" {
			return usecase.StatsResult{Window: "7d", By: q.By, Source: usecase.StatsSourceMetrics, MetricWindow: "24h", Sessions: 4, TotalMicros: 1000, Rows: []usecase.StatsRow{{
				Key: "narrator", Turns: 3, Steps: 9,
				Spend:  usecase.StatsSpend{ModelMicros: 380, ToolMicros: 20, TotalMicros: 400, PerSessionMicros: 100},
				Calls:  usecase.StatsCalls{Model: 4, Tool: 2},
				Tokens: usecase.StatsTokens{In: 1000, Out: 200},
				Share:  0.4,
			}}}, nil
		}
		return usecase.StatsResult{Window: "24h", By: q.By, Source: usecase.StatsSourceStore, TotalMicros: 1000, Rows: []usecase.StatsRow{{
			Key:      "r12",
			Sessions: usecase.StatsSessions{Opened: 5, Running: 1, Closed: 4, Archived: 2},
			Turns:    9, Steps: 11,
			Errors: usecase.StatsErrors{Parks: 1, Crashes: 2, ModelFailures: 3, GuardrailDenials: 4},
			Spend:  usecase.StatsSpend{ModelMicros: 700, ToolMicros: 300, TotalMicros: 1000, PerSessionMicros: 200},
			Share:  1,
		}}}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/stats?by=revision&window=24h", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.StatsQuery{App: "shop", By: "revision", Window: "24h"}, got)
	assert.JSONEq(t, `{"window": "24h", "by": "revision", "source": "store", "total_micros": 1000, "rows": [{"key": "r12",
		"sessions": {"opened": 5, "running": 1, "closed": 4, "archived": 2}, "turns": 9, "steps": 11,
		"errors": {"parks": 1, "crashes": 2, "model_failures": 3, "guardrail_denials": 4},
		"spend": {"model_micros": 700, "tool_micros": 300, "total_micros": 1000, "per_session_micros": 200}, "share": 1}]}`, rec.Body.String())

	// by actor (and model): metric-backed, saying the window the metrics
	// cover and the sessions opened in it; calls and tokens on each row
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/stats?by=actor&window=7d", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.StatsQuery{App: "shop", By: "actor", Window: "7d"}, got)
	assert.JSONEq(t, `{"window": "7d", "by": "actor", "source": "metrics", "metric_window": "24h", "sessions": 4, "total_micros": 1000,
		"rows": [{"key": "narrator",
		"sessions": {"opened": 0, "running": 0, "closed": 0, "archived": 0}, "turns": 3, "steps": 9,
		"errors": {"parks": 0, "crashes": 0, "model_failures": 0, "guardrail_denials": 0},
		"spend": {"model_micros": 380, "tool_micros": 20, "total_micros": 400, "per_session_micros": 100},
		"calls": {"model": 4, "tool": 2}, "tokens": {"in": 1000, "out": 200}, "share": 0.4}]}`, rec.Body.String())
	// by ingress: the ingress each session was opened through
	// (docs/2026-10-23-design-ingress.md §6)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/stats?by=ingress", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.StatsQuery{App: "shop", By: usecase.StatsByIngress}, got)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/stats?by=model", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.StatsQuery{By: "model"}, got, "the fleet's stats group by model too")

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/stats?window=7d", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.StatsQuery{By: "app", Window: "7d"}, got, "the fleet's rollup is by app")

	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/stats?window=2h", nil, bearer(tok)), http.StatusBadRequest)
	assert.Equal(t, "window", env.Details[0].Field)

	cust := bearer(e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead))
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/stats", nil, cust), http.StatusForbidden)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/stats", nil, cust), http.StatusForbidden)
	e.deps.AppStats = nil
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/stats", nil, bearer(tok)), http.StatusServiceUnavailable)
}

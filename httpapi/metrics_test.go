package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

func TestMetricsRoute(t *testing.T) {
	e := newEnv(t)
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	defer tel.Shutdown(context.Background())
	turns, err := tel.Meter("arbor.runtime").Int64Counter(telemetry.MetricTurns)
	require.NoError(t, err)
	turns.Add(context.Background(), 4, metric.WithAttributes(telemetry.KeyTurnOutcome.String("final")))
	e.deps.Metrics = tel

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/metrics", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Metrics []telemetry.Metric `json:"metrics"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Metrics, 1)
	assert.Equal(t, "arbor.turns", body.Metrics[0].Name)
	assert.EqualValues(t, 4, body.Metrics[0].Value)
	assert.Equal(t, "final", body.Metrics[0].Attributes["turn.outcome"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics", nil, bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusForbidden, rec.Code)
	e.deps.Metrics = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics", nil, bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

// GET /v1/admin/metrics/series: one metric's series by name, filtered by
// every other parameter as a dimension; the listing beside this node's
// instruments.
func TestMetricSeriesRoute(t *testing.T) {
	e := newEnv(t)
	m := telemetry.NewMemorySeries(telemetry.NewMetricStore(0, 0), "n1")
	for i, v := range []float64{1, 3} {
		require.NoError(t, m.RecordSeries(context.Background(), t0.Add(time.Duration(i)*time.Minute), []telemetry.MetricSeries{{
			Name: telemetry.MetricRuntimeTurns, Kind: telemetry.KindCounter, Unit: "{turn}", Attributes: map[string]string{"turn.exit": "final"},
			Points: []telemetry.MetricPoint{{Value: v}}}}))
	}
	e.clock.Set(t0.Add(time.Minute))
	e.deps.MetricSeries = usecase.ReadMetricSeries{Reader: m, Clock: e.clock}
	e.deps.ListMetrics = usecase.ListMetrics{Reader: m}
	ops := bearer(e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead))

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.runtime.turns&window=1m&step=1m&agg=sum&turn.exit=final", nil, ops)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "arbor.runtime.turns", body["name"])
	assert.Equal(t, "counter", body["kind"])
	assert.Equal(t, "{turn}", body["unit"])
	assert.EqualValues(t, 60, body["step_seconds"])
	assert.Equal(t, map[string]any{"turn.exit": "final"}, body["dimensions"])
	assert.NotEmpty(t, body["as_of"])
	assert.Equal(t, []any{map[string]any{"dimensions": map[string]any{"node.id": "n1", "turn.exit": "final"},
		"points": []any{[]any{float64(t0.Add(time.Minute).Unix()), 2.0}}}}, body["series"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.nope", nil, ops)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_found.metric")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.runtime.turns&session.id=s1", nil, ops)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "an unknown dimension")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.runtime.turns&turn.exit=a&turn.exit=b", nil, ops)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "one value a dimension")
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.runtime.turns", nil, bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead)))
	assert.Equal(t, http.StatusForbidden, rec.Code, "operators only")

	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	defer tel.Shutdown(context.Background())
	e.deps.Metrics = tel
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics", nil, ops)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listing struct {
		Names []telemetry.MetricInfo `json:"names"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listing))
	assert.Equal(t, []telemetry.MetricInfo{{Name: "arbor.runtime.turns", Kind: "counter", Unit: "{turn}", Dimensions: []string{"node.id", "turn.exit"}}}, listing.Names)

	e.deps.MetricSeries = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/metrics/series?name=arbor.runtime.turns", nil, ops)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

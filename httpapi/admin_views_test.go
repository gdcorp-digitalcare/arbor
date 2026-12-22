package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

type readViewFn func(context.Context, usecase.ViewQuery) (usecase.ViewResult, error)

func (f readViewFn) Do(ctx context.Context, q usecase.ViewQuery) (usecase.ViewResult, error) {
	return f(ctx, q)
}

// GET /v1/admin/views/{view} passes the query through and renders rows
// and [unix_ms, value] series.
func TestReadViewWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.ViewQuery
	e.deps.ReadView = readViewFn(func(_ context.Context, q usecase.ViewQuery) (usecase.ViewResult, error) {
		got = q
		return usecase.ViewResult{View: "llm", Window: "1h", By: "model", Scope: "node", AsOf: t0,
			Rows:   []usecase.ViewRow{{Key: map[string]string{"model": "m1"}, Values: map[string]float64{"calls": 10, "latency_p95": 3.5}}},
			Series: []usecase.ViewSeries{{Name: "calls_per_s", Points: []telemetry.ViewPoint{{At: t0.Add(-10 * time.Second), Value: 0.5}, {At: t0, Value: 1}}}},
		}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/views/llm?window=1h&by=model&app=shop&scope=node", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.ViewQuery{View: "llm", Window: "1h", By: "model", App: "shop", Scope: "node"}, got)
	ms := t0.UnixMilli()
	assert.JSONEq(t, `{"view": "llm", "window": "1h", "by": "model", "scope": "node", "as_of": "2026-09-13T12:00:00Z",
		"rows": [{"key": {"model": "m1"}, "values": {"calls": 10, "latency_p95": 3.5}}],
		"series": [{"name": "calls_per_s", "points": [[`+strconv.FormatInt(ms-10_000, 10)+`, 0.5], [`+strconv.FormatInt(ms, 10)+`, 1]]}]}`, rec.Body.String())

	// A fleet view has no series and an empty view has rows: [].
	e.deps.ReadView = readViewFn(func(context.Context, usecase.ViewQuery) (usecase.ViewResult, error) {
		return usecase.ViewResult{View: "runtime", Window: "15m", By: "definition", Scope: "fleet", AsOf: t0}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/views/runtime?scope=fleet", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"view": "runtime", "window": "15m", "by": "definition", "scope": "fleet", "as_of": "2026-09-13T12:00:00Z", "rows": []}`, rec.Body.String())

	// The use case's verdicts map at the edge.
	e.deps.ReadView = readViewFn(func(_ context.Context, q usecase.ViewQuery) (usecase.ViewResult, error) {
		if q.View == "nope" {
			return usecase.ViewResult{}, domain.NotFound("view", q.View)
		}
		return usecase.ViewResult{}, domain.Invalid("unknown window", domain.FieldDetail("window", "enum", "2h (5m|15m|1h|24h)"))
	})
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/views/nope", nil, bearer(tok)), http.StatusNotFound)
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/views/llm?window=2h", nil, bearer(tok)), http.StatusBadRequest)
	assert.Equal(t, "window", env.Details[0].Field)

	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/views/llm", nil, bearer(e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead))), http.StatusForbidden)
	e.deps.ReadView = nil
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/views/llm", nil, bearer(tok)), http.StatusServiceUnavailable)
}

// GET /v1/admin/views lists the views for the UI's switcher, and both
// routes are in the table the UI's allowlist checks.
func TestListViews(t *testing.T) {
	e := newEnv(t)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/views", nil, bearer(e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Views []struct {
			View      string   `json:"view"`
			Dims      []string `json:"dims"`
			DefaultBy string   `json:"default_by"`
			Scopes    []string `json:"scopes"`
			Values    []string `json:"values"`
			Series    []string `json:"series"`
		} `json:"views"`
		Windows []string `json:"windows"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{"5m", "15m", "1h", "24h"}, body.Windows)
	names := []string{}
	for _, v := range body.Views {
		names = append(names, v.View)
		assert.Equal(t, v.Dims[0], v.DefaultBy)
		assert.NotNil(t, v.Series)
	}
	assert.Equal(t, []string{"process", "runtime", "llm", "tools", "sessions"}, names)
	assert.Equal(t, []string{"model", "provider", "app", "definition", "node"}, body.Views[2].Dims)

	patterns := map[string]string{}
	for _, r := range httpapi.Routes() {
		patterns[r.Pattern] = r.Name
	}
	assert.Equal(t, "views.list", patterns["/v1/admin/views"])
	assert.Equal(t, "views.read", patterns["/v1/admin/views/{view}"])
}

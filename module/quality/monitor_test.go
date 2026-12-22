package quality_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// shopEvals writes app shop's evals of the monitor tests: refunds (each
// triage turn, checked for a refund call) and calm (each front turn, no
// checks).
func shopEvals(t *testing.T, m *quality.Module) {
	t.Helper()
	ctx := context.Background()
	_, err := m.PutEval(ctx, "shop", "ops", "refunds", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"triage"}}}`),
		Checks: []json.RawMessage{json.RawMessage(`{"slot":"recorded","call":"refund"}`)}})
	require.NoError(t, err)
	_, err = m.PutEval(ctx, "shop", "ops", "calm", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`)})
	require.NoError(t, err)
}

// A monitor is written whole by its id: on by default, the sample's rate
// 1, a trigger with its duration when it takes one, every eval the app's;
// a put of one it has keeps its on and its creation; on and off are verbs.
func TestAMonitorIsWrittenWhole(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopEvals(t, f.m)
	mo, err := f.m.PutMonitor(ctx, "shop", "ops", "web-refunds", quality.MonitorBody{Evals: []string{"refunds"},
		Filter: quality.MonitorFilter{Ingress: "web"}, Trigger: quality.Trigger{Kind: quality.TriggerOnMatch}})
	require.NoError(t, err)
	assert.True(t, mo.On, "a new monitor is on")
	assert.Equal(t, quality.Sample{Rate: 1}, mo.Sample, "every match by default, no ceiling")
	assert.Equal(t, []string{"refunds"}, mo.Evals)

	off, err := f.m.SetMonitorOn(ctx, "shop", "web-refunds", false)
	require.NoError(t, err)
	assert.False(t, off.On)
	again, err := f.m.PutMonitor(ctx, "shop", "ops2", "web-refunds", quality.MonitorBody{Evals: []string{"refunds", "calm"},
		Sample: quality.SampleBody{Rate: ptr(0.5), Ceiling: 10}, Trigger: quality.Trigger{Kind: quality.TriggerQuiet, Duration: domain.Duration(2 * time.Hour)}})
	require.NoError(t, err)
	assert.False(t, again.On, "a put keeps its on")
	assert.Equal(t, "ops", again.CreatedBy, "and its creation")
	assert.Equal(t, quality.Sample{Rate: 0.5, Ceiling: 10}, again.Sample)
	assert.Equal(t, quality.MonitorFilter{}, again.Filter, "every field but on replaced")
	got, err := f.m.GetMonitor(ctx, "shop", "web-refunds")
	require.NoError(t, err)
	assert.Equal(t, again, got)

	_, err = f.m.PutMonitor(ctx, "shop", "ops", "bad id!", quality.MonitorBody{Evals: []string{"nope", "refunds", "refunds"},
		Sample: quality.SampleBody{Rate: ptr(1.5), Ceiling: -1}, Filter: quality.MonitorFilter{Revision: -1},
		Trigger: quality.Trigger{Kind: quality.TriggerAfter}})
	if assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err) {
		assert.Equal(t, []string{"id", "sample.rate", "sample.ceiling", "filter.revision", "trigger.duration", "evals[0]", "evals[2]"}, detailFields(err))
	}
	_, err = f.m.PutMonitor(ctx, "shop", "ops", "m", quality.MonitorBody{Trigger: quality.Trigger{Kind: quality.TriggerOnMatch, Duration: domain.Duration(time.Hour)}})
	assert.Equal(t, []string{"trigger.duration", "evals"}, detailFields(err))
	_, err = f.m.PutMonitor(ctx, "shop", "ops", "m", quality.MonitorBody{Evals: []string{"calm"}, Trigger: quality.Trigger{Kind: "later"}})
	assert.Equal(t, []string{"trigger.kind"}, detailFields(err))

	require.NoError(t, f.m.DeleteMonitor(ctx, "shop", "web-refunds"))
	_, err = f.m.GetMonitor(ctx, "shop", "web-refunds")
	assert.True(t, domain.HasCode(err, quality.CodeMonitorNotFound), "%v", err)
}

// The monitor's routes: put, get, list, on, off, delete.
func TestTheMonitorRoutes(t *testing.T) {
	f := newFixture(t)
	shopEvals(t, f.m)
	code, mo, err := serve(t, f.m, http.MethodPut, "/monitors/web-refunds",
		`{"evals":["refunds"],"filter":{"ingress":"web","labels":{"tier":"gold"}},"sample":{"rate":0.25,"ceiling":40},"trigger":{"kind":"after","duration":"24h"}}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, mo["on"])
	assert.Equal(t, map[string]any{"kind": "after", "duration": "24h0m0s"}, mo["trigger"])
	assert.Equal(t, map[string]any{"rate": 0.25, "ceiling": float64(40)}, mo["sample"])
	_, _, err = serve(t, f.m, http.MethodPut, "/monitors/x", `{"evals":["refunds"],"trigger":{"kind":"on_match"},"sampel":{}}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "an unknown field: %v", err)

	_, got, err := serve(t, f.m, http.MethodPost, "/monitors/web-refunds/off", "")
	require.NoError(t, err)
	assert.Equal(t, false, got["on"])
	_, got, err = serve(t, f.m, http.MethodPost, "/monitors/web-refunds/on", "")
	require.NoError(t, err)
	assert.Equal(t, true, got["on"])
	_, got, err = serve(t, f.m, http.MethodGet, "/monitors/web-refunds", "")
	require.NoError(t, err)
	assert.Equal(t, "web-refunds", got["id"])
	_, list, err := serve(t, f.m, http.MethodGet, "/monitors", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 1)
	code, _, err = serve(t, f.m, http.MethodDelete, "/monitors/web-refunds", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	_, _, err = serve(t, f.m, http.MethodGet, "/monitors/web-refunds", "")
	assert.True(t, domain.HasCode(err, quality.CodeMonitorNotFound), "%v", err)
}

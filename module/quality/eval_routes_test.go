package quality_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality"
)

// The eval's routes (docs/2026-11-08-design-eval-v2.md §6), the module's, under the
// actions its other routes use: put a version, read the latest or one,
// list, delete; grade a session on demand (POST /grades); list the
// grades with their aggregate (GET /grades?eval=).
func TestTheEvalRoutes(t *testing.T) {
	h := newFakeHost()
	h.ledgers["s1"] = liveSession("s1")
	f := newRunFixture(t, h, nil)
	body := `{"note":"refunds","matcher":{"when":{"actor_ran":{"definition":"triage"}}},"checks":[{"slot":"recorded","call":"refund"}]}`

	code, e, err := serve(t, f.m, http.MethodPut, "/evals/refunds", body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 1, e["version"])
	assert.Equal(t, map[string]any{"when": map[string]any{"actor_ran": map[string]any{"definition": "triage"}}}, e["matcher"])
	_, e, err = serve(t, f.m, http.MethodPut, "/evals/refunds", `{"matcher":{"when":{"actor_ran":{"definition":"triage"}}}}`)
	require.NoError(t, err)
	assert.EqualValues(t, 2, e["version"])

	_, got, err := serve(t, f.m, http.MethodGet, "/evals/refunds", "")
	require.NoError(t, err)
	assert.EqualValues(t, 2, got["version"])
	_, got, err = serve(t, f.m, http.MethodGet, "/evals/refunds?version=1", "")
	require.NoError(t, err)
	assert.Equal(t, "refunds", got["note"])
	_, list, err := serve(t, f.m, http.MethodGet, "/evals", "")
	require.NoError(t, err)
	assert.Len(t, list["items"], 1)

	_, _, err = serve(t, f.m, http.MethodPut, "/evals/refunds", `{"matcher":{"when":{}}}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = serve(t, f.m, http.MethodPut, "/evals/refunds", `{"matcher":{"when":{"cap_fired":{}}},"why":1}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "an unknown field: %v", err)
	_, _, err = serve(t, f.m, http.MethodGet, "/evals/refunds?version=x", "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	// grade on demand: version 2 (no checks): the two moments, each 1
	code, graded, err := serve(t, f.m, http.MethodPost, "/grades", `{"eval":"refunds","session":"s1"}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	require.Len(t, graded["items"], 2)
	assert.Equal(t, map[string]any{"kind": "on_demand"}, graded["items"].([]any)[0].(map[string]any)["source"], "the grade route's")
	_, _, err = serve(t, f.m, http.MethodPost, "/grades", `{}`)
	if assert.True(t, domain.HasCode(err, "req.invalid"), "an eval and a session are named: %v", err) {
		assert.Equal(t, []string{"eval", "session"}, detailFields(err))
	}

	// the grades, with the aggregate over the filter, and a page
	_, grades, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds", "")
	require.NoError(t, err)
	assert.Len(t, grades["items"], 2)
	assert.Nil(t, grades["next"], "one page")
	assert.Equal(t, []any{map[string]any{"revision": float64(3), "count": float64(2), "mean": float64(1), "cost_micros": float64(0)}}, grades["aggregate"])
	_, page, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&limit=1", "")
	require.NoError(t, err)
	require.Len(t, page["items"], 1)
	next, _ := page["next"].(string)
	require.NotEmpty(t, next, "more is left")
	assert.Len(t, page["aggregate"].([]any), 1, "the aggregate is the filter's, not the page's")
	assert.EqualValues(t, 2, page["aggregate"].([]any)[0].(map[string]any)["count"])
	_, page2, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&limit=1&after="+url.QueryEscape(next), "")
	require.NoError(t, err)
	require.Len(t, page2["items"], 1)
	assert.NotEqual(t, page["items"].([]any)[0], page2["items"].([]any)[0])
	_, byArm, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&by=arm&bucket=24h&session=s1&version=2", "")
	require.NoError(t, err)
	agg := byArm["aggregate"].([]any)
	require.Len(t, agg, 1)
	assert.NotEmpty(t, agg[0].(map[string]any)["bucket"], "a window of time")
	_, bySource, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&by=source", "")
	require.NoError(t, err)
	assert.Equal(t, "on_demand", bySource["aggregate"].([]any)[0].(map[string]any)["source"])
	_, live, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&live=true&run=r9", "")
	require.NoError(t, err)
	assert.Empty(t, live["items"], "no run r9")
	_, _, err = serve(t, f.m, http.MethodGet, "/grades", "")
	assert.Equal(t, []string{"eval"}, detailFields(err), "the eval is named")
	for q, field := range map[string]string{"live=maybe": "live", "by=vibes": "by", "bucket=x": "bucket", "limit=0": "limit", "after=%21": "after", "since=yesterday": "since", "version=-1": "version"} {
		_, _, err := serve(t, f.m, http.MethodGet, "/grades?eval=refunds&"+q, "")
		if assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", q, err) {
			assert.Contains(t, detailFields(err), field, q)
		}
	}

	code, _, err = serve(t, f.m, http.MethodDelete, "/evals/refunds", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	_, _, err = serve(t, f.m, http.MethodGet, "/grades?eval=refunds", "")
	assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%v", err)
}

// Each eval route declares the module's action for what it does, as an
// operator's route.
func TestTheEvalRoutesDeclareTheirActions(t *testing.T) {
	f := newFixture(t)
	want := map[string]string{
		"GET /evals": quality.ActionRead, "GET /evals/{eval}": quality.ActionRead, "PUT /evals/{eval}": quality.ActionWrite,
		"DELETE /evals/{eval}": quality.ActionWrite, "POST /grades": quality.ActionRun, "GET /grades": quality.ActionRead,
	}
	got := map[string]module.Route{}
	for _, r := range f.m.Routes() {
		got[r.Method+" "+r.Path] = r
	}
	for k, action := range want {
		r, ok := got[k]
		if assert.True(t, ok, k) {
			assert.Equal(t, action, r.Action, k)
			assert.Equal(t, domain.ModuleNeedsOperator, r.Needs, k)
		}
	}
}

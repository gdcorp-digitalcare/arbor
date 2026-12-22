package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A monitor on the node (docs/2026-11-08-design-eval-v2.md §4 "When a monitor
// grades"): a session opened while it is on pins the module (uses.quality,
// the monitors that admitted it), its ledger is read as it goes, its
// moment graded on the match (the grade's source the monitor); a monitor
// grading at close grades once the session closes; the session archives
// once the monitors are done with it.
func TestAMonitorGradesLiveSessions(t *testing.T) {
	n, app, _, _, ops := qualityNode(t)
	shipsEval(t, n, app, ops)
	call := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		code, out := qualityCall(t, n, app, method, path, ops.Token, body)
		require.Equal(t, want, code, "%s %s: %v", method, path, out)
		return out
	}
	call(http.StatusOK, http.MethodPut, "/monitors/live", map[string]any{"evals": []any{"ships"}, "trigger": map[string]any{"kind": "on_match"}})
	call(http.StatusOK, http.MethodPut, "/monitors/closing", map[string]any{"evals": []any{"ships"}, "trigger": map[string]any{"kind": "at_close"}})

	svc := arbortest.Caller{Identity: arbortest.Service}
	sid := n.Open(app, nil).Session.ID
	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	var pinned struct {
		Monitors []string `json:"monitors"`
	}
	require.NoError(t, json.Unmarshal(domain.ParamsOf(s).Uses[quality.Name], &pinned))
	assert.Equal(t, []string{"closing", "live"}, pinned.Monitors, "the module pinned itself on the session")

	front := n.Say(sid, "front", "where is my order?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	n.WaitQuiet(sid)
	require.NoError(t, n.App.Quality.PassMonitors(n.Ctx))
	graded := call(http.StatusOK, http.MethodGet, "/monitors/live/graded", nil)["items"].([]any)
	require.Len(t, graded, 1)
	assert.Equal(t, 1.0, graded[0].(map[string]any)["value"])
	due := call(http.StatusOK, http.MethodGet, "/monitors/closing/due", nil)["items"].([]any)
	require.Len(t, due, 1)
	assert.Equal(t, "at close", due[0].(map[string]any)["reason"])
	grades := call(http.StatusOK, http.MethodGet, "/grades?eval=ships&session="+sid, nil)["items"].([]any)
	require.Len(t, grades, 1)
	assert.Equal(t, "monitor", grades[0].(map[string]any)["source"].(map[string]any)["kind"])

	// the views where the console reads them, at the app level
	view := func(path string) map[string]any {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+"/v1/admin/apps/"+app+"/view/quality"+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
		require.Equal(t, http.StatusOK, res.StatusCode, "%s: %v", path, out)
		return out
	}
	hub := view("")
	assert.Equal(t, "7d", hub["window"].(map[string]any)["name"])
	matrix := view("/evals")
	revs := matrix["revisions"].([]any)
	require.NotEmpty(t, revs, "the revisions the ingresses target")
	assert.Contains(t, revs[0].(map[string]any)["ingresses"], "latest")
	cell := matrix["rows"].([]any)[0].(map[string]any)["cells"].([]any)[0].(map[string]any)
	assert.Equal(t, map[string]any{"mean": 1.0, "n": 1.0}, cell["grade"])
	assert.Len(t, view("/sessions/" + sid)["grades"], 1)
	assert.Len(t, view("/monitors")["items"], 2)
	assert.NotEmpty(t, view("/monitors/live")["days"])
	assert.NotNil(t, view("/evals/ships")["eval"])
	assert.Equal(t, "latest", view("/ingresses/latest")["ingress"])

	ctx := domain.WithIdentity(n.Ctx, domain.ServiceIdentity("ci"))
	c, err := n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	_, err = n.App.TerminateSession.Do(ctx, c)
	require.NoError(t, err)
	// at rest, not only quiet: the module hears of the close through the
	// lifecycle call the node makes after the commit, and a pass before
	// it has no close to grade at
	n.WaitAtRest(sid)
	c, err = n.App.Callers.Session(ctx, sid)
	require.NoError(t, err)
	require.NoError(t, n.App.Quality.PassMonitors(n.Ctx))
	assert.Empty(t, call(http.StatusOK, http.MethodGet, "/monitors/closing/due", nil)["items"], "graded at close")
	assert.Len(t, call(http.StatusOK, http.MethodGet, "/monitors/closing/graded", nil)["items"], 1)
	_, err = n.App.ArchiveSession.Do(ctx, c, sid)
	require.NoError(t, err, "the monitors are done with it")

	// a session no monitor admits pins nothing
	call(http.StatusOK, http.MethodPost, "/monitors/live/off", nil)
	call(http.StatusOK, http.MethodPost, "/monitors/closing/off", nil)
	other := n.Open(app, nil).Session.ID
	s, err = n.App.Stores.Coord.GetSession(n.Ctx, other)
	require.NoError(t, err)
	_, ok := domain.ParamsOf(s).Uses[quality.Name]
	assert.False(t, ok)
}

// Finding matches on the node: the sessions listed on their columns, each
// read and matched; a hit kept is a case cut at the write before it,
// replayable by a benchmark's run.
func TestFindingMatchesOnTheNode(t *testing.T) {
	n, app, sid, _, ops := qualityNode(t)
	shipsEval(t, n, app, ops)
	code, out := qualityCall(t, n, app, http.MethodPost, "/evals/ships/matches", ops.Token, map[string]any{"open": true})
	require.Equal(t, http.StatusOK, code, "%v", out)
	items := out["items"].([]any)
	require.Len(t, items, 1)
	hit := items[0].(map[string]any)
	assert.Equal(t, sid, hit["session"])
	assert.Contains(t, hit["preview"], "ships Monday", "the texts of its window")
	code, out = qualityCall(t, n, app, http.MethodPost, "/evals/ships/matches", ops.Token, map[string]any{"open": false})
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Empty(t, out["items"], "no closed session")

	code, b := qualityCall(t, n, app, http.MethodPut, "/benchmarks/smoke", ops.Token, map[string]any{})
	require.Equal(t, http.StatusOK, code, "%v", b)
	from := hit["slice"].(map[string]any)["from"]
	code, c := qualityCall(t, n, app, http.MethodPost, "/cases", ops.Token, map[string]any{"benchmark": "smoke", "hit": map[string]any{"eval": "ships", "session": sid, "from": from}})
	require.Equal(t, http.StatusCreated, code, "%v", c)
	assert.Equal(t, from, c["slice"].(map[string]any)["from"])
	assert.Equal(t, map[string]any{"eval": "ships", "session": sid, "from": from, "to": c["slice"].(map[string]any)["to"]}, c["source"].(map[string]any)["hit"])
	assert.NotEmpty(t, c["intercepts"], "the lookup the window records")
	r := map[string]any{}
	code, r = qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", r)
	arbortest.WaitRun(t, n, r["id"].(string))
	code, got := qualityCall(t, n, app, http.MethodGet, "/runs/"+r["id"].(string), ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "done", got["status"], "%v", got)
}

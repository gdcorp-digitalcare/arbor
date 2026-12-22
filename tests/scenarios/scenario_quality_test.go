package scenarios_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// The quality module end to end (docs/2026-10-04-design-resource.md §7): on a node
// whose app never declared it, an operator captures a case from a session
// at a position into a benchmark (the prefix file is in the module's
// home, named by the SHA-256 of its bytes, an archive of the session cut
// there), runs the benchmark, makes an experiment of the case (a copy)
// with a candidate, and lists them all through the module's routes; a
// participant is refused, an app the node lacks is not found, a case is
// immutable, and the prefix goes with the last case holding it.
func TestQualityEntitiesThroughTheRoutes(t *testing.T) {
	n := arbortest.Counting(t, moduletest.NewCounter(), false)
	app := arbortest.PublishCounting(t, n)
	require.NotNil(t, n.App.Quality, "the module is on")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	tally := n.Say(sid, "tally", "count", ops)
	first := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	n.Say(sid, "tally", "count", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 1 })
	n.WaitQuiet(sid)
	at := first.Entries[len(first.Entries)-1].Pos

	call := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/quality"+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}

	code, b := call(http.MethodPut, "/benchmarks/smoke", ops.Token, map[string]any{"note": "the tally"})
	require.Equal(t, http.StatusOK, code, "%v", b)
	code, c := call(http.MethodPost, "/cases", ops.Token, map[string]any{
		"benchmark":  "smoke",
		"name":       "tally at the first reply",
		"origin":     map[string]any{"session": sid, "at": at},
		"intercepts": []any{map[string]any{"cutpoint": "tool:counter_add", "mode": "stub", "values": []any{map[string]any{"value": 1}}}},
		"seed":       7,
		"until":      map[string]any{"kind": "reply"},
	})
	require.Equal(t, http.StatusCreated, code, "%v", c)
	caseID, _ := c["id"].(string)
	origin, _ := c["origin"].(map[string]any)
	digest, _ := origin["prefix"].(string)
	require.NotEmpty(t, digest)
	assert.Equal(t, float64(at), origin["at"])
	assert.Equal(t, sid, origin["session"])

	// the prefix: an archive of the session cut at the position, in the
	// module's home, named by its digest
	_, file, err := n.App.Stores.Artifacts.Get(n.Ctx, quality.Home(app), "art_"+digest)
	require.NoError(t, err)
	assert.Equal(t, digest, quality.Digest(file))
	cutAt, err := archive.Read(bytes.NewReader(file))
	require.NoError(t, err)
	assert.Equal(t, at, cutAt.Head)
	assert.Equal(t, sid, cutAt.Session.ID)
	_, want, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, at)
	require.NoError(t, err)
	assert.Equal(t, want, file, "the file the operator's download writes")

	code, again := call(http.MethodPost, "/cases", ops.Token, map[string]any{"benchmark": "smoke", "name": "the same point", "origin": map[string]any{"session": sid, "at": at}})
	require.Equal(t, http.StatusCreated, code, "%v", again)
	assert.Equal(t, digest, again["origin"].(map[string]any)["prefix"], "one file for one point")

	code, out := call(http.MethodPut, "/cases/"+caseID, ops.Token, map[string]any{"name": "edited"})
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, quality.CodeCaseImmutable, out["code"])

	code, run := call(http.MethodPost, "/benchmarks/smoke/runs", ops.Token, map[string]any{"label": "nightly"})
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	assert.Equal(t, []any{caseID, again["id"]}, run["cases"])
	assert.Equal(t, map[string]any{"kind": "benchmark", "id": "smoke"}, run["owner"])
	runID, _ := run["id"].(string)
	arbortest.WaitRun(t, n, runID)

	code, x := call(http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "briefer?", "cases": []any{caseID},
		"candidates": []any{map[string]any{"overlay": map[string]any{"prompt.system": map[string]any{"text": "be brief"}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid, _ := x["id"].(string)

	for path, count := range map[string]int{"/cases": 3, "/cases?benchmark=smoke": 2, "/cases?experiment=" + xid: 1, "/benchmarks": 1,
		"/experiments": 1, "/experiments/" + xid + "/candidates": 1, "/benchmarks/smoke/runs": 1, "/benchmarks/smoke/runs/" + runID + "/replays": 2, "/runs": 1} {
		code, l := call(http.MethodGet, path, ops.Token, nil)
		require.Equal(t, http.StatusOK, code, "%s: %v", path, l)
		items, _ := l["items"].([]any)
		assert.Len(t, items, count, path)
	}
	code, got := call(http.MethodGet, "/benchmarks/smoke/runs/"+runID, ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "nightly", got["label"])
	assert.Equal(t, "done", got["status"], "%v", got)

	player := n.Identity("pat", "player")
	code, out = call(http.MethodGet, "/cases", player.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, "an operator's route: %v", out)
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+"/v1/apps/ghost/m/quality/cases", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusNotFound, res.StatusCode, "an app the node lacks")

	// the file goes with the last case that holds it: the benchmark's two
	// with it, the experiment's copy last
	code, _ = call(http.MethodDelete, "/benchmarks/smoke", ops.Token, nil)
	require.Equal(t, http.StatusNoContent, code)
	_, err = n.App.Stores.Artifacts.Stat(n.Ctx, quality.Home(app), "art_"+digest)
	require.NoError(t, err, "the experiment's copy holds it")
	code, _ = call(http.MethodDelete, "/experiments/"+xid, ops.Token, nil)
	require.Equal(t, http.StatusNoContent, code)
	_, err = n.App.Stores.Artifacts.Stat(n.Ctx, quality.Home(app), "art_"+digest)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

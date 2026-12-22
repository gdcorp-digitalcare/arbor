package arbor_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
)

// gradedModel is qualityModel for the app under test, and the shipped
// grader: it calls score once, "ships" 1 when the part to judge says when
// the order ships (else 0) and "tone" 0.5, then says a sentence.
func gradedModel(req model.Request) scripted.Reply {
	if !strings.Contains(req.Instructions, "You are a judge of an eval") {
		return qualityModel(req)
	}
	if scripted.CalledSinceUser(req, quality.JudgeTool) {
		return scripted.Text("Graded.")
	}
	msg := scripted.LastUserText(req)
	_, judged, _ := strings.Cut(msg, match.WindowBegins)
	ships := 0.0
	if strings.Contains(judged, "ships Monday") {
		ships = 1
	}
	return scripted.Calls(scripted.Call{Name: quality.JudgeTool, Args: map[string]any{"scores": map[string]any{"ships": ships, "tone": 0.5}, "reason": "it says when"}})
}

// A session graded by an eval on a node end to end (docs/2026-11-08-design-eval-v2.md
// §4, §6): the eval put through the module's route, a live session graded
// on demand (its front's turn the moment, its lookup the check, the shipped
// grader the judge, its named scores the grade and a measure), the grades
// listed with their aggregate by revision; the same session graded again
// once it is archived, read from its archive file, replacing the grade.
func TestASessionIsGradedEndToEnd(t *testing.T) {
	n, app, sid, _, ops := qualityNode(t, arbortest.WithResponder(gradedModel), arbortest.WithArborOptions(arbor.WithAppSource(apps.Quality())))
	require.NoError(t, n.App.Boot(n.Ctx), "the grader is published at boot")
	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/says-when", ops.Token, map[string]any{
		"note":    "front says when the order ships",
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "front"}}},
		"checks":  []any{map[string]any{"slot": "recorded", "call": "lookup"}},
		"judge":   map[string]any{"rubric": "Says when the order ships.", "score": "ships"}})
	require.Equal(t, http.StatusOK, code, "%v", e)
	require.EqualValues(t, 1, e["version"])

	grade := func() map[string]any {
		t.Helper()
		code, out := qualityCall(t, n, app, http.MethodPost, "/grades", ops.Token, map[string]any{"eval": "says-when", "session": sid})
		require.Equal(t, http.StatusOK, code, "%v", out)
		items := out["items"].([]any)
		require.Len(t, items, 1, "front's one turn: %v", out)
		return items[0].(map[string]any)
	}
	g := grade()
	assert.Equal(t, 1.0, g["value"], "%v", g)
	assert.Equal(t, map[string]any{"tone": 0.5}, g["measures"])
	assert.Equal(t, "pass", g["checks"].([]any)[0].(map[string]any)["status"])
	judge := g["judge"].(map[string]any)
	assert.Equal(t, quality.Grader, judge["agent"])
	assert.Equal(t, apps.QualityApp, judge["app"])
	assert.Equal(t, "it says when", judge["reason"])
	assert.Nil(t, judge["session"], "the judge's session is purged")
	assert.NotZero(t, g["revision"], "the session's revision")

	code, list := qualityCall(t, n, app, http.MethodGet, "/grades?eval=says-when", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%v", list)
	require.Len(t, list["items"], 1)
	agg := list["aggregate"].([]any)
	require.Len(t, agg, 1)
	assert.EqualValues(t, 1, agg[0].(map[string]any)["count"])
	assert.EqualValues(t, 1, agg[0].(map[string]any)["mean"])

	// archived: read from its archive file, graded the same
	svc := domain.WithIdentity(n.Ctx, domain.ServiceIdentity("ci"))
	c, err := n.App.Callers.Session(svc, sid)
	require.NoError(t, err)
	_, err = n.App.TerminateSession.Do(svc, c)
	require.NoError(t, err)
	n.WaitQuiet(sid)
	c, err = n.App.Callers.Session(svc, sid)
	require.NoError(t, err)
	_, err = n.App.ArchiveSession.Do(svc, c, sid)
	require.NoError(t, err)
	again := grade()
	assert.Equal(t, g["slice"], again["slice"], "the same moment")
	assert.Equal(t, 1.0, again["value"])
	_, list = qualityCall(t, n, app, http.MethodGet, "/grades?eval=says-when", ops.Token, nil)
	assert.Len(t, list["items"], 1, "the regrade replaced it")
}

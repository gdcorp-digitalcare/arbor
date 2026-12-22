package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/usecase"
)

// Erasing a partition on the real node (F5): POST
// /v1/admin/apps/{app}/partitions/{key}/erase purges every session of the
// partition (its notes, its artifacts, its blobs) and removes what the
// modules keep across the partition (its notes, its artifact instances and
// their content); another partition and the app's own stay. A session of
// the partition that still runs refuses it, with nothing removed.
func TestErasingAPartitionOnTheNode(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := n.Identity("svc", domain.AudienceService)
	open := func(campaign string) string {
		t.Helper()
		res, err := n.App.CreateSession.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx),
			usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"` + campaign + `"}`)})
		require.NoError(t, err)
		return res.Session.ID
	}
	s1, s2, other := open("ashfall"), open("ashfall"), open("emberfall")

	call := func(method, path, body, contentType, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	put := func(path, body, contentType string) {
		t.Helper()
		code, b := call(http.MethodPut, "/v1/apps/"+app+"/m/"+path, body, contentType, ops.Token)
		require.Less(t, code, 300, "PUT %s: %s", path, b)
	}
	for _, s := range []string{s1, s2, other} {
		put("memory/notes/scene?session="+s, `{"text":"the mill at dusk","scope":"session/all"}`, "application/json")
		put("artifacts/items/scene/now?session="+s, "the mill at dusk", "text/markdown")
	}
	put("memory/notes/world?partition=ashfall", `{"text":"ash falls","scope":"partition/all"}`, "application/json")
	put("memory/notes/world?partition=emberfall", `{"text":"embers fall","scope":"partition/all"}`, "application/json")
	put("memory/notes/rules?session="+s1, `{"text":"roll high","scope":"app/all"}`, "application/json")
	put("artifacts/items/lore/mill?session="+s1, "the mill is old", "text/markdown")
	put("artifacts/items/lore/forge?session="+other, "the forge is hot", "text/markdown")
	put("artifacts/items/rules/dice?session="+s1, "2d6", "text/markdown")

	keys := func(partition, s string) []string {
		t.Helper()
		ns, err := n.App.Memory.List(n.Ctx, memory.Viewer{App: app, Partition: partition, Session: s, Operator: true, By: "operator:ops"}, memory.Decl{}, "", "")
		require.NoError(t, err)
		var out []string
		for _, x := range ns {
			out = append(out, x.Key+"@"+x.Session)
		}
		return out
	}
	instances := func(f artifacts.Filter) []string {
		t.Helper()
		f.App = app
		vs, err := n.App.Artifacts.Store().List(n.Ctx, f)
		require.NoError(t, err)
		out := []string{}
		for _, v := range vs {
			out = append(out, v.Kind+"/"+v.Name)
		}
		return out
	}
	require.Equal(t, []string{"lore/mill"}, instances(artifacts.Filter{Scopes: []string{artifacts.PartitionScope("ashfall")}}))
	erase := "/v1/admin/apps/" + app + "/partitions/ashfall/erase"

	code, body := call(http.MethodPost, erase, "", "", svc.Token)
	require.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, usecase.CodePartitionRunning)
	assert.Contains(t, body, s1)
	assert.ElementsMatch(t, []string{"scene@" + s1, "world@", "rules@"}, keys("ashfall", s1), "nothing removed")

	for _, s := range []string{s1, s2} {
		arbortest.CloseAndWait(t, n, s, arbortest.Caller{Identity: arbortest.Service})
	}
	code, _ = call(http.MethodPost, erase, "", "", ops.Token)
	assert.Equal(t, http.StatusForbidden, code, "admin:write's")
	code, body = call(http.MethodPost, erase, "", "", svc.Token)
	require.Equal(t, http.StatusOK, code, body)
	var res struct {
		Sessions []string `json:"sessions"`
		Blobs    int      `json:"blobs"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &res))
	assert.ElementsMatch(t, []string{s1, s2}, res.Sessions)
	assert.Positive(t, res.Blobs)

	for _, s := range []string{s1, s2} {
		_, err := n.App.Stores.Coord.GetSession(n.Ctx, s)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%s: %v", s, err)
		blobs, err := n.App.Stores.Artifacts.List(n.Ctx, s)
		require.NoError(t, err)
		assert.Empty(t, blobs)
		assert.Empty(t, instances(artifacts.Filter{SessionTree: s}))
	}
	assert.ElementsMatch(t, []string{"rules@"}, keys("ashfall", ""), "the partition's notes went; the app's stay")
	assert.Empty(t, instances(artifacts.Filter{Scopes: []string{artifacts.PartitionScope("ashfall")}}), "the partition's instances went")
	assert.Equal(t, []string{"rules/dice"}, instances(artifacts.Filter{Scopes: []string{artifacts.ScopeApp}}), "the app's stay")

	assert.ElementsMatch(t, []string{"scene@" + other, "world@", "rules@"}, keys("emberfall", other), "another partition keeps everything")
	assert.Equal(t, []string{"lore/forge"}, instances(artifacts.Filter{Scopes: []string{artifacts.PartitionScope("emberfall")}}))
	assert.Equal(t, []string{"scene/now"}, instances(artifacts.Filter{SessionTree: other}))
}

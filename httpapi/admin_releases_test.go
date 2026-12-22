package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Builds, releases, revisions on the wire (model.md §6, stages ii–iii),
// with the real use cases over the memory store.

type manifestBuilder struct{ manifest, artifact string }

func (b manifestBuilder) Build(_ context.Context, dir, _ string) (usecase.BuilderOutput, error) {
	_, _ = os.Stat(dir)
	return usecase.BuilderOutput{Manifest: json.RawMessage(b.manifest), Bundle: []byte(b.artifact)}, nil
}

const relV1 = `{"app":"care","session": {"exposed": ["front"]},"roots":["front"],"agents":{"front":{"instructions":"var:GREETING","modules":{}}},
  "vars":{"GREETING":{"type":"string","required":true},"TONE":{"type":"string","default":"calm"}}}`

const relV2 = `{"app":"care","session": {"exposed": ["front"]},"roots":["front"],"agents":{"front":{"instructions":"var:GREETING","modules":{}}},
  "vars":{"GREETING":{"type":"string","required":true},"TENANT":{"type":"string","required":true}},"imports":["arbor:http"]}`

func wireReleases(t *testing.T, e *env) func(manifest, artifact string, body string) {
	t.Helper()
	e.deps.ListBuilds = usecase.ListBuilds{Coord: e.cat}
	// a node without arbor:http: relV2's import is an absent capability
	caps := func() []string { return []string{"arbor:crypto", "arbor:prompt"} }
	e.deps.ListReleases = usecase.ListReleases{Coord: e.cat, Capabilities: caps}
	e.deps.GetRelease = usecase.GetRelease{Coord: e.cat, Capabilities: caps}
	e.deps.DiffReleases = usecase.DiffReleases{Coord: e.cat}
	e.deps.ListRevisions = usecase.ListRevisions{Coord: e.coord, Catalog: e.cat}
	e.deps.GetRevision = usecase.GetRevision{Coord: e.coord, Catalog: e.cat}
	e.deps.PublishRevision = usecase.PublishRevision{Coord: e.cat, Clock: e.clock}
	e.deps.PutLabel = usecase.PutLabel{Coord: e.cat, Clock: e.clock}
	e.deps.DeleteLabel = usecase.DeleteLabel{Coord: e.cat}
	e.deps.ListLabels = usecase.ListLabels{Coord: e.cat}
	e.deps.GetBundleSource = usecase.GetBundleSource{Coord: e.cat}
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	return func(manifest, artifact, body string) {
		t.Helper()
		e.deps.Build = usecase.Build{Builder: manifestBuilder{manifest, artifact}, Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}
		rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", body, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		e.clock.Advance(time.Minute)
	}
}

func TestReleasesAndRevisionsOverTheWire(t *testing.T) {
	e := newEnv(t)
	build := wireReleases(t, e)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	files := `"entry":"app.ts","files":{"app.ts":"export default 1;"}`
	build(relV1, "js-1", `{`+files+`,"release":true,"version":"1.0.0","note":"first"}`)   // 1.0.0
	build(relV2, "js-2", `{`+files+`}`)                                                   // a save
	build(relV2, "js-2", `{`+files+`,"release":true,"version":"2.0.0","note":"tenants"}`) // 2.0.0: the contract changed

	// builds and releases
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/builds", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var builds struct {
		App    string `json:"app"`
		Builds []struct {
			Digest   string   `json:"digest"`
			Releases []string `json:"releases"`
		} `json:"builds"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &builds))
	require.Len(t, builds.Builds, 2)
	assert.Equal(t, []string{"2.0.0"}, builds.Builds[0].Releases)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rels map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rels))
	list := rels["releases"].([]any)
	require.Len(t, list, 2)
	newest := list[0].(map[string]any)
	assert.Equal(t, "2.0.0", newest["version"])
	assert.Equal(t, "tenants", newest["note"])
	assert.Equal(t, "emp", newest["created_by"])
	assert.Equal(t, []any{}, newest["revisions"])
	assert.Equal(t, map[string]any{"blocking": float64(3), "warnings": float64(1)}, newest["check"], "missing GREETING, TENANT; arbor:http absent; no settings admit role user")

	// the editor opens a release's sources; latest names nothing yet
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/source", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"entry":"app.ts"`)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/latest/source", nil, bearer(ro)), http.StatusNotFound)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/x/source", nil, bearer(ro)), http.StatusBadRequest)

	// publish: blocked while settings miss what 1.0.0 needs
	env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/revisions", `{"release":"1.0.0"}`, bearer(tok)), http.StatusBadRequest)
	assert.Equal(t, domain.CodeInvalidSettings, env.Code)
	require.Len(t, env.Details, 1)
	assert.Equal(t, "var.GREETING", env.Details[0].Field)
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/revisions", `{}`, bearer(tok)), http.StatusBadRequest)
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/revisions", `{"release":"1.0.0"}`, bearer(ro)), http.StatusForbidden)

	_, err := catalog.PutSettingsAs(context.Background(), e.cat, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars: map[string]string{"GREETING": "hi", "STALE": "x"}})
	require.NoError(t, err)
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/revisions", `{"release":"1.0.0"}`, bearer(tok))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
		"revision": {"app":"care","number":1,"release":"1.0.0","settings_version":1,"note":"",
			"warnings":[{"field":"var.STALE","code":"unused","message":"var \"STALE\" is set but the release declares no such var"}],
			"created_at":"`+e.clock.Now().UTC().Format(time.RFC3339)+`","created_by":"emp","labels":["latest"],"sessions_running":0},
		"label": {"label":"latest","revision":1,"updated_at":"`+e.clock.Now().UTC().Format(time.RFC3339)+`","updated_by":"emp"},
		"reused": false,
		"warnings":[{"field":"var.STALE","code":"unused","message":"var \"STALE\" is set but the release declares no such var"}]
	}`, rec.Body.String())
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/apps/care/revisions", `{"release":"1.0.0","label":""}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"label":null`)
	assert.Contains(t, rec.Body.String(), `"reused":true`, "the same release with the same settings is latest's own revision")

	// revisions
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"labels":["latest"]`)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions/1", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rev map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rev))
	revision := rev["revision"].(map[string]any)
	assert.Equal(t, "hi", revision["settings"].(map[string]any)["var"].(map[string]any)["GREETING"], "the snapshot")
	assert.EqualValues(t, 1, revision["number"])
	assert.Equal(t, "1.0.0", revision["release"])
	assert.Contains(t, revision, "requirements")
	assert.Contains(t, revision, "published_by")
	assert.Contains(t, revision, "published_at")
	release := rev["release"].(map[string]any)
	assert.Equal(t, "1.0.0", release["version"])
	assert.Equal(t, "first", release["note"])
	manifest := release["manifest"].(map[string]any)
	assert.Equal(t, []any{map[string]any{"root": "front"}}, manifest["exposed"], "the roots the session declaration exposes")
	assert.NotContains(t, manifest, "gateways")
	assert.Equal(t, []any{"user"}, manifest["roles"], "the declared roles, sorted")
	assert.NotContains(t, manifest, "entry")
	assert.Equal(t, []any{"front"}, manifest["roots"])
	assert.Equal(t, []any{map[string]any{"name": "front", "kind": "agent", "model": "", "instructions": "var:GREETING"}}, manifest["agents"])
	assert.Equal(t, map[string]any{}, manifest["uses"])
	assert.Equal(t, []any{}, manifest["imports"])
	assert.Equal(t, []any{}, manifest["prompts"])
	assert.Equal(t, map[string]any{}, manifest["models"])
	assert.Equal(t, []any{}, rev["prompts"])
	assert.Equal(t, []any{"latest"}, rev["labels"])
	assert.Equal(t, map[string]any{"total": 0.0, "running": 0.0, "closed": 0.0, "archived": 0.0}, rev["sessions"])
	assert.Nil(t, rev["previous"])
	assert.Contains(t, rev, "previous", "null, not absent")
	env = decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions/9", nil, bearer(ro)), http.StatusNotFound)
	assert.Equal(t, "not_found.revision", env.Code)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/revisions/zero", nil, bearer(ro)), http.StatusBadRequest)

	// one release in detail, against the current settings
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var detail map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
	assert.Equal(t, float64(1), detail["settings_version"])
	assert.Len(t, detail["blocking"], 2, "TENANT, and arbor:http absent")
	assert.Len(t, detail["warnings"], 1, "STALE")
	assert.NotNil(t, detail["manifest"])
	assert.NotNil(t, detail["requirements"])
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/latest", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"version":"1.0.0"`)

	// the declaration diff: from the release latest runs by default
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/diff", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var diff map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &diff))
	assert.Equal(t, "1.0.0", diff["from"])
	assert.Equal(t, "2.0.0", diff["to"])
	assert.Equal(t, false, diff["empty"])
	assert.Equal(t, map[string]any{
		"added":   []any{map[string]any{"name": "TENANT", "desc": "string, required", "needs_settings": true}},
		"removed": []any{map[string]any{"name": "TONE", "desc": `string, default "calm"`, "needs_settings": false}},
		"changed": []any{},
	}, diff["vars"])
	assert.Equal(t, []any{map[string]any{"name": "arbor:http", "desc": "host module", "needs_settings": false}}, diff["imports"].(map[string]any)["added"])
	for _, k := range []string{"inputs", "labels", "roles", "prompts", "roots"} {
		assert.Contains(t, diff, k)
	}
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/diff?from=2.0.0", nil, bearer(ro))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"empty":true`)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/diff?from=-1", nil, bearer(ro)), http.StatusBadRequest)

	// labels act on revisions
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/stable", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"label":"stable","revision":1,"updated_at":"`+e.clock.Now().UTC().Format(time.RFC3339)+`","updated_by":"emp"}`, rec.Body.String())
	env = decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/5/labels/stable", nil, bearer(tok)), http.StatusNotFound)
	assert.Equal(t, "not_found.revision", env.Code)
}

func TestReleaseRoutesUnavailableWhenUnwired(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	for _, c := range []struct{ method, path, body, code string }{
		{http.MethodGet, "/v1/admin/apps/care/builds", "", "unavailable.builds"},
		{http.MethodGet, "/v1/admin/apps/care/releases", "", "unavailable.releases"},
		{http.MethodGet, "/v1/admin/apps/care/releases/1.0.0", "", "unavailable.releases"},
		{http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/diff", "", "unavailable.releases"},
		{http.MethodGet, "/v1/admin/apps/care/revisions", "", "unavailable.revisions"},
		{http.MethodGet, "/v1/admin/apps/care/revisions/1", "", "unavailable.revisions"},
		{http.MethodPost, "/v1/admin/apps/care/revisions", `{"release":"1.0.0"}`, "unavailable.revisions"},
	} {
		var body any
		if c.body != "" {
			body = c.body
		}
		env := decodeErr(t, do(t, e.handler(), c.method, c.path, body, bearer(tok)), http.StatusServiceUnavailable)
		assert.Equal(t, c.code, env.Code, c.path)
	}
}

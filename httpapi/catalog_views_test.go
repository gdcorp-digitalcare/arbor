package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The console's catalog views on the wire, with the real use cases over
// the memory catalog.

const viewManifest = `{"app":"care","roots":["front"],"agents":{"front":{"instructions":"hi"}},
  "vars":{"TONE":{"type":"string","default":"warm"}},"imports":["arbor:http"]}`

func viewsEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	v := usecase.NewCatalogViews(e.cat, nil).WithClock(e.clock)
	e.deps.CatalogViews = &httpapi.CatalogViews{Configuration: v.Configuration, Drift: v.Drift, Capabilities: v.Capabilities,
		Releases: v.Releases, ReleaseTree: v.ReleaseTree, ReleaseDiff: v.ReleaseDiff}
	return e, e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
}

func putEnvDoc(t *testing.T, e *env, doc string) {
	t.Helper()
	cur, err := e.cat.GetAppSettingsDoc(ctx, "care", catalog.SettingsEnvironment)
	v := 0
	if err == nil {
		v = cur.Version
	}
	_, err = e.cat.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: json.RawMessage(doc), Version: v})
	require.NoError(t, err)
}

func TestViewConfigurationOverTheWire(t *testing.T) {
	e, tok := viewsEnv(t)
	putEnvDoc(t, e, `{"var":{"TONE":"terse"}}`)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(viewManifest), []byte("a"))
	putEnvDoc(t, e, `{"var":{"TONE":"warm"}}`)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(viewManifest), []byte("b"))

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/configuration?revision=2", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		App      string `json:"app"`
		Revision *int   `json:"revision"`
		Release  string `json:"release"`
		Previous *int   `json:"previous"`
		Fields   []struct {
			Key  string `json:"key"`
			Home string `json:"home"`
		} `json:"fields"`
		Diff []map[string]any `json:"diff"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, 2, *body.Revision)
	assert.Equal(t, 1, *body.Previous)
	assert.Equal(t, "2.0.0", body.Release)
	assert.Equal(t, []map[string]any{{"key": "var.TONE", "change": "changed", "from": "terse", "to": "warm"}}, body.Diff)
	var keys []string
	for _, f := range body.Fields {
		keys = append(keys, f.Key)
	}
	assert.Contains(t, keys, "var")
	assert.Contains(t, keys, "capability")
	assert.Contains(t, rec.Body.String(), `"key":"var.TONE","path":"var.*","home":"any","default":"warm","override":"warm","effective":"warm"`)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/configuration?draft=true", nil, bearer(tok))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not_found.draft")

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/configuration?revision=x", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	e.deps.CatalogViews = nil
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/configuration", nil, bearer(tok))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}

func TestViewDriftOverTheWire(t *testing.T) {
	e, tok := viewsEnv(t)
	putEnvDoc(t, e, `{"var":{"TONE":"terse"}}`)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(viewManifest), []byte("a"))
	putEnvDoc(t, e, `{"var":{"TONE":"warm"}}`)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/drift", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"as_of":"`+e.clock.Now().Format(time.RFC3339Nano)+`","app":"care","revision":1,"pinned_settings_version":1,"settings_version":2,
	  "keys":[{"key":"var.TONE","change":"changed","from":"terse","to":"warm"}],
	  "drifted":true,"draft":false,"publish_pending":true}`, rec.Body.String())
}

func TestViewCapabilitiesOverTheWire(t *testing.T) {
	e, tok := viewsEnv(t)
	putEnvDoc(t, e, `{"capability":{"arbor:http":false}}`)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(viewManifest), []byte("a"))
	putEnvDoc(t, e, `{"capability":{}}`)
	at := e.clock.Now().Format(time.RFC3339Nano)
	for _, c := range []struct{ query, want string }{
		{"?release=1.0.0", `{"as_of":"` + at + `","app":"care","release":"1.0.0","revision":null,"against":"live","settings_version":2,
		  "capabilities":[{"name":"arbor:http","kind":"host","declared":true,"state":"unset","policy":null,"check":"ok"}],"connections":[]}`},
		{"?release=latest", `{"as_of":"` + at + `","app":"care","release":"1.0.0","revision":null,"against":"live","settings_version":2,
		  "capabilities":[{"name":"arbor:http","kind":"host","declared":true,"state":"unset","policy":null,"check":"ok"}],"connections":[]}`},
		{"?revision=1", `{"as_of":"` + at + `","app":"care","release":"1.0.0","revision":1,"against":"revision","settings_version":1,
		  "capabilities":[{"name":"arbor:http","kind":"host","declared":true,"state":"refused","policy":false,"check":"refused",
		  "detail":"the environment refuses arbor:http (capability.arbor:http is false)"}],"connections":[]}`},
	} {
		rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/capabilities"+c.query, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, c.want, rec.Body.String(), c.query)
	}
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/capabilities?release=v1", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

// sourcedRelease stores a build of files tagged version, unpublished.
func sourcedRelease(t *testing.T, e *env, version string, files map[string]string) {
	t.Helper()
	art := []byte(version)
	digest := domain.BundleHash(json.RawMessage(viewManifest), art)
	_, _, err := e.cat.PutBuild(ctx, catalog.Build{App: "care", Digest: digest, Manifest: json.RawMessage(viewManifest), Artifact: art,
		Source: &catalog.Source{Entry: "app.ts", Files: files}})
	require.NoError(t, err)
	_, err = e.cat.CreateRelease(ctx, catalog.Release{App: "care", Version: version, Digest: digest})
	require.NoError(t, err)
}

func TestViewReleasesTreeAndDiffOverTheWire(t *testing.T) {
	e, tok := viewsEnv(t)
	catalogtest.Publish(t, e.cat, "care", json.RawMessage(viewManifest), []byte("a")) // 1.0.0, r1
	sourcedRelease(t, e, "1.1.0", map[string]string{"app.ts": "one\n"})
	sourcedRelease(t, e, "1.2.0", map[string]string{"app.ts": "two\n", "src/x.ts": "x"})

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/releases", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rels struct {
		Releases []struct {
			Version     string `json:"version"`
			Revisions   []int  `json:"revisions"`
			Unpublished bool   `json:"unpublished"`
		} `json:"releases"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rels))
	require.Len(t, rels.Releases, 3)
	assert.Equal(t, "1.2.0", rels.Releases[0].Version)
	assert.True(t, rels.Releases[0].Unpublished)
	assert.Equal(t, []int{1}, rels.Releases[2].Revisions)
	assert.False(t, rels.Releases[2].Unpublished)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/release-tree?release=1.2.0", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"as_of":"`+e.clock.Now().Format(time.RFC3339Nano)+`","app":"care","release":"1.2.0","digest":"`+domain.BundleHash(json.RawMessage(viewManifest), []byte("1.2.0"))+`","entry":"app.ts","files":2,"size":5,
	  "tree":[{"name":"src","path":"src","kind":"dir","size":1,"children":[{"name":"x.ts","path":"src/x.ts","kind":"ts","size":1}]},
	          {"name":"app.ts","path":"app.ts","kind":"ts","size":4}]}`, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/release-tree", nil, bearer(tok))
	assert.Equal(t, http.StatusNotFound, rec.Code, "latest's release kept no sources: %s", rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/release-diff?release=1.2.0", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var diff struct {
		From  string               `json:"from"`
		To    string               `json:"to"`
		Files []catalog.FileChange `json:"files"`
		Empty bool                 `json:"empty"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &diff))
	assert.Equal(t, "1.1.0", diff.From)
	assert.Equal(t, []catalog.FileChange{
		{Path: "app.ts", Change: "changed", Diff: "--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-one\n+two\n"},
		{Path: "src/x.ts", Change: "added", Diff: "--- /dev/null\n+++ b/src/x.ts\n@@ -0,0 +1 @@\n+x\n"},
	}, diff.Files)
	assert.Contains(t, rec.Body.String(), `"declarations":{`)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/release-diff?release=1.2.0&from=", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &diff))
	assert.Equal(t, "", diff.From)
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/view/release-diff?release=1.2.0&from=x", nil, bearer(tok))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

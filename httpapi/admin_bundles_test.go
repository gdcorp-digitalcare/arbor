package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

type putLabelFn func(context.Context, usecase.PutLabelCmd) (catalog.Label, error)

func (f putLabelFn) Do(ctx context.Context, c usecase.PutLabelCmd) (catalog.Label, error) {
	return f(ctx, c)
}

type bundleSourceFn func(context.Context, usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error)

func (f bundleSourceFn) Do(ctx context.Context, q usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error) {
	return f(ctx, q)
}

type bundleManifestFn func(context.Context, usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error)

func (f bundleManifestFn) Do(ctx context.Context, q usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error) {
	return f(ctx, q)
}

// GET /v1/admin/apps/{app}/releases/{version}/source returns the files a
// version was built from, and its source map as a string when it has one
// (absent otherwise).
func TestGetBundleSourceWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.GetBundleSourceQuery
	e.deps.GetBundleSource = bundleSourceFn(func(_ context.Context, q usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error) {
		got = q
		return usecase.GetBundleSourceResult{App: q.App, Version: q.Version, Hash: "h2",
			Source:    catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;", "lib/x.ts": "export const x = 1;"}},
			SourceMap: []byte(`{"version":3,"sources":["app.ts"],"names":[],"mappings":"AAAA"}`)}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/source", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"app": "care", "version": "2.0.0", "hash": "h2", "entry": "app.ts",
		"files": {"app.ts": "export default 1;", "lib/x.ts": "export const x = 1;"},
		"source_map": "{\"version\":3,\"sources\":[\"app.ts\"],\"names\":[],\"mappings\":\"AAAA\"}"}`, rec.Body.String())
	assert.Equal(t, usecase.GetBundleSourceQuery{App: "care", Version: "2.0.0"}, got)

	// Empty files render as an object, never null.
	e.deps.GetBundleSource = bundleSourceFn(func(_ context.Context, q usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error) {
		return usecase.GetBundleSourceResult{App: q.App, Version: q.Version, Hash: "h1", Source: catalog.Source{Entry: "app.ts"}}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/source", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"app": "care", "version": "1.0.0", "hash": "h1", "entry": "app.ts", "files": {}}`, rec.Body.String())

	// The version segment must be a semver version: a shape check at the edge.
	for _, v := range []string{"0", "-1", "abc", "1.5", "01x"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/"+v+"/source", nil, bearer(tok)), http.StatusBadRequest)
		assert.True(t, domain.HasCode(domain.New(env.Code, ""), "req.invalid"), "%s: %s", v, env.Code)
		require.NotEmpty(t, env.Details, v)
		assert.Equal(t, "version", env.Details[0].Field, v)
	}

	// Missing version and missing sources come back as the use case says.
	e.deps.GetBundleSource = bundleSourceFn(func(context.Context, usecase.GetBundleSourceQuery) (usecase.GetBundleSourceResult, error) {
		return usecase.GetBundleSourceResult{}, domain.New("not_found.source", "care version 1 was published without sources")
	})
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/source", nil, bearer(tok)), http.StatusNotFound)
	assert.Equal(t, "not_found.source", env.Code)

	// admin:read is required.
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/source", nil), http.StatusUnauthorized)
}

// GET /v1/admin/apps/{app}/releases/{version}/manifest returns the version's
// published manifest with its settings (redacted, or null).
func TestGetBundleManifestWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.GetBundleManifestQuery
	settings := &domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}
	e.deps.GetBundleManifest = bundleManifestFn(func(_ context.Context, q usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error) {
		got = q
		return usecase.GetBundleManifestResult{App: q.App, Version: "2.0.0", Hash: "h2",
			Manifest: json.RawMessage(`{"app":"care","roots":["one"]}`), Settings: settings}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)

	// The "latest" literal reaches the use case as no version ("").
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/latest/manifest", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.GetBundleManifestQuery{App: "care", Version: ""}, got)
	assert.JSONEq(t, `{"app": "care", "version": "2.0.0", "hash": "h2", "manifest": {"app":"care","roots":["one"]},
		"settings": {"name": "care", "role": {"user": ["customer"]}, "version": 0},
		"requirements": {"vars": null, "inputs": null, "roles": null, "capabilities": null, "prompts": null, "models": null, "http": null, "schedules": null, "connections": null}}`, rec.Body.String())

	// An explicit version reaches the use case as given.
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/2.0.0/manifest", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.GetBundleManifestQuery{App: "care", Version: "2.0.0"}, got)

	// No settings record: the field is null, not an empty object.
	e.deps.GetBundleManifest = bundleManifestFn(func(_ context.Context, q usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error) {
		return usecase.GetBundleManifestResult{App: q.App, Version: "1.0.0", Hash: "h1", Manifest: json.RawMessage(`{"app":"care"}`)}, nil
	})
	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/manifest", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"app": "care", "version": "1.0.0", "hash": "h1", "manifest": {"app":"care"}, "settings": null,
		"requirements": {"vars": null, "inputs": null, "roles": null, "capabilities": null, "prompts": null, "models": null, "http": null, "schedules": null, "connections": null}}`, rec.Body.String())

	// The version segment must be a semver version or "latest".
	for _, v := range []string{"0", "-1", "abc", "1.5"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/"+v+"/manifest", nil, bearer(tok)), http.StatusBadRequest)
		assert.True(t, domain.HasCode(domain.New(env.Code, ""), "req.invalid"), "%s: %s", v, env.Code)
		require.NotEmpty(t, env.Details, v)
		assert.Equal(t, "version", env.Details[0].Field, v)
	}

	// Semantics come back from the use case through the envelope.
	e.deps.GetBundleManifest = bundleManifestFn(func(context.Context, usecase.GetBundleManifestQuery) (usecase.GetBundleManifestResult, error) {
		return usecase.GetBundleManifestResult{}, domain.NotFound("release", "care/9")
	})
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/9.0.0/manifest", nil, bearer(tok)), http.StatusNotFound)
	assert.Equal(t, "not_found.release", env.Code)

	// admin:read is required.
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/manifest", nil), http.StatusUnauthorized)
}

// Arbor accepts bundle sources only (model.md §6): there is no route that
// takes prebuilt code. POST /v1/admin/bundles (an artifact in the body) is
// gone; a version comes from POST /v1/admin/build with publish=true.
func TestNoPrebuiltBundleIntake(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "svc", domain.AudienceService, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/bundles", `{"manifest":{"app":"demo"},"artifact_base64":"Y29uc29sZS5sb2coMSk="}`, bearer(tok))
	assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, rec.Code, rec.Body.String())
	for _, r := range httpapi.Routes() {
		assert.NotEqual(t, "/v1/admin/bundles", r.Pattern, "no artifact intake route")
		assert.NotEqual(t, "bundles.publish", r.Name)
	}
}

// Without the use cases wired the routes answer 503 with an envelope.
func TestBundleAdminUnavailableWhenUnwired(t *testing.T) {
	e := newEnv(t)
	e.deps.GetBundleSource, e.deps.GetBundleManifest = nil, nil
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/source", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.bundle_source", env.Code)
	env = decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/care/releases/1.0.0/manifest", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.bundle_manifest", env.Code)
}

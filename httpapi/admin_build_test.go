package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type buildFn func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error)

func (f buildFn) Do(ctx context.Context, c usecase.BuildCmd) (usecase.BuildResult, error) {
	return f(ctx, c)
}

type typesFn func() (map[string]string, string)

func (f typesFn) Declarations() (map[string]string, string) { return f() }

// POST /v1/admin/build: the request maps onto the command, an ok build
// renders the manifest, hash, size, duration and where it was published.
func TestBuildRunWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.BuildCmd
	var gotID domain.Identity
	e.deps.Build = buildFn(func(ctx context.Context, c usecase.BuildCmd) (usecase.BuildResult, error) {
		got, gotID = c, domain.IdentityFrom(ctx)
		return usecase.BuildResult{
			OK: true, Manifest: json.RawMessage(`{"app":"care","roots":["front"]}`), BundleBytes: 1234, Hash: "sha256-abc",
			Diagnostics: []usecase.BuildDiagnostic{{File: "app.ts", Line: 3, Col: 1, Message: "unused", Severity: "warning", Code: "prompts/ref-in-bundle", Fix: "fromPrompt('x')"}},
			Duration:    1500 * time.Millisecond,
			Build:       &usecase.StoredBuild{Digest: "sha256-abc", Contract: "c-abc", Reused: true},
			Release: &usecase.ReleasedBuild{Version: "1.4.0", Contract: "c-abc", Note: "n", Reused: true,
				Package: catalog.PackageRef{Name: "@arbor/care", Ref: "art_1", Integrity: "sha512-AAAA", Size: 512}},
			Published: &usecase.PublishedBundle{App: "care", Version: "1.4.0", Revision: 6, Label: "latest"},
		}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build",
		`{"app":"care","entry":"app.ts","files":{"app.ts":"export default 1;","lib/x.ts":"export const x = 1;"},"publish":true,"label":"latest"}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.BuildCmd{App: "care", Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;", "lib/x.ts": "export const x = 1;"},
		Publish: true, Label: "latest"}, got)
	assert.Equal(t, "emp", gotID.Subject)
	assert.JSONEq(t, `{
		"ok": true,
		"manifest": {"app":"care","roots":["front"]},
		"bundle_bytes": 1234,
		"hash": "sha256-abc",
		"diagnostics": [{"file":"app.ts","line":3,"col":1,"message":"unused","severity":"warning","code":"prompts/ref-in-bundle","fix":"fromPrompt('x')"}],
		"duration_ms": 1500,
		"build": {"digest":"sha256-abc","contract":"c-abc","reused":true},
		"release": {"version":"1.4.0","contract":"c-abc","note":"n","reused":true,"package":{"name":"@arbor/care","integrity":"sha512-AAAA","size":512}},
		"published": {"app":"care","version":"1.4.0","revision":6,"label":"latest"}
	}`, rec.Body.String())
}

// release:true (the editor's Release, model.md §6 stage ii) maps onto the
// command with its note and answers the release; it needs bundles:publish
// like a publish.
func TestBuildRunRelease(t *testing.T) {
	e := newEnv(t)
	var got usecase.BuildCmd
	e.deps.Build = buildFn(func(_ context.Context, c usecase.BuildCmd) (usecase.BuildResult, error) {
		got = c
		return usecase.BuildResult{OK: true, Manifest: json.RawMessage(`{"app":"care"}`), Hash: "d1",
			Build: &usecase.StoredBuild{Digest: "d1"}, Release: &usecase.ReleasedBuild{Version: c.Version, Note: c.Note}}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeBundlesPublish, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"app":"care","entry":"app.ts","files":{"app.ts":"x"},"release":true,"note":"tenants","version":"1.12.0"}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.BuildCmd{App: "care", Entry: "app.ts", Files: map[string]string{"app.ts": "x"}, Release: true, Note: "tenants", Version: "1.12.0"}, got)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.JSONEq(t, `{"digest":"d1","contract":"","reused":false}`, string(body["build"]))
	assert.JSONEq(t, `{"version":"1.12.0","contract":"","note":"tenants","reused":false}`, string(body["release"]))

	// the project's scope reaches the command
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"app":"care","entry":"app.ts","files":{"app.ts":"x"},"release":true,"version":"1.12.0","scope":"@acme"}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "@acme", got.Scope)

	// dev: true reaches the command
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"app":"care","entry":"app.ts","files":{"app.ts":"x"},"release":true,"dev":true}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, got.Dev)
	assert.JSONEq(t, `null`, string(body["published"]))

	ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"},"release":true}`, bearer(ro)), http.StatusForbidden)
}

// A build with errors is a 200 with ok=false: the diagnostics are the
// product. manifest and published are null, never omitted.
func TestBuildRunFailedBuildIs200(t *testing.T) {
	e := newEnv(t)
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		return usecase.BuildResult{OK: false, Diagnostics: []usecase.BuildDiagnostic{
			{File: "app.ts", Line: 2, Col: 7, Message: "TS2322: Type 'string' is not assignable to type 'number'.", Severity: "error", Code: "TS2322"},
		}, Duration: 40 * time.Millisecond}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"const x: number = 's';"}}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
		"ok": false, "manifest": null, "bundle_bytes": 0, "hash": "",
		"diagnostics": [{"file":"app.ts","line":2,"col":7,"message":"TS2322: Type 'string' is not assignable to type 'number'.","severity":"error","code":"TS2322"}],
		"duration_ms": 40, "build": null, "release": null, "published": null
	}`, rec.Body.String())

	// No diagnostics at all is still a list.
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		return usecase.BuildResult{OK: true, Manifest: json.RawMessage(`{"app":"x"}`)}, nil
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"}}`, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"diagnostics":[]`)
	assert.Contains(t, rec.Body.String(), `"published":null`)
}

// Shape errors are 400 envelopes with the field named; the use case's own
// req.invalid (entry not among the files) comes through the same way.
func TestBuildRunShapeErrors(t *testing.T) {
	e := newEnv(t)
	e.deps.Build = buildFn(func(_ context.Context, c usecase.BuildCmd) (usecase.BuildResult, error) {
		if _, ok := c.Files[c.Entry]; !ok {
			return usecase.BuildResult{}, domain.Invalid("invalid build request", domain.FieldDetail("entry", "not_in_files", c.Entry))
		}
		return usecase.BuildResult{OK: true}, nil
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminWrite)
	for name, tc := range map[string]struct{ body, field string }{
		"no entry":           {`{"files":{"app.ts":"x"}}`, "entry"},
		"no files":           {`{"entry":"app.ts"}`, "files"},
		"empty files":        {`{"entry":"app.ts","files":{}}`, "files"},
		"entry not in files": {`{"entry":"main.ts","files":{"app.ts":"x"}}`, "entry"},
		"not json":           {`nope`, "body"},
		"files not strings":  {`{"entry":"app.ts","files":{"app.ts":1}}`, "body"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", tc.body, bearer(tok))
			env := decodeErr(t, rec, http.StatusBadRequest)
			assert.True(t, strings.HasPrefix(env.Code, "req.invalid"), env.Code)
			require.NotEmpty(t, env.Details)
			assert.Equal(t, tc.field, env.Details[0].Field)
		})
	}
	t.Run("scope", func(t *testing.T) {
		// admin:read is enough to build without publishing (a developer may
		// build without publishing); no credentials at all still fails the
		// route's admin:read requirement.
		ro := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
		rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"}}`, bearer(ro))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"}}`), http.StatusUnauthorized)

		// Publishing needs bundles:publish (or admin:write) in addition.
		decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"},"publish":true}`, bearer(ro)), http.StatusForbidden)
	})
	t.Run("too large", func(t *testing.T) {
		big := `{"entry":"app.ts","files":{"app.ts":"` + strings.Repeat("x", 9<<20) + `"}}`
		env := decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/build", big, bearer(tok)), http.StatusRequestEntityTooLarge)
		assert.True(t, strings.HasPrefix(env.Code, "req.invalid"), env.Code)
	})
	t.Run("unwired", func(t *testing.T) {
		e2 := newEnv(t)
		e2.deps.Build = nil
		env := decodeErr(t, do(t, e2.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"}}`, bearer(tok)), http.StatusServiceUnavailable)
		assert.Equal(t, "unavailable.build", env.Code)
	})
}

// GET /v1/admin/sdk/types: the files and their version; the version is the
// ETag, so a matching If-None-Match is a 304.
func TestSDKTypesWireShape(t *testing.T) {
	e := newEnv(t)
	e.deps.SDKTypes = typesFn(func() (map[string]string, string) {
		return map[string]string{
			"arbor.d.ts":                         `declare module "arbor:crypto" { export function sha256(data: string): string; }`,
			"node_modules/@arbor/sdk/index.d.ts": `export declare function agent(name: string): unknown;`,
		}, "v-abc123"
	})
	tok := e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead)
	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/sdk/types", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `"v-abc123"`, rec.Header().Get("ETag"))
	assert.JSONEq(t, `{
		"files": {
			"arbor.d.ts": "declare module \"arbor:crypto\" { export function sha256(data: string): string; }",
			"node_modules/@arbor/sdk/index.d.ts": "export declare function agent(name: string): unknown;"
		},
		"version": "v-abc123"
	}`, rec.Body.String())

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/sdk/types", nil, bearer(tok), header("If-None-Match", `"v-abc123"`))
	assert.Equal(t, http.StatusNotModified, rec.Code)
	assert.Empty(t, rec.Body.String())

	// admin:read is required; unwired is 503.
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/sdk/types", nil), http.StatusUnauthorized)
	e.deps.SDKTypes = nil
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/sdk/types", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.sdk_types", env.Code)
}

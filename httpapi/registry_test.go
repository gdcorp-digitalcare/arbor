package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The registry (docs/2026-10-10-design-application.md §8): the subset npm needs, read
// only, under /npm/, for a caller holding packages:read (every audience but
// anonymous by default). npm encodes the slash of a scoped name
// (/npm/@arbor%2Fcare); a browser or curl may not (/npm/@arbor/care): both
// are the packument.

type fakeRegistry struct {
	packuments map[string]usecase.Packument
	tarballs   map[string][]byte // name + "/" + file
	asked      []string
}

func (f *fakeRegistry) Packument(_ context.Context, name string) (usecase.Packument, error) {
	f.asked = append(f.asked, name)
	if name == usecase.ClientPackageName {
		return usecase.Packument{}, domain.New(usecase.CodeClientNotBuilt, "not built: make client")
	}
	p, ok := f.packuments[name]
	if !ok {
		return usecase.Packument{}, domain.NotFound("package", name)
	}
	return p, nil
}

func (f *fakeRegistry) Tarball(_ context.Context, name, file string) ([]byte, string, error) {
	b, ok := f.tarballs[name+"/"+file]
	if !ok {
		return nil, "", domain.NotFound("package", name+"/-/"+file)
	}
	return b, "sha512-T", nil
}

func registryFixture() *fakeRegistry {
	return &fakeRegistry{
		packuments: map[string]usecase.Packument{"@arbor/care": {
			Name: "@arbor/care", DistTags: map[string]string{"latest": "1.0.0", "beta": "1.1.0-dev.2"},
			Versions: []usecase.PackumentVersion{
				{Version: "1.0.0", Manifest: json.RawMessage(`{"name":"@arbor/care","version":"1.0.0","type":"module","peerDependencies":{"@arbor/client":"^0.1.0"},"arbor":{"app":"care","contract":"c1"}}`),
					Integrity: "sha512-A", Shasum: "aa", CreatedAt: t0},
				{Version: "1.1.0-dev.2", Manifest: json.RawMessage(`{"name":"@arbor/care","version":"1.1.0-dev.2"}`),
					Integrity: "sha512-B", CreatedAt: t0.Add(time.Hour)},
			},
		}},
		tarballs: map[string][]byte{"@arbor/care/care-1.0.0.tgz": []byte("TGZ")},
	}
}

func TestRegistryPing(t *testing.T) {
	e := newEnv(t)
	e.deps.Registry = registryFixture()
	rec := do(t, e.handler(), http.MethodGet, "/npm/-/ping", nil, bearer(e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{}`, rec.Body.String())
}

func TestRegistryPackumentBothURLForms(t *testing.T) {
	e := newEnv(t)
	reg := registryFixture()
	e.deps.Registry = reg
	tok := e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead)
	for _, path := range []string{"/npm/@arbor%2Fcare", "/npm/@arbor%2fcare", "/npm/@arbor/care"} {
		rec := do(t, e.handler(), http.MethodGet, path, nil, bearer(tok))
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
		assert.JSONEq(t, `{
			"name": "@arbor/care",
			"dist-tags": {"latest": "1.0.0", "beta": "1.1.0-dev.2"},
			"versions": {
				"1.0.0": {"name":"@arbor/care","version":"1.0.0","type":"module","peerDependencies":{"@arbor/client":"^0.1.0"},
					"arbor":{"app":"care","contract":"c1"},
					"dist": {"tarball":"http://example.com/npm/@arbor/care/-/care-1.0.0.tgz","integrity":"sha512-A","shasum":"aa"}},
				"1.1.0-dev.2": {"name":"@arbor/care","version":"1.1.0-dev.2",
					"dist": {"tarball":"http://example.com/npm/@arbor/care/-/care-1.1.0-dev.2.tgz","integrity":"sha512-B"}}
			},
			"time": {"1.0.0": "2026-09-13T12:00:00Z", "1.1.0-dev.2": "2026-09-13T13:00:00Z"}
		}`, rec.Body.String(), path)
	}
	assert.Equal(t, []string{"@arbor/care", "@arbor/care", "@arbor/care"}, reg.asked, "the package name, unescaped")

	// behind a proxy the tarball URL is the one the caller reached
	rec := do(t, e.handler(), http.MethodGet, "/npm/@arbor%2Fcare", nil, bearer(tok), header("X-Forwarded-Proto", "https"), header("X-Forwarded-Host", "arbor.example"))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"tarball":"https://arbor.example/npm/@arbor/care/-/care-1.0.0.tgz"`)

	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/npm/@arbor%2Fnope", nil, bearer(tok)), http.StatusNotFound)
	assert.Equal(t, "not_found.package", env.Code)
	env = decodeErr(t, do(t, e.handler(), http.MethodGet, "/npm/@arbor/client", nil, bearer(tok)), http.StatusServiceUnavailable)
	assert.Equal(t, usecase.CodeClientNotBuilt, env.Code)
}

func TestRegistryTarball(t *testing.T) {
	e := newEnv(t)
	e.deps.Registry = registryFixture()
	tok := e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead)
	rec := do(t, e.handler(), http.MethodGet, "/npm/@arbor/care/-/care-1.0.0.tgz", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "TGZ", rec.Body.String())
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))
	assert.Equal(t, `"sha512-T"`, rec.Header().Get("ETag"))
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/npm/@arbor/care/-/care-9.9.9.tgz", nil, bearer(tok)), http.StatusNotFound)
	assert.Equal(t, "not_found.package", env.Code)
}

// packages:read: anonymous is told to sign in (401); a signed-in caller
// without the scope is forbidden (403); with it, served.
func TestRegistryNeedsPackagesRead(t *testing.T) {
	e := newEnv(t)
	e.deps.Registry = registryFixture()
	for _, path := range []string{"/npm/-/ping", "/npm/@arbor%2Fcare", "/npm/@arbor/care", "/npm/@arbor/care/-/care-1.0.0.tgz"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodGet, path, nil), http.StatusUnauthorized)
		assert.Equal(t, domain.CodeUnauthenticated, env.Code, path)
		anon := e.token(t, "session:s1", domain.AudienceAnonymous, domain.ScopeSessionsRead)
		decodeErr(t, do(t, e.handler(), http.MethodGet, path, nil, bearer(anon)), http.StatusUnauthorized)
		decodeErr(t, do(t, e.handler(), http.MethodGet, path, nil, bearer(e.token(t, "c", domain.AudienceCustomer, domain.ScopeSessionsRead))), http.StatusForbidden)
		rec := do(t, e.handler(), http.MethodGet, path, nil, bearer(e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead)))
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
	}
	// npm writes nothing here: the registry is read-only
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/npm/@arbor%2Fcare", `{}`, bearer(e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead))), http.StatusMethodNotAllowed)
}

func TestRegistryUnwired(t *testing.T) {
	e := newEnv(t)
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/npm/@arbor%2Fcare", nil, bearer(e.token(t, "c", domain.AudienceCustomer, domain.ScopePackagesRead))), http.StatusServiceUnavailable)
	assert.Equal(t, "unavailable.registry", env.Code)
}

var _ httpapi.Registry = (*fakeRegistry)(nil)

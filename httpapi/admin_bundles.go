package httpapi

import (
	"encoding/json"
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ---- wire shapes (snake_case) ---------------------------------------------------

// bundleSourceJSON is the releases.source response: the files the version was
// built from and, when the version has one, its source map (JSON v3, as a
// string) from the stored artifact back to them.
type bundleSourceJSON struct {
	App       string            `json:"app"`
	Version   string            `json:"version"`
	Hash      string            `json:"hash"`
	Entry     string            `json:"entry"`
	Files     map[string]string `json:"files"`
	SourceMap *string           `json:"source_map,omitempty"`
}

// bundleManifestJSON is the releases.manifest response: the manifest exactly
// as published, and settings (redacted of credentials) or null when the app
// has none.
type bundleManifestJSON struct {
	App          string                  `json:"app"`
	Version      string                  `json:"version"`
	Hash         string                  `json:"hash"`
	Manifest     json.RawMessage         `json:"manifest"`
	Settings     *domain.AppSettings     `json:"settings"`
	Requirements catalog.AppRequirements `json:"requirements"`
}

// getBundleSource answers GET /v1/admin/apps/{app}/releases/{version}/source
// (a "version" is a release). The segment is a semver version or "latest" (the release the
// latest label's revision runs); the rest is the query's.
func (s *Server) getBundleSource(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetBundleSource == nil {
		return domain.New("unavailable.bundle_source", "this node cannot read bundle sources")
	}
	version, err := releasePath(r)
	if err != nil {
		return err
	}
	res, err := s.deps.GetBundleSource.Do(r.Context(), usecase.GetBundleSourceQuery{App: r.PathValue("app"), Version: version})
	if err != nil {
		return err
	}
	files := res.Source.Files
	if files == nil {
		files = map[string]string{}
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: res.App, BundleRelease: res.Version}.Attributes()...)
	out := bundleSourceJSON{App: res.App, Version: res.Version, Hash: res.Hash, Entry: res.Source.Entry, Files: files}
	if res.SourceMap != nil {
		sm := string(res.SourceMap)
		out.SourceMap = &sm
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// getBundleManifest answers GET /v1/admin/apps/{app}/releases/{version}/manifest.
// The version segment is a semver version or the literal "latest"; the
// rest is the query's.
func (s *Server) getBundleManifest(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetBundleManifest == nil {
		return domain.New("unavailable.bundle_manifest", "this node cannot read bundle manifests")
	}
	version, err := releasePath(r)
	if err != nil {
		return err
	}
	res, err := s.deps.GetBundleManifest.Do(r.Context(), usecase.GetBundleManifestQuery{App: r.PathValue("app"), Version: version})
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: res.App, BundleRelease: res.Version}.Attributes()...)
	writeJSON(w, http.StatusOK, bundleManifestJSON{App: res.App, Version: res.Version, Hash: res.Hash, Manifest: res.Manifest, Settings: res.Settings, Requirements: res.Requirements})
	return nil
}

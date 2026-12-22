package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Build is the editor's build use case.
type Build interface {
	Do(ctx context.Context, cmd usecase.BuildCmd) (usecase.BuildResult, error)
}

// SDKTypes serves the TypeScript declarations the editor loads into Monaco:
// published path -> source, and a version that changes when any file does.
// script/tsgen is the implementation.
type SDKTypes interface {
	Declarations() (files map[string]string, version string)
}

// maxBuildBody bounds the build request: the files (4 MB by default, checked
// by the use case) plus JSON overhead.
const maxBuildBody = 8 << 20

// ---- wire shapes (snake_case) ---------------------------------------------------

type buildRequest struct {
	App     string            `json:"app"`
	Entry   string            `json:"entry"`
	Files   map[string]string `json:"files"`
	Publish bool              `json:"publish"`
	Release bool              `json:"release"`
	Note    string            `json:"note"`
	Label   string            `json:"label"`
	// Version is the release's semver version ("": package.json's); Dev
	// publishes a -dev.N prerelease instead (usecase.BuildCmd).
	Version string `json:"version"`
	Dev     bool   `json:"dev"`
	// Defaults is the deploy's defaults settings document (arbor.yaml's
	// defaults as JSON), written on release or publish
	// (usecase.BuildCmd.Defaults); absent leaves the app's as they are.
	Defaults json.RawMessage `json:"defaults"`
	// Scope is the npm scope of the release's package (arbor.yaml's scope;
	// "" = @arbor; usecase.BuildCmd.Scope).
	Scope string `json:"scope"`
}

type buildDiagnosticJSON struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Fix      string `json:"fix,omitempty"`
}

// buildPublishedJSON is where a publish landed: the release (version) and,
// since builds, releases and revisions (model.md §6), the revision the
// label now names.
type buildPublishedJSON struct {
	App      string `json:"app"`
	Version  string `json:"version"`
	Revision int    `json:"revision"`
	Label    string `json:"label"`
}

// buildStoredJSON is the build row a successful build is: its digest, its
// contract hash, and whether the app already had it ("unchanged").
type buildStoredJSON struct {
	Digest   string `json:"digest"`
	Contract string `json:"contract"`
	Reused   bool   `json:"reused"`
}

// buildReleaseJSON is the release tagging the build (release or publish)
// and the build's contract hash; reused when the app had already released
// this build under the version.
type buildReleaseJSON struct {
	Version  string       `json:"version"`
	Contract string       `json:"contract"`
	Note     string       `json:"note"`
	Reused   bool         `json:"reused"`
	Package  *packageJSON `json:"package,omitempty"` // absent when the node packed none
}

// packageJSON is a release's npm package (docs/2026-10-10-design-application.md §8):
// its name, the tarball's integrity and size. The tarball itself is the
// registry's (GET /npm/…).
type packageJSON struct {
	Name      string `json:"name"`
	Integrity string `json:"integrity"`
	Size      int64  `json:"size"`
}

func packageOf(p catalog.PackageRef) *packageJSON {
	if p.IsZero() {
		return nil
	}
	return &packageJSON{Name: p.Name, Integrity: p.Integrity, Size: p.Size}
}

type buildResponse struct {
	OK          bool                  `json:"ok"`
	Manifest    json.RawMessage       `json:"manifest"` // the manifest object, or null
	BundleBytes int                   `json:"bundle_bytes"`
	Hash        string                `json:"hash"`
	Diagnostics []buildDiagnosticJSON `json:"diagnostics"`
	DurationMS  int64                 `json:"duration_ms"`
	Build       *buildStoredJSON      `json:"build"`     // or null
	Release     *buildReleaseJSON     `json:"release"`   // or null
	Published   *buildPublishedJSON   `json:"published"` // or null
}

// runBuild answers POST /v1/admin/build. A build with errors is a 200 with
// ok=false and the diagnostics: they are the product. Only a request of the
// wrong shape is a 400.
func (s *Server) runBuild(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Build == nil {
		return domain.New("unavailable.build", "this node has no build pipeline")
	}
	var body buildRequest
	if err := decodeJSONLimit(w, r, &body, false, maxBuildBody); err != nil {
		return err
	}
	if strings.TrimSpace(body.Entry) == "" {
		return domain.Invalid("entry is required", domain.FieldDetail("entry", "required", "entry names the file the bundle starts from"))
	}
	if len(body.Files) == 0 {
		return domain.Invalid("files is required", domain.FieldDetail("files", "required", "files maps at least one path to its source"))
	}
	// The route itself needs only admin:read (a Save is a build row);
	// releasing or publishing needs bundles:publish (or admin:write),
	// checked here since it depends on the body.
	if (body.Publish || body.Release) && !scopeAllowed(domain.IdentityFrom(r.Context()), domain.ScopeBundlesPublish) {
		return domain.IdentityFrom(r.Context()).Refusal(false, fmt.Sprintf("scope %q required to release or publish", domain.ScopeBundlesPublish))
	}
	res, err := s.deps.Build.Do(r.Context(), usecase.BuildCmd{
		App: body.App, Entry: body.Entry, Files: body.Files, Publish: body.Publish, Release: body.Release, Note: body.Note,
		Label: body.Label, Version: body.Version, Dev: body.Dev, Defaults: defaultsOf(body.Defaults),
		Scope: body.Scope,
	})
	if err != nil {
		return err
	}
	out := buildResponse{
		OK: res.OK, BundleBytes: res.BundleBytes, Hash: res.Hash, DurationMS: res.Duration.Milliseconds(),
		Diagnostics: make([]buildDiagnosticJSON, 0, len(res.Diagnostics)),
		Manifest:    json.RawMessage("null"),
	}
	if res.OK && jsonPresent(res.Manifest) {
		out.Manifest = res.Manifest
	}
	for _, d := range res.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, buildDiagnosticJSON{File: d.File, Line: d.Line, Col: d.Col, Message: d.Message, Severity: d.Severity,
			Code: d.Code, Fix: d.Fix})
	}
	if res.Build != nil {
		out.Build = &buildStoredJSON{Digest: res.Build.Digest, Contract: res.Build.Contract, Reused: res.Build.Reused}
	}
	if res.Release != nil {
		out.Release = &buildReleaseJSON{Version: res.Release.Version, Contract: res.Release.Contract, Note: res.Release.Note, Reused: res.Release.Reused,
			Package: packageOf(res.Release.Package)}
	}
	if res.Published != nil {
		out.Published = &buildPublishedJSON{App: res.Published.App, Version: res.Published.Version, Revision: res.Published.Revision, Label: res.Published.Label}
		trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{
			BundleApp: res.Published.App, BundleRelease: res.Published.Version, BundleRevision: res.Published.Revision,
		}.Attributes()...)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// sdkTypes answers GET /v1/admin/sdk/types: the declaration files and their
// version, which doubles as the ETag so an editor reloads them only when the
// node changed.
func (s *Server) sdkTypes(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.SDKTypes == nil {
		return domain.New("unavailable.sdk_types", "this node serves no SDK typings")
	}
	files, version := s.deps.SDKTypes.Declarations()
	if files == nil {
		files = map[string]string{}
	}
	etag := `"` + version + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if version != "" && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	writeJSON(w, http.StatusOK, struct {
		Files   map[string]string `json:"files"`
		Version string            `json:"version"`
	}{files, version})
	return nil
}

// defaultsOf is a request's defaults: nil when absent or null.
func defaultsOf(raw json.RawMessage) json.RawMessage {
	if !jsonPresent(raw) {
		return nil
	}
	return raw
}

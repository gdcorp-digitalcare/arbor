package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Builds, releases and revisions on the wire (model.md §6 "Builds,
// releases, revisions", stages ii and iii): the editor's builds rail, the
// app page's "Releases & revisions", and the operator's "Publish revision".

// ListBuilds lists an app's builds.
type ListBuilds interface {
	Do(ctx context.Context, app string) ([]usecase.BuildRow, error)
}

// ListReleases lists an app's releases.
type ListReleases interface {
	Do(ctx context.Context, app string) ([]usecase.ReleaseRow, error)
}

// GetRelease reads one release (0 = the release latest runs).
type GetRelease interface {
	Do(ctx context.Context, app string, version string) (usecase.ReleaseDetail, error)
}

// DiffReleases is the declaration diff between two releases.
type DiffReleases interface {
	Do(ctx context.Context, app string, to string, from *string) (usecase.ReleaseDiff, error)
}

// ListRevisions lists an app's revisions.
type ListRevisions interface {
	Do(ctx context.Context, app string) ([]usecase.RevisionRow, error)
}

// GetRevision reads one revision.
type GetRevision interface {
	Do(ctx context.Context, app string, number int) (usecase.RevisionView, error)
}

// PublishRevision publishes a release with the current settings as a
// revision.
type PublishRevision interface {
	Do(ctx context.Context, cmd usecase.PublishRevisionCmd) (usecase.PublishRevisionResult, error)
}

// ---- wire shapes (snake_case) ---------------------------------------------------

type buildRowJSON struct {
	Digest    string    `json:"digest"`
	Contract  string    `json:"contract"` // the manifest's contract hash (domain.ContractOf)
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	Releases  []string  `json:"releases"`
}

type checkCountsJSON struct {
	Blocking int `json:"blocking"`
	Warnings int `json:"warnings"`
}

type releaseRowJSON struct {
	Version   string           `json:"version"`
	Digest    string           `json:"digest"`
	Note      string           `json:"note"`
	CreatedAt time.Time        `json:"created_at"`
	CreatedBy string           `json:"created_by"`
	Revisions []int            `json:"revisions"`
	Labels    []string         `json:"labels"`
	Check     *checkCountsJSON `json:"check"`
	Package   *packageJSON     `json:"package,omitempty"` // absent when the node packed none
}

type releaseDetailJSON struct {
	App string `json:"app"`
	releaseRowJSON
	Manifest        json.RawMessage         `json:"manifest"`
	SettingsVersion int                     `json:"settings_version"`
	Requirements    catalog.AppRequirements `json:"requirements"`
	Blocking        []domain.Detail         `json:"blocking"`
	Warnings        []domain.Detail         `json:"warnings"`
}

type releaseDiffJSON struct {
	App   string `json:"app"`
	From  string `json:"from"` // "": nothing before
	To    string `json:"to"`
	Empty bool   `json:"empty"`
	catalog.DeclarationDiff
}

type revisionJSON struct {
	App             string          `json:"app"`
	Number          int             `json:"number"`
	Release         string          `json:"release"`
	SettingsVersion int             `json:"settings_version"`
	Warnings        []domain.Detail `json:"warnings"`
	Note            string          `json:"note"` // the publisher's note ("" when none)
	CreatedAt       time.Time       `json:"created_at"`
	CreatedBy       string          `json:"created_by"`
	Labels          []string        `json:"labels"`
	SessionsRunning int             `json:"sessions_running"`
}

// revisionViewJSON is GET …/revisions/{r}: the revision view's one read
// (docs/2026-10-05-design-rollout.md §5).
type revisionViewJSON struct {
	Revision revisionViewRevisionJSON `json:"revision"`
	Release  struct {
		Version   string              `json:"version"`
		Note      string              `json:"note"`
		Digest    string              `json:"digest"`
		CreatedAt time.Time           `json:"created_at"`
		Manifest  manifestSummaryJSON `json:"manifest"`
	} `json:"release"`
	Prompts  []revisionPromptJSON `json:"prompts"`
	Labels   []string             `json:"labels"`
	Sessions struct {
		Total    int `json:"total"`
		Running  int `json:"running"`
		Closed   int `json:"closed"`
		Archived int `json:"archived"`
	} `json:"sessions"`
	Previous *int `json:"previous"`
}

type revisionViewRevisionJSON struct {
	Number          int                 `json:"number"`
	Release         string              `json:"release"`
	SettingsVersion int                 `json:"settings_version"`
	Settings        *domain.AppSettings `json:"settings"` // the snapshot, redacted; null when it had no settings record
	Requirements    []domain.Detail     `json:"requirements"`
	Note            string              `json:"note"` // the publisher's note ("" when none)
	PublishedBy     string              `json:"published_by"`
	PublishedAt     time.Time           `json:"published_at"`
}

type manifestAgentJSON struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Model        string `json:"model"`
	Instructions string `json:"instructions"`
}

type manifestPromptJSON struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Ref    string `json:"ref"`
}

type manifestSummaryJSON struct {
	// Exposed is the roots the session declaration exposes, in order,
	// each with its signals; Roles its participant roles, sorted.
	Exposed []domain.ExposedRoot        `json:"exposed"`
	Roles   []string                    `json:"roles"`
	Roots   []string                    `json:"roots"`
	Agents  []manifestAgentJSON         `json:"agents"`
	Uses    map[string]json.RawMessage  `json:"uses"`
	Imports []string                    `json:"imports"`
	Prompts []manifestPromptJSON        `json:"prompts"`
	Models  map[string]domain.ModelRole `json:"models"`
}

type revisionPromptJSON struct {
	ID       string  `json:"id"`
	Source   string  `json:"source"`
	Ref      string  `json:"ref"`
	Override *string `json:"override"`
	Version  *string `json:"version"` // "v3": the store version it resolves to today; null when the source cannot resolve it
}

func toRevisionViewJSON(v usecase.RevisionView) revisionViewJSON {
	var out revisionViewJSON
	r := v.Revision
	out.Revision = revisionViewRevisionJSON{Number: r.Number, Release: r.ReleaseVersion, SettingsVersion: r.SettingsVersion,
		Requirements: orEmpty(r.Requirements), Note: r.Note, PublishedBy: r.CreatedBy, PublishedAt: r.CreatedAt}
	if r.HasSettings() {
		red := domain.RedactSettings(r.Settings)
		out.Revision.Settings = &red
	}

	out.Release.Version, out.Release.Note, out.Release.Digest, out.Release.CreatedAt = v.Release.Version, v.Release.Note, v.Release.Digest, v.Release.CreatedAt
	m := &out.Release.Manifest
	m.Exposed, m.Roles, m.Roots, m.Imports = v.Manifest.Exposed, v.Manifest.Roles, v.Manifest.Roots, v.Manifest.Imports
	m.Uses, m.Models = v.Manifest.Uses, v.Manifest.Models
	if m.Uses == nil {
		m.Uses = map[string]json.RawMessage{}
	}
	if m.Models == nil {
		m.Models = map[string]domain.ModelRole{}
	}
	m.Agents = make([]manifestAgentJSON, 0, len(v.Manifest.Agents))
	for _, a := range v.Manifest.Agents {
		m.Agents = append(m.Agents, manifestAgentJSON{Name: a.Name, Kind: a.Kind, Model: a.Model, Instructions: a.Instructions})
	}
	m.Prompts = make([]manifestPromptJSON, 0, len(v.Manifest.Prompts))
	for _, p := range v.Manifest.Prompts {
		m.Prompts = append(m.Prompts, manifestPromptJSON{ID: p.ID, Source: p.Source, Ref: p.Ref})
	}

	out.Prompts = make([]revisionPromptJSON, 0, len(v.Prompts))
	for _, p := range v.Prompts {
		row := revisionPromptJSON{ID: p.ID, Source: p.Source, Ref: p.Ref}
		if p.Override != "" {
			o := p.Override
			row.Override = &o
		}
		if p.Version > 0 {
			ver := "v" + strconv.Itoa(p.Version)
			row.Version = &ver
		}
		out.Prompts = append(out.Prompts, row)
	}
	out.Labels = orEmpty(v.Labels)
	out.Sessions.Total, out.Sessions.Running, out.Sessions.Closed, out.Sessions.Archived = v.Sessions.Total, v.Sessions.Running, v.Sessions.Closed, v.Sessions.Archived
	if v.Previous > 0 {
		out.Previous = &v.Previous
	}
	return out
}

type publishRevisionJSON struct {
	Revision revisionJSON    `json:"revision"`
	Label    *labelJSON      `json:"label"` // null when no label moved
	Reused   bool            `json:"reused"`
	Warnings []domain.Detail `json:"warnings"`
}

func toReleaseRowJSON(r usecase.ReleaseRow) releaseRowJSON {
	out := releaseRowJSON{Version: r.Version, Digest: r.Digest, Note: r.Note, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		Revisions: orEmpty(r.Revisions), Labels: orEmpty(r.Labels), Package: packageOf(r.Package)}
	if r.Check != nil {
		out.Check = &checkCountsJSON{Blocking: r.Check.Blocking, Warnings: r.Check.Warnings}
	}
	return out
}

func toRevisionJSON(r usecase.RevisionRow) revisionJSON {
	out := revisionJSON{App: r.App, Number: r.Number, Release: r.ReleaseVersion, SettingsVersion: r.SettingsVersion,
		Warnings: orEmpty(r.Requirements), Note: r.Note, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		Labels: make([]string, 0, len(r.Labels)), SessionsRunning: r.SessionsRunning}
	for _, l := range r.Labels {
		out.Labels = append(out.Labels, l.Label)
	}
	return out
}

// releasePath reads the {version} segment: a release's semver version, or
// "latest" ("": the release the latest label's revision runs).
func releasePath(r *http.Request) (string, error) {
	return releaseSegment(r.PathValue("version"))
}

// releaseSegment is a release named on the wire: a semver version ("1.2.0"),
// or "latest" ("").
func releaseSegment(raw string) (string, error) {
	if raw == "latest" {
		return "", nil
	}
	if !domain.IsValidVersion(raw) {
		return "", domain.Invalid("a release is a semver version (1.2.0) or \"latest\"", domain.FieldDetail("version", "format.semver", raw))
	}
	return raw, nil
}

// ---- handlers ----------------------------------------------------------------

// listBuilds answers GET /v1/admin/apps/{app}/builds.
func (s *Server) listBuilds(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListBuilds == nil {
		return domain.New("unavailable.builds", "this node cannot list builds")
	}
	rows, err := s.deps.ListBuilds.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	out := make([]buildRowJSON, 0, len(rows))
	for _, b := range rows {
		out = append(out, buildRowJSON{Digest: b.Digest, Contract: b.Contract, CreatedAt: b.CreatedAt, CreatedBy: b.CreatedBy, Releases: orEmpty(b.Releases)})
	}
	writeJSON(w, http.StatusOK, struct {
		App    string         `json:"app"`
		Builds []buildRowJSON `json:"builds"`
	}{r.PathValue("app"), out})
	return nil
}

// listReleases answers GET /v1/admin/apps/{app}/releases.
func (s *Server) listReleases(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListReleases == nil {
		return domain.New("unavailable.releases", "this node cannot list releases")
	}
	rows, err := s.deps.ListReleases.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ReleasesView(r.PathValue("app"), rows))
	return nil
}

// getRelease answers GET /v1/admin/apps/{app}/releases/{version}.
func (s *Server) getRelease(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetRelease == nil {
		return domain.New("unavailable.releases", "this node cannot read releases")
	}
	v, err := releasePath(r)
	if err != nil {
		return err
	}
	res, err := s.deps.GetRelease.Do(r.Context(), r.PathValue("app"), v)
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: res.App, BundleRelease: res.Version}.Attributes()...)
	manifest := res.Manifest
	if !jsonPresent(manifest) {
		manifest = json.RawMessage("null")
	}
	writeJSON(w, http.StatusOK, releaseDetailJSON{App: res.App, releaseRowJSON: toReleaseRowJSON(res.ReleaseRow), Manifest: manifest,
		SettingsVersion: res.SettingsVersion, Requirements: res.Requirements,
		Blocking: orEmpty(res.Check.Blocking), Warnings: orEmpty(res.Check.Warnings)})
	return nil
}

// diffReleases answers GET /v1/admin/apps/{app}/releases/{version}/diff?from=N:
// the declaration diff; from absent is the release latest runs, empty
// (?from=) nothing.
func (s *Server) diffReleases(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.DiffReleases == nil {
		return domain.New("unavailable.releases", "this node cannot diff releases")
	}
	v, err := releasePath(r)
	if err != nil {
		return err
	}
	var from *string
	if q := r.URL.Query(); q.Has("from") {
		f := q.Get("from")
		if f != "" && !domain.IsValidVersion(f) {
			return domain.Invalid("from must be a release version (empty = nothing)", domain.FieldDetail("from", "format.semver", f))
		}
		from = &f
	}
	res, err := s.deps.DiffReleases.Do(r.Context(), r.PathValue("app"), v, from)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, releaseDiffJSON{App: res.App, From: res.From, To: res.To, Empty: res.Diff.Empty(), DeclarationDiff: res.Diff})
	return nil
}

// listRevisions answers GET /v1/admin/apps/{app}/revisions.
func (s *Server) listRevisions(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListRevisions == nil {
		return domain.New("unavailable.revisions", "this node cannot list revisions")
	}
	rows, err := s.deps.ListRevisions.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, RevisionsView(r.PathValue("app"), rows))
	return nil
}

// getRevision answers GET /v1/admin/apps/{app}/revisions/{revision}.
func (s *Server) getRevision(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetRevision == nil {
		return domain.New("unavailable.revisions", "this node cannot read revisions")
	}
	raw := r.PathValue("revision")
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return domain.Invalid("a revision is a positive integer", domain.FieldDetail("revision", "format", raw))
	}
	res, err := s.deps.GetRevision.Do(r.Context(), r.PathValue("app"), n)
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: r.PathValue("app"), BundleRelease: res.Revision.ReleaseVersion, BundleRevision: res.Revision.Number}.Attributes()...)
	writeJSON(w, http.StatusOK, toRevisionViewJSON(res))
	return nil
}

// publishRevision answers POST /v1/admin/apps/{app}/revisions
// {release, label?, note?}: the operator's publish, strict — missing
// requirements are req.invalid.settings, unused settings come back as
// warnings. label absent is latest; "" moves no label; note is recorded on
// a minted revision.
func (s *Server) publishRevision(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PublishRevision == nil {
		return domain.New("unavailable.revisions", "this node cannot publish revisions")
	}
	var body struct {
		Release *string `json:"release"`
		Label   *string `json:"label"`
		Note    string  `json:"note"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body.Release == nil || *body.Release == "" {
		return domain.Invalid("release is required", domain.FieldDetail("release", "required", "release names the release (its version) to publish"))
	}
	cmd := usecase.PublishRevisionCmd{App: r.PathValue("app"), Release: *body.Release, Strict: true, Note: body.Note}
	if body.Label != nil {
		cmd.Label = *body.Label
		cmd.NoLabel = *body.Label == ""
	}
	res, err := s.deps.PublishRevision.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: res.Revision.App, BundleRelease: res.Revision.ReleaseVersion, BundleRevision: res.Revision.Number}.Attributes()...)
	status := http.StatusCreated
	if res.Reused {
		status = http.StatusOK
	}
	writeJSON(w, status, PublishRevisionView(res))
	return nil
}

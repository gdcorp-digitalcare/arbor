package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The console's catalog views (usecase/catalog_views.go;
// docs/console-handoff.md "Catalog views for the console"): projections
// under /v1/admin/apps/{app}/view/…, beside the catalog's REST collections.
// Each handler decodes the query, calls its view's use case and writes
// what it answers; the gathering and the merging are the use case's.

// CatalogViews are the views' use cases; nil (or a nil view) = their
// routes answer unavailable.views.
type CatalogViews struct {
	Configuration interface {
		Do(ctx context.Context, q usecase.ConfigurationQuery) (usecase.ConfigurationView, error)
	}
	Drift interface {
		Do(ctx context.Context, app string) (usecase.DriftView, error)
	}
	Capabilities interface {
		Do(ctx context.Context, q usecase.CapabilitiesQuery) (usecase.CapabilitiesView, error)
	}
	Releases interface {
		Do(ctx context.Context, app string) (usecase.ReleasesView, error)
	}
	ReleaseTree interface {
		Do(ctx context.Context, app, release string) (usecase.ReleaseTreeView, error)
	}
	ReleaseDiff interface {
		Do(ctx context.Context, q usecase.ReleaseDiffQuery) (usecase.ReleaseDiffView, error)
	}
}

func (s *Server) catalogViews() *CatalogViews {
	if s.deps.CatalogViews == nil {
		return &CatalogViews{}
	}
	return s.deps.CatalogViews
}

func viewsUnavailable() error {
	return domain.New("unavailable.views", "this node serves no catalog views")
}

// queryRevision reads ?revision=N: 0 when absent.
func queryRevision(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("revision")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, domain.Invalid("a revision is a positive integer", domain.FieldDetail("revision", "format", raw))
	}
	return n, nil
}

// queryRelease reads ?release=V: a semver version, or "latest" or absent
// ("": the latest label's).
func queryRelease(r *http.Request) (string, error) {
	raw := r.URL.Query().Get("release")
	if raw == "" {
		return "", nil
	}
	return releaseSegment(raw)
}

// viewConfiguration answers GET /v1/admin/apps/{app}/view/configuration
// [?revision=N | ?draft=true]: the configuration tree of a revision (none
// named: the latest label's) or of the draft.
func (s *Server) viewConfiguration(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().Configuration
	if v == nil {
		return viewsUnavailable()
	}
	n, err := queryRevision(r)
	if err != nil {
		return err
	}
	draft := false
	if raw := r.URL.Query().Get("draft"); raw != "" {
		if draft, err = strconv.ParseBool(raw); err != nil {
			return domain.Invalid("draft is true or false", domain.FieldDetail("draft", "format.bool", raw))
		}
	}
	res, err := v.Do(r.Context(), usecase.ConfigurationQuery{App: r.PathValue("app"), Revision: n, Draft: draft})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewDrift answers GET /v1/admin/apps/{app}/view/drift: the live
// configuration against what the latest label's revision pinned.
func (s *Server) viewDrift(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().Drift
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewCapabilities answers GET /v1/admin/apps/{app}/view/capabilities
// [?release=V | ?revision=N]: a release's capabilities (none named: the
// latest label's) against the live configuration, or a revision's against
// its pinned settings.
func (s *Server) viewCapabilities(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().Capabilities
	if v == nil {
		return viewsUnavailable()
	}
	n, err := queryRevision(r)
	if err != nil {
		return err
	}
	release, err := queryRelease(r)
	if err != nil {
		return err
	}
	res, err := v.Do(r.Context(), usecase.CapabilitiesQuery{App: r.PathValue("app"), Release: release, Revision: n})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewReleases answers GET /v1/admin/apps/{app}/view/releases: the
// releases, each with the revisions that pin it (unpublished: none).
func (s *Server) viewReleases(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().Releases
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewReleaseTree answers GET /v1/admin/apps/{app}/view/release-tree
// [?release=V]: a release's sources (none named: the latest label's) as
// a file tree.
func (s *Server) viewReleaseTree(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().ReleaseTree
	if v == nil {
		return viewsUnavailable()
	}
	release, err := queryRelease(r)
	if err != nil {
		return err
	}
	res, err := v.Do(r.Context(), r.PathValue("app"), release)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewReleaseDiff answers GET /v1/admin/apps/{app}/view/release-diff
// [?release=V][&from=W]: a release (none named: the latest label's)
// against the release before it, or from (empty: nothing), file by file
// and declaration by declaration.
func (s *Server) viewReleaseDiff(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.catalogViews().ReleaseDiff
	if v == nil {
		return viewsUnavailable()
	}
	release, err := queryRelease(r)
	if err != nil {
		return err
	}
	q := usecase.ReleaseDiffQuery{App: r.PathValue("app"), Release: release}
	if r.URL.Query().Has("from") {
		f := r.URL.Query().Get("from")
		q.From = &f
	}
	res, err := v.Do(r.Context(), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

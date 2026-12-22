package usecase

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// GetBundleSourceQuery names one version of an app.
type GetBundleSourceQuery struct {
	App     string
	Version string // "" = the latest label's release
}

// GetBundleSourceResult is the version's sources with the hash of what they
// built, so an editor can tell a draft from the published bytes.
type GetBundleSourceResult struct {
	App     string
	Version string
	Hash    string
	Source  catalog.Source
	// SourceMap is the version's source map (JSON v3) from the artifact back
	// to Source; nil when the version has none.
	SourceMap []byte
}

// GetBundleSource reads the files a version was built from: what the editor
// opens to start the next version, with its source map. A version that
// exists but has no sources (a build stored without them) is
// not_found.source. Sources
// are code: only operators (the route table's operators) read them.
type GetBundleSource struct {
	Coord catalog.Store
}

// Do runs the query.
func (u GetBundleSource) Do(ctx context.Context, q GetBundleSourceQuery) (GetBundleSourceResult, error) {
	var details []domain.Detail
	if q.App == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if q.Version != "" && !domain.IsValidVersion(q.Version) {
		details = append(details, domain.FieldDetail("version", "format.semver", "version is a release version, or empty for the latest label's"))
	}
	if len(details) > 0 {
		return GetBundleSourceResult{}, domain.Invalid("invalid bundle source query", details...)
	}
	version := q.Version
	if version == "" {
		// "" means "whatever latest points at", like the manifest route.
		// latest's release (the revision it points at runs it)
		release, found, err := latestRelease(ctx, u.Coord, q.App)
		if err != nil {
			return GetBundleSourceResult{}, err
		}
		if !found {
			return GetBundleSourceResult{}, domain.NotFound("label", q.App+"/"+catalog.LabelLatest)
		}
		version = release
	}
	rel, b, err := releaseBuild(ctx, u.Coord, q.App, version)
	if err != nil {
		return GetBundleSourceResult{}, err
	}
	if b.Source == nil {
		return GetBundleSourceResult{}, domain.New("not_found.source",
			fmt.Sprintf("%s version %s was published without sources", q.App, rel.Version))
	}
	src := copySource(b.Source)
	return GetBundleSourceResult{App: b.App, Version: rel.Version, Hash: b.Digest, Source: *src, SourceMap: b.SourceMap}, nil
}

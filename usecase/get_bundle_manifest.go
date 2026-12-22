package usecase

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// GetBundleManifestQuery names one version of an app; Version "" resolves
// to whatever the "latest" label names.
type GetBundleManifestQuery struct {
	App     string
	Version string
}

// GetBundleManifestResult is the version's published manifest, alongside the
// app's settings with model credentials redacted (nil when the app has no
// settings record), and what the manifest requires of settings
// (catalog.RequirementsOf): the "Needs" panel's data.
type GetBundleManifestResult struct {
	App          string
	Version      string
	Hash         string
	Manifest     json.RawMessage
	Settings     *domain.AppSettings
	Requirements catalog.AppRequirements
}

// GetBundleManifest reads one version's published manifest for the UI's
// topology view, with the settings layer that shapes it (the role map, supervisor,
// capabilities) alongside — redacted of credentials, since settings carry the
// operator's model api_keys. The manifest is code, like bundle sources:
// operators (the route table's operators) only.
type GetBundleManifest struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	Coord    catalog.Store
	// Env probes this node's environment for the references the outbound
	// endpoints' settings name (EnvProbe); nil probes nothing.
	Env EnvProbe
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
}

// Do runs the query.
func (u GetBundleManifest) Do(ctx context.Context, q GetBundleManifestQuery) (GetBundleManifestResult, error) {
	var details []domain.Detail
	if q.App == "" {
		details = append(details, domain.FieldDetail("app", "required", "app is required"))
	}
	if q.Version != "" && !domain.IsValidVersion(q.Version) {
		details = append(details, domain.FieldDetail("version", "format.semver", "version is a release version, or empty for latest's"))
	}
	if len(details) > 0 {
		return GetBundleManifestResult{}, domain.Invalid("invalid bundle manifest query", details...)
	}

	version := q.Version
	if version == "" {
		// latest's release (the revision it points at runs it)
		release, found, err := latestRelease(ctx, u.Coord, q.App)
		if err != nil {
			return GetBundleManifestResult{}, err
		}
		if !found {
			return GetBundleManifestResult{}, domain.NotFound("label", q.App+"/"+catalog.LabelLatest)
		}
		version = release
	}

	rel, b, err := releaseBuild(ctx, u.Coord, q.App, version)
	if err != nil {
		return GetBundleManifestResult{}, err
	}

	var settings *domain.AppSettings
	s, err := u.Coord.GetAppSettings(ctx, q.App)
	switch {
	case err == nil:
		red := domain.RedactSettings(s)
		settings = &red
	case domain.HasCode(err, "not_found"):
		s = domain.AppSettings{}
	default:
		return GetBundleManifestResult{}, err
	}

	// Requirements are best-effort: a manifest that fails to parse (should
	// not happen for anything already published) just gets none, rather
	// than failing a read the UI needs for everything else on the page.
	var reqs catalog.AppRequirements
	if m, mErr := domain.ParseManifest(b.Manifest); mErr == nil {
		prompts, lerr := u.Coord.ListPrompts(ctx, q.App)
		if lerr != nil && !domain.HasCode(lerr, "not_found") {
			return GetBundleManifestResult{}, lerr
		}
		reqs = catalog.RequirementsOf(u.Settings, m, s, prompts, capabilitiesOf(u.Capabilities))
		probeHTTP(ctx, u.Env, q.App, s, reqs.HTTP)
	}

	return GetBundleManifestResult{App: b.App, Version: rel.Version, Hash: b.Digest, Manifest: b.Manifest, Settings: settings, Requirements: reqs}, nil
}

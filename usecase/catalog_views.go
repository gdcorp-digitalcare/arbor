package usecase

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The console's catalog views (docs/console-handoff.md "Catalog views for
// the console"): projections under /v1/admin/apps/{app}/view/…, each a
// use case that composes the aggregate reads (catalog_reads.go and the
// release and draft reads) and merges what they gather into the view's
// shape with the catalog's pure functions (catalog.ConfigurationTree,
// catalog.ConfigurationChanges, catalog.ReadCapabilities,
// catalog.SourceTree, catalog.DiffSources). Nothing new in the model: each
// is a reading of what the catalog holds. Operators only (the routes').
// Each New… wires its view's reads over a catalog store; a test may hand
// it others.

// CatalogViews is every catalog view, wired over one catalog store.
type CatalogViews struct {
	Configuration ReadConfigurationView
	Drift         ReadDriftView
	Capabilities  ReadCapabilitiesView
	Releases      ReadReleasesView
	ReleaseTree   ReadReleaseTreeView
	ReleaseDiff   ReadReleaseDiffView
}

// WithClock stamps every view's read with clock's time (as_of).
func (v CatalogViews) WithClock(clock domain.Clock) CatalogViews {
	v.Configuration.Clock, v.Drift.Clock, v.Capabilities.Clock = clock, clock, clock
	v.Releases.Clock, v.ReleaseTree.Clock, v.ReleaseDiff.Clock = clock, clock, clock
	return v
}

// WithEnv names the environment every view carries (env).
func (v CatalogViews) WithEnv(name string) CatalogViews {
	v.Configuration.Env, v.Drift.Env, v.Capabilities.Env = name, name, name
	v.Releases.Env, v.ReleaseTree.Env, v.ReleaseDiff.Env = name, name, name
	return v
}

// WithSettings gives the configuration view the node's walk of the
// configuration (the components' sections composed in).
func (v CatalogViews) WithSettings(w *domain.SettingsWalk) CatalogViews {
	v.Configuration.Settings, v.Capabilities.Settings = w, w
	return v
}

// asOf is clock's time, or the zero instant without one.
func asOf(clock domain.Clock) time.Time {
	if clock == nil {
		return time.Time{}
	}
	return clock.Now()
}

// NewCatalogViews wires every catalog view over c; capabilities lists the
// node's host and resource modules by name (nil: unknown, none absent).
func NewCatalogViews(c catalog.Store, capabilities func() []string) CatalogViews {
	return CatalogViews{
		Configuration: NewReadConfigurationView(c),
		Drift:         NewReadDriftView(c),
		Capabilities:  NewReadCapabilitiesView(c, capabilities),
		Releases:      NewReadReleasesView(c, capabilities),
		ReleaseTree:   NewReadReleaseTreeView(c),
		ReleaseDiff:   NewReadReleaseDiffView(c),
	}
}

// ---- the configuration tree ---------------------------------------------------

// ConfigurationQuery names the configuration to read: a revision
// (Revision), the app's draft (Draft), or neither, the revision the latest
// label names.
type ConfigurationQuery struct {
	App      string
	Revision int
	Draft    bool
}

// ConfigurationView is the configuration tree of one revision or of the
// draft. For a revision: Revision and Release are its, SettingsVersion
// the settings version it pinned, Fields the tree over its pinned
// settings, Previous the revision before it (null: none) and Diff the
// keys that differ from it (against nothing when there is none). For the
// draft: Revision is null, Draft says which, Release is the release it
// would publish (its own, else its base revision's), Fields the tree over
// the live configuration with pending beside effective on each key the
// draft changes, and Diff the draft against the live configuration.
type ConfigurationView struct {
	Env             string                 `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf            time.Time              `json:"as_of"`
	App             string                 `json:"app"`
	Revision        *int                   `json:"revision"`
	Release         string                 `json:"release"`
	SettingsVersion int                    `json:"settings_version"`
	Draft           *DraftHead             `json:"draft,omitempty"`
	Previous        *int                   `json:"previous"`
	Fields          []catalog.ConfigNode   `json:"fields"`
	Diff            []catalog.ConfigChange `json:"diff"`
}

// DraftHead is which draft a configuration view read.
type DraftHead struct {
	Version      int    `json:"version"`
	BaseRevision int    `json:"base_revision"`
	Release      string `json:"release"` // as staged; "" = the base revision's
	Note         string `json:"note"`
}

// ReadConfigurationView is the configuration tree's view.
type ReadConfigurationView struct {
	Clock    domain.Clock // the read's time (as_of); nil: none
	Revision func(ctx context.Context, app string, n int) (catalog.Revision, error)
	Previous func(ctx context.Context, app string, n int) (catalog.Revision, bool, error)
	Labeled  func(ctx context.Context, app, label string) (catalog.Revision, bool, error)
	Release  func(ctx context.Context, app, version string) (catalog.Release, domain.Manifest, error)
	Live     func(ctx context.Context, app string) (domain.AppSettings, error)
	Draft    func(ctx context.Context, app string) (catalog.Draft, error)
	// Docs is the app's settings documents by kind (a key's origin); nil
	// leaves the origins out.
	Docs func(ctx context.Context, app string) (map[catalog.SettingsKind]json.RawMessage, error)
	Env  string // the environment's name its view carries
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone): the tree's fields.
	Settings *domain.SettingsWalk
}

// ReadSettingsDocs reads an app's settings documents, by kind (an absent
// document is left out).
func ReadSettingsDocs(c catalog.Store) func(ctx context.Context, app string) (map[catalog.SettingsKind]json.RawMessage, error) {
	return func(ctx context.Context, app string) (map[catalog.SettingsKind]json.RawMessage, error) {
		out := map[catalog.SettingsKind]json.RawMessage{}
		for _, k := range catalog.SettingsKinds() {
			d, err := c.GetAppSettingsDoc(ctx, app, k)
			switch {
			case domain.HasCode(err, "not_found"):
				continue
			case err != nil:
				return nil, err
			}
			out[k] = d.Doc
		}
		return out, nil
	}
}

// originate marks each node with the document its effective value comes
// from: the overrides over the environment over the defaults.
func originate(nodes []catalog.ConfigNode, docs map[catalog.SettingsKind]json.RawMessage) {
	flat := map[catalog.SettingsKind]map[string]any{}
	for k, d := range docs {
		flat[k] = flatDoc(d)
	}
	has := func(kind catalog.SettingsKind, path string) bool {
		for k := range flat[kind] {
			if k == path || strings.HasPrefix(k, path+".") {
				return true
			}
		}
		return false
	}
	var walk func(ns []catalog.ConfigNode)
	walk = func(ns []catalog.ConfigNode) {
		for i := range ns {
			for _, kind := range []catalog.SettingsKind{catalog.SettingsOverrides, catalog.SettingsEnvironment, catalog.SettingsDefaults} {
				if has(kind, ns[i].Key) {
					ns[i].Origin = kind
					break
				}
			}
			walk(ns[i].Fields)
		}
	}
	walk(nodes)
}

// NewReadConfigurationView wires the view's reads over c.
func NewReadConfigurationView(c catalog.Store) ReadConfigurationView {
	return ReadConfigurationView{
		Revision: ReadRevisionRecord{Catalog: c}.Do,
		Previous: ReadPreviousRevision{Catalog: c}.Do,
		Labeled:  ReadLabeledRevision{Catalog: c}.Do,
		Release:  ReadReleaseManifest{Catalog: c}.Do,
		Live:     ReadLiveSettings{Catalog: c}.Do,
		Draft:    ReadDraftRecord{Catalog: c}.Do,
		Docs:     ReadSettingsDocs(c),
	}
}

// Do runs the query.
func (u ReadConfigurationView) Do(ctx context.Context, q ConfigurationQuery) (ConfigurationView, error) {
	if err := requireApp(q.App); err != nil {
		return ConfigurationView{}, err
	}
	if q.Draft && q.Revision != 0 {
		return ConfigurationView{}, domain.Invalid("name a revision or the draft, not both",
			domain.FieldDetail("draft", "exclusive", "draft and revision are exclusive"))
	}
	if q.Draft {
		return u.draft(ctx, q.App)
	}
	var rev catalog.Revision
	var err error
	if q.Revision == 0 {
		var ok bool
		if rev, ok, err = u.Labeled(ctx, q.App, catalog.LabelLatest); err != nil {
			return ConfigurationView{}, err
		} else if !ok {
			return ConfigurationView{}, domain.NotFound("label", q.App+"/"+catalog.LabelLatest)
		}
	} else if rev, err = u.Revision(ctx, q.App, q.Revision); err != nil {
		return ConfigurationView{}, err
	}
	_, m, err := u.Release(ctx, q.App, rev.ReleaseVersion)
	if err != nil {
		return ConfigurationView{}, err
	}
	prev, hasPrev, err := u.Previous(ctx, q.App, rev.Number)
	if err != nil {
		return ConfigurationView{}, err
	}
	n := rev.Number
	out := ConfigurationView{Env: u.Env, AsOf: asOf(u.Clock), App: q.App, Revision: &n, Release: rev.ReleaseVersion, SettingsVersion: rev.SettingsVersion,
		Fields: catalog.ConfigurationTree(catalog.ConfigTreeInput{Manifest: m, Settings: shownDoc(rev.Settings), Walk: u.Settings})}
	before := domain.AppSettings{App: q.App}
	if hasPrev {
		p := prev.Number
		out.Previous, before = &p, prev.Settings
	}
	out.Diff = catalog.ConfigurationChanges(before, rev.Settings)
	// the documents say where a key comes from only while they are what
	// the revision pinned
	if u.Docs != nil && u.Live != nil {
		live, err := u.Live(ctx, q.App)
		if err != nil {
			return ConfigurationView{}, err
		}
		if live.Version == rev.SettingsVersion {
			docs, err := u.Docs(ctx, q.App)
			if err != nil {
				return ConfigurationView{}, err
			}
			originate(out.Fields, docs)
		}
	}
	return out, nil
}

// draft is the draft's configuration view.
func (u ReadConfigurationView) draft(ctx context.Context, app string) (ConfigurationView, error) {
	d, err := u.Draft(ctx, app)
	if err != nil {
		return ConfigurationView{}, err
	}
	live, err := u.Live(ctx, app)
	if err != nil {
		return ConfigurationView{}, err
	}
	release := d.Release
	if release == "" && d.BaseRevision > 0 {
		base, err := u.Revision(ctx, app, d.BaseRevision)
		if err != nil {
			return ConfigurationView{}, err
		}
		release = base.ReleaseVersion
	}
	var m domain.Manifest
	if release != "" {
		if _, m, err = u.Release(ctx, app, release); err != nil {
			return ConfigurationView{}, err
		}
	}
	out := ConfigurationView{Env: u.Env, AsOf: asOf(u.Clock), App: app, Release: release, SettingsVersion: live.Version,
		Draft:  &DraftHead{Version: d.Version, BaseRevision: d.BaseRevision, Release: d.Release, Note: d.Note},
		Fields: catalog.ConfigurationTree(catalog.ConfigTreeInput{Manifest: m, Settings: shownDoc(live), Pending: shownDoc(d.Settings), Walk: u.Settings}),
		Diff:   catalog.ConfigurationChanges(live, d.Settings)}
	if u.Docs != nil {
		docs, err := u.Docs(ctx, app)
		if err != nil {
			return ConfigurationView{}, err
		}
		originate(out.Fields, docs)
	}
	return out, nil
}

// shownDoc is s as a settings document, its credentials redacted.
func shownDoc(s domain.AppSettings) []byte {
	return catalog.SettingsDocOf(domain.RedactSettings(s))
}

// ---- drift -------------------------------------------------------------------

// DriftView is how the live configuration (the three documents merged: a
// put of the environment document or of the overrides changes it without
// minting a revision) stands against what the latest label's revision
// pinned. Revision is that revision (null: no latest label, and every live
// key is drift), Keys every key that differs from it (from: pinned, to:
// live), Drifted whether any does, Draft whether a draft is staged, and
// PublishPending whether a publish would change what latest runs (drift,
// or a draft).
type DriftView struct {
	Env                   string                 `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf                  time.Time              `json:"as_of"`
	App                   string                 `json:"app"`
	Revision              *int                   `json:"revision"`
	PinnedSettingsVersion int                    `json:"pinned_settings_version"`
	SettingsVersion       int                    `json:"settings_version"`
	Keys                  []catalog.ConfigChange `json:"keys"`
	Drifted               bool                   `json:"drifted"`
	Draft                 bool                   `json:"draft"`
	PublishPending        bool                   `json:"publish_pending"`
}

// ReadDriftView is the drift view.
type ReadDriftView struct {
	Clock   domain.Clock // the read's time (as_of); nil: none
	Labeled func(ctx context.Context, app, label string) (catalog.Revision, bool, error)
	Live    func(ctx context.Context, app string) (domain.AppSettings, error)
	Draft   func(ctx context.Context, app string) (catalog.Draft, error)
	Env     string // the environment's name its view carries
}

// NewReadDriftView wires the view's reads over c.
func NewReadDriftView(c catalog.Store) ReadDriftView {
	return ReadDriftView{
		Labeled: ReadLabeledRevision{Catalog: c}.Do,
		Live:    ReadLiveSettings{Catalog: c}.Do,
		Draft:   ReadDraftRecord{Catalog: c}.Do,
	}
}

// Do runs the query.
func (u ReadDriftView) Do(ctx context.Context, app string) (DriftView, error) {
	if err := requireApp(app); err != nil {
		return DriftView{}, err
	}
	rev, ok, err := u.Labeled(ctx, app, catalog.LabelLatest)
	if err != nil {
		return DriftView{}, err
	}
	live, err := u.Live(ctx, app)
	if err != nil {
		return DriftView{}, err
	}
	hasDraft := true
	if _, err := u.Draft(ctx, app); domain.HasCode(err, "not_found") {
		hasDraft = false
	} else if err != nil {
		return DriftView{}, err
	}
	out := DriftView{Env: u.Env, AsOf: asOf(u.Clock), App: app, SettingsVersion: live.Version, Draft: hasDraft}
	pinned := domain.AppSettings{App: app}
	if ok {
		n := rev.Number
		out.Revision, out.PinnedSettingsVersion, pinned = &n, rev.SettingsVersion, rev.Settings
	}
	out.Keys = catalog.ConfigurationChanges(pinned, live)
	out.Drifted = len(out.Keys) > 0
	out.PublishPending = out.Drifted || out.Draft
	return out, nil
}

// ---- capabilities --------------------------------------------------------------

// CapabilitiesQuery names what to read: a revision (Revision: its release
// against its pinned settings) or a release (Release; "" the latest
// label's) against the live configuration.
type CapabilitiesQuery struct {
	App      string
	Release  string
	Revision int
}

// CapabilitiesView is a release's capabilities read against an
// environment's policy (catalog.ReadCapabilities). Against is "revision"
// (Revision's pinned settings) or "live" (the live configuration);
// SettingsVersion the settings version read.
type CapabilitiesView struct {
	Env             string                      `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf            time.Time                   `json:"as_of"`
	App             string                      `json:"app"`
	Release         string                      `json:"release"`
	Revision        *int                        `json:"revision"`
	Against         string                      `json:"against"`
	SettingsVersion int                         `json:"settings_version"`
	Capabilities    []catalog.CapabilityReading `json:"capabilities"`
	// Connections is the release's declared connections
	// (uses.connections), each with how its recipe stands in the
	// environment now (catalog.WithRecipes); empty when it declares none.
	Connections []catalog.ConnectionRequirement `json:"connections"`
}

// What a CapabilitiesView reads against.
const (
	AgainstRevision = "revision"
	AgainstLive     = "live"
)

// ReadCapabilitiesView is the capabilities view.
type ReadCapabilitiesView struct {
	Clock    domain.Clock // the read's time (as_of); nil: none
	Revision func(ctx context.Context, app string, n int) (catalog.Revision, error)
	Release  func(ctx context.Context, app, version string) (catalog.Release, domain.Manifest, error)
	Live     func(ctx context.Context, app string) (domain.AppSettings, error)
	// Capabilities lists the node's host and resource modules by name;
	// nil: unknown, none absent.
	Capabilities func() []string
	Env          string // the environment's name its view carries
	// Settings is the configuration's walk (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	// Recipes lists the environment's connection recipes; nil: the
	// connections are shown without them.
	Recipes func(ctx context.Context) ([]catalog.ConnectionRecipe, error)
}

// NewReadCapabilitiesView wires the view's reads over c.
func NewReadCapabilitiesView(c catalog.Store, capabilities func() []string) ReadCapabilitiesView {
	return ReadCapabilitiesView{
		Revision:     ReadRevisionRecord{Catalog: c}.Do,
		Release:      ReadReleaseManifest{Catalog: c}.Do,
		Live:         ReadLiveSettings{Catalog: c}.Do,
		Capabilities: capabilities,
		Recipes:      c.ListConnectionRecipes,
	}
}

// Do runs the query.
func (u ReadCapabilitiesView) Do(ctx context.Context, q CapabilitiesQuery) (CapabilitiesView, error) {
	if err := requireApp(q.App); err != nil {
		return CapabilitiesView{}, err
	}
	if q.Revision != 0 && q.Release != "" {
		return CapabilitiesView{}, domain.Invalid("name a release or a revision, not both",
			domain.FieldDetail("revision", "exclusive", "release and revision are exclusive"))
	}
	var settings domain.AppSettings
	out := CapabilitiesView{Env: u.Env, AsOf: asOf(u.Clock), App: q.App, Against: AgainstLive}
	release := q.Release
	if q.Revision != 0 {
		rev, err := u.Revision(ctx, q.App, q.Revision)
		if err != nil {
			return CapabilitiesView{}, err
		}
		n := rev.Number
		out.Revision, out.Against, release, settings = &n, AgainstRevision, rev.ReleaseVersion, rev.Settings
		out.SettingsVersion = rev.SettingsVersion
	}
	rel, m, err := u.Release(ctx, q.App, release)
	if err != nil {
		return CapabilitiesView{}, err
	}
	if q.Revision == 0 {
		if settings, err = u.Live(ctx, q.App); err != nil {
			return CapabilitiesView{}, err
		}
		out.SettingsVersion = settings.Version
	}
	out.Release = rel.Version
	out.Capabilities = catalog.ReadCapabilities(u.Settings, m, settings, capabilitiesOf(u.Capabilities))
	out.Connections = catalog.RequirementsOf(u.Settings, m, settings, nil, nil).Connections
	if len(out.Connections) > 0 && u.Recipes != nil {
		recipes, err := u.Recipes(ctx)
		if err != nil {
			return CapabilitiesView{}, err
		}
		out.Connections = catalog.WithRecipes(out.Connections, recipes)
	}
	return out, nil
}

// ---- releases --------------------------------------------------------------------

// ReleasesView is the app's releases, highest version first, each with
// the revisions that pin it and the labels on those (ListReleases), and
// Unpublished when no revision pins it.
type ReleasesView struct {
	Env      string           `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf     time.Time        `json:"as_of"`
	App      string           `json:"app"`
	Releases []ReleaseViewRow `json:"releases"`
}

// ReleaseViewRow is one release of the releases view. Check is how a
// revision of it would stand against the live configuration (null past
// the newest ReleasesChecked).
type ReleaseViewRow struct {
	Version     string       `json:"version"`
	Digest      string       `json:"digest"`
	Note        string       `json:"note"`
	CreatedAt   time.Time    `json:"created_at"`
	CreatedBy   string       `json:"created_by"`
	Revisions   []int        `json:"revisions"`
	Labels      []string     `json:"labels"`
	Unpublished bool         `json:"unpublished"`
	Check       *CheckCounts `json:"check"`
}

// ReadReleasesView is the releases view.
type ReadReleasesView struct {
	Clock domain.Clock // the read's time (as_of); nil: none
	List  func(ctx context.Context, app string) ([]ReleaseRow, error)
	Env   string // the environment's name its view carries
}

// NewReadReleasesView wires the view's read over c.
func NewReadReleasesView(c catalog.Store, capabilities func() []string) ReadReleasesView {
	return ReadReleasesView{List: ListReleases{Coord: c, Capabilities: capabilities}.Do}
}

// Do runs the query.
func (u ReadReleasesView) Do(ctx context.Context, app string) (ReleasesView, error) {
	rows, err := u.List(ctx, app)
	if err != nil {
		return ReleasesView{}, err
	}
	out := ReleasesView{Env: u.Env, AsOf: asOf(u.Clock), App: app, Releases: make([]ReleaseViewRow, 0, len(rows))}
	for _, r := range rows {
		out.Releases = append(out.Releases, ReleaseViewRow{Version: r.Version, Digest: r.Digest, Note: r.Note,
			CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, Revisions: orInts(r.Revisions), Labels: orStrings(r.Labels),
			Unpublished: len(r.Revisions) == 0, Check: r.Check})
	}
	return out, nil
}

// ReleaseTreeView is a release's sources as a tree (catalog.SourceTree):
// the entry, how many files and bytes, and the tree.
type ReleaseTreeView struct {
	Env     string               `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf    time.Time            `json:"as_of"`
	App     string               `json:"app"`
	Release string               `json:"release"`
	Digest  string               `json:"digest"`
	Entry   string               `json:"entry"`
	Files   int                  `json:"files"`
	Size    int                  `json:"size"`
	Tree    []catalog.SourceNode `json:"tree"`
}

// ReadReleaseTreeView is the release tree view.
type ReadReleaseTreeView struct {
	Clock   domain.Clock // the read's time (as_of); nil: none
	Sources func(ctx context.Context, q GetBundleSourceQuery) (GetBundleSourceResult, error)
	Env     string // the environment's name its view carries
}

// NewReadReleaseTreeView wires the view's read over c.
func NewReadReleaseTreeView(c catalog.Store) ReadReleaseTreeView {
	return ReadReleaseTreeView{Sources: GetBundleSource{Coord: c}.Do}
}

// Do runs the query; release "" is the latest label's. A release built
// without sources is not_found.source.
func (u ReadReleaseTreeView) Do(ctx context.Context, app, release string) (ReleaseTreeView, error) {
	src, err := u.Sources(ctx, GetBundleSourceQuery{App: app, Version: release})
	if err != nil {
		return ReleaseTreeView{}, err
	}
	out := ReleaseTreeView{Env: u.Env, AsOf: asOf(u.Clock), App: app, Release: src.Version, Digest: src.Hash, Entry: src.Source.Entry,
		Files: len(src.Source.Files), Tree: catalog.SourceTree(src.Source.Files)}
	for _, n := range out.Tree {
		out.Size += n.Size
	}
	return out, nil
}

// ReleaseDiffQuery names the releases to diff: To (Release; "" the latest
// label's) against From (nil: the release before To by semver; "":
// nothing).
type ReleaseDiffQuery struct {
	App     string
	Release string
	From    *string
}

// ReleaseDiffView is what changed from release From to release To: the
// files their sources differ on, each with a unified diff
// (catalog.DiffSources), and the declarations (DiffReleases). From is ""
// when there is nothing before (every file and declaration is added);
// FromSources and ToSources say whether each release kept its sources (a
// release without them diffs as no files).
type ReleaseDiffView struct {
	Env          string                  `json:"env,omitempty"` // the environment's name (Deps.EnvName)
	AsOf         time.Time               `json:"as_of"`
	App          string                  `json:"app"`
	From         string                  `json:"from"`
	To           string                  `json:"to"`
	FromSources  bool                    `json:"from_sources"`
	ToSources    bool                    `json:"to_sources"`
	Files        []catalog.FileChange    `json:"files"`
	Declarations catalog.DeclarationDiff `json:"declarations"`
	Empty        bool                    `json:"empty"`
}

// ReadReleaseDiffView is the release diff view.
type ReadReleaseDiffView struct {
	Clock        domain.Clock // the read's time (as_of); nil: none
	Release      func(ctx context.Context, app, version string) (catalog.Release, domain.Manifest, error)
	Previous     func(ctx context.Context, app, version string) (string, bool, error)
	Sources      func(ctx context.Context, q GetBundleSourceQuery) (GetBundleSourceResult, error)
	Declarations func(ctx context.Context, app string, to string, from *string) (ReleaseDiff, error)
	Env          string // the environment's name its view carries
}

// NewReadReleaseDiffView wires the view's reads over c.
func NewReadReleaseDiffView(c catalog.Store) ReadReleaseDiffView {
	return ReadReleaseDiffView{
		Release:      ReadReleaseManifest{Catalog: c}.Do,
		Previous:     ReadPreviousRelease{Catalog: c}.Do,
		Sources:      GetBundleSource{Coord: c}.Do,
		Declarations: DiffReleases{Coord: c}.Do,
	}
}

// Do runs the query.
func (u ReadReleaseDiffView) Do(ctx context.Context, q ReleaseDiffQuery) (ReleaseDiffView, error) {
	if q.From != nil && *q.From != "" && !domain.IsValidVersion(*q.From) {
		return ReleaseDiffView{}, domain.Invalid("invalid release diff", domain.FieldDetail("from", "format.semver", "from is a release version, or empty for nothing"))
	}
	to, _, err := u.Release(ctx, q.App, q.Release)
	if err != nil {
		return ReleaseDiffView{}, err
	}
	from := ""
	if q.From != nil {
		from = *q.From
	} else if prev, ok, err := u.Previous(ctx, q.App, to.Version); err != nil {
		return ReleaseDiffView{}, err
	} else if ok {
		from = prev
	}
	decl, err := u.Declarations(ctx, q.App, to.Version, &from)
	if err != nil {
		return ReleaseDiffView{}, err
	}
	toFiles, toKept, err := u.files(ctx, q.App, to.Version)
	if err != nil {
		return ReleaseDiffView{}, err
	}
	var fromFiles map[string]string
	fromKept := false
	if from != "" {
		if fromFiles, fromKept, err = u.files(ctx, q.App, from); err != nil {
			return ReleaseDiffView{}, err
		}
	}
	out := ReleaseDiffView{Env: u.Env, AsOf: asOf(u.Clock), App: q.App, From: from, To: to.Version, FromSources: fromKept, ToSources: toKept,
		Files: catalog.DiffSources(fromFiles, toFiles), Declarations: decl.Diff}
	out.Empty = len(out.Files) == 0 && decl.Diff.Empty()
	return out, nil
}

// files is a release's source files; kept is false when it was built
// without them.
func (u ReadReleaseDiffView) files(ctx context.Context, app, version string) (map[string]string, bool, error) {
	src, err := u.Sources(ctx, GetBundleSourceQuery{App: app, Version: version})
	switch {
	case domain.HasCode(err, "not_found.source"):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	}
	return src.Source.Files, true, nil
}

func orInts(s []int) []int {
	if s == nil {
		return []int{}
	}
	return s
}

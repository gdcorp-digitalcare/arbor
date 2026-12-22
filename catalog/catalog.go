// Package catalog is the definition plane beside the kernel
// (docs/core-model.md "The forest, and where its definition comes from";
// docs/2026-10-04-design-catalog.md): builds, releases, revisions, labels,
// ingresses, app settings and prompts exist to produce a session's pinned definition
// (domain.Definition), and the fleet's configuration an operator puts (the
// price sheet, the tunables) is kept here too, durable. The kernel never
// reads it: a session carries what it was created from, and the handler
// runtime asks only for code by build digest (CodeOf).
//
// The catalog brings its own storage the way a resource module does
// (docs/2026-10-04-design-resource.md §1): this interface, an implementation per
// profile under catalog/store (memory, sqlite, postgres) with its own
// tables and embedded idempotent migration, a contract suite
// (catalog/catalogtest), and the node's database handle. Nothing assumes a
// catalog write and a kernel write share a transaction.
package catalog

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Source is the editor's view of a build: the entry file and every source
// file by path, as handed to the build.
type Source struct {
	Entry string            `json:"entry"`
	Files map[string]string `json:"files"`
}

// Build is one successful compile of an app's sources, content-addressed
// (model.md §6 "Builds, releases, revisions"): one row per digest per app,
// immutable, plentiful, never selected by an app. Digest is
// domain.BundleHash over the manifest and artifact the node built; the
// sources and the map are part of the record, not of the digest, so two
// formattings of the same program are one build.
type Build struct {
	App       string
	Digest    string
	Manifest  json.RawMessage
	Artifact  []byte
	Source    *Source // nil when the publisher had no sources (a fixture)
	SourceMap []byte  // nil when the build has none
	// Contract is the hash of the manifest's contract
	// (domain.ContractOf(manifest).Hash()): what the layer above binds to.
	// Set by the build use case; "" for a fixture that gives none.
	Contract  string
	CreatedAt time.Time
	CreatedBy string
}

// Code is the build as the engine runs it (domain.Code).
func (b Build) Code() domain.Code {
	return domain.Code{App: b.App, Digest: b.Digest, Manifest: b.Manifest, Artifact: b.Artifact, SourceMap: b.SourceMap}
}

// Release is a tag on a build: a semver version the publisher carries
// ("1.2.0", "0.1.0-dev.17"; docs/2026-10-10-design-application.md §4), the only thing
// an app may select (model.md §6). The store never assigns one; the build
// use case checks the version rules. A release never changes.
type Release struct {
	App       string
	Version   string // semver, no leading "v" (domain.IsValidVersion)
	Digest    string
	CreatedAt time.Time
	CreatedBy string
	Note      string
	// Package is the release's npm package (docs/2026-10-10-design-application.md §8):
	// the tarball generated from its contract, written at release; the zero
	// value when the node packed none.
	Package PackageRef
}

// PackageRef is a release's package: its name ("@arbor/<app>", or the
// project's scope), the ref of its tarball in the node's ArtifactStore
// under the home PackageHome(app), the tarball's subresource integrity
// ("sha512-<base64>") and its size in bytes.
type PackageRef struct {
	Name      string
	Ref       string
	Integrity string
	Size      int64
}

// IsZero reports a release without a package.
func (p PackageRef) IsZero() bool { return p == PackageRef{} }

// PackageHome is where an app's package tarballs are kept in the node's
// ArtifactStore: a home of the catalog's that no session id can be (a
// session id never holds "~"), the app escaped as the artifacts module
// escapes it.
func PackageHome(app string) string {
	return "catalog~" + url.PathEscape(app) + "~packages"
}

// Revision is what labels name and sessions pin (model.md §6): a
// release and a settings snapshot, rN, monotonic per app, immutable. Its
// number is its name; the pair is its content.
type Revision struct {
	App            string
	Number         int // N of "rN"; assigned by the store, one past the app's highest
	ReleaseVersion string
	// SettingsVersion is the AppSettings.Version the snapshot was taken at;
	// 0 when the app had no settings record (Settings is then the zero
	// value with App set, and a session runs on DefaultSettings).
	SettingsVersion int
	Settings        domain.AppSettings
	// Requirements is what the settings left unsatisfied against the
	// release's manifest when the revision was published
	// (RequirementWarnings of RequirementsOf): warnings, never a block.
	Requirements []domain.Detail
	// Note is the publisher's note, given when the revision was published
	// from a draft (PublishDraft); stored as given.
	Note      string
	CreatedAt time.Time
	CreatedBy string
	// PublishKey is the idempotency key of the draft publish that minted
	// the revision, "" for none (a revision made another way, or by a
	// publish that sent no key); unique per app where not empty.
	PublishKey string
}

// HasSettings reports whether the revision snapshotted a settings record.
func (r Revision) HasSettings() bool { return r.SettingsVersion > 0 }

// RevisionName is how a revision is written: "r7".
func RevisionName(number int) string { return "r" + strconv.Itoa(number) }

// DefaultSettings is what an app with no settings record runs on (a
// revision published before anyone put settings): a role map admitting
// employees (the operators who published it) to every role m declares, no
// vars, no grants beyond the creator's. A
// bundle that declares vars is refused at creation as any unsatisfying
// settings would be, which names what to put. It replaces the v1
// manifest's audiences and grants, which are no longer read.
func DefaultSettings(app string, m domain.Manifest) domain.AppSettings {
	roles := map[string][]domain.Admit{}
	for role := range m.ParticipantRoles() {
		roles[role] = []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	}
	return domain.AppSettings{App: app, Roles: roles}
}

// PriceSheet is the operator's live price sheet (model.md §17.2), as put:
// every node's pricer reads it.
type PriceSheet struct {
	Sheet     []byte
	UpdatedAt time.Time
	By        string
}

// Store is the catalog's storage. Every method is atomic on its own; no
// method shares a transaction with the kernel's store. A done context is
// refused as unavailable.
type Store interface {
	Builds
	Releases
	Revisions
	Labels
	Publishing
	Settings
	Prompts
	Config
	Spend
	Ingresses
	Drafts
}

// Builds are an app's compiled programs by digest. Lists are ordered by app
// then created_at, digest; an empty app means every app; an app with none
// is an empty list. Lists omit Artifact, Source and SourceMap (GetBuild has
// them).
type Builds interface {
	// PutBuild stores a build under (app, digest) and returns it as stored.
	// A digest the app already has is kept as it is (a build is
	// immutable). created reports a new row.
	PutBuild(ctx context.Context, b Build) (stored Build, created bool, err error)
	// GetBuild is not_found.build when the app has no such digest.
	GetBuild(ctx context.Context, app, digest string) (Build, error)
	ListBuilds(ctx context.Context, app string) ([]Build, error)
}

// Releases tag builds. Lists are ordered by app, then version by semver
// precedence (SortReleases).
type Releases interface {
	// CreateRelease tags the build r.Digest of r.App as release r.Version,
	// stored as given (the build use case checks the version and its
	// rules). conflict.version_taken when the app already has that version,
	// whatever its digest (two concurrent creates of one version never both
	// succeed); not_found.build when the app has no such build. CreatedAt,
	// CreatedBy and Note are stored as given.
	CreateRelease(ctx context.Context, r Release) (Release, error)
	// GetRelease is not_found.release.
	GetRelease(ctx context.Context, app string, version string) (Release, error)
	ListReleases(ctx context.Context, app string) ([]Release, error)
}

// Revisions pair a release with a settings snapshot. Lists are ordered by
// app then number.
type Revisions interface {
	// CreateRevision publishes (r.ReleaseVersion, r.Settings) as the app's
	// next revision: Number is one past the app's highest, assigned
	// atomically. The settings are stored as given, a snapshot: a later
	// settings put never changes a revision. not_found.release when the
	// app has no such release.
	CreateRevision(ctx context.Context, r Revision) (Revision, error)
	// GetRevision is not_found.revision.
	GetRevision(ctx context.Context, app string, number int) (Revision, error)
	ListRevisions(ctx context.Context, app string) ([]Revision, error)
}

// Settings are an app's settings, as three documents (SettingsKind:
// defaults, environment, overrides; docs/2026-10-10-design-application.md §5).
//
//   - PutAppSettingsDoc stores d.Doc (NormalizeSettingsDoc: a JSON object
//     without the bookkeeping keys; anything else is req.invalid.params) as
//     the d.Kind document of d.App and bumps that document's version (one on
//     its first put). A non-zero d.Version that is not the stored
//     document's is conflict.stale_version (not retryable as is) and
//     changes nothing. UpdatedAt and UpdatedBy are stored as given. The
//     other documents are untouched.
//   - GetAppSettingsDoc is one document; not_found.app_settings when the
//     app has none of that kind.
//   - GetAppSettings is the effective settings (EffectiveSettings): the
//     documents the app has, merged defaults, then environment, then
//     overrides (RFC 7386: null removes a key), with Version the sum of
//     their versions; not_found.app_settings when the app has none.
type Settings interface {
	PutAppSettingsDoc(ctx context.Context, d SettingsDoc) (SettingsDoc, error)
	GetAppSettingsDoc(ctx context.Context, app string, kind SettingsKind) (SettingsDoc, error)
	GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error)
}

// PutSettingsAs writes s as the kind document of s.App (SettingsDocOf: what
// s sets, nothing more), with s.Version as the expected document version
// and s.UpdatedAt as its time, and returns the effective settings after
// it. For a caller that holds a whole AppSettings: a settings file at boot,
// a test's fixture.
func PutSettingsAs(ctx context.Context, st Settings, kind SettingsKind, s domain.AppSettings) (domain.AppSettings, error) {
	if _, err := st.PutAppSettingsDoc(ctx, SettingsDoc{App: s.App, Kind: kind, Doc: SettingsDocOf(s), Version: s.Version, UpdatedAt: s.UpdatedAt}); err != nil {
		return domain.AppSettings{}, err
	}
	return st.GetAppSettings(ctx, s.App)
}

// Prompts are versioned, tagged prompt texts per app, which sessions pin at
// creation (model.md §6 "Prompts"). By and CreatedAt are stored as given.
//
//   - PutPrompt stores the next version of (app, id) when the text differs
//     from the latest (created=true), else returns the latest unchanged;
//     latest moves with it.
//   - GetPrompt reads one version (0 = the latest; not_found.prompt).
//   - ListPrompts is the app's prompts by id (latest, tags, updated).
//   - ListPromptVersions is every version of one prompt, newest first
//     (not_found.prompt when there is none).
//   - TagPrompt points a tag at an existing version, moving it if it is set
//     (not_found.prompt when the version does not exist; latest is
//     conflict.duplicate).
//   - UntagPrompt removes a tag and reports whether it was set (latest is
//     conflict.duplicate).
//   - ResolvePrompt reads the version a reference names: "" or "latest" the
//     newest, "v<N>" that version, anything else a tag (not_found.prompt,
//     not_found.prompt_tag).
type Prompts interface {
	PutPrompt(ctx context.Context, p Prompt) (Prompt, bool, error)
	GetPrompt(ctx context.Context, app, id string, version int) (Prompt, error)
	ListPrompts(ctx context.Context, app string) ([]PromptSummary, error)
	ListPromptVersions(ctx context.Context, app, id string) ([]Prompt, error)
	TagPrompt(ctx context.Context, t PromptTag) error
	UntagPrompt(ctx context.Context, app, id, tag string) (bool, error)
	ResolvePrompt(ctx context.Context, app, id, ref string) (Prompt, error)
}

// Config is the fleet's configuration an operator puts: the live price
// sheet and the tunables (domain.TunableKeys). It is durable here; a node
// reads it on its own interval (the price sheet every 30s, the tunables
// every ReflectInterval).
type Config interface {
	// PutPriceSheet replaces the sheet. GetPriceSheet is
	// not_found.price_sheet when none was put.
	PutPriceSheet(ctx context.Context, p PriceSheet) error
	GetPriceSheet(ctx context.Context) (PriceSheet, error)
	// ListTunables is every set value by key (empty when none). PutTunable
	// upserts one, stored as given (validating against the registry is the
	// caller's). DeleteTunable removes one; a key not set is not an error.
	ListTunables(ctx context.Context) (map[string]domain.TunableValue, error)
	PutTunable(ctx context.Context, key string, v domain.TunableValue) error
	DeleteTunable(ctx context.Context, key string) error
	// The fleet's model providers (docs/2026-10-08-design-providers.md §1).
	Providers
	// The environment's connection recipes (docs/2026-11-10-design-connections.md §3).
	ConnectionRecipes
}

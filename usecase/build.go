package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Builder turns an app directory into a bundle: it is what script/build does
// (esbuild, the manifest evaluated in the sandbox, tsc when found), behind
// the interface this use case needs. A failed build returns its diagnostics
// in the output beside a req.invalid error; any other error is the builder
// itself failing. Build is the only caller: Arbor compiles every version
// itself from sources and never accepts prebuilt code (model.md §6).
type Builder interface {
	Build(ctx context.Context, dir, entry string) (BuilderOutput, error)
}

// BuilderOutput is what a Builder produced. The hash is not the
// builder's to say: Build computes it over Manifest and Bundle.
type BuilderOutput struct {
	Manifest    json.RawMessage
	Bundle      []byte
	SourceMap   []byte // JSON v3, Bundle back to the sources; stored with the version
	Diagnostics []BuildDiagnostic
}

// BuildDiagnostic is one message from the build, located when the stage
// knew where (Line and Col are 1-based; 0 = no position). File is the path
// as the request named it.
type BuildDiagnostic struct {
	File     string
	Line     int
	Col      int
	Message  string
	Severity string // "error" | "warning"
	// Code names what emitted it: a lint rule ("prompts/missing-file"),
	// tsc's "TS<n>", a stage ("esbuild", "manifest"), or the use case's own
	// (CodeBuildApp, RuleStoreMissing, "build").
	Code string
	// Fix is the text to write at the position instead, when the emitter
	// knows it.
	Fix string
}

// CodeBuildApp is the diagnostic of a bundle that declares another app than
// the build is for.
const CodeBuildApp = "build/app"

// CodeBuildSupervisorNotes is the diagnostic of a bundle whose supervisor cannot
// write its notes: the memory scope they live at is not declared
// (domain.Manifest.SupervisorsWithoutNotes).
const CodeBuildSupervisorNotes = "build/supervisor-notes"

// BuildCmd builds a set of source files into a bundle (model.md §6
// "Builds, releases, revisions"): with neither flag it is the editor's Save
// (build, lint, and the build row); Release also tags it as a release
// under the publisher's version; Publish is the one-shot (build + release +
// revision + the label) that seed, boot and `arbor run` keep. A release
// obeys the version and contract rules (build_version.go).
type BuildCmd struct {
	// App, when set, is the app the manifest must declare: a bundle naming
	// another app fails the build rather than publishing under a name the
	// editor did not open.
	App     string
	Entry   string            // the entry file's path among Files
	Files   map[string]string // relative path -> source
	Publish bool              // the one-shot: release, revise, and move the label when the build is ok
	Release bool              // tag the build as a release (no revision, no label); implied by Publish
	Note    string            // the release's note (Release or Publish)
	Label   string            // label to move on publish; "" = latest
	// Version is the release's semver version, the publisher's ("1.2.0");
	// "" reads it from package.json at the sources' root (PackageJSON).
	// Release or Publish without one is refused unless Dev.
	Version string
	// Dev publishes a disposable prerelease, <base>-dev.N: base is
	// Version, else package.json's, else DefaultDevBase; N is one past the
	// app's highest dev build on that base (the newest is reused when it is
	// this build). A dev build skips the contract rule.
	Dev bool
	// Defaults is the deploy's defaults document (arbor.yaml's defaults,
	// YAML already turned to JSON by the caller: CollectBundleSources):
	// the lowest of the app's three settings documents
	// (docs/2026-10-10-design-application.md §5). On Release or Publish it is written
	// before the revision is published, so the revision snapshots the
	// effective settings with it; nil leaves the app's defaults as they
	// are, {} clears them. It is checked before anything builds: a field
	// whose home is the environment refuses the build (req.invalid.params,
	// field defaults.<path>, code environment_only).
	Defaults json.RawMessage
	// Scope is the npm scope of the release's package (arbor.yaml's scope,
	// CollectBundleSources): the package is <scope>/<app>
	// (docs/2026-10-10-design-application.md §8). "" takes the scope of the app's
	// newest release's package, and DefaultPackageScope ("@arbor") when the
	// app has none, so a caller that does not read arbor.yaml (the
	// console's release, arbor run) lands beside the project's packages.
	Scope string
}

// BuildResult is the outcome: a build with errors is a result with OK false
// and the diagnostics, not an error.
type BuildResult struct {
	OK          bool
	Manifest    json.RawMessage // nil unless OK
	BundleBytes int
	Hash        string // domain.BundleHash over the manifest and bundle this node built
	Diagnostics []BuildDiagnostic
	Duration    time.Duration
	Build       *StoredBuild     // the build row, when the build was ok and the node stores builds
	Release     *ReleasedBuild   // set on Release or Publish
	Published   *PublishedBundle // set when the bundle was published
}

// StoredBuild is the build row a successful build is: its digest, its
// contract hash (domain.ContractOf), and whether the app already had it
// (Reused: "unchanged").
type StoredBuild struct {
	Digest   string
	Contract string
	Reused   bool
}

// ReleasedBuild is the release that tags the build. Reused: the app had
// already released this digest under this version, so no release was
// minted and its note is unchanged.
type ReleasedBuild struct {
	Version  string
	Contract string // the build's contract hash
	Note     string
	Reused   bool
	// Package is the release's package (the zero value when the node packs
	// none): a reused release's is the one it has.
	Package catalog.PackageRef
}

// PublishedBundle is where a published build landed (model.md §6 "Builds,
// releases, revisions"): the release (Version, semver) and the revision
// (rN) the label now names.
type PublishedBundle struct {
	App      string
	Version  string // the release
	Revision int    // the revision of that release with the settings current at publish
	Label    string
	// Reused: the app had already released this build under this version,
	// so no new release was minted (the revision is new only if the
	// settings changed since).
	Reused bool
}

// MaxReleaseNote bounds a release's note.
const MaxReleaseNote = 2000

// DefaultMaxBuildBytes bounds the total size of the files in one build.
const DefaultMaxBuildBytes = 4 << 20

// Build is the one way a build comes to exist (model.md §6: Arbor
// compiles; it never accepts prebuilt code): the source files are written to
// a temporary directory, the Builder runs on it, and the result (manifest,
// hash, diagnostics) comes back. A successful build is stored as a build
// row (manifest, artifact, source map, and the very files it built from)
// when the node has a store; Release tags it as a release under the
// publisher's version (the rules of build_version.go); Publish
// also publishes a revision of that release with the app's current
// settings and moves the label to it (model.md §6 "Builds, releases,
// revisions"; storeBuild). The editor (POST /v1/admin/build), `arbor
// deploy` and `arbor dev watch`, `arbor run` and the boot path (--app) all come
// through here. Only operators (the route table's operators) may build, since a build
// evaluates the bundle on the node.
type Build struct {
	Builder  Builder
	Coord    catalog.Store // where a publish stores the version; nil = publishing is unavailable
	Clock    domain.Clock
	MaxBytes int    // total source bytes per build; 0 = DefaultMaxBuildBytes
	TempDir  string // where the per-build directories go; "" = the OS default
	// Modules is the node's resource modules: a publish of a bundle that
	// declares one the node lacks is refused (revisionTerms).
	Modules domain.ModuleCatalog
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Packager generates a release's package and Artifacts keeps its
	// tarball (the node's ArtifactStore, the kernel's own); with either nil
	// a release carries no package (build_package.go).
	Packager  Packager
	Artifacts domain.ArtifactStore
	// Admits is each ingress kind's admission (catalog.IngressKindAdmits),
	// as for PublishRevision; nil admits every app.
	Admits catalog.IngressKindAdmits
	// Settings is the configuration's walk (nil: the kernel's alone): what
	// a deploy's defaults are checked against, as PutAppSettings checks them.
	Settings *domain.SettingsWalk
}

// Do runs the use case.
func (u Build) Do(ctx context.Context, cmd BuildCmd) (BuildResult, error) {
	if err := u.validate(cmd); err != nil {
		return BuildResult{}, err
	}
	defaults, err := u.checkDefaults(cmd)
	if err != nil {
		return BuildResult{}, err
	}
	if cmd.Publish && cmd.Label == "" {
		cmd.Label = catalog.LabelLatest
	}

	dir, err := os.MkdirTemp(u.TempDir, "arbor-build-")
	if err != nil {
		return BuildResult{}, domain.Internal("create build directory", err)
	}
	defer os.RemoveAll(dir)
	for p, src := range cmd.Files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return BuildResult{}, domain.Internal("write build files", err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			return BuildResult{}, domain.Internal("write build files", err)
		}
	}

	start := u.Clock.Now()
	out, err := u.Builder.Build(ctx, dir, cmd.Entry)
	res := BuildResult{Diagnostics: out.Diagnostics, Duration: u.Clock.Now().Sub(start)}
	if res.Diagnostics == nil {
		res.Diagnostics = []BuildDiagnostic{}
	}
	if err != nil {
		if !domain.HasCode(err, "req.invalid") {
			return BuildResult{}, domain.Internal("build", err)
		}
		if !hasError(res.Diagnostics) {
			res.Diagnostics = append(res.Diagnostics, BuildDiagnostic{File: cmd.Entry, Message: describe(err), Severity: "error", Code: "build"})
		}
		return res, nil
	}
	manifest, err := domain.ParseManifest(out.Manifest)
	if err != nil {
		res.Diagnostics = append(res.Diagnostics, BuildDiagnostic{File: cmd.Entry, Message: describe(err), Severity: "error", Code: "manifest"})
		return res, nil
	}
	if cmd.App != "" && manifest.App != cmd.App {
		res.Diagnostics = append(res.Diagnostics, BuildDiagnostic{File: cmd.Entry, Severity: "error", Code: CodeBuildApp,
			Message: fmt.Sprintf("bundle declares app %q; this build is for %q: change bundle({ app }) to %q", manifest.App, cmd.App, cmd.App)})
		return res, nil
	}
	if supervisors := manifest.SupervisorsWithoutNotes(); len(supervisors) > 0 {
		for _, name := range supervisors {
			res.Diagnostics = append(res.Diagnostics, BuildDiagnostic{File: cmd.Entry, Severity: "error", Code: CodeBuildSupervisorNotes,
				Message: fmt.Sprintf("agent %q is the app's supervisor, and its notes (supervisor.note) are app-wide notes of the memory module at the scope %s, which the bundle does not declare: add uses: { memory: { scopes: ['%s'] } } to bundle({ ... }), beside any other memory declaration",
					name, domain.SupervisorNoteScope, domain.SupervisorNoteScope)})
		}
		return res, nil
	}
	res.OK, res.Manifest, res.BundleBytes, res.Hash = true, out.Manifest, len(out.Bundle), domain.BundleHash(out.Manifest, out.Bundle)
	missing, err := u.missingStorePrompts(ctx, manifest, cmd.Entry)
	if err != nil {
		return BuildResult{}, err
	}
	res.Diagnostics = append(res.Diagnostics, missing...)
	if u.Coord == nil {
		if cmd.Publish || cmd.Release {
			return BuildResult{}, domain.New("unavailable.publish", "this node cannot publish bundles")
		}
		return res, nil
	}
	// The files built from are stored with the build, so the editor can
	// open any release and a stack trace maps back to them.
	b := built{
		manifest: out.Manifest, artifact: out.Bundle, sourceMap: out.SourceMap,
		source: catalog.Source{Entry: cmd.Entry, Files: cmd.Files},
	}
	sb := storeBuild{Coord: u.Coord, Clock: u.Clock, Modules: u.Modules, Caps: capabilitiesOf(u.Capabilities), Walk: u.Settings, Admits: u.Admits}
	contract := domain.ContractOf(manifest).Hash()
	version, versionReused := "", false
	if cmd.Publish || cmd.Release {
		if version, versionReused, err = u.releaseVersion(ctx, cmd, manifest, res.Hash); err != nil {
			return BuildResult{}, err
		}
	}
	var pkg catalog.PackageRef
	if (cmd.Publish || cmd.Release) && !versionReused {
		if pkg, err = u.pack(ctx, manifest, cmd.Scope, version); err != nil {
			return BuildResult{}, err
		}
	}
	if (cmd.Publish || cmd.Release) && defaults != nil {
		if err := u.putDefaults(ctx, manifest.App, defaults); err != nil {
			return BuildResult{}, err
		}
	}
	switch {
	case cmd.Publish:
		st, err := sb.do(ctx, b, version, cmd.Label, cmd.Note, pkg)
		if err != nil {
			return BuildResult{}, err
		}
		res.Build = &StoredBuild{Digest: st.digest, Contract: contract, Reused: st.buildReused}
		res.Release = &ReleasedBuild{Version: st.release.Version, Contract: contract, Note: st.release.Note, Reused: st.reused,
			Package: st.release.Package}
		res.Published = &PublishedBundle{App: st.release.App, Version: st.release.Version, Revision: st.revision.Number, Label: cmd.Label,
			Reused: st.reused}
	default:
		_, stored, reused, err := sb.put(ctx, b)
		if err != nil {
			return BuildResult{}, err
		}
		res.Build = &StoredBuild{Digest: stored.Digest, Contract: stored.Contract, Reused: reused}
		if cmd.Release {
			rel, err := sb.release(ctx, stored.App, stored.Digest, version, versionReused, cmd.Note, pkg)
			if err != nil {
				return BuildResult{}, err
			}
			res.Release = &ReleasedBuild{Version: rel.Version, Contract: stored.Contract, Note: rel.Note, Reused: versionReused,
				Package: rel.Package}
		}
	}
	return res, nil
}

// checkDefaults is the command's defaults document as it is stored, checked
// as PutAppSettings checks one of kind defaults (checkSettingsDoc), its
// details' fields under defaults.; nil when the command carries none or
// neither releases nor publishes.
func (u Build) checkDefaults(cmd BuildCmd) (json.RawMessage, error) {
	if cmd.Defaults == nil || !(cmd.Publish || cmd.Release) {
		return nil, nil
	}
	doc, err := checkSettingsDoc(u.Settings, catalog.SettingsDefaults, cmd.Defaults, nil)
	if err != nil {
		if e := domain.As(err); e != nil {
			out := *e
			out.Details = make([]domain.Detail, len(e.Details))
			for i, d := range e.Details {
				d.Field = "defaults." + d.Field
				out.Details[i] = d
			}
			return nil, &out
		}
		return nil, err
	}
	return doc, nil
}

// putDefaults writes the app's defaults document, unless the stored one
// already says the same (catalog.SameSettingsDoc): a redeploy of unchanged
// defaults bumps no version, so its revision is reused.
func (u Build) putDefaults(ctx context.Context, app string, doc json.RawMessage) error {
	cur, err := u.Coord.GetAppSettingsDoc(ctx, app, catalog.SettingsDefaults)
	switch {
	case err == nil && catalog.SameSettingsDoc(cur.Doc, doc):
		return nil
	case err != nil && !domain.HasCode(err, "not_found"):
		return err
	}
	_, err = u.Coord.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: app, Kind: catalog.SettingsDefaults, Doc: doc,
		UpdatedAt: u.Clock.Now(), UpdatedBy: domain.IdentityFrom(ctx).Subject})
	return err
}

// RuleStoreMissing is the warning a build gives for a store prompt the
// bundle declares that the store does not have yet (docs/scripting.md
// "Linting"). It is the node's, not the linter's: only the node has the
// store.
const RuleStoreMissing = "prompts/store-missing"

// missingStorePrompts warns, once per store prompt the bundle declares, when
// the coordination store cannot resolve it for the bundle's app: sessions
// would fail to open (not_found.prompt) until it is put. A warning, since
// the operator may put the prompt right after publishing. Nothing to say
// without a store.
func (u Build) missingStorePrompts(ctx context.Context, m domain.Manifest, entry string) ([]BuildDiagnostic, error) {
	if u.Coord == nil || m.App == "" {
		return nil, nil
	}
	var out []BuildDiagnostic
	for _, d := range m.PromptDecls() {
		if d.Source != domain.PromptFromStore {
			continue
		}
		ref := d.Ref
		if ref == "" {
			ref = domain.PromptTagLatest
		}
		_, err := u.Coord.ResolvePrompt(ctx, m.App, d.ID, ref)
		switch {
		case err == nil:
		case domain.HasCode(err, "not_found"):
			out = append(out, BuildDiagnostic{File: entry, Severity: "warning", Code: RuleStoreMissing,
				Message: fmt.Sprintf("%s: store prompt %s/%s@%s does not exist yet; put it in the app's prompt store, or sessions fail to open", RuleStoreMissing, m.App, d.ID, ref)})
		default:
			return nil, err
		}
	}
	return out, nil
}

// validate is the semantic check of the command: an entry among the files,
// clean relative paths, a bounded total, a well-formed label.
func (u Build) validate(cmd BuildCmd) error {
	var details []domain.Detail
	if cmd.Entry == "" {
		details = append(details, domain.FieldDetail("entry", "required", "entry names the file the bundle starts from"))
	}
	if len(cmd.Files) == 0 {
		details = append(details, domain.FieldDetail("files", "required", "files maps at least one path to its source"))
	}
	total := 0
	for p, src := range cmd.Files {
		if !cleanPath(p) {
			details = append(details, domain.FieldDetail("files", "format.path", fmt.Sprintf("%q: paths are relative, with no empty, . or .. segments", p)))
		}
		total += len(src)
		// A source file is text. A NUL is stored as \u0000 in the build's jsonb, which Postgres refuses
		// (22P05, an "internal" error naming no file) where memory and SQLite accept it; a file written
		// or extracted incompletely often ends in NULs. Refused here, naming the file, on every store.
		if i := strings.IndexByte(src, 0); i >= 0 {
			details = append(details, domain.FieldDetail("files", "format.nul", fmt.Sprintf("%q holds a NUL character at byte %d: a source file is text (a file written or extracted incompletely often ends in NULs)", p, i)))
		}
	}
	max := u.MaxBytes
	if max <= 0 {
		max = DefaultMaxBuildBytes
	}
	if total > max {
		details = append(details, domain.FieldDetail("files", "too_large", fmt.Sprintf("%d bytes of source; at most %d", total, max)))
	}
	if cmd.Entry != "" && len(cmd.Files) > 0 {
		if _, ok := cmd.Files[cmd.Entry]; !ok {
			details = append(details, domain.FieldDetail("entry", "not_in_files", fmt.Sprintf("%q is not among the files", cmd.Entry)))
		}
	}
	if cmd.Label != "" {
		if d := catalog.LabelDetail("label", cmd.Label); d != nil {
			details = append(details, *d)
		}
	}
	if len(cmd.Note) > MaxReleaseNote {
		details = append(details, domain.FieldDetail("note", "too_long", fmt.Sprintf("a release note is at most %d bytes", MaxReleaseNote)))
	}
	details = append(details, versionDetails(cmd)...)
	details = append(details, scopeDetails(cmd)...)
	if len(details) > 0 {
		return domain.Invalid("invalid build request", details...)
	}
	return nil
}

// cleanPath accepts a relative slash path with no empty, . or .. segments.
func cleanPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || filepath.IsAbs(p) {
		return false
	}
	if path.Clean(p) != p {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func hasError(ds []BuildDiagnostic) bool {
	for _, d := range ds {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

// describe renders a build error for a diagnostic: the reason and the
// detail messages, never the wrapped cause.
func describe(err error) string {
	de := domain.As(err)
	if de == nil {
		return err.Error()
	}
	parts := make([]string, 0, len(de.Details))
	for _, d := range de.Details {
		parts = append(parts, d.Message)
	}
	if len(parts) == 0 {
		return de.Reason
	}
	return de.Reason + ": " + strings.Join(parts, "; ")
}

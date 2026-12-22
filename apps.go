package arbor

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// AppSource is one app the node builds at boot from its TypeScript sources
// (model.md §6: Arbor compiles; it never accepts prebuilt code), given as a
// file tree: a directory (AppDir, what --app names), or a go:embed
// of a bundle (the quality app's, apps/embed.go), so a binary that ships its app need not write it to disk
// first.
type AppSource struct {
	// Name says which app this is in logs and errors (the directory, or
	// the embedder's name for it); the app's own name comes from its manifest.
	Name string
	// FS is the app's directory: the entry and every file it imports.
	FS fs.FS
	// Entry is the entry file in FS ("" = app.ts).
	Entry string
	// Settings is a settings file in FS (YAML or JSON) put as the app's
	// environment document after every app is built, as a --settings file
	// is ("" = none). An app's own defaults travel in its arbor.yaml
	// instead (CollectBundleSources), under the operator's overrides.
	Settings string
}

// AppDir is the AppSource of an app directory (what --app names).
func AppDir(dir string) AppSource { return AppSource{Name: dir, FS: os.DirFS(dir)} }

// WithAppSource adds apps the node builds at boot (Config.AppSources): an
// embedded bundle, built and published as latest like any --app.
func WithAppSource(srcs ...AppSource) Option {
	return func(d *Deps) { d.AppSources = append(d.AppSources, srcs...) }
}

// bootApps is what Boot builds: Config.Apps (directories), then
// Config.AppSources.
func (a *App) bootApps() []AppSource {
	out := make([]AppSource, 0, len(a.Cfg.Apps)+len(a.Cfg.AppSources))
	for _, dir := range a.Cfg.Apps {
		out = append(out, AppDir(dir))
	}
	return append(out, a.Cfg.AppSources...)
}

// Boot is what Run does before it serves: every boot app built from its
// sources and published as latest (BuildAppSources), then each app
// source's settings file and every Config.Settings file put
// (PutSettingsFiles). A build or settings error refuses the start.
func (a *App) Boot(ctx context.Context) error {
	srcs := a.bootApps()
	if err := a.BuildAppSources(ctx, srcs); err != nil {
		return err
	}
	for _, src := range srcs {
		if src.Settings == "" {
			continue
		}
		s, err := readSettingsFS(src.FS, src.Settings)
		if err != nil {
			return fmt.Errorf("settings of %s: %w", src.Name, err)
		}
		if err := a.PutSettings(ctx, s); err != nil {
			return fmt.Errorf("settings of %s: %w", src.Name, err)
		}
	}
	return a.PutSettingsFiles(ctx, a.Cfg.Settings)
}

// readSettingsFS reads a settings file out of a file tree (ReadSettingsFile
// for an embedded app).
func readSettingsFS(fsys fs.FS, name string) (domain.AppSettings, error) {
	raw, err := fs.ReadFile(fsys, path.Clean(name))
	if err != nil {
		return domain.AppSettings{}, domain.Invalid("cannot read settings", domain.FieldDetail("settings", "io", err.Error()))
	}
	return ParseSettings(raw, path.Ext(name))
}

// BuildApps builds each app directory (its .ts files, entry app.ts): it is
// BuildAppSources over AppDir of each.
func (a *App) BuildApps(ctx context.Context, dirs []string) error {
	srcs := make([]AppSource, 0, len(dirs))
	for _, dir := range dirs {
		srcs = append(srcs, AppDir(dir))
	}
	return a.BuildAppSources(ctx, srcs)
}

// BuildAppSources builds each app through the build use case as the
// service identity, publishing as "latest" when the hash differs from
// latest's (the version is reused otherwise, and given sources and a
// source map if it was published without them). Every app is tried; any
// that fails to build is logged with its diagnostics and the whole call
// fails, so a node with a broken app refuses to start (a config error is
// fatal).
func (a *App) BuildAppSources(ctx context.Context, srcs []AppSource) error {
	ctx = domain.WithIdentity(ctx, domain.ServiceIdentity("arbor-node"))
	log := a.Telemetry.Logger()
	var failed []domain.Detail
	for _, src := range srcs {
		if err := a.buildApp(ctx, src); err != nil {
			log.ErrorContext(ctx, "app build failed", slog.String("app.dir", src.Name), slog.String("error", err.Error()))
			msg := err.Error()
			if de := domain.As(err); de != nil {
				msg = de.Reason
				for _, d := range de.Details {
					msg += ": " + d.Message
				}
			}
			failed = append(failed, domain.FieldDetail("apps", "build", src.Name+": "+msg))
		}
	}
	if len(failed) > 0 {
		return domain.Invalid("apps failed to build", failed...)
	}
	return nil
}

func (a *App) buildApp(ctx context.Context, app AppSource) error {
	log := a.Telemetry.Logger()
	if app.FS == nil {
		return domain.Invalid("an app source has no files", domain.FieldDetail("apps", "required", app.Name))
	}
	src, err := usecase.CollectBundleSourcesFS(app.FS, app.Entry)
	if err != nil {
		return err
	}
	// a dev build unless the sources carry a package.json version: then a
	// real release, and a changed app under an unbumped version refuses the
	// boot (conflict.version_taken: bump package.json's version)
	res, err := a.Build.Do(ctx, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Label: "latest",
		Dev: usecase.DevUnlessVersioned(src.Files), Defaults: src.Defaults, Scope: src.Scope})
	if err != nil {
		return err
	}
	var warnings, failures []string
	for _, d := range res.Diagnostics {
		line := fmt.Sprintf("%s:%d:%d: %s", d.File, d.Line, d.Col, d.Message)
		if d.Severity == "error" {
			failures = append(failures, line)
		} else {
			warnings = append(warnings, line)
		}
	}
	if !res.OK {
		for _, e := range failures {
			log.ErrorContext(ctx, "app build diagnostic", slog.String("app.dir", app.Name), slog.String("diagnostic", e))
		}
		if len(failures) == 0 {
			failures = []string{"the build failed with no diagnostic"}
		}
		return domain.Invalid("build failed", domain.FieldDetail("build", "diagnostics", strings.Join(failures, "; ")))
	}
	p := res.Published
	attrs := []any{
		slog.String(string(telemetry.KeyBundleApp), p.App), slog.String(string(telemetry.KeyBundleRelease), p.Version),
		slog.Int(string(telemetry.KeyBundleRevision), p.Revision),
		slog.String("bundle.hash", res.Hash), slog.String("app.dir", app.Name), slog.Int("files", len(src.Files)),
		slog.Duration("build_time", res.Duration), slog.Bool("reused", p.Reused),
		slog.Int("warnings", len(warnings)),
	}
	if len(warnings) > 0 {
		attrs = append(attrs, slog.Any("warning_list", warnings))
	}
	log.InfoContext(ctx, "app built", attrs...)
	return nil
}

// PutSettingsFiles stores each settings file (YAML or JSON) through
// PutSettings. Runs after the apps are built so settings are validated
// against the bundle they configure.
func (a *App) PutSettingsFiles(ctx context.Context, paths []string) error {
	for _, p := range paths {
		settings, err := ReadSettingsFile(p)
		if err != nil {
			return err
		}
		if err := a.PutSettings(ctx, settings); err != nil {
			return fmt.Errorf("put settings %s: %w", p, err)
		}
	}
	return nil
}

// PutSettings stores an app's settings as its environment document through
// the PutAppSettings use case as the service identity, unconditionally (a
// settings file is the environment's values as written: its version, if
// any, is not read), then publishes them. A session runs a revision's
// settings snapshot, never the live row (model.md §6 "Builds, releases,
// revisions"), so an app that has a latest label then gets a revision of
// latest's release with these settings, and latest moves to it (nothing is
// minted when latest already has them: a restart). An app with no release
// yet keeps them for its first publish.
func (a *App) PutSettings(ctx context.Context, settings domain.AppSettings) error {
	_, err := a.PutSettingsWarned(ctx, settings)
	return err
}

// PutSettingsWarned is PutSettings answering the put's warnings (none when
// the stored document already said the same and nothing was put): what
// `arbor run --settings` prints.
func (a *App) PutSettingsWarned(ctx context.Context, settings domain.AppSettings) ([]domain.Detail, error) {
	ctx = domain.WithIdentity(ctx, domain.ServiceIdentity("arbor-node"))
	settings.Version = 0
	stored, err := a.putSettingsIfChanged(ctx, settings)
	if err != nil {
		return nil, err
	}
	return stored.Warnings, a.publishBootRevision(ctx, stored.App)
}

// publishBootRevision publishes the app's latest release with its stored
// settings (nothing is minted when latest already runs them).
func (a *App) publishBootRevision(ctx context.Context, app string) error {
	ctx = domain.WithIdentity(ctx, domain.ServiceIdentity("arbor-node"))
	rev, err := a.PublishRevision.Do(ctx, usecase.PublishRevisionCmd{App: app})
	switch {
	case err == nil:
		a.Telemetry.Logger().InfoContext(ctx, "app revision published", slog.String(string(telemetry.KeyBundleApp), app),
			slog.String(string(telemetry.KeyBundleRelease), rev.Revision.ReleaseVersion), slog.Int(string(telemetry.KeyBundleRevision), rev.Revision.Number),
			slog.Bool("reused", rev.Reused))
	case domain.HasCode(err, "not_found"):
		// no release yet: the first publish snapshots these settings
	default:
		return fmt.Errorf("publish revision for the settings of %s: %w", app, err)
	}
	return nil
}

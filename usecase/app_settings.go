package usecase

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PutAppSettingsCmd writes one of an app's settings documents
// (docs/2026-10-10-design-application.md §5): Kind names which (the defaults a deploy
// carries, the environment's values, the operator's overrides), Doc is the
// document, a partial domain.AppSettings in its JSON form (its app,
// version and updated_at keys are bookkeeping and ignored), and Version, when
// not 0, the document version the caller read (conflict.stale_version
// otherwise).
type PutAppSettingsCmd struct {
	App     string
	Kind    catalog.SettingsKind
	Doc     json.RawMessage
	Version int
}

// PutSettingsOf is the command that writes s, a whole AppSettings, as the
// kind document of s.App: what s sets (catalog.SettingsDocOf), with
// s.Version as the expected document version. What a settings file at
// boot and a test's fixture write.
func PutSettingsOf(kind catalog.SettingsKind, s domain.AppSettings) PutAppSettingsCmd {
	return PutAppSettingsCmd{App: s.App, Kind: kind, Doc: catalog.SettingsDocOf(s), Version: s.Version}
}

// PutAppSettingsResult is the effective settings after the put (embedded:
// the three documents merged, Version their sum), the document as stored,
// and what the effective settings still do not satisfy against the
// manifest they were validated against (catalog.RequirementsOf, as
// catalog.RequirementWarnings turns it into detail-shaped warnings): a
// missing required var, an audience or role the bundle declares but
// settings do not admit, a capability absent or refused, or a store/service
// prompt that is not there. Unlike a shape or reference error, none of
// these block the put — the operator may be mid-edit, or putting settings
// before the bundle that needs them — so they come back here instead of as
// an error. Nil (an app with no bundle yet, so nothing to check against) is
// not the same as empty: both marshal as no "warnings" key.
type PutAppSettingsResult struct {
	domain.AppSettings
	Doc      catalog.SettingsDoc
	Warnings []domain.Detail
}

// PutAppSettings stores one of an app's settings documents (docs/model.md
// §5.3). Only operators (the route table's operators: an admin-class scope)
// may change settings. The document is checked as written: a JSON object,
// a shape that holds on its own (domain.ValidateSettingsDocShape), and for
// the defaults nothing whose home is the environment
// (catalog.CheckDefaultsDoc: req.invalid.params, code environment_only). The
// effective settings it makes with the other two documents are validated
// against the app's latest bundle when one exists (domain.ValidateSettings),
// else as a shape (domain.ValidateSettingsShape), so settings and the first
// bundle can land in either order. A domain.Redacted value is the editor's
// round trip of a credential it was shown redacted and keeps what the
// stored document of the kind has there. Version fencing is the store's
// (conflict.stale_version); UpdatedAt is stamped here from the clock and
// UpdatedBy is the caller's subject.
type PutAppSettings struct {
	Coord catalog.Store
	Clock domain.Clock
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone): what a document's keys are
	// checked against.
	Settings *domain.SettingsWalk
	// ModelAPIs lists the model APIs the node has a provider for, as for
	// CreateSession. Nil: domain.BuiltinModelAPIs.
	ModelAPIs func() []string
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
}

// Do runs the use case and returns the effective settings, the stored
// document and the warnings.
func (u PutAppSettings) Do(ctx context.Context, cmd PutAppSettingsCmd) (PutAppSettingsResult, error) {
	// a document may land before the app's first release: it names the app
	if err := domain.CheckAppName(cmd.App); err != nil {
		return PutAppSettingsResult{}, err
	}
	if _, err := catalog.ParseSettingsKind(string(cmd.Kind)); err != nil {
		return PutAppSettingsResult{}, err
	}
	doc, err := checkSettingsDoc(u.Settings, cmd.Kind, cmd.Doc, modelAPIs(u.ModelAPIs))
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	// The editor's round trip of a read shows a literal credential as
	// domain.Redacted; a put of that back means "keep what is stored
	// there" (docs/tasks.md §8a), so resolve it before validation sees it.
	var old json.RawMessage
	if d, err := u.Coord.GetAppSettingsDoc(ctx, cmd.App, cmd.Kind); err == nil {
		old = d.Doc
	} else if !domain.HasCode(err, "not_found") {
		return PutAppSettingsResult{}, err
	}
	if doc, err = catalog.ResolveRedactedDoc(doc, old); err != nil {
		return PutAppSettingsResult{}, err
	}

	others, err := u.otherDocs(ctx, cmd.App, cmd.Kind)
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	effective, err := catalog.EffectiveSettings(cmd.App, append(others, catalog.SettingsDoc{App: cmd.App, Kind: cmd.Kind, Doc: doc}))
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	manifest, found, err := u.latestManifest(ctx, cmd.App)
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	var warnings []domain.Detail
	if found {
		if err := validateSettings(u.Settings, effective, manifest, modelAPIs(u.ModelAPIs)); err != nil {
			return PutAppSettingsResult{}, err
		}
		prompts, lerr := u.Coord.ListPrompts(ctx, cmd.App)
		if lerr != nil && !domain.HasCode(lerr, "not_found") {
			return PutAppSettingsResult{}, lerr
		}
		warnings = catalog.RequirementWarnings(catalog.RequirementsOf(u.Settings, manifest, effective, prompts, capabilitiesOf(u.Capabilities)))
		warnings = append(warnings, catalog.ReasoningWarnings(manifest, effective, u.Efforts)...)
	} else if err := validateShape(u.Settings, effective, modelAPIs(u.ModelAPIs)); err != nil {
		return PutAppSettingsResult{}, err
	}

	stored, err := u.Coord.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: cmd.App, Kind: cmd.Kind, Doc: doc, Version: cmd.Version,
		UpdatedAt: u.Clock.Now(), UpdatedBy: domain.IdentityFrom(ctx).Subject})
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	// the effective settings as stored, from what was read and written: no
	// read after the write, so a retry of a failed call never writes twice
	live, err := catalog.EffectiveSettings(cmd.App, append(others, stored))
	if err != nil {
		return PutAppSettingsResult{}, err
	}
	return PutAppSettingsResult{AppSettings: live, Doc: stored, Warnings: warnings}, nil
}

// otherDocs is the app's stored documents of every kind but kind.
func (u PutAppSettings) otherDocs(ctx context.Context, app string, kind catalog.SettingsKind) ([]catalog.SettingsDoc, error) {
	var docs []catalog.SettingsDoc
	for _, k := range catalog.SettingsKinds() {
		if k == kind {
			continue
		}
		d, err := u.Coord.GetAppSettingsDoc(ctx, app, k)
		switch {
		case err == nil:
			docs = append(docs, d)
		case !domain.HasCode(err, "not_found"):
			return nil, err
		}
	}
	return docs, nil
}

// checkSettingsDoc is a document as it is stored (catalog.NormalizeSettingsDoc),
// checked as written: a shape on its own (domain.ValidateSettingsDocShape)
// and no key whose scopes the kind may not carry
// (catalog.CheckSettingsDocScopes: for the defaults, nothing whose scopes
// leave out app, environment_only; CheckDefaultsDoc). The build use case checks a deploy's defaults
// the same way.
func checkSettingsDoc(w *domain.SettingsWalk, kind catalog.SettingsKind, raw json.RawMessage, apis []string) (json.RawMessage, error) {
	doc, err := catalog.NormalizeSettingsDoc(raw)
	if err != nil {
		return nil, err
	}
	// every kind carries only the keys whose scopes it may
	// (catalog.CheckSettingsDocScopes asks SettingsWalk.KeyPolicy)
	if err := catalog.CheckSettingsDocScopes(w, kind, doc); err != nil {
		return nil, err
	}
	var part domain.AppSettings
	if err := json.Unmarshal(doc, &part); err != nil {
		return nil, domain.Invalid("the settings document does not decode as settings", domain.FieldDetail(string(kind), "format.json", err.Error()))
	}
	if err := withSections(domain.ValidateSettingsDocShape(part, apis...), componentDetails(w, part)); err != nil {
		return nil, err
	}
	return doc, nil
}

// latestManifest parses the manifest of the release the app's latest
// label runs (its revision's); found is false when the app has no label
// or bundle yet.
func (u PutAppSettings) latestManifest(ctx context.Context, app string) (domain.Manifest, bool, error) {
	release, found, err := latestRelease(ctx, u.Coord, app)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return domain.Manifest{}, false, nil
		}
		return domain.Manifest{}, false, err
	}
	if !found {
		return domain.Manifest{}, false, nil
	}
	_, bundle, err := releaseBuild(ctx, u.Coord, app, release)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return domain.Manifest{}, false, nil
		}
		return domain.Manifest{}, false, err
	}
	manifest, err := domain.ParseManifest(bundle.Manifest)
	if err != nil {
		return domain.Manifest{}, false, err
	}
	return manifest, true, nil
}

// GetAppSettings reads an app's effective settings: its three documents
// merged. Only operators (the route table's operators) may see them: var
// values are prompts and the role map is policy.
type GetAppSettings struct {
	Coord catalog.Store
}

// Do runs the query. The model credentials come back redacted: a literal
// api_key or header value the operator typed is never shown again
// (domain.Redacted); a reference ("${NAME}" or "secret:<ref>") is not a
// secret and comes back verbatim (docs/tasks.md §8a).
func (u GetAppSettings) Do(ctx context.Context, app string) (domain.AppSettings, error) {
	s, err := u.Coord.GetAppSettings(ctx, app)
	if err != nil {
		return domain.AppSettings{}, err
	}
	return domain.RedactSettings(s), nil
}

// GetAppSettingsDoc reads one of an app's settings documents, its
// credentials redacted as GetAppSettings redacts them
// (catalog.RedactSettingsDoc). Operators only, as GetAppSettings.
type GetAppSettingsDoc struct {
	Coord catalog.Store
}

// Do runs the query; not_found.app_settings when the app has no document
// of the kind.
func (u GetAppSettingsDoc) Do(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	if _, err := catalog.ParseSettingsKind(string(kind)); err != nil {
		return catalog.SettingsDoc{}, err
	}
	d, err := u.Coord.GetAppSettingsDoc(ctx, app, kind)
	if err != nil {
		return catalog.SettingsDoc{}, err
	}
	d.Doc = catalog.RedactSettingsDoc(d.Doc)
	return d, nil
}

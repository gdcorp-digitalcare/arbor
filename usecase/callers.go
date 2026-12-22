package usecase

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Callers resolves a request's caller (domain.Caller) against the scope it
// touches, once, at the edge (docs/2026-10-04-design-access.md §2 "One caller"): the
// route table asks it the coarse question before the handler runs, and the
// use cases ask it the fine ones. A test calling use cases in-process
// resolves its callers here too. The identity is the one in ctx: a
// delegated one (domain.Delegated, the edge's delegation authenticator) is
// the person's, and resolves as the person.
type Callers struct {
	Coord domain.Sessions
	// Apps is the catalog, for an app-scoped module route: the latest
	// release's declaration of the module.
	Apps    catalog.Store
	Catalog domain.ModuleCatalog
}

// Session is the caller in ctx resolved against the session: a participant
// when its subject is a present participant (with its role's pinned
// grants). not_found.session when there is no such session; auth.forbidden
// when the caller's token is bound to another partition (the partition
// claim, domain.Identity.StandsIn), before any finer check: a session
// outside the claim is neither joined nor read nor posted to.
func (u Callers) Session(ctx context.Context, sessionID string) (domain.Caller, error) {
	s, err := u.Coord.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Caller{}, err
	}
	return u.sessionCaller(ctx, s)
}

// SessionIn is Session for a request that names the session under its app
// (every route under /v1/apps/{app}/sessions/{id}): a session of another
// app is not_found.session, exactly as one that does not exist (never a
// hint that it exists elsewhere, never auth.forbidden), decided before the
// partition claim is asked.
func (u Callers) SessionIn(ctx context.Context, app, sessionID string) (domain.Caller, error) {
	s, err := u.Coord.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Caller{}, err
	}
	if s.App != app {
		return domain.Caller{}, domain.NotFound("session", sessionID)
	}
	return u.sessionCaller(ctx, s)
}

func (u Callers) sessionCaller(ctx context.Context, s domain.Session) (domain.Caller, error) {
	id := domain.IdentityFrom(ctx)
	if err := id.StandsIn(s.Partition); err != nil {
		return domain.Caller{}, err
	}
	c := domain.SessionCaller(id, s)
	// settings are frozen by app version: the admission is the one the
	// session was opened with, from its pinned definition (no catalog read)
	c.AnonymousOK = domain.ParamsOf(s).Anonymous
	return c, nil
}

// App is the caller in ctx at an app: no session, no standing. An app of
// "" is no app (the caller itself).
func (u Callers) App(ctx context.Context, app string) (domain.Caller, error) {
	c := domain.AppCaller(domain.IdentityFrom(ctx), app)
	var err error
	c.AnonymousOK, err = u.anonymousOK(ctx, c.Identity, app)
	return c, err
}

// anonymousOK is whether anonymous callers are supported at an app (a route that names only the app, not a session: a session keeps the admission it was opened with, Session): its
// latest revision's settings admit them (revisionAdmitsAnonymous). Only an
// anonymous caller asks (everyone else's answer is never read); no app is
// no condition; an app with no release, or a node with no catalog, admits
// no one.
func (u Callers) anonymousOK(ctx context.Context, id domain.Identity, app string) (bool, error) {
	if !id.IsAnonymous() || app == "" {
		return true, nil
	}
	if u.Apps == nil {
		return false, nil
	}
	rev, ok, err := labeledRevision(ctx, u.Apps, app, catalog.LabelLatest)
	if domain.HasCode(err, "not_found") || err == nil && !ok {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return revisionAdmitsAnonymous(ctx, u.Apps, app, rev)
}

// Ingress is the caller in ctx at an app's ingress, the routes that open
// (or post into) a session through it: App's caller, with anonymous callers
// supported when a revision the ingress's target yields admits them
// (ingressAdmitsAnonymous), since a session opened there runs that
// revision, not the latest label's. An ingress the app does not have reads
// as App does: the use case answers its not_found.
func (u Callers) Ingress(ctx context.Context, app, ingress string) (domain.Caller, error) {
	c := domain.AppCaller(domain.IdentityFrom(ctx), app)
	if !c.Identity.IsAnonymous() || app == "" || u.Apps == nil {
		var err error
		c.AnonymousOK, err = u.anonymousOK(ctx, c.Identity, app)
		return c, err
	}
	ok, found, err := ingressAdmitsAnonymous(ctx, u.Apps, app, ingress)
	if err != nil {
		return domain.Caller{}, err
	}
	if !found {
		c.AnonymousOK, err = u.anonymousOK(ctx, c.Identity, app)
		return c, err
	}
	c.AnonymousOK = ok
	return c, nil
}

// ingressAdmitsAnonymous is whether a revision the app's ingress name can
// yield (its target's revisions and labels, the labels as they resolve
// now; any member of a split) admits anonymous callers; found is false when
// the app has no such ingress.
func ingressAdmitsAnonymous(ctx context.Context, cat admissionCatalog, app, name string) (ok, found bool, err error) {
	in, err := cat.GetIngress(ctx, app, name)
	if domain.HasCode(err, "not_found") {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	for _, ref := range in.Targets() {
		var rev catalog.Revision
		var has bool
		if ref.Label != "" {
			rev, has, err = labeledRevision(ctx, cat, app, ref.Label)
		} else {
			rev, err = cat.GetRevision(ctx, app, ref.Revision)
			has = err == nil
		}
		if domain.HasCode(err, "not_found") || err == nil && !has {
			continue
		}
		if err != nil {
			return false, true, err
		}
		admits, err := revisionAdmitsAnonymous(ctx, cat, app, rev)
		if err != nil {
			return false, true, err
		}
		if admits {
			return true, true, nil
		}
	}
	return false, true, nil
}

// admissionCatalog is what the anonymous admission reads of the catalog:
// an ingress, the labels and revisions it names, and the release and build
// a revision runs.
type admissionCatalog interface {
	catalog.Labels
	catalog.Ingresses
	catalog.Revisions
	catalog.Releases
	catalog.Builds
}

// revisionAdmitsAnonymous is whether rev's settings (the ones a session it
// runs is opened under; a revision with none runs on
// catalog.DefaultSettings, which admits employees only) admit the anonymous
// audience to a role an exposed root's gate admits
// (domain.AppSettings.AdmitsAnonymous; docs/model.md §4 "Anonymous
// callers").
func revisionAdmitsAnonymous(ctx context.Context, cat admissionCatalog, app string, rev catalog.Revision) (bool, error) {
	if !rev.HasSettings() {
		return false, nil // DefaultSettings admits employees only
	}
	m, err := releaseManifest(ctx, cat, app, rev.ReleaseVersion)
	if err != nil {
		return false, err
	}
	return rev.Settings.AdmitsAnonymous(m), nil
}

// Partition is the caller in ctx at an app's partition: a participant by its
// standing there (the newest session of the partition where it is a
// present participant) with the latest release's grants for its role.
func (u Callers) Partition(ctx context.Context, app, partition string) (domain.Caller, error) {
	if !domain.ValidPartition(partition) {
		return domain.Caller{}, domain.Invalid("this route needs a partition", domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	if u.Apps == nil {
		return domain.Caller{}, domain.NotFound("app", app)
	}
	m, _, err := u.latest(ctx, app, "")
	if err != nil {
		return domain.Caller{}, err
	}
	c, err := u.standing(ctx, app, partition, m)
	if err != nil {
		return domain.Caller{}, err
	}
	c.AnonymousOK, err = u.anonymousOK(ctx, c.Identity, app)
	return c, err
}

// standing is the caller's standing in the partition; a caller bound to
// another partition has none and is refused (domain.Identity.StandsIn).
func (u Callers) standing(ctx context.Context, app, partition string, m domain.Manifest) (domain.Caller, error) {
	id := domain.IdentityFrom(ctx)
	if err := id.StandsIn(partition); err != nil {
		return domain.Caller{}, err
	}
	scope := domain.Scope{App: app, Partition: partition}
	if id.IsAnonymous() || id.Subject == "" {
		return domain.NewCaller(id, scope, nil, nil, nil), nil
	}
	found, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Partition: partition, Participant: id.Subject, Limit: 1})
	if err != nil {
		return domain.Caller{}, err
	}
	if len(found) > 0 {
		if p, ok := domain.PresentParticipant(found[0], id.Subject); ok {
			return domain.NewCaller(id, scope, nil, &p, m.ModuleGrants()[p.Role]), nil
		}
	}
	return domain.NewCaller(id, scope, nil, nil, nil), nil
}

// ModuleRequest is what a module route names: the app and the module, and
// the scope it needs (domain.ModuleNeeds*) with the session or the
// partition the request gave.
type ModuleRequest struct {
	App       string
	Module    string
	Needs     string
	Session   string // ?session=
	Partition string // ?partition=
}

// Resolve resolves a module route's caller and scope before the module
// runs (docs/2026-10-04-design-resource.md §1 "Routes"): the edge never hands a module
// a credential. The session scope is a session of the app and the caller
// resolved against it (Session); the partition scope is the caller's
// standing in the partition with the latest release's grants; the app
// scope has no participant. The app must use the module (not_found.module
// otherwise), and the declaration is the session's pinned one, or the
// latest release's accepted one; the operator scope is the app scope of a
// module that is the operator's (always on, never declared: no
// declaration). It decides nothing about the route's
// action: the edge asks the caller that.
func (u Callers) Resolve(ctx context.Context, q ModuleRequest) (domain.ModuleAccess, error) {
	out := domain.ModuleAccess{Module: q.Module, Scope: domain.Scope{App: q.App}}
	needs := q.Needs
	if needs == domain.ModuleNeedsAny {
		switch {
		case q.Session != "":
			needs = domain.ModuleNeedsSession
		case q.Partition != "":
			needs = domain.ModuleNeedsPartition
		default:
			needs = domain.ModuleNeedsApp
		}
	}
	switch needs {
	case domain.ModuleNeedsSession:
		if q.Session == "" {
			return domain.ModuleAccess{}, domain.Invalid("this route needs a session", domain.FieldDetail("session", "required", "?session=<id>"))
		}
		c, err := u.SessionIn(ctx, q.App, q.Session)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		decl, ok := domain.ParamsOf(*c.Session).Uses[q.Module]
		if !ok {
			return domain.ModuleAccess{}, domain.NotFound("module", q.Module)
		}
		out.Scope, out.Declared, out.Caller = c.Scope, decl, c
	case domain.ModuleNeedsPartition:
		if !domain.ValidPartition(q.Partition) {
			return domain.ModuleAccess{}, domain.Invalid("this route needs a partition", domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
		}
		m, decl, err := u.latest(ctx, q.App, q.Module)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		c, err := u.standing(ctx, q.App, q.Partition, m)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		if c.AnonymousOK, err = u.anonymousOK(ctx, c.Identity, q.App); err != nil {
			return domain.ModuleAccess{}, err
		}
		out.Scope, out.Declared, out.Caller = c.Scope, decl, c
	case "", domain.ModuleNeedsApp:
		_, decl, err := u.latest(ctx, q.App, q.Module)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		if err := u.appPlace(ctx, q); err != nil {
			return domain.ModuleAccess{}, err
		}
		c, err := u.App(ctx, q.App)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		out.Declared, out.Caller = decl, c
	case domain.ModuleNeedsOperator:
		// the operator's module (evals): always on, so nothing declared to
		// resolve, only an app the node has (its latest release)
		if _, _, err := u.latest(ctx, q.App, ""); err != nil {
			return domain.ModuleAccess{}, err
		}
		if err := u.appPlace(ctx, q); err != nil {
			return domain.ModuleAccess{}, err
		}
		c, err := u.App(ctx, q.App)
		if err != nil {
			return domain.ModuleAccess{}, err
		}
		out.Caller = c
	default:
		return domain.ModuleAccess{}, domain.Internal("module route needs an unknown scope", fmt.Errorf("%q", q.Needs))
	}
	return out, nil
}

// appPlace is the partition claim at an app-scoped module route, where the
// module picks the place itself (?session=, ?partition=: the memory
// module's /notes): a caller bound to a partition names a session in it or
// the partition, and naming neither is the app, which is outside the claim
// (domain.Identity.StandsIn). A caller without a claim passes as before.
func (u Callers) appPlace(ctx context.Context, q ModuleRequest) error {
	id := domain.IdentityFrom(ctx)
	if id.Partition == "" {
		return nil
	}
	if q.Session != "" {
		s, err := u.Coord.GetSession(ctx, q.Session)
		if err != nil {
			return err
		}
		if s.App != q.App {
			// another app's session is none of this app's, before the claim
			return domain.NotFound("session", q.Session)
		}
		if err := id.StandsIn(s.Partition); err != nil {
			return err
		}
		if q.Partition == "" {
			return nil
		}
	}
	return id.StandsIn(q.Partition)
}

// latest is the app's latest release's manifest and the declaration of
// module it carries, as the node accepts it ("" names no module: the
// manifest alone).
func (u Callers) latest(ctx context.Context, app, module string) (domain.Manifest, json.RawMessage, error) {
	release, ok, err := latestRelease(ctx, u.Apps, app)
	if err != nil {
		return domain.Manifest{}, nil, err
	}
	if !ok {
		return domain.Manifest{}, nil, domain.NotFound("app", app)
	}
	_, b, err := releaseBuild(ctx, u.Apps, app, release)
	if err != nil {
		return domain.Manifest{}, nil, err
	}
	m, err := domain.ParseManifest(b.Manifest)
	if err != nil {
		return domain.Manifest{}, nil, err
	}
	if module == "" {
		return m, nil, nil
	}
	raw, ok := m.Uses[module]
	if !ok {
		return domain.Manifest{}, nil, domain.NotFound("module", module)
	}
	accepted, err := acceptUses(u.Catalog, domain.Manifest{Uses: map[string]json.RawMessage{module: raw}})
	if err != nil {
		return domain.Manifest{}, nil, err
	}
	return m, accepted[module], nil
}

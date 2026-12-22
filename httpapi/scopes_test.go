package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The routeTable is the one place access is declared (docs/2026-10-04-design-access.md
// §2 "The route table says who may call"): every route declares one of
// operators only (with the operator scope), a participant with a named action
// (with the coarse scope), anyone holding a coarse scope, a module's own
// action, or public; this table pins every route's declaration so a change
// there is deliberate, and a route with none fails (here, and New panics).
// There is no split in notional role between an app creator and a bundle
// creator (docs/tasks.md §3): bundles:publish and settings:write are the
// same admin role seen from two angles, and admin:write is their union.
func TestRouteAccess(t *testing.T) {
	const (
		read, write, create   = domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsCreate
		adminRead, adminWrite = domain.ScopeAdminRead, domain.ScopeAdminWrite
		publish, settings     = domain.ScopeBundlesPublish, domain.ScopeSettingsWrite
	)
	want := map[string]string{
		"sessions.open":               "anyone " + create,
		"a2a.card":                    "public",
		"a2a.rpc":                     "anyone " + read,
		"roots.instances.open":        "anyone " + write,
		"sessions.create":             "operators " + create + " narrows",
		"sessions.find":               "operators " + adminRead + " narrows; ?mine: anyone " + read,
		"sessions.get":                "participant " + read + " session.read",
		"sessions.terminate":          "participant " + write + " session.terminate",
		"sessions.purge":              "operators " + adminWrite,
		"sessions.operator_terminate": "operators " + adminWrite,
		"sessions.clock_advance":      "operators " + adminWrite,
		"sessions.archive":            "operators " + adminWrite,
		"sessions.archive_file":       "operators " + adminRead,
		"sessions.outbound":           "operators " + adminRead,
		"sessions.streams":            "operators " + adminRead,
		"agent.unpark":                "operators " + adminWrite,
		"agent.inbox":                 "operators " + adminWrite,
		"caps.set":                    "operators " + adminWrite,
		"costs.read":                  "participant " + read + " ledger.read",
		"view.session.overview":       "participant " + read + " session.read",
		"view.session.actor":          "participant " + read + " session.read",
		"view.session.topology":       "participant " + read + " session.read",
		"ledger.read":                 "participant " + read + " ledger.read",
		"view.session.ledger":         "participant " + read + " ledger.read",
		"view.session.step":           "participant " + read + " ledger.read",
		"view.session.activity":       "participant " + read + " ledger.read",
		"view.session.chat":           "participant " + read + " ledger.read",
		"view.session.diagnostics":    "participant " + read + " ledger.read",
		"view.session.trace":          "participant " + read + " ledger.read",
		"view.session.quality":        "participant " + read + " ledger.read",
		"logs.read":                   "participant " + read + " ledger.read",
		"outbox.read":                 "participant " + read + " session.read",
		"session.fork":                "operators " + domain.ScopeSessionsReadAll,
		"sessions.import":             "operators " + domain.ScopeSessionsReadAll,
		"session.replay_next":         "operators " + domain.ScopeSessionsReadAll,
		"sessions.compare":            "operators " + adminRead,
		"participants.list":           "participant " + read + " session.read",
		"participants.join":           "anyone " + write,
		"participants.leave":          "anyone " + write,
		"participants.identify":       "anyone " + write,
		"messages.post":               "participant " + write + " session.post",
		"messages.get":                "participant " + read + " session.post",
		"roots.get":                   "participant " + read + " session.read",
		"roots.post":                  "participant " + write + " session.post",
		"roots.tail":                  "participant " + read + " session.tail",
		"call.answer":                 "participant " + write + " session.post",
		"calls.list":                  "participant " + read + " session.read session.post",
		"artifacts.put":               "participant " + write + " session.upload",
		"artifacts.get":               "participant " + read + " session.read",
		"exchange.get":                "participant " + read + " ledger.read",
		"exchange.http.get":           "participant " + read + " ledger.read",
		"module.get":                  "module " + read,
		"module.post":                 "module " + write,
		"module.put":                  "module " + write,
		"module.patch":                "module " + write,
		"module.delete":               "module " + write,
		"events.tail":                 "participant " + read + " session.tail",
		"labels.list":                 "operators " + adminRead,
		"labels.put":                  "operators " + publish,
		"labels.delete":               "operators " + publish,
		"ingress.list":                "operators " + adminRead,
		"ingress.get":                 "operators " + adminRead,
		"ingress.log":                 "operators " + adminRead,
		"builds.list":                 "operators " + adminRead,
		"releases.list":               "operators " + adminRead,
		"releases.get":                "operators " + adminRead,
		"releases.source":             "operators " + adminRead,
		"releases.diff":               "operators " + adminRead,
		"revisions.publish":           "operators " + publish,
		"revisions.list":              "operators " + adminRead,
		"revisions.get":               "operators " + adminRead,
		"releases.manifest":           "operators " + adminRead,
		"settings.put_environment":    "operators " + settings,
		"settings.put_overrides":      "operators " + settings,
		"settings.get_doc":            "operators " + adminRead,
		"draft.get":                   "operators " + adminRead,
		"draft.stage":                 "operators " + settings,
		"draft.patch":                 "operators " + settings,
		"draft.discard":               "operators " + settings,
		"draft.review":                "operators " + adminRead,
		"draft.publish":               "operators " + settings,
		"settings.get":                "operators " + adminRead,
		"settings.schema":             "operators " + adminRead,
		"settings.json_schema":        "operators " + adminRead,
		"reference.configuration":     "operators " + adminRead,
		"sheet.get":                   "operators " + adminRead,
		"sheet.markdown":              "operators " + adminRead,
		"partitions.list":             "operators " + adminRead + " narrows",
		"schedules.list":              "operators " + adminRead,
		"schedules.pause":             "operators " + settings,
		"schedules.resume":            "operators " + settings,
		"partitions.post":             "anyone " + create,
		"partitions.get":              "anyone " + read,
		"prompts.list":                "operators " + adminRead,
		"prompts.get":                 "operators " + adminRead,
		"prompts.put":                 "operators " + settings,
		"prompts.tag":                 "operators " + settings,
		"prompts.untag":               "operators " + settings,
		"prompts.usage":               "operators " + adminRead,
		"apps.list":                   "operators " + adminRead,
		"nodes.list":                  "operators " + adminRead,
		"nodes.events":                "operators " + adminRead,
		"config.read":                 "operators " + adminRead,
		"config.put":                  "operators " + settings,
		"config.delete":               "operators " + settings,
		"build.run":                   "operators " + adminRead + "; body.publish|body.release: operators " + publish,
		"sdk.types":                   "operators " + adminRead,
		"traces.query":                "operators " + adminRead + " narrows",
		"metrics.read":                "operators " + adminRead,
		"metrics.series":              "operators " + adminRead,
		"views.list":                  "operators " + adminRead,
		"views.read":                  "operators " + adminRead,
		"views.home":                  "operators " + adminRead,
		"views.apps":                  "operators " + adminRead,
		"views.nodes":                 "operators " + adminRead,
		"views.spend":                 "operators " + adminRead,
		"views.settings":              "operators " + adminRead,
		"views.attention":             "operators " + adminRead,
		"view.app.overview":           "operators " + adminRead,
		"view.app.sessions":           "operators " + adminRead + " narrows",
		"view.app.deployments":        "operators " + adminRead,
		"view.app.spend":              "operators " + adminRead,
		"view.revisions":              "operators " + adminRead,
		"view.compare":                "operators " + adminRead,
		"view.settings":               "operators " + adminRead,
		"view.configuration":          "operators " + adminRead,
		"view.module":                 "operators " + adminRead,
		"view.module.hub":             "operators " + adminRead,
		"view.drift":                  "operators " + adminRead,
		"view.capabilities":           "operators " + adminRead,
		"view.releases":               "operators " + adminRead,
		"view.release_tree":           "operators " + adminRead,
		"view.release_diff":           "operators " + adminRead,
		"stats.app":                   "operators " + adminRead,
		"stats.fleet":                 "operators " + adminRead,
		"price.put":                   "operators " + adminWrite,
		"price.get":                   "operators " + adminRead,
		"providers.list":              "operators " + adminRead,
		"providers.get":               "operators " + adminRead,
		"providers.put":               "operators " + settings,
		"providers.delete":            "operators " + settings,
		"providers.refresh":           "operators " + settings,
		"providers.models":            "operators " + adminRead,
		"participants.erase":          "operators " + adminWrite,
		"connections.authorize":       "anyone " + write,
		"connections.list":            "anyone " + read,
		"connections.declared":        "anyone " + read,
		"connections.revoke":          "anyone " + write,
		"connections.callback":        "public",
		"recipes.list":                "operators " + adminRead,
		"recipes.get":                 "operators " + adminRead,
		"recipes.put":                 "operators " + adminWrite,
		"recipes.delete":              "operators " + adminWrite,
		"recipes.register":            "operators " + adminWrite,
		"secrets.list":                "operators " + adminWrite,
		"secrets.get":                 "operators " + adminWrite,
		"secrets.put":                 "operators " + adminWrite,
		"secrets.rotate":              "operators " + adminWrite,
		"secrets.delete":              "operators " + adminWrite,
		"me.get":                      "anyone " + read,
		"dev.tokens.mint":             "operators " + adminWrite, // and a --dev node's only (the use case)
		"identities.list":             "operators " + adminRead,
		"partitions.erase":            "operators " + adminWrite,
		"check.run":                   "operators " + adminRead,
		"hosts.bootstrap":             "operators " + adminRead, // the hash alone, never the secret
		"check.residue":               "operators " + adminRead, // a POST that only reads: its ids do not fit a query string
		"identities.invite":           "operators " + domain.ScopeIdentitiesWrite,
		"identities.revoke":           "operators " + domain.ScopeIdentitiesWrite,
		"identities.reissue":          "operators " + domain.ScopeIdentitiesWrite,
		"registry.ping":               "anyone " + domain.ScopePackagesRead,
		"registry.packument":          "anyone " + domain.ScopePackagesRead,
		"registry.tarball":            "anyone " + domain.ScopePackagesRead,
		"auth.redeem":                 "public", // the code is the credential
		"capabilities.get":            "public", // names features, nothing more
	}
	seen := map[string]bool{}
	for _, r := range httpapi.Routes() {
		seen[r.Name] = true
		assert.NotEmpty(t, r.Access.Class, "route %q declares no access", r.Name)
		exp, ok := want[r.Name]
		if !assert.True(t, ok, "route %q is not covered by this table; add it", r.Name) {
			continue
		}
		assert.Equal(t, exp, r.Access.String(), "route %q", r.Name)
	}
	for name := range want {
		assert.True(t, seen[name], "route %q in this table no longer exists", name)
	}
}

// A route a participant reaches is closed to a caller the session grants
// nothing, before any use case runs; a route an operator reaches is closed
// to a participant; build.run's publish needs bundles:publish, decided by the
// declaration before the handler reads the body.
func TestTheRouteTableClosesWhatItDeclares(t *testing.T) {
	e := newEnv(t)
	e.deps.Callers = usecase.Callers{Coord: e.coord} // an unknown session is not found
	e.seedSession(t, "s1", domain.Grant{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "alice"}, Actions: []domain.Action{domain.ActionRead}})
	reached := 0
	e.deps.GetSession = getFn(func(context.Context, string) (usecase.GetSessionResult, error) {
		reached++
		return usecase.GetSessionResult{Session: domain.Session{ID: "s1"}}, nil
	})
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		reached++
		return usecase.BuildResult{OK: true}, nil
	})
	h := e.handler()
	alice := bearer(e.token(t, "alice", domain.AudienceCustomer, domain.ScopeSessionsRead))
	bob := bearer(e.token(t, "bob", domain.AudienceCustomer, domain.ScopeSessionsRead))
	rec := do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, alice)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	decodeErr(t, do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bob), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodPost, "/v1/apps/demo/sessions/s1/agents/a1/messages", map[string]any{"payload": map[string]any{}}, alice), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/apps/demo/sessions/s1/ledger", nil, alice), http.StatusForbidden)
	decodeErr(t, do(t, h, http.MethodGet, "/v1/apps/demo/sessions/nope", nil, alice), http.StatusNotFound)
	assert.Equal(t, 1, reached, "only alice's read reached a use case")

	dev := bearer(e.token(t, "dev", domain.AudienceEmployee, domain.ScopeAdminRead))
	body := map[string]any{"entry": "app.ts", "files": map[string]string{"app.ts": "x"}}
	rec = do(t, h, http.MethodPost, "/v1/admin/build", body, dev)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body["publish"] = true
	decodeErr(t, do(t, h, http.MethodPost, "/v1/admin/build", body, dev), http.StatusForbidden)
	assert.Equal(t, 2, reached)
}

// GET /v1/me: the caller's own identity, so the UI can show or hide
// affordances by scope. sessions:read is required; the scopes come back
// exactly as the token (and any authorizer) resolved them.
func TestGetMe(t *testing.T) {
	e := newEnv(t)
	tok := e.token(t, "alice", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSettingsWrite)

	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, bearer(tok))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, "alice", body["subject"])
	assert.Equal(t, "employee", body["audience"])
	assert.ElementsMatch(t, []any{"sessions:read", "settings:write"}, body["scopes"])

	// sessions:read is required (anonymous callers hold it by default, so
	// strip that to see the check).
	e.deps.AnonymousScopes = []string{}
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/me", nil), http.StatusUnauthorized)
}

// The open audience set (model.md §4): a deployment that names dm its
// operator audience (--operator-audiences dm) gives a dm token the
// operator scopes, and /v1/me shows them; an employee that is no operator
// there shows none of them.
func TestGetMeShowsTheConfiguredOperatorScopes(t *testing.T) {
	e := newEnv(t)
	tbl, err := auth.NewScopeTable([]domain.Audience{"dm"}, map[domain.Audience][]string{"player": {domain.ScopeSessionsRead}})
	require.NoError(t, err)
	e.deps.Authorizer = tbl
	scopesOf := func(sub string, aud domain.Audience) []any {
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, bearer(e.token(t, sub, aud)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := decode(t, rec)
		assert.Equal(t, string(aud), body["audience"])
		return body["scopes"].([]any)
	}
	assert.ElementsMatch(t, []any{"sessions:create", "sessions:read", "sessions:write", "packages:read", "sessions:read_all", "admin:read"}, scopesOf("dana", "dm"))
	assert.ElementsMatch(t, []any{"sessions:read"}, scopesOf("sam", "player"))
	assert.ElementsMatch(t, []any{"sessions:create", "sessions:read", "sessions:write", "packages:read", "admin:read"}, scopesOf("eve", domain.AudienceEmployee),
		"employee keeps its default row; not an operator audience here, so no sessions:read_all")
}

// A developer token (bundles:publish) can publish a build but is 403 on a
// settings put; an operator token (settings:write) is the reverse. Neither
// crosses into the other's territory, and each still reads admin:read
// routes.
func TestDeveloperAndOperatorTokensAreDisjoint(t *testing.T) {
	e := newEnv(t)
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		return usecase.BuildResult{OK: true, Published: &usecase.PublishedBundle{App: "care", Version: "1.0.0", Label: "latest"}}, nil
	})
	e.deps.PutAppSettings = putSettingsFn(func(_ context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
		return usecase.PutAppSettingsResult{AppSettings: domain.AppSettings{App: cmd.App}}, nil
	})

	developer := e.token(t, "dev", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeBundlesPublish, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite)
	operator := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite)

	// The developer can build-and-publish...
	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"},"publish":true}`, bearer(developer))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// ...but not put settings.
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles":{"user":["customer"]}}`, bearer(developer)), http.StatusForbidden)

	// The operator can put settings...
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles":{"user":["customer"]}}`, bearer(operator))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// ...but a build with publish:true is 403 for them.
	decodeErr(t, do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"},"publish":true}`, bearer(operator)), http.StatusForbidden)
	// A build without publishing needs only admin:read, which both hold.
	rec = do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"}}`, bearer(operator))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Neither scope lets the other move a label.
	e.deps.PutLabel = putLabelFn(func(_ context.Context, c usecase.PutLabelCmd) (catalog.Label, error) {
		return catalog.Label{App: c.App, Label: c.Label, Revision: c.Revision}, nil
	})
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/latest", nil, bearer(developer))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	decodeErr(t, do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/latest", nil, bearer(operator)), http.StatusForbidden)
}

// admin:write is the union: a token holding only admin:write passes every
// admin:read/bundles:publish/settings:write check, but it is not a session
// scope substitute (sessions:* stays its own axis).
func TestAdminWriteIsTheUnion(t *testing.T) {
	e := newEnv(t)
	e.deps.Build = buildFn(func(context.Context, usecase.BuildCmd) (usecase.BuildResult, error) {
		return usecase.BuildResult{OK: true}, nil
	})
	e.deps.PutAppSettings = putSettingsFn(func(_ context.Context, cmd usecase.PutAppSettingsCmd) (usecase.PutAppSettingsResult, error) {
		return usecase.PutAppSettingsResult{AppSettings: domain.AppSettings{App: cmd.App}}, nil
	})
	e.deps.PutLabel = putLabelFn(func(_ context.Context, c usecase.PutLabelCmd) (catalog.Label, error) {
		return catalog.Label{App: c.App, Label: c.Label, Revision: c.Revision}, nil
	})
	admin := e.token(t, "root", domain.AudienceService, domain.ScopeAdminWrite)

	rec := do(t, e.handler(), http.MethodPost, "/v1/admin/build", `{"entry":"app.ts","files":{"app.ts":"x"},"publish":true}`, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/settings/overrides", `{"roles":{"user":["customer"]}}`, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = do(t, e.handler(), http.MethodPut, "/v1/admin/apps/care/revisions/1/labels/latest", nil, bearer(admin))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// It does not grant session scopes.
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/apps/demo/sessions/s1", nil, bearer(admin)), http.StatusForbidden)
}

// A route says who may call it, or the edge does not build: no class, a
// participant route with no action, a scoped class with no scope, a public
// route with a scope.
func TestARouteWithoutADeclarationDoesNotBuild(t *testing.T) {
	for name, a := range map[string]httpapi.Access{
		"nothing":                      {},
		"a participant with no action": {Class: httpapi.Participants, Scope: domain.ScopeSessionsRead},
		"operators with no scope":      {Class: httpapi.Operators},
		"a public route scoped":        {Class: httpapi.Public, Scope: domain.ScopeSessionsRead},
		"a variant naming nothing":     {Class: httpapi.Operators, Scope: domain.ScopeAdminRead, When: &httpapi.When{Then: httpapi.Access{Class: httpapi.Anyone, Scope: domain.ScopeSessionsRead}}},
	} {
		assert.Error(t, httpapi.ValidAccess(a), name)
	}
	for _, r := range httpapi.Routes() {
		assert.NoError(t, httpapi.ValidAccess(r.Access), r.Name)
	}
}

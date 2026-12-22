package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// routedCare is care with three revisions: r2 (v1, careSettings), r3 (v2,
// the same settings), latest on r3; root "one" is exposed, "two" internal.
func routedCare(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.publishCare(t)
	s := careSettings()
	s.Roles["user"] = append(s.Roles["user"], domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)) // operators open sessions too
	e.putCare(t, s)                                                                                                                        // r2 over v1
	e.publishCareAgain(t)                                                                                                                  // v2, r3
	l, err := e.cat.GetLabel(context.Background(), "care", "latest")
	require.NoError(t, err)
	require.Equal(t, 3, l.Revision)
	return e
}

// ingress puts in on its app (in.App), as a publish of a draft writing it
// would: the store's own write, which the tests of the publish's checks
// reach through the draft instead.
func (e *env) ingress(t *testing.T, in catalog.Ingress) {
	t.Helper()
	in.UpdatedBy, in.UpdatedAt = "emp-1", e.clock.Now()
	require.NoError(t, e.cat.PutIngress(context.Background(), in))
}

// latest: the system's ingress follows the label latest, and the session
// is stamped with the ingress it came through, never a gateway.
func TestCreateSession_LatestIngress(t *testing.T) {
	e := routedCare(t)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Session.Revision)
	assert.Equal(t, "0.1.0-dev.2", res.Session.Release)
	_, gw := res.Session.Labels["arbor.gateway"]
	assert.False(t, gw, "no gateway is stamped")
	assert.Equal(t, res.Roots["one"], res.Session.EntryAgent, "naming no root: the first exposed")
	assert.Equal(t, catalog.IngressLatest, res.Session.Labels[domain.LabelIngress], "stamped with the ingress's name")

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{domain.LabelIngress: "prod"}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "arbor.ingress is Arbor's to stamp: %v", err)
}

// A label target reads its label now; a revision target is the number;
// each side runs its own release.
func TestCreateSession_LabelAndRevisionIngress(t *testing.T) {
	e := routedCare(t)
	_, err := usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 2})
	require.NoError(t, err)
	e.ingress(t, catalog.Ingress{App: "care", Name: "prod", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "stable"}})
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod"})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Session.Revision)
	assert.Equal(t, "0.1.0-dev.1", res.Session.Release)
	assert.Equal(t, "care:one:0.1.0-dev.1", mustAgent(t, e, res.Roots["one"]).DefinitionURN, "the definition is the release's")
	assert.Equal(t, "prod", res.Session.Labels[domain.LabelIngress])

	_, err = usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(employee), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: 3})
	require.NoError(t, err)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod"})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Session.Revision, "moving the label moves the traffic")

	e.ingress(t, catalog.Ingress{App: "care", Name: "prod", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 2}})
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod"})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Session.Revision)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "qa"})
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
}

// A split draws the caller's cohort over the cumulative weights; a share
// may name a label.
func TestCreateSession_SplitIngressDraws(t *testing.T) {
	e := routedCare(t)
	e.ingress(t, catalog.Ingress{App: "care", Name: "ramp", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: 2, Weight: 30}, {Label: "latest", Weight: 70}}}})
	for draw, want := range map[int]int{0: 2, 29: 2, 30: 3, 99: 3} {
		e.ramp = draw
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "ramp"})
		require.NoError(t, err)
		assert.Equal(t, want, res.Session.Revision, "draw %d", draw)
		assert.Equal(t, "ramp", res.Session.Labels[domain.LabelIngress])
	}
}

// A10, docs/2026-10-23-design-ingress.md §4 (the private ingress, which replaces the
// canary header): a private ingress refuses a caller who is not an
// operator or a service, auth.forbidden with the detail ingress (an
// anonymous caller, where the app admits anonymous callers, 403 too), and
// admits an operator or a service.
func TestAPrivateIngressRefusesAnUnprivilegedCaller(t *testing.T) {
	e := routedCare(t)
	e.ingress(t, catalog.Ingress{App: "care", Name: "canary", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 2}})
	for _, ctx := range []context.Context{as(customer), context.Background()} {
		_, err := e.create.Do(ctx, usecase.CreateSessionCmd{App: "care", Ingress: "canary"})
		require.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		require.Len(t, domain.As(err).Details, 1)
		assert.Equal(t, "ingress", domain.As(err).Details[0].Field)
		assert.Equal(t, "canary", domain.As(err).Details[0].Value)
	}
	for _, id := range []domain.Identity{employee, service} {
		res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "care", Ingress: "canary"})
		require.NoError(t, err)
		assert.Equal(t, 2, res.Session.Revision)
		assert.Equal(t, "canary", res.Session.Labels[domain.LabelIngress])
	}
}

// An operator or a service opens a session on an explicit revision at a
// root of it; anyone else is refused, told the ingress path (an
// anonymous caller, where the app admits anonymous callers, with 403 too);
// the explicit open names no ingress and is stamped with none.
func TestCreateSession_ExplicitRevision(t *testing.T) {
	e := routedCare(t)
	for _, id := range []domain.Identity{employee, service} {
		res, err := e.create.Do(as(id), usecase.CreateSessionCmd{App: "care", Revision: 2, Root: "one"})
		require.NoError(t, err)
		assert.Equal(t, 2, res.Session.Revision)
		assert.Equal(t, res.Roots["one"], res.Session.EntryAgent, "the root named")
		_, stamped := res.Session.Labels[domain.LabelIngress]
		assert.False(t, stamped, "the explicit open has no ingress")
	}
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Revision: 2, Root: "one"})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "/ingress/", "told the ingress path")
	_, err = e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", Revision: 2, Root: "one"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "care admits anonymous callers: 403, not 401: %v", err)

	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Revision: 2, Ingress: "latest", Root: "one"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "an ingress or a revision: %v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Revision: 9, Root: "one"})
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Revision: -1})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

// A session names the root it talks to: an exposed one opens; an internal
// one is refused the outside (auth.forbidden, detail root); a root no
// revision of the ingress has is conflict.ingress_root, and on the
// explicit open not_found.root.
func TestCreateSession_NamedRoots(t *testing.T) {
	e := routedCare(t)
	e.ingress(t, catalog.Ingress{App: "care", Name: "prod", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 2}})
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod", Root: "one"})
	require.NoError(t, err)
	assert.Equal(t, 2, res.Session.Revision)
	assert.Equal(t, res.Roots["one"], res.Session.EntryAgent)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod", Root: "two"})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "two is internal: %v", err)
	assert.Equal(t, "root", domain.As(err).Details[0].Field)

	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Root: "one"})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Session.Revision, "one through latest")
	assert.Equal(t, res.Roots["one"], res.Session.EntryAgent)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Root: "qa"})
	assert.True(t, domain.HasCode(err, usecase.CodeIngressRoot), "no revision of latest has qa: %v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Revision: 2, Root: "qa"})
	assert.True(t, domain.HasCode(err, "not_found.root"), "%v", err)
}

// An open naming no root talks to the first root the session declaration
// exposes (docs/2026-11-06-design-exposure.md D3), whether the ingress is named or
// latest by default.
func TestCreateSession_AnOpenNamingNoRootTakesTheFirstExposed(t *testing.T) {
	e := routedCare(t)
	for _, ingress := range []string{"", catalog.IngressLatest} {
		res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: ingress})
		require.NoError(t, err, "ingress %q", ingress)
		assert.Equal(t, res.Roots["one"], res.Session.EntryAgent)
	}
}

// A session of a bundle without settings (operators only): an operator
// opens it through latest at its one exposed root, or on the explicit
// open, and it carries no gateway.
func TestCreateSession_AnAppWithoutSettings(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, `{"app":"bare","roots":["solo"], "session": {"exposed": ["solo"]},"agents":{"solo":{"instructions":"hi"}}}`)
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "bare"})
	require.NoError(t, err)
	assert.Equal(t, catalog.IngressLatest, res.Session.Labels[domain.LabelIngress])

	res, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "bare", Revision: 1})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Session.Revision)
	_, stamped := res.Session.Labels["arbor.gateway"]
	assert.False(t, stamped)
	_, through := res.Session.Labels[domain.LabelIngress]
	assert.False(t, through, "the explicit open has no ingress")
	assert.Equal(t, res.Roots["solo"], res.Session.EntryAgent, "its only root is its entry")
}

// The explicit open (its own route, docs/2026-10-23-design-ingress.md §3.3) is an
// operator's or a service's, and names its revision: the use case decides
// both, in that order, so a caller who may not open explicitly is told so
// whatever its body says, and an operator who names no revision is told
// to name one (the route never falls back to an ingress).
func TestCreateSession_TheExplicitOpenDecidesWhoAndWhichRevision(t *testing.T) {
	e := routedCare(t)
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Explicit: true})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a customer, naming no revision: %v", err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Explicit: true, Revision: 3})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a customer, naming one: %v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Explicit: true})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "an operator naming no revision: %v", err)
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care", Explicit: true, Revision: 3})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Session.Revision)
}

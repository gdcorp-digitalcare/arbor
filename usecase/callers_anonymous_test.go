package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An app supports anonymous callers when its latest revision's settings
// admit the anonymous audience (docs/model.md §4 "Anonymous callers"): the
// resolved caller says so (AnonymousOK) for an anonymous identity at the
// app, and at a session of it by the admission the session was opened with
// (its pinned definition, never the app's latest settings); an app that has none, or a node with no
// catalog, supports none; a refusal is then 401 where it is not supported
// and 403 where it is.
func TestCallersResolveWhetherTheAppSupportsAnonymousCallers(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	callers := usecase.Callers{Coord: e.coord, Apps: e.cat}
	anon := as(domain.Anonymous())

	setAudiences := func(aud ...domain.Audience) {
		t.Helper()
		var admits []domain.Admit
		for _, a := range aud {
			admits = append(admits, domain.AdmitAudience(a))
		}
		_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": admits}}))
		require.NoError(t, err)
		_, err = usecase.PublishRevision{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PublishRevisionCmd{App: "care"})
		require.NoError(t, err)
	}
	status := func(c domain.Caller, err error) string {
		t.Helper()
		require.NoError(t, err)
		return domain.CodeOf(c.Refuse("no grant"))
	}

	setAudiences(domain.AudienceEmployee)
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.App(anon, "care")), "the app admits no anonymous callers")
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.App(anon, "no-such-app")), "an app with no release admits none")
	assert.Equal(t, domain.CodeForbidden, status(callers.App(as(service), "care")), "a signed-in caller is never told 401")
	c, err := callers.App(anon, "")
	assert.Equal(t, domain.CodeForbidden, status(c, err), "a route that names no app has no app to refuse")
	assert.Equal(t, domain.CodeUnauthenticated, status(usecase.Callers{Coord: e.coord}.App(anon, "care")), "no catalog admits none")

	setAudiences(domain.AudienceEmployee, domain.AudienceAnonymous)
	assert.Equal(t, domain.CodeForbidden, status(callers.App(anon, "care")), "anonymous callers are supported: a refusal is 403")
	assert.Equal(t, domain.CodeForbidden, status(callers.App(as(service), "care")))

	res, err := e.create.Do(anon, usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	sc, err := callers.Session(anon, res.Session.ID)
	assert.Equal(t, domain.CodeForbidden, status(sc, err), "at a session of an app that admits anonymous callers")

	// settings are frozen by app version: a session keeps the admission it
	// was opened with, read from its pinned definition (no catalog read)
	setAudiences(domain.AudienceEmployee)
	sc, err = callers.Session(anon, res.Session.ID)
	assert.Equal(t, domain.CodeForbidden, status(sc, err), "the app stopped admitting anonymous callers: the session open before keeps its admission")
	sc, err = usecase.Callers{Coord: e.coord}.Session(anon, res.Session.ID)
	assert.Equal(t, domain.CodeForbidden, status(sc, err), "no catalog is read for a session route")
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.App(anon, "care")), "a route that names only the app reads what the app runs now")
	_, err = e.create.Do(anon, usecase.CreateSessionCmd{App: "care"})
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "a new session is refused 401: %v", err)

	// and the other way: a session opened while the app did not admit them
	// stays unsupported after the app starts to
	opened, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	setAudiences(domain.AudienceEmployee, domain.AudienceAnonymous)
	sc, err = callers.Session(anon, opened.Session.ID)
	assert.Equal(t, domain.CodeUnauthenticated, status(sc, err), "a session opened without the admission keeps that too")
}

// At an app's ingress the anonymous admission is the ingress target's: a
// fixed revision's settings, any member of a split's, a label's as it
// resolves now; an ingress the app does not have reads as the app.
func TestCallersAtAnIngressReadTheTargetsAdmission(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	callers := usecase.Callers{Coord: e.coord, Apps: e.cat}
	anon := as(domain.Anonymous())
	publish := func(aud ...domain.Audience) int {
		t.Helper()
		var admits []domain.Admit
		for _, a := range aud {
			admits = append(admits, domain.AdmitAudience(a))
		}
		_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": admits}}))
		require.NoError(t, err)
		res, err := usecase.PublishRevision{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PublishRevisionCmd{App: "care"})
		require.NoError(t, err)
		return res.Revision.Number
	}
	status := func(c domain.Caller, err error) string {
		t.Helper()
		require.NoError(t, err)
		return domain.CodeOf(c.Refuse("no grant"))
	}
	open := publish(domain.AudienceEmployee, domain.AudienceAnonymous)
	closed := publish(domain.AudienceEmployee)
	e.ingress(t, catalog.Ingress{App: "care", Name: "open", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: open}})
	e.ingress(t, catalog.Ingress{App: "care", Name: "half", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: closed, Weight: 90}, {Revision: open, Weight: 10}}}})
	e.ingress(t, catalog.Ingress{App: "care", Name: "shut", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: closed}})

	assert.Equal(t, domain.CodeUnauthenticated, status(callers.App(anon, "care")), "latest admits none")
	assert.Equal(t, domain.CodeForbidden, status(callers.Ingress(anon, "care", "open")), "the ingress's revision admits them")
	assert.Equal(t, domain.CodeForbidden, status(callers.Ingress(anon, "care", "half")), "a member of the split admits them")
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.Ingress(anon, "care", "shut")))
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.Ingress(anon, "care", "latest")), "the label as it resolves now")
	assert.Equal(t, domain.CodeUnauthenticated, status(callers.Ingress(anon, "care", "nope")), "no such ingress: the app's answer")
	assert.Equal(t, domain.CodeForbidden, status(callers.Ingress(as(service), "care", "shut")), "a signed-in caller is never told 401")
}

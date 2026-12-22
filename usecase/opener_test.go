package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A repeated open is answered only to its opener (docs/model.md §7.1, K-65):
// the session an external id names is handed back, with its roots and, to an
// anonymous caller, a fresh session token, only when the caller is the one
// the first open recorded as the creator (domain.Session.OpenedBy); an
// operator reads it as it reads any session, with no token; anyone else is
// told the id is taken (conflict.duplicate) and nothing of the session.

const openerID = "0123456789abcdef0123456789abcdef"

func openAs(e *env, id domain.Identity, external string) (usecase.CreateSessionResult, error) {
	return e.create.Do(as(id), usecase.CreateSessionCmd{App: "care", ExternalID: external, Params: json.RawMessage(`{"greeting":true}`)})
}

// refusedAsTaken asserts a refused repeat: conflict.duplicate, nothing of the
// session in the answer or the error, no token minted.
func refusedAsTaken(t *testing.T, e *env, first usecase.CreateSessionResult, got usecase.CreateSessionResult, err error, minted int) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, domain.CodeDuplicate, domain.CodeOf(err), "%v", err)
	assert.Empty(t, got.Token)
	assert.Empty(t, got.Session.ID)
	assert.Empty(t, got.Session.Participants)
	assert.Empty(t, got.Roots)
	assert.Empty(t, got.Instances)
	body, mErr := json.Marshal(domain.As(err))
	require.NoError(t, mErr)
	assert.NotContains(t, string(body), first.Session.ID, "the error names no session")
	for _, id := range first.Roots {
		assert.NotContains(t, string(body), id, "nor its roots")
	}
	assert.NotContains(t, err.Error(), first.Session.ID)
	assert.Len(t, e.tokens.minted, minted, "no token minted")
	assert.Len(t, sessionsOf(t, e, "care"), 1, "nothing opened")
}

func sessionsOf(t *testing.T, e *env, app string) []domain.Session {
	t.Helper()
	found, err := e.coord.FindSessions(t.Context(), domain.SessionFilter{App: app})
	require.NoError(t, err)
	return found
}

func TestCreateSession_AnonymousRepeatsItsOwnOpenAndGetsTheToken(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	first, err := openAs(e, domain.Anonymous(), openerID)
	require.NoError(t, err)
	again, err := openAs(e, domain.Anonymous(), openerID)
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.Equal(t, first.Roots, again.Roots)
	assert.Equal(t, "tok-"+first.Session.ID, again.Token)
}

func TestCreateSession_AnonymousIsRefusedAnIdentifiedCreatorsSession(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	first, err := openAs(e, customer, openerID)
	require.NoError(t, err)
	got, err := openAs(e, domain.Anonymous(), openerID)
	refusedAsTaken(t, e, first, got, err, 0)
}

func TestCreateSession_IdentifiedIsRefusedAnotherSubjectsSession(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	first, err := openAs(e, customer, "ticket-77")
	require.NoError(t, err)
	got, err := openAs(e, stranger, "ticket-77")
	refusedAsTaken(t, e, first, got, err, 0)

	// an anonymous creator's session is not an identified caller's either
	anonFirst, err := openAs(e, domain.Anonymous(), openerID)
	require.NoError(t, err)
	got, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", ExternalID: openerID, Params: json.RawMessage(`{"greeting":true}`)})
	require.Error(t, err)
	assert.Equal(t, domain.CodeDuplicate, domain.CodeOf(err))
	assert.Empty(t, got.Session.ID)
	assert.NotContains(t, err.Error(), anonFirst.Session.ID)
}

func TestCreateSession_IdentifiedRepeatsItsOwnOpen(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	first, err := openAs(e, customer, "ticket-77")
	require.NoError(t, err)
	again, err := openAs(e, customer, "ticket-77")
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.Empty(t, again.Token, "an identified caller is handed no token")
}

// The creator record keeps the person, not the service that acted for them:
// the open of service S for person P is repeated by S for P, and by P; S for
// another person is another caller.
func TestCreateSession_ADelegatedOpenAndItsRepeat(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	forCustomer := domain.Delegated(customer, service)
	first, err := openAs(e, forCustomer, "ticket-77")
	require.NoError(t, err)

	again, err := openAs(e, forCustomer, "ticket-77")
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, again.Session.ID)

	own, err := openAs(e, customer, "ticket-77")
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, own.Session.ID, "the person the session was opened for repeats it")

	got, err := openAs(e, domain.Delegated(stranger, service), "ticket-77")
	refusedAsTaken(t, e, first, got, err, 0)
}

func openRPG(e *env, id domain.Identity, external string) (usecase.CreateSessionResult, error) {
	return e.create.Do(as(id), usecase.CreateSessionCmd{App: "rpg", ExternalID: external, Params: json.RawMessage(`{"campaign": "emberfall"}`)})
}

func TestCreateSession_AServiceRepeatsItsOwnOpenAndNoOtherService(t *testing.T) {
	e := newCampaignEnv(t, "")
	first, err := openRPG(e, service, "job-1")
	require.NoError(t, err)
	again, err := openRPG(e, service, "job-1")
	require.NoError(t, err)
	assert.Equal(t, first.Session.ID, again.Session.ID)

	// another service that holds sessions:read_all reads every session, and is
	// answered as an operator is: the session, no token (K-65)
	readsAll := domain.Identity{Subject: "svc-2", Audience: domain.AudienceService, Scopes: serviceScopes}
	got, err := openRPG(e, readsAll, "job-1")
	require.NoError(t, err)
	assert.True(t, got.Existing)
	assert.Equal(t, first.Session.ID, got.Session.ID)
	assert.Empty(t, got.Token)
	assert.Empty(t, e.tokens.minted)

	// one without that scope is another caller
	without := domain.Identity{Subject: "svc-3", Audience: domain.AudienceService, Scopes: []string{domain.ScopeSessionsCreate}}
	got, err = openRPG(e, without, "job-1")
	require.Error(t, err)
	assert.Equal(t, domain.CodeDuplicate, domain.CodeOf(err), "%v", err)
	assert.Empty(t, got.Session.ID)
	assert.Empty(t, got.Token)
	assert.Empty(t, got.Roots)
	assert.Empty(t, got.Session.Participants)
	body, mErr := json.Marshal(domain.As(err))
	require.NoError(t, mErr)
	assert.NotContains(t, string(body), first.Session.ID)
	assert.Len(t, sessionsOfApp(t, e), 1)
}

// A call a service makes for a person is judged as the person
// (domain.Delegated: the person's own identity, audience and scopes, with the
// service only in Actor): the service's sessions:read_all does not reach "S
// for P", which is refused the session another person opened though S alone
// is answered it.
func TestCreateSession_ADelegatedCallIsJudgedAsThePersonNotTheServiceReadingAll(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	sam := domain.Identity{Subject: "sam", Audience: "player", Scopes: customer.Scopes}
	first, err := e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", ExternalID: "ticket-77"})
	require.NoError(t, err)
	got, err := e.create.Do(as(domain.Delegated(sam, service)), usecase.CreateSessionCmd{App: "rpg", ExternalID: "ticket-77"})
	require.Error(t, err)
	assert.Equal(t, domain.CodeDuplicate, domain.CodeOf(err), "%v", err)
	assert.Empty(t, got.Session.ID)
	s, gerr := e.coord.GetSession(t.Context(), first.Session.ID)
	require.NoError(t, gerr)
	assert.True(t, domain.AppCaller(service, "rpg").SeesExternalID(s))
	assert.False(t, domain.AppCaller(domain.Delegated(sam, service), "rpg").SeesExternalID(s), "S for P reads as P")
}

func TestCreateSession_AnOperatorIsAnsweredWithNoToken(t *testing.T) {
	e := newCampaignEnv(t, "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	first, err := e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", ExternalID: "ticket-77"})
	require.NoError(t, err)
	got, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", ExternalID: "ticket-77"})
	require.NoError(t, err)
	assert.True(t, got.Existing)
	assert.Equal(t, first.Session.ID, got.Session.ID)
	assert.Empty(t, got.Token)
	assert.Empty(t, e.tokens.minted)
}

// The external id is served to the session's opener and to operators only
// (domain.Caller.SeesExternalID): a participant who joined later reads the
// session without it, on the session read, its views and a listing.
func TestSessionReads_TheExternalIDIsTheOpenersAndTheOperators(t *testing.T) {
	r := newRPG(t)
	opened, err := r.create.Do(as(customer), usecase.CreateSessionCmd{App: "rpg", ExternalID: "ticket-77"})
	require.NoError(t, err)
	sid := opened.Session.ID
	_, err = call(as(stranger), r.join.Coord, sid, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)

	getAs := func(who domain.Identity) domain.Session {
		c, err := usecase.Callers{Coord: r.coord}.Session(as(who), sid)
		require.NoError(t, err)
		res, err := r.get.Do(as(who), c)
		require.NoError(t, err)
		return res.Session
	}
	assert.Equal(t, "ticket-77", getAs(customer).ExternalID, "its opener")
	assert.Equal(t, "ticket-77", getAs(employee).ExternalID, "an operator")
	assert.Empty(t, getAs(stranger).ExternalID, "a participant who joined later")

	uc := usecase.FindSessions{Coord: r.coord}
	listed := func(who domain.Identity) string {
		rows, err := uc.List(as(who), usecase.FindSessionsQuery{Mine: true, SessionFilter: domain.SessionFilter{App: "rpg"}})
		require.NoError(t, err)
		for _, row := range rows {
			if row.Session.ID == sid {
				return row.Session.ExternalID
			}
		}
		t.Fatalf("session not listed for %s", who.Subject)
		return ""
	}
	assert.Equal(t, "ticket-77", listed(customer))
	assert.Empty(t, listed(stranger), "a listing a participant reaches")

	head := func(who domain.Identity) string {
		c, err := usecase.Callers{Coord: r.coord}.Session(as(who), sid)
		require.NoError(t, err)
		views := usecase.SessionViews{Get: r.get.Do, ReadLedger: usecase.ReadLedger{Coord: r.coord}.Do, Clock: r.clock}
		out, err := views.Overview(as(who), c)
		require.NoError(t, err)
		return out.Head.ExternalID
	}
	assert.Equal(t, "ticket-77", head(customer))
	assert.Empty(t, head(stranger), "the session overview's head")
}

// The prefixes the node derives its own external ids under are reserved: a
// caller's own never starts with one (req.invalid.params, field external_id,
// detail code reserved), so an id derived by the node is never a caller's.
func TestCreateSession_TheReservedPrefixesAreRefused(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	for _, id := range []string{"key:" + openerID, "a2a:" + openerID, "schedule:" + openerID} {
		_, err := openAs(e, customer, id)
		require.Error(t, err, id)
		assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), id)
		require.NotEmpty(t, domain.As(err).Details)
		d := domain.As(err).Details[0]
		assert.Equal(t, "external_id", d.Field)
		assert.Equal(t, "reserved", d.Code, id)
	}
	assert.Empty(t, sessionsOf(t, e, "care"))
}

// An anonymous caller's external id is the only thing that identifies them
// when their token has expired: at least 32 characters, never a business
// key. An identified caller keeps any id.
func TestCreateSession_AnAnonymousExternalIDHasAFloor(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	_, err := openAs(e, domain.Anonymous(), "ticket-77")
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	assert.Equal(t, "external_id", domain.As(err).Details[0].Field)
	assert.Empty(t, sessionsOf(t, e, "care"), "nothing opened")
	_, err = openAs(e, domain.Anonymous(), openerID[:31])
	require.Error(t, err)
	_, err = openAs(e, domain.Anonymous(), openerID)
	require.NoError(t, err)
	_, err = openAs(e, customer, "ticket-77")
	require.NoError(t, err, "an identified caller has no floor")
}

// The creator who later identifies (usecase.IdentifyParticipant) is the
// creator under the subject they signed in with: the anonymous external id no
// longer reaches the session, and the refusal names nothing of it.
func TestCreateSession_AnonymousIDStopsReachingASessionItsCreatorIdentified(t *testing.T) {
	e := newParticipantsEnv(t)
	cmd := usecase.CreateSessionCmd{App: "support", ExternalID: openerID}
	first, err := e.create.Do(as(domain.Anonymous()), cmd)
	require.NoError(t, err)
	sid := first.Session.ID
	again, err := e.create.Do(as(domain.Anonymous()), cmd)
	require.NoError(t, err)
	assert.True(t, again.Existing, "before it identifies, the id returns the creator")

	token := domain.Identity{Subject: domain.SessionTokenSubject(sid), Audience: domain.AudienceAnonymous}
	_, err = call(as(customer), e.identify.Coord, sid, "", e.identify.Do, usecase.IdentifyParticipantCmd{ParticipantID: "p1", Proof: &token})
	require.NoError(t, err)
	minted := len(e.tokens.minted)

	got, err := e.create.Do(as(domain.Anonymous()), cmd)
	require.Error(t, err)
	assert.Equal(t, domain.CodeDuplicate, domain.CodeOf(err), "%v", err)
	assert.Empty(t, got.Session.ID)
	assert.Empty(t, got.Token)
	assert.Empty(t, got.Roots)
	assert.Empty(t, got.Session.Participants)
	assert.Empty(t, got.Instances)
	body, mErr := json.Marshal(domain.As(err))
	require.NoError(t, mErr)
	assert.NotContains(t, string(body), sid)
	assert.Len(t, e.tokens.minted, minted, "no token minted")

	// the signed-in creator repeats it as themselves
	own, err := e.create.Do(as(customer), cmd)
	require.NoError(t, err)
	assert.Equal(t, sid, own.Session.ID)
}

package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func TestCreateSession_CustomerHappyPath(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{
		App:    "care",
		Params: json.RawMessage(`{"greeting":true}`),
		Labels: map[string]string{"correlation_id": "abc"},
	})
	require.NoError(t, err)
	res = e.everyRoot(t, res)

	s := res.Session
	assert.NotEmpty(t, s.ID)
	assert.Equal(t, "care", s.App)
	assert.Equal(t, "0.1.0-dev.1", s.Release, "version pinned at creation")
	assert.Equal(t, domain.SessionRunning, s.Status)
	assert.Equal(t, map[string]string{"correlation_id": "abc", domain.LabelIngress: "latest"}, s.Labels, "the caller's, and the ingress it came through")
	assert.JSONEq(t, `{"greeting":true}`, string(domain.ParamsOf(s).Inputs), "the caller's params are the inputs")
	assert.Equal(t, T0, s.CreatedAt)
	assert.Empty(t, res.Token, "authenticated creators get no minted token")
	assert.Empty(t, e.tokens.minted)

	// Grants derived at the open (the fixture's v1 grants have no home):
	// the creator reads and ends the session and talks to the entry; its
	// role the same, its voice on the exposed root its gate admits.
	oneRoot := res.Roots["one"]
	assert.Equal(t, []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
		{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: oneRoot},
		// the creator's grants again, for the implicit role the creator joined as
		{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "user"},
			Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
		{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "user"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: oneRoot},
	}, s.Grants)
	assert.Equal(t, []domain.Participant{{ID: "p1", Role: "user", Subject: "cust-1", Audience: domain.AudienceCustomer, JoinedAt: T0}}, s.Participants,
		"the creator is p1 in the implicit role")
	assert.True(t, holds(s, customer).Reaches(domain.ActionPost, domain.AgentByID(oneRoot)))
	assert.False(t, holds(s, employee).Reaches(domain.ActionRead, domain.AgentByID(oneRoot)), "no audience grant: an operator reads by its scope, not the session's grants")
	assert.False(t, holds(s, stranger).Reaches(domain.ActionRead, domain.AgentByID("")))

	// Both roots exist, initializing, with the right definition and lifetime.
	require.Len(t, res.Roots, 2)
	oneID, twoID := res.Roots["one"], res.Roots["two"]
	require.NotEmpty(t, oneID)
	require.NotEmpty(t, twoID)
	assert.NotEqual(t, oneID, twoID)
	assert.NotEqual(t, s.ID, oneID)

	one, err := e.coord.GetAgent(context.Background(), oneID)
	require.NoError(t, err)
	assert.Equal(t, s.ID, one.SessionID)
	assert.Equal(t, "one", one.Name, "a root carries its definition's name")
	assert.Empty(t, one.ParentID)
	assert.Equal(t, "care:one:0.1.0-dev.1", one.DefinitionURN)
	assert.Equal(t, domain.AgentInitializing, one.Status)
	assert.JSONEq(t, `{"greeted":false}`, string(one.State), "initial_state from the definition")
	assert.Equal(t, T0.Add(6*time.Hour), one.MaxLifetimeAt, "default lifetime")
	assert.Equal(t, T0, one.CreatedAt)
	assert.True(t, domain.IsExposed(one))

	two, err := e.coord.GetAgent(context.Background(), twoID)
	require.NoError(t, err)
	assert.Equal(t, "care:two:0.1.0-dev.1", two.DefinitionURN)
	assert.JSONEq(t, `{}`, string(two.State), "no initial_state means an empty object")
	assert.Equal(t, T0.Add(10*time.Minute), two.MaxLifetimeAt, "lifetime module honored")

	// Wiretap source rewritten from the agent name to the root's id.
	w, ok, err := domain.ModuleConfig[domain.WiretapConfig](two.Modules, domain.ModuleWiretap)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, oneID, w.Source)

	// One boot message per root, due now.
	for name, id := range res.Roots {
		due := e.dueFor(t, id)
		require.Len(t, due, 1, "root %s", name)
		assert.Equal(t, domain.KindBoot, due[0].Kind)
		assert.Equal(t, s.ID, due[0].SessionID)
		assert.Empty(t, due[0].FromAgent)
		assert.JSONEq(t, `{}`, string(due[0].Payload))
		assert.Equal(t, T0, due[0].DeliverAt)
	}

	// Everything is visible through the store.
	stored, err := e.coord.GetSession(context.Background(), s.ID)
	require.NoError(t, err)
	assert.Equal(t, s, stored)
	agents, err := e.coord.ListAgents(context.Background(), s.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2)
}

func TestCreateSession_AnonymousGetsSessionToken(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	res, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)

	assert.Equal(t, "tok-"+res.Session.ID, res.Token)
	assert.Equal(t, []string{res.Session.ID}, e.tokens.minted)
	assert.JSONEq(t, `{}`, string(domain.ParamsOf(res.Session).Inputs), "empty params stored as an empty object")

	subject := domain.SessionTokenSubject(res.Session.ID)
	assert.Equal(t, "session:"+res.Session.ID, subject)
	assert.Contains(t, res.Session.Grants, domain.Grant{
		Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: subject},
		Actions:   []domain.Action{domain.ActionRead, domain.ActionTerminate},
	})
	assert.Contains(t, res.Session.Grants, domain.Grant{
		Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: subject},
		Actions:   []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: res.Roots["one"],
	})
	holder := domain.Identity{Subject: subject, Audience: domain.AudienceAnonymous}
	assert.True(t, holds(res.Session, holder).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])))
	assert.False(t, holds(res.Session, domain.Anonymous()).Reaches(domain.ActionPost, domain.AgentByID(res.Roots["one"])),
		"a bare anonymous caller without the token has nothing")
}

func TestCreateSession_AudienceRules(t *testing.T) {
	e := newEnv(t)
	customersOnly := strings.Replace(manifestJSON, `"audiences": ["anonymous", "customer"]`, `"audiences": ["customer"]`, 1)
	e.publishManifest(t, customersOnly)

	_, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, domain.CodeUnauthenticated, domain.CodeOf(err), "anonymous on a non-anonymous app: 401")
	assert.Empty(t, e.tokens.minted, "no token minted for a rejected caller")

	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "wrong audience: 403")

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	assert.NoError(t, err)
}

func TestCreateSession_UnknownApp(t *testing.T) {
	e := newEnv(t)
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "nope"})
	assert.Equal(t, "not_found.app", domain.CodeOf(err))
}

func TestCreateSession_InvalidLabels(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"": "x"}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "empty key: %v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "labels", domain.As(err).Details[0].Field)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"k": ""}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "empty value: %v", err)
	assert.Equal(t, "labels.k", domain.As(err).Details[0].Field)

	// The global cap is defense in depth on top of the schema: declare
	// sixteen labels, then send sixteen and seventeen.
	e = newEnv(t)
	specs := make([]string, 0, 16)
	for i := 0; i < 16; i++ {
		specs = append(specs, `"k`+string(rune('a'+i))+`": {"type": "string"}`)
	}
	wide := strings.Replace(manifestJSON, `"labels": {`, `"labels": {`+strings.Join(specs, ",")+",", 1)
	e.publishManifest(t, wide)

	many := map[string]string{}
	for i := 0; i < 17; i++ {
		many["k"+string(rune('a'+i))] = "v"
	}
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: many})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "too many: %v", err)
	assert.Equal(t, "labels", domain.As(err).Details[0].Field)
	assert.Equal(t, "too_many", domain.As(err).Details[0].Code)

	sixteen := map[string]string{}
	for i := 0; i < 16; i++ {
		sixteen["k"+string(rune('a'+i))] = "v"
	}
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: sixteen})
	assert.NoError(t, err, "sixteen labels is the limit, not over it")
}

func TestCreateSession_ParamsMustBeObject(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	for _, bad := range []string{`[1,2]`, `"str"`, `42`, `null`, `{not json`} {
		_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(bad)})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "params %s: %v", bad, err)
		require.NotEmpty(t, domain.As(err).Details)
		assert.Equal(t, "inputs", domain.As(err).Details[0].Field)
	}
}

func TestCreateSession_WiretapOnNonRootIsInvalid(t *testing.T) {
	e := newEnv(t)
	// "helper" is defined but not a root, so ParseManifest accepts it while
	// CreateSession cannot resolve it to a root id.
	bad := strings.Replace(manifestJSON, `"wiretap": {"source": "one"}`, `"wiretap": {"source": "helper"}`, 1)
	e.publishManifest(t, bad)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "agents.two.modules.wiretap.source", domain.As(err).Details[0].Field)
}

// The pool (§10.1) is set at creation: pinned with the budget policy and
// translated into the session's caps on cost_micros.
func TestCreateSession_BudgetPool(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), BudgetMicros: 2500})
	require.NoError(t, err)
	ses, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 2500, domain.BudgetOf(ses).Pool(), "the pool is pinned with the policy")
	assert.Equal(t, domain.BudgetConfig{}.Caps(2500), ses.Caps, "and is the session's cost cap")
	assert.Equal(t, ses.Caps, res.Session.Caps)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), BudgetMicros: -1})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func TestCreateSession_WiretapBecomesABinding(t *testing.T) {
	ctx := context.Background()

	// Defaults: no inbound/outbound lists, descendants off.
	e := newEnv(t)
	res := e.createCare(t, customer)
	oneID, twoID := res.Roots["one"], res.Roots["two"]
	binds := bindingsTo(t, e.coord, res.Session.ID, twoID)
	require.Len(t, binds, 1, "two wiretaps one: one binding")
	b := binds[0]
	assert.NotEmpty(t, b.ID)
	assert.NotEqual(t, res.Session.ID, b.ID)
	assert.Equal(t, domain.BindingTarget{Actor: twoID}, b.Target)
	assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: oneID}, b.Source, "source resolved from the agent name to the root's id")
	assert.Equal(t, []string{"reply", string(domain.KindChildReport), domain.HeardType(string(domain.KindUserMsg)), domain.HeardType(string(domain.KindChildReport))}, b.Types,
		"default outbound kinds, and what the source heard of the default inbound kinds: a binding watches what the source emits")
	wOf := func(a domain.Agent) domain.WiretapConfig {
		w, _, err := domain.ModuleConfig[domain.WiretapConfig](a.Modules, domain.ModuleWiretap)
		require.NoError(t, err)
		return w
	}
	twoRow, err := e.coord.GetAgent(ctx, twoID)
	require.NoError(t, err)
	assert.Equal(t, []domain.MessageKind{domain.KindUserMsg, domain.KindChildReport}, wOf(twoRow).Inbound, "default inbound kinds")
	assert.EqualValues(t, 0, b.Position, "bound from the start of the session")
	assert.Equal(t, domain.MadeByDefinition, b.Made)
	assert.Empty(t, bindingsTo(t, e.coord, res.Session.ID, oneID), "the source holds no binding")
	_ = ctx

	// Explicit lists and descendants.
	e = newEnv(t)
	explicit := strings.Replace(manifestJSON, `"wiretap": {"source": "one"}`,
		`"wiretap": {"source": "one", "descendants": true, "inbound": ["user_msg"], "outbound": ["reply", "status"]}`, 1)
	e.publishManifest(t, explicit)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	binds = bindingsTo(t, e.coord, res.Session.ID, res.Roots["two"])
	require.Len(t, binds, 1)
	assert.True(t, binds[0].Source.Descendants)
	assert.Equal(t, []string{"reply", "status", domain.HeardType(string(domain.KindUserMsg))}, binds[0].Types, "the heard entries of its own inbound kinds alone")
	two, err := e.coord.GetAgent(ctx, res.Roots["two"])
	require.NoError(t, err)
	w, ok, err := domain.ModuleConfig[domain.WiretapConfig](two.Modules, domain.ModuleWiretap)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, res.Roots["one"], w.Source, "the row still carries the resolved source id")
	assert.True(t, w.Descendants)
	assert.Equal(t, []domain.MessageKind{domain.KindUserMsg}, w.Inbound)

	// Over a subtree the default inbound set includes the chatter between
	// the source's children (§7.3b).
	e = newEnv(t)
	subtree := strings.Replace(manifestJSON, `"wiretap": {"source": "one"}`, `"wiretap": {"source": "one", "descendants": true}`, 1)
	e.publishManifest(t, subtree)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	binds = bindingsTo(t, e.coord, res.Session.ID, res.Roots["two"])
	require.Len(t, binds, 1)
	twoRow, err = e.coord.GetAgent(ctx, res.Roots["two"])
	require.NoError(t, err)
	assert.Equal(t, []domain.MessageKind{domain.KindUserMsg, domain.KindChildReport, domain.KindPeerMsg}, wOf(twoRow).Inbound, "peer messages are tapped over a subtree")
}

// anonExternalID is the kind of external id an anonymous caller gives: random,
// at least 32 characters (usecase.AnonymousExternalIDFloor).
const anonExternalID = "7f3c9a1e-5b2d-4e8f-9a6c-1d2e3f4a5b6c"

// The caller's key makes create idempotent (§7.1): a repeat returns the
// session that exists, with its roots and a fresh token for an anonymous
// caller, and forks nothing.
func TestCreateSession_ExternalIDReturnsTheExisting(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	first, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", ExternalID: anonExternalID})
	require.NoError(t, err)
	assert.False(t, first.Existing)
	assert.Equal(t, anonExternalID, first.Session.ExternalID)

	again, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", ExternalID: anonExternalID})
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.Equal(t, first.Roots, again.Roots, "the same roots, by name")
	assert.Equal(t, "tok-"+first.Session.ID, again.Token, "an anonymous caller gets a token for the session again")
	assert.Equal(t, []string{first.Session.ID, first.Session.ID}, e.tokens.minted)

	sessions, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Len(t, sessions, 1, "nothing was forked")

	other, err := e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care", ExternalID: anonExternalID + "-2"})
	require.NoError(t, err)
	assert.NotEqual(t, first.Session.ID, other.Session.ID)
}

// A freshly published app has no settings record and a v2 manifest declares
// no audiences. It is still usable by the operators who published it: the
// defaults are employee-only, nothing exposed, no vars. Exposure to anyone
// else is a settings put, as before.
func TestCreateSession_NoSettingsDefaultsToEmployees(t *testing.T) {
	e := newEnv(t)
	noAudiences := strings.Replace(manifestJSON, `"audiences": ["anonymous", "customer"],`, ``, 1)
	require.NotEqual(t, manifestJSON, noAudiences)
	e.publishManifest(t, noAudiences)

	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, res.Session.Status)
	assert.True(t, holds(res.Session, employee).Reaches(domain.ActionRead, domain.AgentByID("")))
	assert.True(t, holds(res.Session, employee).Reaches(domain.ActionTerminate, domain.AgentByID("")))

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "customers need a settings record that admits them")
	_, err = e.create.Do(context.Background(), usecase.CreateSessionCmd{App: "care"})
	assert.Equal(t, domain.CodeUnauthenticated, domain.CodeOf(err))
}

// Only ForkSession writes params.fork (model.md §20): a caller's params
// carrying it would run the session's tools as a fork's.
func TestCreateSession_RefusesACallersForkKey(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"fork":{"from":"s0","at":1,"tools":"stubbed"}}`)})
	require.True(t, domain.HasCode(err, "req.invalid"), "v1 path: %v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "params.fork", domain.As(err).Details[0].Field)
	assert.Equal(t, "fork is set by ForkSession, not by a caller", domain.As(err).Details[0].Message)

	e = newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id":"c-42","fork":{"tools":"live"}}`)})
	require.True(t, domain.HasCode(err, "req.invalid"), "v2 path: %v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "params.fork", domain.As(err).Details[0].Field)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id":"c-42"}`)})
	require.NoError(t, err)
}

// K-63: an open retried with its key after the first session was archived
// is answered with that session (the row stays as the archive's index), not
// refused or made again.
func TestCreateSession_ExternalIDFindsAnArchivedSession(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.publishCare(t)

	first, err := e.create.Do(ctx, usecase.CreateSessionCmd{App: "care", ExternalID: anonExternalID})
	require.NoError(t, err)
	agents, err := e.coord.ListAgents(ctx, first.Session.ID)
	require.NoError(t, err)
	for _, a := range agents {
		if a.ParentID == "" {
			_, err = e.coord.KillSubtree(ctx, a.ID, e.clock.Now())
			require.NoError(t, err)
		}
	}
	snap, err := domain.SessionSnapshotOf(ctx, e.coord, domain.SnapshotQuery{SessionIDs: []string{first.Session.ID}})
	require.NoError(t, err)
	require.NoError(t, e.coord.ArchiveSession(ctx, first.Session.ID, domain.SessionArchive{Ref: "art", Size: 1, Head: snap.Head, At: e.clock.Now()}))

	again, err := e.create.Do(ctx, usecase.CreateSessionCmd{App: "care", ExternalID: anonExternalID})
	require.NoError(t, err, "the retry names the archived session")
	assert.True(t, again.Existing)
	assert.Equal(t, first.Session.ID, again.Session.ID)
	assert.Equal(t, domain.SessionArchived, again.Session.Status)
	assert.Empty(t, again.Roots, "its actors left the kernel's tables with the archive")
	assert.Equal(t, "tok-"+first.Session.ID, again.Token, "the key's holder is handed the token the archive's reads need")
	sessions, err := e.coord.FindSessions(ctx, domain.SessionFilter{App: "care", Status: domain.SessionArchived})
	require.NoError(t, err)
	assert.Len(t, sessions, 1, "nothing was made")
}

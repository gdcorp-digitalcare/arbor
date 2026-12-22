package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// as is id resolved against s, the way the edge resolves a session route's
// caller (usecase.Callers.Session) when no one acts for anyone.
func as(s domain.Session, id domain.Identity) domain.Caller { return domain.SessionCaller(id, s) }

// acting is real acting for person: the delegated identity the edge's
// delegation authenticator (or a test in process) builds, resolved
// against s (by is the person, posted_by the real caller).
func acting(s domain.Session, real, person domain.Identity) domain.Caller {
	return domain.SessionCaller(domain.Delegated(person, real), s)
}

// One caller, every rule (docs/2026-10-04-design-access.md §2): each kind of caller
// against each question the edge and the use cases ask it.
func TestTheCallerAnswersEveryRuleByKind(t *testing.T) {
	s := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "tale", Params: json.RawMessage(`{"may":{"player":["notes.read"],"scribe":["ledger.read"]}}`)},
		EntryAgent: "front",
		Labels:     map[string]string{"shift": "night"},
		Participants: []domain.Participant{
			{ID: "p1", Role: "player", Subject: "ana", Audience: "player"},
			{ID: "p2", Role: "player", Subject: "bo", Audience: "player"},
			{ID: "p3", Role: "scribe", Subject: "sam", Audience: "player"},
		},
		Grants: []domain.Grant{
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "player"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "front"},
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "player"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, Definition: "desk", Instance: domain.InstanceParticipant},
			{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "creator"}, Actions: []domain.Action{domain.ActionRead, domain.ActionTerminate}},
		},
	}
	operator := domain.Identity{Subject: "op", Audience: "staff", Scopes: []string{domain.ScopeSessionsReadAll}}
	service := domain.Identity{Subject: "house", Audience: domain.AudienceService}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	sam := domain.Identity{Subject: "sam", Audience: "player"}
	creator := domain.Identity{Subject: "creator", Audience: "customer"}
	stranger := domain.Identity{Subject: "zed", Audience: "customer"}
	anonOp := domain.Identity{Subject: "anonymous", Audience: domain.AudienceAnonymous, Scopes: []string{domain.ScopeSessionsReadAll}}

	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	front := domain.Agent{ID: "front", DefinitionURN: "tale:front:1", Modules: exposed}
	anasDesk := domain.Agent{ID: "d1", DefinitionURN: "tale:desk:1", InstanceKey: "p1", Path: "/d1", Modules: exposed}
	bosDesk := domain.Agent{ID: "d2", DefinitionURN: "tale:desk:1", InstanceKey: "p2", Path: "/d2", Modules: exposed}
	toBo := domain.HeldCall{CallID: "c", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p2"}}
	external := domain.HeldCall{CallID: "x", Reason: domain.HoldExternal}
	agentsBlob := domain.Artifact{CreatedBy: "front", Mime: "text/plain"}
	bosUpload := domain.Artifact{CreatedBy: "bo", Mime: "image/png"}

	type want struct {
		kind                                 domain.CallerKind
		ledger, read, post, terminate, grant bool
		frontPost, ownDesk, othersDesk       bool
		answerBo, answerExternal             bool
		agentsBlob, uploads, whisperToBo     bool
		module                               bool
		instanceErr                          bool
	}
	cases := []struct {
		name string
		c    domain.Caller
		want want
	}{
		// an operator and a service pass every coarse check and read every
		// actor; an operator's posting, tailing and ending are the
		// session's grants' (it holds none here), so an instance stays its
		// participant's; the service, the platform's machinery, reaches every
		// actor
		{"an operator", as(s, operator), want{kind: domain.CallerOperator, ledger: true, read: true, post: true, grant: true,
			answerBo: true, answerExternal: true, agentsBlob: true, uploads: true, whisperToBo: true, module: true, instanceErr: true}},
		{"a service", as(s, service), want{kind: domain.CallerService, ledger: true, read: true, post: true, terminate: true, grant: true,
			frontPost: true, ownDesk: true, othersDesk: true, answerBo: true, answerExternal: true, agentsBlob: true, uploads: true, whisperToBo: true, module: true, instanceErr: true}},
		{"a participant", as(s, ana), want{kind: domain.CallerParticipant, read: true, post: true,
			frontPost: true, ownDesk: true, uploads: true, module: true}},
		// a role granted ledger.read reads the journal (the ledger, logs,
		// exchanges, an actor's state), never another participant's
		// whispers: the outbox's floor holds for it
		{"a participant granted ledger.read", as(s, sam), want{kind: domain.CallerParticipant, ledger: true, read: true,
			agentsBlob: true, uploads: true, instanceErr: false}},
		{"an outsider with a grant", as(s, creator), want{kind: domain.CallerOutsider, read: true, terminate: true, uploads: true, instanceErr: true}},
		{"an outsider", as(s, stranger), want{kind: domain.CallerOutsider, instanceErr: true}},
		{"anonymous, whatever its scopes", as(s, anonOp), want{kind: domain.CallerOutsider, instanceErr: true}},
		{"a service delegated for a participant", acting(s, service, ana), want{kind: domain.CallerParticipant, read: true, post: true,
			frontPost: true, ownDesk: true, uploads: true, module: true}},
	}
	for _, tc := range cases {
		c, w := tc.c, tc.want
		assert.Equal(t, w.kind, c.Kind, "%s: kind", tc.name)
		assert.Equal(t, w.ledger, c.ReadsLedger(), "%s: reads the ledger", tc.name)
		assert.Equal(t, w.read, c.May(domain.ActionRead), "%s: may read", tc.name)
		assert.Equal(t, w.post, c.May(domain.ActionPost), "%s: may post somewhere", tc.name)
		assert.Equal(t, w.terminate, c.MayOnSession(domain.ActionTerminate), "%s: may terminate", tc.name)
		assert.Equal(t, w.grant, c.May(domain.ActionGrant), "%s: may grant", tc.name)
		assert.Equal(t, w.frontPost, c.Reaches(domain.ActionPost, front), "%s: reaches the front", tc.name)
		assert.Equal(t, w.ownDesk, c.Reaches(domain.ActionPost, anasDesk), "%s: reaches ana's desk", tc.name)
		assert.Equal(t, w.othersDesk, c.Reaches(domain.ActionPost, bosDesk), "%s: reaches bo's desk", tc.name)
		assert.Equal(t, w.answerBo, c.MayAnswer(toBo), "%s: answers bo's call", tc.name)
		assert.Equal(t, w.answerExternal, c.MayAnswer(external), "%s: answers an external call", tc.name)
		assert.Equal(t, w.agentsBlob, c.ReadsBlob(agentsBlob), "%s: reads an agent's blob", tc.name)
		assert.Equal(t, w.uploads, c.ReadsBlob(bosUpload), "%s: reads a participant's upload", tc.name)
		assert.Equal(t, w.whisperToBo, c.Admits(domain.ForParticipant("p2")), "%s: hears a whisper to bo", tc.name)
		assert.True(t, c.Admits(domain.ForAll), "%s: hears what is for all", tc.name)
		assert.False(t, c.Admits(domain.ForNone), "%s: hears nothing for no one", tc.name)
		assert.Equal(t, w.module, c.May("notes.read"), "%s: a module action its role is granted", tc.name)
		assert.False(t, c.May("notes.write") && !c.Privileged(), "%s: default closed", tc.name)
		_, err := c.InstanceKey(domain.InstanceParticipant)
		assert.Equal(t, w.instanceErr, err != nil, "%s: has an instance key", tc.name)
		key, err := c.InstanceKey("label:shift")
		require.NoError(t, err)
		assert.Equal(t, "night", key, "%s: a label-keyed root is anyone's", tc.name)
	}

	// The read filter: the forest a caller reaches; coach is internal (it
	// carries no http module: the session declaration does not expose it)
	agents := []domain.Agent{front, anasDesk, bosDesk, {ID: "d2c", ParentID: "d2", Path: "/d2/d2c"}, {ID: "coach", Path: "/coach"}, {ID: "cc", ParentID: "coach", Path: "/coach/cc"}}
	ids := func(as []domain.Agent) []string {
		var out []string
		for _, a := range as {
			out = append(out, a.ID)
		}
		return out
	}
	assert.Equal(t, []string{"front", "d1", "d2", "d2c", "coach", "cc"}, ids(as(s, operator).ReadFilter(agents).Forest(agents)), "an operator reads everything")
	assert.Equal(t, []string{"front", "d1"}, ids(as(s, ana).ReadFilter(agents).Forest(agents)),
		"a participant never sees another's instance or its subtree, nor an internal root or its subtree")
	assert.Equal(t, []string{"d1"}, ids(as(s, ana).ReadFilter(agents).Instances(agents)))
}

// Delegation is authentication's (docs/2026-10-04-design-access.md §4 "Decided" 2):
// the identity a service builds for a person resolves as that person, a
// participant when they hold a seat, and its posts carry the service as
// posted_by. Who may delegate is the authenticator's rule (auth.Delegate,
// auth/delegation_test.go); the caller knows nothing about it.
func TestADelegatedIdentityIsThePerson(t *testing.T) {
	s := tableSession()
	s.ID = "s1"
	svc := domain.Identity{Subject: "house", Audience: domain.AudienceService, Scopes: []string{domain.ScopeAdminWrite}}
	ada := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}

	c := as(s, ada)
	assert.Nil(t, c.Identity.Actor, "no delegation: the caller is themselves")
	assert.Equal(t, domain.Poster{Speaker: &domain.Speaker{Participant: "p2", Role: "player"}, By: "ada"}, c.Poster())

	c = acting(s, svc, ada)
	require.NotNil(t, c.Participant)
	assert.Equal(t, "p2", c.Participant.ID)
	assert.Equal(t, "ada", c.Identity.Subject)
	assert.Equal(t, domain.CallerParticipant, c.Kind, "judged as the person")
	assert.False(t, c.Privileged(), "the service's powers do not come along")
	require.NotNil(t, c.Identity.Actor)
	assert.Equal(t, domain.IdentityRef{Subject: "house", Audience: domain.AudienceService}, *c.Identity.Actor, "the actor is a principal: no scopes, attributes or extension")
	assert.Equal(t, domain.Poster{Speaker: &domain.Speaker{Participant: "p2", Role: "player"}, By: "ada", PostedBy: "house"}, c.Poster())
	assert.Equal(t, c.Identity, c.Against(s).Identity, "judged again, still the person with its actor")

	gone := acting(s, svc, domain.Identity{Subject: "cy", Audience: domain.AudienceCustomer})
	assert.Nil(t, gone.Participant, "a person who left holds no seat")
	assert.Equal(t, domain.CallerOutsider, gone.Kind)
}

// A park's and a retry's causes are the operator's (a provider's error
// body, a crash's text): a participant reads that the agent is unavailable
// and nothing more.
func TestAParticipantReadsNoParkOrRetryCause(t *testing.T) {
	s := tableSession()
	ada := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}
	op := domain.Identity{Subject: "op", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	p := domain.Park{Reason: "max_retries", Error: `provider 429: {"error":"quota for org-123 exceeded"}`, Step: 4}
	r := domain.PendingRetry{Attempt: 2, Reason: "provider_unavailable", Error: "upstream body", DueAt: p.At}
	assert.Equal(t, domain.Park{}, as(s, ada).ReadFilter(nil).Park(p))
	assert.Equal(t, domain.PendingRetry{DueAt: r.DueAt}, as(s, ada).ReadFilter(nil).Retry(r))
	assert.Equal(t, p, as(s, op).ReadFilter(nil).Park(p))
	assert.Equal(t, r, as(s, op).ReadFilter(nil).Retry(r))
}

// Who reaches an internal actor (docs/2026-11-06-design-exposure.md D3): Arbor's own
// machinery acting in process (a service identity that is Internal: the
// evals host, a schedule's firing) and, on a development node, an
// operator. A service arriving through the API (no Internal: what a token
// gives), a participant, an outsider and an operator on a production node
// do not, whatever they hold.
func TestTheCallerReachesAnInternalActor(t *testing.T) {
	s := domain.Session{ID: "s1", Definition: domain.Definition{App: "tale"},
		Participants: []domain.Participant{{ID: "p1", Role: "player", Subject: "ana", Audience: "player"}}}
	machinery := domain.ServiceIdentity("quality")
	schedule := domain.ScheduleIdentity("tale")
	backend := domain.Identity{Subject: "app-backend", Audience: domain.AudienceService, Scopes: domain.CoarseScopes()}
	operator := domain.Identity{Subject: "op", Audience: "staff", Scopes: []string{domain.ScopeSessionsReadAll}}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	for name, tc := range map[string]struct {
		id       domain.Identity
		dev, off bool
	}{
		"the quality host":      {machinery, true, true},
		"a schedule's firing":   {schedule, true, true},
		"an app's backend":      {backend, false, false},
		"an operator":           {operator, true, false},
		"a participant":         {ana, false, false},
		"a stranger":            {domain.Identity{Subject: "zed", Audience: "customer"}, false, false},
		"the anonymous creator": {domain.Anonymous(), false, false},
	} {
		c := domain.SessionCaller(tc.id, s)
		assert.Equal(t, tc.dev, c.ReachesInternal(true), "%s on a development node", name)
		assert.Equal(t, tc.off, c.ReachesInternal(false), "%s on a production node", name)
	}
	assert.True(t, machinery.Internal && schedule.Internal, "the in-process constructors mark Arbor's own machinery")
	assert.False(t, domain.NodeIdentity("tale", domain.NodePolicy{}).Internal, "arbor:node is the app's code: outside")
}

// Who manages the seats and ends the session without the configuration's
// grants (docs/2026-11-06-design-exposure.md D6): session.grant is the service's
// (the app's backend) and a role's may; session.terminate a role's may
// too. Post and tail stay the gate's: a may naming them grants nothing.
func TestSessionGrantAndTerminateAreARolesMay(t *testing.T) {
	s := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk"},
		Participants: []domain.Participant{{ID: "p1", Role: "staff", Subject: "gus", Audience: "employee"}, {ID: "p2", Role: "customer", Subject: "cy", Audience: "customer"}}}
	backend := domain.Identity{Subject: "app-backend", Audience: domain.AudienceService, Scopes: domain.CoarseScopes()}
	assert.True(t, domain.SessionCaller(backend, s).Holds(domain.ActionGrant), "the app's backend manages the seats")
	operator := domain.Identity{Subject: "op", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	assert.True(t, domain.SessionCaller(operator, s).Holds(domain.ActionGrant), "so does an operator (the console invites)")

	gus, cy := s.Participants[0], s.Participants[1]
	staff := domain.NewCaller(domain.Identity{Subject: "gus", Audience: "employee"}, domain.Scope{App: "desk", Session: "s1"}, &s, &gus, []string{"session.grant", "session.terminate", "session.post"})
	assert.True(t, staff.Holds(domain.ActionGrant))
	assert.True(t, staff.MayOnSession(domain.ActionTerminate), "the role's may ends the session")
	assert.False(t, staff.Reaches(domain.ActionPost, domain.AgentByID("front")), "post is the gate's, never a may")
	customer := domain.NewCaller(domain.Identity{Subject: "cy", Audience: "customer"}, domain.Scope{App: "desk", Session: "s1"}, &s, &cy, nil)
	assert.False(t, customer.Holds(domain.ActionGrant))
	assert.False(t, customer.MayOnSession(domain.ActionTerminate))
}

package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// participantManifest is a two-root manifest (front, copilot, both
// exposed) with the session declaration's roles (participants, "" none)
// and front's gate (agentRoles, "" none).
func participantManifest(participants, agentRoles string) json.RawMessage {
	return participantManifestWith(participants, agentRoles, `["front", "copilot"]`)
}

// participantManifestWith is participantManifest with the session
// declaration's exposed list (a JSON list).
func participantManifestWith(participants, agentRoles, exposed string) json.RawMessage {
	agent := `{"modules": {}}`
	if agentRoles != "" {
		agent = `{"modules": {}, "participants": ` + agentRoles + `}`
	}
	session := `{"exposed": ` + exposed + `}`
	if participants != "" {
		session = `{"roles": ` + participants + `, "exposed": ` + exposed + `}`
	}
	return json.RawMessage(`{"app": "care", "roots": ["front", "copilot"], "session": ` + session + `, "agents": {"front": ` + agent + `, "copilot": {"modules": {}}}}`)
}

func TestParseManifest_Participants(t *testing.T) {
	m, err := domain.ParseManifest(participantManifest(`{"customer": {"max": 1, "principal": true}, "staff": {"max": 3, "join": "invite"}}`, `["customer", "staff"]`))
	require.NoError(t, err)
	assert.Equal(t, "customer", m.PrincipalRole())
	assert.Equal(t, domain.ParticipantJoinInvite, m.Session.Roles["staff"].JoinMode())
	assert.Equal(t, domain.ParticipantJoinSelf, m.Session.Roles["customer"].JoinMode(), "join defaults to self")
	assert.Equal(t, []string{"customer", "staff"}, m.AdmittedRoles("front"))
	assert.Equal(t, []string{"customer"}, m.AdmittedRoles("copilot"), "a root with no participants admits the principal role")
	assert.Equal(t, []string{"front"}, m.RootsAdmitting("staff"))
	assert.Equal(t, []string{"front", "copilot"}, m.RootsAdmitting("customer"))

	// No section: one implicit role, user, max 1, principal, self.
	m, err = domain.ParseManifest(participantManifest("", ""))
	require.NoError(t, err)
	assert.Equal(t, domain.ImplicitParticipantRole, m.PrincipalRole())
	assert.Equal(t, map[string]domain.ParticipantRole{"user": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf}}, m.ParticipantRoles())
	assert.Equal(t, []string{"user"}, m.AdmittedRoles("front"))
	assert.Empty(t, m.Session.Roles, "the implicit role is derived, not written")
}

func TestParseManifest_ParticipantsInvalid(t *testing.T) {
	for _, tc := range []struct {
		name         string
		participants string
		agentRoles   string
		field, code  string
	}{
		{"role name", `{"Customer": {"max": 1, "principal": true}}`, "", "session.roles.Customer", "format.role"},
		{"role too long", `{"a234567890123456789012345678901234": {"max": 1, "principal": true}}`, "", "session.roles.a234567890123456789012345678901234", "format.role"},
		{"max", `{"customer": {"max": 0, "principal": true}}`, "", "session.roles.customer.max", "range"},
		{"no principal", `{"customer": {"max": 1}, "staff": {"max": 1}}`, "", "session.roles", "principal"},
		{"two principals", `{"customer": {"max": 1, "principal": true}, "staff": {"max": 1, "principal": true}}`, "", "session.roles", "principal"},
		{"join", `{"customer": {"max": 1, "principal": true, "join": "knock"}}`, "", "session.roles.customer.join", "enum"},
		{"agent names an undeclared role", `{"customer": {"max": 1, "principal": true}}`, `["staff"]`, "agents.front.participants[0]", "unknown_role"},
		{"agent names a role with none declared", "", `["staff"]`, "agents.front.participants[0]", "unknown_role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := domain.ParseManifest(participantManifest(tc.participants, tc.agentRoles))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "details: %v", codes)
		})
	}
	// an agent may name the implicit role
	_, err := domain.ParseManifest(participantManifest("", `["user"]`))
	require.NoError(t, err)
}

func TestNextParticipantID(t *testing.T) {
	assert.Equal(t, "p1", domain.NextParticipantID(nil))
	left := time.Now()
	assert.Equal(t, "p4", domain.NextParticipantID([]domain.Participant{{ID: "p1"}, {ID: "p3", LeftAt: &left}, {ID: "p2"}}),
		"one past the highest ever assigned, left or not")
}

func TestPlanJoin(t *testing.T) {
	t0 := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
	left := t0.Add(time.Minute)
	existing := []domain.Participant{
		{ID: "p1", Role: "customer", Subject: "c"},
		{ID: "p2", Role: "staff", Subject: "g1", LeftAt: &left},
		{ID: "p3", Role: "staff", Subject: "g2"},
	}
	p, err := domain.PlanJoin(existing, domain.Participant{Role: "staff", Subject: "g1"}, 2)
	require.NoError(t, err)
	assert.Equal(t, "p4", p.ID)
	_, err = domain.PlanJoin(existing, domain.Participant{Role: "staff", Subject: "g3"}, 1)
	assert.True(t, domain.HasCode(err, domain.CodeParticipantsFull), "got %v", err)
	_, err = domain.PlanJoin(existing, domain.Participant{Role: "staff", Subject: "c"}, 5)
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "got %v", err)
}

func TestSession_AllowsParticipants(t *testing.T) {
	t0 := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
	left := t0.Add(time.Minute)
	ses := domain.Session{
		ID: "s1",
		Participants: []domain.Participant{
			{ID: "p1", Role: "customer", Subject: "session:s1", Audience: domain.AudienceAnonymous},
			{ID: "p2", Role: "staff", Subject: "g1", Audience: domain.AudienceEmployee},
			{ID: "p3", Role: "staff", Subject: "g-gone", Audience: domain.AudienceEmployee, LeftAt: &left},
		},
		Grants: []domain.Grant{
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "customer"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "front"},
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "front"},
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}, Actions: []domain.Action{domain.ActionPost}, AgentID: "assist"},
			{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "service"}, Actions: []domain.Action{domain.ActionGrant}},
		},
	}
	customer := domain.Identity{Subject: "session:s1", Audience: domain.AudienceAnonymous}
	g1 := domain.Identity{Subject: "g1", Audience: domain.AudienceEmployee}
	gone := domain.Identity{Subject: "g-gone", Audience: domain.AudienceEmployee}
	stranger := domain.Identity{Subject: "x", Audience: domain.AudienceEmployee}
	svc := domain.Identity{Subject: "svc", Audience: domain.AudienceService}

	assert.True(t, as(ses, customer).Reaches(domain.ActionRead, domain.AgentByID("")), "every participant reads the session")
	assert.True(t, as(ses, customer).Reaches(domain.ActionRead, domain.AgentByID("assist")))
	assert.True(t, as(ses, customer).Reaches(domain.ActionPost, domain.AgentByID("front")))
	assert.False(t, as(ses, customer).Reaches(domain.ActionPost, domain.AgentByID("assist")), "a role's grants are scoped to its roots")
	assert.False(t, as(ses, customer).Reaches(domain.ActionTerminate, domain.AgentByID("")))
	assert.True(t, as(ses, g1).Reaches(domain.ActionPost, domain.AgentByID("assist")))
	assert.False(t, as(ses, g1).Reaches(domain.ActionTail, domain.AgentByID("assist")))
	assert.False(t, as(ses, gone).Reaches(domain.ActionRead, domain.AgentByID("")), "a participant who left holds nothing")
	assert.False(t, as(ses, gone).Reaches(domain.ActionPost, domain.AgentByID("front")))
	assert.False(t, as(ses, stranger).Reaches(domain.ActionPost, domain.AgentByID("front")), "a role grant reaches participants only, not the audience")
	assert.True(t, as(ses, svc).Reaches(domain.ActionGrant, domain.AgentByID("")), "the audience grants still apply")
	assert.False(t, domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}.Matches(g1), "a role principal never matches by identity alone")
}

// callerViewManifest is a two-role app: customer is the self-joined
// principal (max 1), staff is invite-only (max 1); the session pins staff's
// self-join to employee too, so both join conditions can be exercised.
func callerViewManifest(t *testing.T) domain.Manifest {
	t.Helper()
	m, err := domain.ParseManifest(json.RawMessage(`{
		"app": "care", "roots": ["front"], "session": {"roles": {
			"customer": {"max": 1, "principal": true},
			"staff": {"max": 1, "join": "invite"}
		}, "exposed": ["front"]}, "agents": {"front": {"modules": {}}}
	}`))
	require.NoError(t, err)
	return m
}

func callerViewSession(t *testing.T, participants []domain.Participant, grants []domain.Grant) domain.Session {
	t.Helper()
	params, err := json.Marshal(domain.SessionParams{Roles: map[string][]domain.Admit{
		"customer": []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}, "staff": []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)},
	}})
	require.NoError(t, err)
	return domain.Session{ID: "s1", EntryAgent: "front", Participants: participants, Grants: grants, Definition: domain.Definition{Params: params}}
}

func TestCallerViewOf_Participant(t *testing.T) {
	m := callerViewManifest(t)
	s := callerViewSession(t, []domain.Participant{{ID: "p1", Role: "customer", Subject: "cust-1", Audience: domain.AudienceCustomer}}, nil)
	v := as(s, domain.Identity{Subject: "cust-1", Audience: domain.AudienceCustomer}).View(m)
	require.NotNil(t, v.Participant)
	assert.Equal(t, "p1", v.Participant.ID)
	assert.Equal(t, domain.CallerMay{Post: false, Tail: false, Grant: false}, v.May, "no grants named yet; participation alone carries only read")
	assert.Empty(t, v.Join, "already a participant: the store would refuse a second join under any role")
}

func TestCallerViewOf_GrantHolderNotAParticipant(t *testing.T) {
	m := callerViewManifest(t)
	// customer already holds its one seat; an operator's grant is
	// session.grant and session.tail on the entry root only; staff
	// (invite-only, room for one) is open to invite, but never to self
	// (its join mode is invite, not self).
	s := callerViewSession(t, []domain.Participant{{ID: "p1", Role: "customer", Subject: "cust-1", Audience: domain.AudienceCustomer}}, []domain.Grant{
		{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionGrant, domain.ActionTail}, AgentID: "front"},
	})
	op := domain.Identity{Subject: "op-1", Audience: domain.AudienceEmployee}
	v := as(s, op).View(m)
	assert.Nil(t, v.Participant)
	assert.Equal(t, domain.CallerMay{Post: false, Tail: true, Grant: true}, v.May)
	assert.Equal(t, []domain.JoinOption{{Role: "staff", How: domain.ParticipantJoinInvite}}, v.Join,
		"customer is full (p1 holds it); staff is invite-only, open because the caller holds grant")
}

func TestCallerViewOf_SelfJoinable(t *testing.T) {
	m := callerViewManifest(t)
	s := callerViewSession(t, nil, nil)
	cust := domain.Identity{Subject: "cust-2", Audience: domain.AudienceCustomer}
	v := as(s, cust).View(m)
	assert.Equal(t, domain.CallerMay{}, v.May, "no grants at all")
	assert.Equal(t, []domain.JoinOption{{Role: "customer", How: domain.ParticipantJoinSelf}}, v.Join,
		"customer self-joins (room, admitted audience); staff excluded (no grant, and its join mode is invite, not self)")
}

func TestCallerViewOf_RoleFullIsExcluded(t *testing.T) {
	m := callerViewManifest(t)
	s := callerViewSession(t, []domain.Participant{{ID: "p1", Role: "customer", Subject: "cust-1", Audience: domain.AudienceCustomer}}, nil)
	stranger := domain.Identity{Subject: "cust-2", Audience: domain.AudienceCustomer}
	v := as(s, stranger).View(m)
	assert.Empty(t, v.Join, "customer is full and stranger holds no grant for staff")
}

// SessionRoles joins the manifest's role spec with the audiences pinned at
// creation for each role: what an inviter needs to pick an admitted
// audience without the app's whole audience list.
func TestSessionRoles(t *testing.T) {
	m := callerViewManifest(t)
	s := callerViewSession(t, nil, nil)
	assert.Equal(t, map[string]domain.SessionRole{
		"customer": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}},
		"staff":    {Max: 1, Join: domain.ParticipantJoinInvite, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}},
	}, domain.SessionRoles(s, m))
}

// A role the session pins no admits for (the role map leaves it out) comes
// back with an empty, non-nil Admits, never a role missing from the map.
func TestSessionRoles_NoneAdmitted(t *testing.T) {
	m := callerViewManifest(t)
	s := domain.Session{ID: "s1", EntryAgent: "front"} // no Params: no role map pinned
	assert.Equal(t, map[string]domain.SessionRole{
		"customer": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{}},
		"staff":    {Max: 1, Join: domain.ParticipantJoinInvite, Admits: []domain.Admit{}},
	}, domain.SessionRoles(s, m))
}

// An app with no participants section gets the implicit "user" role.
func TestSessionRoles_Implicit(t *testing.T) {
	m, err := domain.ParseManifest(participantManifest("", ""))
	require.NoError(t, err)
	s := domain.Session{ID: "s1"}
	assert.Equal(t, map[string]domain.SessionRole{
		"user": {Max: 1, Principal: true, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{}},
	}, domain.SessionRoles(s, m))
}

func TestPlanIdentify(t *testing.T) {
	existing := []domain.Participant{
		{ID: "p1", Role: "customer", Subject: "session:s1", Audience: domain.AudienceAnonymous},
		{ID: "p2", Role: "staff", Subject: "g1", Audience: domain.AudienceEmployee},
	}
	out, p, changed, identified, err := domain.PlanIdentify(existing, "p1", "alice", domain.AudienceCustomer, []string{"b", "a"})
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, identified)
	assert.Equal(t, domain.Participant{ID: "p1", Role: "customer", Subject: "alice", Audience: domain.AudienceCustomer, Scopes: []string{"a", "b"}}, p)
	assert.Equal(t, "session:s1", existing[0].Subject, "the input is not modified")
	assert.Equal(t, "alice", out[0].Subject)

	_, _, changed, identified, err = domain.PlanIdentify(out, "p1", "alice", domain.AudienceCustomer, []string{"a", "b", "a"})
	require.NoError(t, err)
	assert.False(t, changed, "the same subject and set: nothing")
	assert.False(t, identified)

	refreshed, p, changed, identified, err := domain.PlanIdentify(out, "p1", "alice", domain.AudienceEmployee, []string{"c"})
	require.NoError(t, err)
	assert.True(t, changed, "the same subject with another set: a write")
	assert.False(t, identified, "and no event")
	assert.Equal(t, []string{"c"}, p.Scopes)
	assert.Equal(t, domain.AudienceCustomer, p.Audience, "a refresh keeps the audience")
	assert.Equal(t, []string{"a", "b"}, out[0].Scopes, "the input is not modified")
	assert.Equal(t, p, refreshed[0])

	_, _, _, _, err = domain.PlanIdentify(out, "p1", "bob", domain.AudienceCustomer, nil)
	assert.True(t, domain.HasCode(err, domain.CodeSessionPrincipal), "got %v", err)
	_, _, _, _, err = domain.PlanIdentify(existing, "p1", "g1", domain.AudienceEmployee, nil)
	assert.True(t, domain.HasCode(err, domain.CodeParticipantPresent), "got %v", err)
}

func TestNormalizeScopes(t *testing.T) {
	assert.Nil(t, domain.NormalizeScopes(nil))
	assert.Nil(t, domain.NormalizeScopes([]string{""}))
	assert.Equal(t, []string{"a", "b"}, domain.NormalizeScopes([]string{"b", "", "a", "b"}))
	assert.True(t, domain.Participant{Scopes: []string{"b", "a"}}.SameScopes([]string{"a", "b", "a"}))
	assert.False(t, domain.Participant{}.SameScopes([]string{"a"}))
}

// The role map (docs/2026-10-23-design-ingress.md §3.1): who holds which role, once per
// app. A caller opens in the first role an exposed root's gate admits that
// the map admits them to (docs/2026-11-06-design-exposure.md D1), in the exposed
// list's order and each gate's; an internal root's gate opens nothing. A
// role the bundle does not declare and a malformed admit are refused where
// they are written.
func TestSettings_RolesAndCreatorRole(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith(`{"customer": {"max": 1, "principal": true}, "staff": {"max": 3}}`, `["customer", "staff"]`, `["front"]`))
	require.NoError(t, err)
	s := domain.AppSettings{App: "care",
		Roles: map[string][]domain.Admit{
			"customer": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)},
			"staff":    {domain.AdmitAudience(domain.AudienceEmployee)},
		}}
	require.NoError(t, domain.ValidateSettings(s, m))
	assert.Equal(t, s.Roles, s.RoleAdmits(m))
	assert.Equal(t, []string{"customer", "staff"}, s.ServedRoles(m), "the exposed root's gate")
	anon := domain.Anonymous()
	emp := domain.Identity{Subject: "e", Audience: domain.AudienceEmployee}
	assert.Equal(t, "customer", s.CreatorRole(m, "front", anon))
	assert.Equal(t, "staff", s.CreatorRole(m, "front", emp), "the first of the gate's roles admitting the creator")
	stranger := domain.Identity{Subject: "x", Audience: "martian"}
	assert.Equal(t, "customer", s.CreatorRole(m, "front", stranger), "a creator the open rule did not admit (a schedule's): the principal role")

	// copilot is internal: its gate (the principal role, by default) opens nothing
	internal, err := domain.ParseManifest(participantManifestWith(`{"customer": {"max": 1, "principal": true}, "staff": {"max": 3}}`, `["staff"]`, `["copilot"]`))
	require.NoError(t, err)
	assert.Equal(t, []string{"customer"}, s.ServedRoles(internal), "front's gate (staff) is not the outside's: front is internal")
	_, err = s.OpenRole(internal, "copilot", emp)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a staff member reaches no exposed root: %v", err)

	bad := s
	bad.Roles = map[string][]domain.Admit{"chef": {domain.AdmitAudience(domain.AudienceEmployee)}, "staff": {domain.AdmitAudience("Mar tian")},
		"Bad": {domain.AdmitAudience(domain.AudienceEmployee)}, "customer": {}}
	codes := detailCodes(t, domain.ValidateSettings(bad, m))
	assert.Equal(t, "unknown_role", codes["role.chef"])
	assert.Equal(t, "format.audience", codes["role.staff[0]"], "the audience set is open, but an audience is still an id")
	assert.Equal(t, "format.role", codes["role.Bad"])
	assert.Equal(t, "required", codes["role.customer"])
	codes = detailCodes(t, domain.ValidateSettingsShape(domain.AppSettings{App: "care"}))
	assert.Equal(t, "required", codes["role"], "the merged settings map someone to a role")
	assert.NoError(t, domain.ValidateSettingsDocShape(domain.AppSettings{Vars: map[string]string{"X": "y"}}), "one document need not")
}

// The open rule (docs/2026-11-06-design-exposure.md D1): a caller opens when the role
// map puts them in a role an exposed root's gate admits. A refusal names
// the roles; an anonymous caller is told 401 where the app admits no
// anonymous caller to any such role, 403 where it does.
func TestSettings_OpenRole(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith(`{"customer": {"max": 1, "principal": true}, "staff": {"max": 3}}`, `["customer", "staff"]`, `["front"]`))
	require.NoError(t, err)
	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAttr("groups", "desk")},
	}}
	cust := domain.Identity{Subject: "c", Audience: domain.AudienceCustomer}
	role, err := s.OpenRole(m, "front", cust)
	require.NoError(t, err)
	assert.Equal(t, "customer", role)
	role, err = s.OpenRole(m, "front", domain.Identity{Subject: "d", Audience: "visitor", Attributes: map[string][]string{"groups": {"desk"}}})
	require.NoError(t, err)
	assert.Equal(t, "staff", role, "by attribute")

	_, err = s.OpenRole(m, "front", domain.Identity{Subject: "x", Audience: "visitor"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "role", domain.As(err).Details[0].Field)
	assert.Equal(t, "customer,staff", domain.As(err).Details[0].Value)

	_, err = s.OpenRole(m, "front", domain.Anonymous())
	assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "no role an exposed root admits admits anonymous: sign in: %v", err)
	assert.False(t, s.AdmitsAnonymous(m))

	s.Roles["customer"] = append(s.Roles["customer"], domain.AdmitAudience(domain.AudienceAnonymous))
	assert.True(t, s.AdmitsAnonymous(m))
	_, err = s.OpenRole(m, "front", domain.Anonymous())
	assert.NoError(t, err)

	// an app that declares no roles opens in the implicit one
	bare, err := domain.ParseManifest(participantManifest("", ""))
	require.NoError(t, err)
	plain := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}}
	role, err = plain.OpenRole(bare, "front", domain.Identity{Subject: "e", Audience: domain.AudienceEmployee})
	require.NoError(t, err)
	assert.Equal(t, "user", role)
	_, err = plain.OpenRole(bare, "front", cust)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

// An exposed root carries the http module (domain.IsExposed): the
// identities its gate's roles admit and its entry's signals; an internal
// root carries none.
func TestSessionDecl_Exposure(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith(`{"customer": {"max": 1, "principal": true}, "staff": {"max": 3}}`, `["customer", "staff"]`,
		`[{"root": "front", "events": {"retract": false}}]`))
	require.NoError(t, err)
	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceCustomer)},
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceCustomer)},
	}}
	assert.Equal(t, []string{"front"}, m.ExposedRoots())
	assert.True(t, m.IsExposedRoot("front"))
	assert.False(t, m.IsExposedRoot("copilot"), "a root the declaration does not list is internal")
	cfg, ok := s.ExposureOf(m, "front")
	require.True(t, ok)
	assert.Equal(t, []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceEmployee)}, cfg.Admits,
		"the union of the gate's roles' admits, in the gate's order, once each")
	assert.False(t, cfg.ExposesRetract(), "the exposed entry's signals")
	_, ok = s.ExposureOf(m, "copilot")
	assert.False(t, ok, "an internal root has no exposure")
}

// The session declaration (docs/2026-11-06-design-exposure.md D2): every exposed name
// is a root of the bundle, once; at least one root is exposed; an actor's
// gate names declared roles; the partition names a declared string input,
// a known mode and a known source.
func TestParseManifest_SessionDecl(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith("", "", `["copilot", {"root": "front"}]`))
	require.NoError(t, err)
	assert.Equal(t, []string{"copilot", "front"}, m.ExposedRoots(), "a bare name or {root}, in declared order")

	for name, tc := range map[string]struct {
		exposed, roles, gate string
		field, code          string
	}{
		"an exposed non-root":       {`["ghost"]`, "", "", "session.exposed[0].root", "not_root"},
		"exposed twice":             {`["front", {"root": "front"}]`, "", "", "session.exposed[1].root", "duplicate"},
		"an entry naming no root":   {`[{"events": {}}]`, "", "", "session.exposed[0].root", "required"},
		"no exposed root":           {`[]`, "", "", "session.exposed", "required"},
		"an undeclared role":        {`["front"]`, `{"customer": {"max": 1, "principal": true}}`, `["staff"]`, "agents.front.participants[0]", "unknown_role"},
		"a role with none declared": {`["front"]`, "", `["staff"]`, "agents.front.participants[0]", "unknown_role"},
	} {
		_, err := domain.ParseManifest(participantManifestWith(tc.roles, tc.gate, tc.exposed))
		assert.Equal(t, tc.code, detailCodes(t, err)[tc.field], name)
	}
	none, err := domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "agents": {"front": {"modules": {}}}}`))
	assert.Equal(t, "required", detailCodes(t, err)["session.exposed"], "a manifest without a session declaration exposes nothing: %v", none.App)

	partition := func(p string) error {
		_, err := domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "agents": {"front": {"modules": {}}},
		  "inputs": {"account": "string", "level": "integer"}, "session": {"partition": ` + p + `, "exposed": ["front"]}}`))
		return err
	}
	require.NoError(t, partition(`{"by": "account", "mode": "one", "from": "identity.attr:account"}`))
	assert.Equal(t, "unknown_input", detailCodes(t, partition(`{"by": "region"}`))["session.partition.by"])
	assert.Equal(t, "not_string", detailCodes(t, partition(`{"by": "level"}`))["session.partition.by"])
	assert.Equal(t, "required", detailCodes(t, partition(`{"mode": "one"}`))["session.partition.by"])
	assert.Equal(t, "enum", detailCodes(t, partition(`{"by": "account", "mode": "twice"}`))["session.partition.mode"])
	assert.Equal(t, "enum", detailCodes(t, partition(`{"by": "account", "from": "cookie"}`))["session.partition.from"])
	m, err = domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "agents": {"front": {"modules": {}}},
	  "inputs": {"account": "string"}, "session": {"partition": {"by": "account", "from": "identity.subject"}, "exposed": ["front"]}}`))
	require.NoError(t, err)
	assert.Equal(t, "account", m.PartitionInput())
	assert.Equal(t, domain.PartitionMany, m.PartitionModeOf(), "many when the declaration names no mode")
	assert.Equal(t, domain.PartitionSource(domain.PartitionFromSubject), m.PartitionFrom())
}

package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Principals (docs/2026-11-10-design-connections.md §1): who an actor acts for, a fact
// of its row fixed at creation.

func TestManifestParsesThePrincipalDeclaration(t *testing.T) {
	m, err := domain.ParseManifest(instanceManifest(`{"modules": {}, "participants": ["staff"], "principal": "opener"}`, ""))
	require.NoError(t, err)
	assert.Equal(t, domain.PrincipalOpener, m.Agents["assist"].PrincipalDecl())
	assert.Equal(t, domain.PrincipalDeclApp, m.Agents["front"].PrincipalDecl(), "absent is the app")

	m, err = domain.ParseManifest(instanceManifest(`{"modules": {}, "participants": ["staff"], "instance": "participant", "principal": "opener"}`, ""))
	require.NoError(t, err, "a participant-mode root acts for the person whose instance it is")
	assert.Equal(t, domain.PrincipalOpener, m.Agents["assist"].PrincipalDecl())

	_, err = domain.ParseManifest(instanceManifest(`{"modules": {}, "principal": "app"}`, ""))
	require.NoError(t, err)
}

func TestManifestRefusesABadPrincipal(t *testing.T) {
	for _, tc := range []struct{ assist, extra, field, code string }{
		{`{"modules": {}, "principal": "customer"}`, "", "agents.assist.principal", "enum"},
		{`{"modules": {}, "instance": "role", "principal": "opener"}`, "", "agents.assist.principal", "shared_instance"},
		{`{"modules": {}, "instance": "key", "principal": "opener"}`, "", "agents.assist.principal", "shared_instance"},
		{`{"modules": {}, "instance": "label:shift", "principal": "opener"}`, "", "agents.assist.principal", "shared_instance"},
	} {
		_, err := domain.ParseManifest(instanceManifest(tc.assist, tc.extra))
		require.Error(t, err, tc.assist)
		assert.True(t, hasDetail(err, tc.field, tc.code), "%s: %v", tc.assist, err)
	}
	// a non-root (helper) that declares opener: a spawn decides a child's
	// principal, so the declaration is refused
	m := `{"app": "care", "roots": ["front"], "session": {"exposed": ["front"]},
		"agents": {"front": {"modules": {}}, "helper": {"modules": {}, "principal": "opener"}}}`
	_, err := domain.ParseManifest([]byte(m))
	require.Error(t, err)
	assert.True(t, hasDetail(err, "agents.helper.principal", "not_root"), "%v", err)
}

func TestRootPrincipal(t *testing.T) {
	creator := &domain.Participant{ID: "p1", Role: "customer", Subject: "cust-1"}
	opener := domain.AgentDef{Principal: "opener"}
	app := domain.AgentDef{}

	assert.Equal(t, domain.ParticipantPrincipal("p1"), domain.RootPrincipal(opener, "", creator), "a singleton acts for the session's creator")
	assert.Equal(t, domain.AppPrincipal(), domain.RootPrincipal(opener, "", nil), "an opener root no participant created acts for the app")
	assert.Equal(t, domain.AppPrincipal(), domain.RootPrincipal(app, "", creator), "the default is the app")

	seat := domain.AgentDef{Principal: "opener", Instance: "participant"}
	assert.Equal(t, domain.ParticipantPrincipal("p3"), domain.RootPrincipal(seat, "p3", creator), "a participant-mode instance acts for its participant, whoever opened it")
	assert.Equal(t, domain.AppPrincipal(), domain.RootPrincipal(domain.AgentDef{Instance: "participant"}, "p3", creator))
}

func TestSpawnPrincipal(t *testing.T) {
	left := time.Unix(10, 0)
	people := []domain.Participant{{ID: "p1", Subject: "a"}, {ID: "p2", Subject: "b"}, {ID: "p3", Subject: "c", LeftAt: &left}}
	bound := domain.ParticipantPrincipal("p1")

	got, err := domain.SpawnPrincipal(bound, "", people)
	require.NoError(t, err)
	assert.Equal(t, bound, got, "a child inherits")
	got, err = domain.SpawnPrincipal(domain.AppPrincipal(), "", people)
	require.NoError(t, err)
	assert.Equal(t, domain.AppPrincipal(), got)

	got, err = domain.SpawnPrincipal(bound, "app", people)
	require.NoError(t, err)
	assert.Equal(t, domain.AppPrincipal(), got, "for: 'app' drops it")

	got, err = domain.SpawnPrincipal(domain.AppPrincipal(), "p2", people)
	require.NoError(t, err)
	assert.Equal(t, domain.ParticipantPrincipal("p2"), got, "for: <participant> binds it to another member")

	for _, bad := range []string{"p3", "p9", "everyone"} {
		_, err = domain.SpawnPrincipal(bound, bad, people)
		require.Error(t, err, bad)
		assert.True(t, domain.HasCode(err, "req.invalid.params"), "%s: %v", bad, err)
		assert.True(t, hasDetail(err, "for", "not_present"), "%s: %v", bad, err)
	}
}

func TestPrincipalAudienceAndSubject(t *testing.T) {
	assert.Equal(t, domain.ForAll, domain.AppPrincipal().Audience(), "an app-principal actor speaks to the room")
	assert.Equal(t, domain.ForAll, domain.ActorPrincipal{}.Audience(), "the zero value is the app's")
	assert.Equal(t, domain.ForParticipant("p2"), domain.ParticipantPrincipal("p2").Audience())
	assert.False(t, domain.ActorPrincipal{}.Bound())
	assert.True(t, domain.ParticipantPrincipal("p2").Bound())

	s := domain.Session{Participants: []domain.Participant{{ID: "p1", Subject: "a"}, {ID: "p2", Subject: "b"}}}
	assert.Equal(t, "b", s.PrincipalSubject(domain.ParticipantPrincipal("p2")))
	assert.Equal(t, "", s.PrincipalSubject(domain.AppPrincipal()))
	assert.Equal(t, "", s.PrincipalSubject(domain.ParticipantPrincipal("p9")))
}

// A bound actor's own outbox entries are for its principal unless they name
// an audience; for: everyone (ForEveryone) is every participant, committed
// as ForAll; a hold's signals and the session's outcome keep theirs.
func TestOutboxAudienceOfABoundActor(t *testing.T) {
	bound, app := domain.ParticipantPrincipal("p2"), domain.AppPrincipal()
	reply := domain.Send{To: domain.ToOutside, Type: "reply"}
	assert.Equal(t, domain.ForParticipant("p2"), bound.OutboxAudience(reply))
	assert.Equal(t, domain.ForAll, app.OutboxAudience(reply), "an app-principal actor's default is unchanged")

	everyone := reply
	everyone.For = domain.ForEveryone
	assert.Equal(t, domain.ForAll, bound.OutboxAudience(everyone))
	assert.Equal(t, domain.ForAll, app.OutboxAudience(everyone))

	named := reply
	named.For = domain.ForRole("staff")
	assert.Equal(t, domain.ForRole("staff"), bound.OutboxAudience(named), "a named audience stands")
	none := reply
	none.For = domain.ForNone
	assert.Equal(t, domain.ForNone, bound.OutboxAudience(none))

	for _, kind := range []string{domain.OutboxCallWaiting, domain.OutboxCallSettled, domain.KindOutcome} {
		assert.Equal(t, domain.ForAll, bound.OutboxAudience(domain.Send{To: domain.ToOutside, Type: kind}), kind)
	}
	fact := domain.Send{To: domain.ToNoOne, Type: "x.fact"}
	assert.Equal(t, domain.ForAll, bound.OutboxAudience(fact), "a published fact is no outbox entry")
	msg := domain.Send{To: "kid", Type: "task"}
	assert.Equal(t, domain.ForAll, bound.OutboxAudience(msg), "a message to an actor has no audience")
	assert.True(t, domain.ForEveryone.Valid(), "a behavior may stage it")
}

// A bound actor's live text (its streamed tokens) is its principal's, as
// its replies are: another participant does not hear it; an operator does.
func TestABoundActorsLiveTextIsItsPrincipals(t *testing.T) {
	p1 := domain.Participant{ID: "p1", Role: "user"}
	p2 := domain.Participant{ID: "p2", Role: "user"}
	bound := domain.Agent{ID: "a", Principal: domain.ParticipantPrincipal("p1")}
	app := domain.Agent{ID: "b", Principal: domain.AppPrincipal()}
	assert.True(t, domain.Caller{Participant: &p1}.HearsLive(bound))
	assert.False(t, domain.Caller{Participant: &p2}.HearsLive(bound))
	assert.False(t, domain.Caller{}.HearsLive(bound), "no participant")
	assert.True(t, domain.Caller{Kind: domain.CallerOperator}.HearsLive(bound))
	assert.True(t, domain.Caller{Participant: &p2}.HearsLive(app))
}

// A step's entries say whom its calls acted for: a tool result's item
// (arbor.acted_for), a recorded call or a host call's entry (acted_for);
// each subject once, in order.
func TestActedForOfASteps(t *testing.T) {
	entries := []byte(`[
		{"type":"function_call_result","callId":"c1","output":"x","arbor":{"acted_for":"cust-1"}},
		{"role":"call","name":"pay","result":1,"acted_for":"cust-1"},
		{"role":"host","module":"arbor:http","key":"k","n":1,"acted_for":"cust-2"},
		{"role":"assistant","text":"hi"}
	]`)
	assert.Equal(t, []string{"cust-1", "cust-2"}, domain.ActedForOf(entries))
	assert.Nil(t, domain.ActedForOf([]byte(`[{"role":"assistant","text":"hi"}]`)))
	assert.Nil(t, domain.ActedForOf(nil))
}

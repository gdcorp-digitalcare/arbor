package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func instanceManifest(assist, extra string) json.RawMessage {
	return json.RawMessage(`{"app": "care", "roots": ["front", "assist"], "labels": {"shift": "string"},
		"session": {"roles": {"customer": {"max": 1, "principal": true}, "staff": {"max": 3}}, "exposed": ["front", "assist"]},
		"agents": {"front": {"modules": {}, "participants": ["customer", "staff"]},
		           "assist": ` + assist + `,
		           "helper": {"modules": {}}}` + extra + `}`)
}

func TestManifestParsesInstanceModes(t *testing.T) {
	for _, mode := range []string{"singleton", "participant", "role", "label:shift"} {
		m, err := domain.ParseManifest(instanceManifest(`{"modules": {}, "participants": ["staff"], "instance": "`+mode+`"}`, ""))
		require.NoError(t, err, mode)
		assert.Equal(t, domain.InstanceMode(mode), m.Agents["assist"].InstanceMode())
		assert.Equal(t, mode != "singleton", m.IsInstanced("assist"))
	}
	m, err := domain.ParseManifest(instanceManifest(`{"modules": {}, "instance": "participant"}`, ""))
	require.NoError(t, err)
	assert.Equal(t, []string{"front"}, m.SingletonRoots())
	assert.Equal(t, []string{"assist"}, m.InstancedRoots())
	assert.Equal(t, domain.InstanceSingleton, m.Agents["front"].InstanceMode(), "absent is singleton")
}

func TestManifestRefusesBadInstanceModes(t *testing.T) {
	cases := map[string]struct{ assist, extra, field, code string }{
		"malformed":     {`{"modules": {}, "instance": "per-key"}`, "", "agents.assist.instance", "enum"},
		"empty label":   {`{"modules": {}, "instance": "label:"}`, "", "agents.assist.instance", "enum"},
		"unknown label": {`{"modules": {}, "instance": "label:tier"}`, "", "agents.assist.instance", "unknown_label"},
		"not a root":    {`{"modules": {}}`, "", "agents.helper.instance", "not_root"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw := instanceManifest(tc.assist, tc.extra)
			if name == "not a root" {
				raw = json.RawMessage(`{"app": "care", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"modules": {}}, "helper": {"modules": {}, "instance": "participant"}}}`)
			}
			_, err := domain.ParseManifest(raw)
			require.Error(t, err)
			var found bool
			for _, d := range domain.As(err).Details {
				if d.Field == tc.field && d.Code == tc.code {
					found = true
				}
			}
			assert.True(t, found, "want %s %s in %v", tc.field, tc.code, domain.As(err).Details)
		})
	}
}

func TestInstanceKeyFor(t *testing.T) {
	ses := domain.Session{
		Labels: map[string]string{"shift": "night"},
		Participants: []domain.Participant{
			{ID: "p1", Role: "customer", Subject: "c"},
			{ID: "p2", Role: "staff", Subject: "g"},
		},
	}
	g := domain.Identity{Subject: "g", Audience: "employee"}
	key, err := as(ses, g).InstanceKey(domain.InstanceParticipant)
	require.NoError(t, err)
	assert.Equal(t, "p2", key)
	key, err = as(ses, g).InstanceKey(domain.InstanceRole)
	require.NoError(t, err)
	assert.Equal(t, "staff", key)
	key, err = as(ses, g).InstanceKey("label:shift")
	require.NoError(t, err)
	assert.Equal(t, "night", key)
	key, err = as(ses, g).InstanceKey("")
	require.NoError(t, err)
	assert.Equal(t, "", key, "a singleton has no key")

	_, err = as(ses, domain.Identity{Subject: "op", Audience: "employee"}).InstanceKey(domain.InstanceParticipant)
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a caller who is no participant has no instance")
	_, err = as(ses, g).InstanceKey("label:tier")
	assert.True(t, domain.HasCode(err, "req.invalid"), "an unset label is the caller's error")
	assert.Equal(t, "assist[p2]", domain.InstanceName("assist", "p2"))
}

// A participant holds post and tail on its own instance of a
// participant-keyed root, never on another participant's; a role-keyed
// instance is shared by the role; an audience grant on the definition
// reaches nobody who is no participant.
func TestAllowsAgentOnInstances(t *testing.T) {
	ses := domain.Session{
		Participants: []domain.Participant{
			{ID: "p1", Role: "customer", Subject: "c"},
			{ID: "p2", Role: "staff", Subject: "g2"},
			{ID: "p3", Role: "staff", Subject: "g3"},
		},
		Grants: []domain.Grant{
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, Definition: "assist", Instance: domain.InstanceParticipant},
			{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}, Actions: []domain.Action{domain.ActionPost}, Definition: "desk", Instance: domain.InstanceRole},
			{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}, Actions: []domain.Action{domain.ActionTail}, Definition: "assist", Instance: domain.InstanceParticipant},
		},
	}
	g2 := domain.Identity{Subject: "g2", Audience: "employee"}
	g3 := domain.Identity{Subject: "g3", Audience: "employee"}
	c := domain.Identity{Subject: "c", Audience: "customer"}
	op := domain.Identity{Subject: "op", Audience: "employee"}
	a2 := domain.Agent{ID: "a2", DefinitionURN: "care:assist:1", InstanceKey: "p2"}
	a3 := domain.Agent{ID: "a3", DefinitionURN: "care:assist:1", InstanceKey: "p3"}
	desk := domain.Agent{ID: "d", DefinitionURN: "care:desk:1", InstanceKey: "staff"}

	assert.True(t, as(ses, g2).Reaches(domain.ActionPost, a2))
	assert.True(t, as(ses, g2).Reaches(domain.ActionTail, a2))
	assert.False(t, as(ses, g2).Reaches(domain.ActionPost, a3), "another participant's instance")
	assert.False(t, as(ses, g3).Reaches(domain.ActionPost, a2))
	assert.True(t, as(ses, g3).Reaches(domain.ActionPost, a3))
	assert.False(t, as(ses, c).Reaches(domain.ActionPost, domain.Agent{ID: "a1", DefinitionURN: "care:assist:1", InstanceKey: "p1"}), "the customer's role holds no grant on assist")
	assert.True(t, as(ses, g2).Reaches(domain.ActionPost, desk) && as(ses, g3).Reaches(domain.ActionPost, desk), "a role-keyed instance is the role's")
	assert.False(t, as(ses, op).Reaches(domain.ActionTail, a2), "an audience grant on a definition reaches only a participant whose key matches")
	assert.False(t, as(ses, g2).Reaches(domain.ActionPost, domain.AgentByID("a2")), "by id alone a definition-scoped grant matches nothing")
	assert.True(t, as(ses, g2).Reaches(domain.ActionRead, a3), "a participant reads the whole session")
}

// A root instanced by a key (model.md §4 "Route modes", instance: 'key')
// has one row per key chosen when the instance is opened: the caller's
// name of the root resolves no key (it is opened by the instances route),
// every participant the gate admits reaches each of its instances, and only
// a root declares it.
func TestInstanceByKey(t *testing.T) {
	m, err := domain.ParseManifest(instanceManifest(`{"modules": {}, "participants": ["staff"], "instance": "key"}`, ""))
	require.NoError(t, err)
	assert.Equal(t, domain.InstanceKeyed, m.Agents["assist"].InstanceMode())
	assert.True(t, m.IsInstanced("assist"))
	assert.Equal(t, "key", domain.InstanceKeyed.Kind())

	ses := domain.Session{
		Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "c"}, {ID: "p2", Role: "staff", Subject: "g2"}, {ID: "p3", Role: "staff", Subject: "g3"}},
		Grants:       []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "staff"}, Actions: []domain.Action{domain.ActionPost}, Definition: "assist", Instance: domain.InstanceKeyed}},
	}
	g2 := domain.Identity{Subject: "g2", Audience: "employee"}
	_, err = as(ses, g2).InstanceKey(domain.InstanceKeyed)
	assert.True(t, domain.HasCode(err, domain.CodeInstanceKey), "a keyed root's key is chosen at its open, never derived from the caller: %v", err)
	inst := domain.Agent{ID: "a9", DefinitionURN: "care:assist:1", InstanceKey: "order-17"}
	assert.True(t, as(ses, g2).Reaches(domain.ActionPost, inst))
	assert.True(t, as(ses, domain.Identity{Subject: "g3", Audience: "employee"}).Reaches(domain.ActionPost, inst), "every participant the gate admits")
	assert.False(t, as(ses, domain.Identity{Subject: "c", Audience: "customer"}).Reaches(domain.ActionPost, inst), "a role the gate does not admit")

	_, err = domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"modules": {}}, "helper": {"modules": {}, "instance": "key"}}}`))
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("agents.helper.instance", "not_root", `agent "helper" is not a root; only a root has instances`))

	assert.NoError(t, domain.CheckInstanceKey("order-17"))
	for _, bad := range []string{"", "a[b", "x]", "*", "has space", strings.Repeat("k", 129)} {
		assert.True(t, domain.HasCode(domain.CheckInstanceKey(bad), "req.invalid"), "%q", bad)
	}
}

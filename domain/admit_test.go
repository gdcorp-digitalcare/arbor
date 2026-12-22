package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An admit matches by audience, by the attributes the authenticator exposed,
// or both (model.md §4; docs/2026-10-23-design-ingress.md §3.1): the audience when it
// names one, and every attribute it names; an identity's attribute carries
// several values, and any of them matches.
func TestAdmit_Matches(t *testing.T) {
	dm := domain.AdmitAttr("groups", "rpg-dm")
	player := domain.AdmitAudience("player")
	both := domain.Admit{Audience: "player", Attrs: map[string]string{"groups": "rpg-dm", "tier": "gold"}}
	for name, tc := range map[string]struct {
		id               domain.Identity
		dm, player, both bool
	}{
		"the player audience":                 {domain.Identity{Subject: "p", Audience: "player"}, false, true, false},
		"groups holds rpg-dm alone":           {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"groups": {"rpg-dm"}}}, true, false, false},
		"groups lists rpg-dm, second":         {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"groups": {"players", "rpg-dm"}}}, true, false, false},
		"groups lists rpg-dm, first":          {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"groups": {"rpg-dm", "players"}}}, true, false, false},
		"groups lists rpg-dm, as a player":    {domain.Identity{Subject: "d", Audience: "player", Attributes: map[string][]string{"groups": {"players", "rpg-dm"}}}, true, true, false},
		"the audience and every attribute":    {domain.Identity{Subject: "d", Audience: "player", Attributes: map[string][]string{"groups": {"rpg-dm"}, "tier": {"gold"}}}, true, true, true},
		"every attribute, another audience":   {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"groups": {"rpg-dm"}, "tier": {"gold"}}}, true, false, false},
		"a prefix is not a member":            {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"groups": {"rpg-dm-old"}}}, false, false, false},
		"another attribute holding the value": {domain.Identity{Subject: "d", Audience: "customer", Attributes: map[string][]string{"tenant": {"rpg-dm"}}}, false, false, false},
		"no attributes":                       {domain.Identity{Subject: "d", Audience: "customer"}, false, false, false},
		"an audience named like the value":    {domain.Identity{Subject: "d", Audience: "rpg-dm"}, false, false, false},
	} {
		assert.Equal(t, tc.dm, dm.Matches(tc.id), name+": dm")
		assert.Equal(t, tc.player, player.Matches(tc.id), name+": player")
		assert.Equal(t, tc.both, both.Matches(tc.id), name+": both")
	}
	assert.True(t, domain.AdmitsIdentity([]domain.Admit{player, dm}, domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"rpg-dm"}}}))
	assert.False(t, domain.AdmitsIdentity(nil, domain.Identity{Subject: "d", Audience: "player"}))
	assert.False(t, domain.Admit{}.Matches(domain.Identity{Subject: "d", Audience: "player"}), "an admit naming nothing admits nobody")
}

// Three audiences are reserved (docs/2026-10-23-design-ingress.md §3.1): anonymous is a
// caller with no credentials, service the platform's machinery, and
// authenticated any signed-in caller, whatever its audience.
func TestAdmit_ReservedAudiences(t *testing.T) {
	customer := domain.Identity{Subject: "c", Audience: domain.AudienceCustomer}
	svc := domain.Identity{Subject: "s", Audience: domain.AudienceService}
	anon := domain.Anonymous()
	authenticated := domain.AdmitAudience(domain.AudienceAuthenticated)
	assert.True(t, authenticated.Matches(customer))
	assert.True(t, authenticated.Matches(svc))
	assert.False(t, authenticated.Matches(anon), "anonymous is not signed in")
	assert.True(t, domain.AdmitAudience(domain.AudienceAnonymous).Matches(anon))
	assert.True(t, domain.AdmitAudience(domain.AudienceAnonymous).Matches(domain.Identity{}), "no audience at all is anonymous")
	assert.False(t, domain.AdmitAudience(domain.AudienceAnonymous).Matches(customer))
	gold := domain.Admit{Audience: domain.AudienceAuthenticated, Attrs: map[string]string{"tier": "gold"}}
	assert.True(t, gold.Matches(domain.Identity{Subject: "c", Audience: "customer", Attributes: map[string][]string{"tier": {"gold"}}}))
	assert.False(t, gold.Matches(customer))
	assert.True(t, domain.AudienceAuthenticated.Reserved())
	assert.Equal(t, []domain.Audience{"customer"}, domain.AdmittedAudiences([]domain.Admit{authenticated, domain.AdmitAudience("customer"), gold}),
		"an invitee may be given an audience admitted outright, never authenticated")
}

// On the wire an audience alone is a bare string and any other admit an
// object {audience?, attrs?}.
func TestAdmit_JSON(t *testing.T) {
	const wire = `{"dm":[{"attrs":{"groups":"rpg-dm"}}],"player":["anonymous","player",{"audience":"player","attrs":{"tier":"gold"}}]}`
	var roles map[string][]domain.Admit
	require.NoError(t, json.Unmarshal([]byte(wire), &roles))
	assert.Equal(t, map[string][]domain.Admit{
		"dm":     {domain.AdmitAttr("groups", "rpg-dm")},
		"player": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player"), {Audience: "player", Attrs: map[string]string{"tier": "gold"}}},
	}, roles)
	out, err := json.Marshal(roles)
	require.NoError(t, err)
	assert.JSONEq(t, wire, string(out))

	var bad []domain.Admit
	assert.Error(t, json.Unmarshal([]byte(`[{"attr":"groups","value":"x"}]`), &bad), "an unknown field")
	assert.Error(t, json.Unmarshal([]byte(`[{}]`), &bad), "an empty object")
	assert.Error(t, json.Unmarshal([]byte(`[3]`), &bad))
}

// The RPG mapping (examples/seed/11-participants README) as the role map: a
// dm admitted by attribute and players by audience validate, the attribute
// holder opens at the table as the dm, and a malformed admit is named at
// its place in the map.
func TestSettings_RoleMapByAttribute(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith(`{"player": {"max": 4, "principal": true}, "dm": {"max": 1}}`, `["player", "dm"]`, `["front"]`))
	require.NoError(t, err)
	s := domain.AppSettings{App: "rpg", Roles: map[string][]domain.Admit{
		"dm":     {domain.AdmitAttr("groups", "rpg-dm")},
		"player": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player")},
	}}
	require.NoError(t, domain.ValidateSettings(s, m))
	dana := domain.Identity{Subject: "u_dana", Audience: domain.AudienceCustomer, Attributes: map[string][]string{"groups": {"players", "rpg-dm"}}}
	assert.Equal(t, "dm", s.CreatorRole(m, "front", dana), "the map admits her to dm only, by attribute")
	both := domain.Identity{Subject: "u_dana", Audience: "player", Attributes: map[string][]string{"groups": {"rpg-dm"}}}
	assert.Equal(t, "player", s.CreatorRole(m, "front", both), "the first of the gate's roles the map admits her to")
	assert.Equal(t, "player", s.CreatorRole(m, "front", domain.Identity{Subject: "u_sam", Audience: "player"}))

	for name, tc := range map[string]struct {
		admit domain.Admit
		field string
		code  string
	}{
		"malformed audience":        {domain.AdmitAudience("Player"), "role.dm[0]", "format.audience"},
		"malformed audience beside": {domain.Admit{Audience: "Player", Attrs: map[string]string{"groups": "x"}}, "role.dm[0].audience", "format.audience"},
		"nothing named":             {domain.Admit{}, "role.dm[0]", "required"},
		"malformed attr key":        {domain.AdmitAttr("Groups!", "rpg-dm"), "role.dm[0].attrs.Groups!", "format"},
		"missing value":             {domain.AdmitAttr("groups", ""), "role.dm[0].attrs.groups", "required"},
		"a control character":       {domain.AdmitAttr("groups", "a\nb"), "role.dm[0].attrs.groups", "format"},
		"attributes of anonymous":   {domain.Admit{Audience: domain.AudienceAnonymous, Attrs: map[string]string{"groups": "x"}}, "role.dm[0].attrs", "not_allowed"},
	} {
		bad := s
		bad.Roles = map[string][]domain.Admit{"dm": {tc.admit}, "player": s.Roles["player"]}
		codes := detailCodes(t, domain.ValidateSettings(bad, m))
		assert.Equal(t, tc.code, codes[tc.field], name)
	}
}

// The attribute key format and the display name bound are domain's, so
// the directory and an outside issuer's mapping (auth/oidc) hold one rule.
func TestValidAttributeKeyAndDisplayName(t *testing.T) {
	for _, k := range []string{"groups", "dept.name", "a", "x-y_z.0"} {
		assert.True(t, domain.ValidAttributeKey(k), k)
	}
	for _, k := range []string{"", "Groups", "0groups", "g roups", "g:x", "a" + string(make([]byte, 64))} {
		assert.False(t, domain.ValidAttributeKey(k), k)
	}
	long := ""
	for range domain.MaxDisplayName {
		long += "é"
	}
	assert.True(t, domain.ValidDisplayName(long), "the bound is characters, not bytes")
	assert.True(t, domain.ValidDisplayName(""))
	assert.False(t, domain.ValidDisplayName(long+"e"))
	assert.False(t, domain.ValidDisplayName("Ada\nLovelace"))
	assert.False(t, domain.ValidDisplayName("Ada\u0000"))
}

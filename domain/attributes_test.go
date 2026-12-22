package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An identity's attribute carries several values (docs/2026-11-11-design-identity.md
// §5): an admit naming one matches when it is among them, compared whole, and
// the identity's values are never split.
func TestAdmitMatchesOneOfSeveralValues(t *testing.T) {
	dm := domain.AdmitAttr("groups", "rpg-dm")
	assert.True(t, dm.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"players", "rpg-dm"}}}))
	assert.True(t, dm.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"rpg-dm"}}}))
	assert.False(t, dm.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"players"}}}))
	assert.False(t, dm.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {}}}))
	assert.False(t, dm.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"players, rpg-dm"}}}),
		"a value is compared whole, never split")

	users := domain.AdmitAttr("groups", "Domain Users")
	assert.True(t, users.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"Domain Admins", "Domain Users"}}}))
	assert.False(t, users.Matches(domain.Identity{Subject: "d", Attributes: map[string][]string{"groups": {"Domain", "Users"}}}))
}

// An admit value is refused only when it is empty, over 256 bytes or holds a
// control character: a space or a comma is part of a group's name.
func TestAdmitValueWithASpaceIsValid(t *testing.T) {
	m, err := domain.ParseManifest(participantManifestWith(`{"player": {"max": 4, "principal": true}, "dm": {"max": 1}}`, `["player", "dm"]`, `["front"]`))
	require.NoError(t, err)
	player := []domain.Admit{domain.AdmitAudience("player")}
	for _, v := range []string{"Domain Users", "a,b", "rpg-dm, players", strings.Repeat("x", 256)} {
		s := domain.AppSettings{App: "rpg", Roles: map[string][]domain.Admit{"dm": {domain.AdmitAttr("groups", v)}, "player": player}}
		assert.NoError(t, domain.ValidateSettings(s, m), "%q", v)
	}
	for name, tc := range map[string]struct{ value, code string }{
		"empty":          {"", "required"},
		"over 256 bytes": {strings.Repeat("x", 257), "format"},
		"a control char": {"rpg\ndm", "format"},
		"a tab":          {"rpg\tdm", "format"},
		"a delete":       {"rpg\x7fdm", "format"},
	} {
		s := domain.AppSettings{App: "rpg", Roles: map[string][]domain.Admit{"dm": {domain.AdmitAttr("groups", tc.value)}, "player": player}}
		codes := detailCodes(t, domain.ValidateSettings(s, m))
		assert.Equal(t, tc.code, codes["role.dm[0].attrs.groups"], name)
	}
}

// A partition from an attribute comes from exactly one value of it: none is
// refused as before, and several are refused, since no one value is the
// caller's.
func TestResolvePartitionFromAnAttributeWithSeveralValues(t *testing.T) {
	m := partitionManifest(t, "campaign")
	src := domain.PartitionSource("identity.attr:campaign")
	several := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"redmoor", "ashfall"}}}
	_, _, err := domain.ResolvePartition(m, src, domain.AppCaller(several, "tale"), json.RawMessage(`{}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.Equal(t, "the caller's identity carries several values of campaign; a partition comes from one", domain.As(err).Reason)

	one := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"redmoor"}}}
	v, in, err := domain.ResolvePartition(m, src, domain.AppCaller(one, "tale"), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "redmoor", v)
	assert.JSONEq(t, `{"campaign": "redmoor"}`, string(in))

	none := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {}}}
	_, _, err = domain.ResolvePartition(m, src, domain.AppCaller(none, "tale"), json.RawMessage(`{}`))
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// partitionManifest is a one-root manifest whose session declaration's
// partition is the input by ("" none).
func partitionManifest(t *testing.T, by string) domain.Manifest {
	t.Helper()
	session := `{"exposed": ["table"]}`
	if by != "" {
		session = `{"partition": {"by": "` + by + `"}, "exposed": ["table"]}`
	}
	m, err := domain.ParseManifest(json.RawMessage(`{"app": "rpg", "roots": ["table"], "agents": {"table": {"modules": {}}},
		"inputs": {"campaign": "string", "level": "integer"}, "session": ` + session + `}`))
	require.NoError(t, err)
	return m
}

func hasDetail(err error, field, code string) bool {
	for _, d := range domain.As(err).Details {
		if d.Field == field && d.Code == code {
			return true
		}
	}
	return false
}

func TestValidPartition(t *testing.T) {
	for _, v := range []string{"ashfall", "A", "acme.eu:42", "x-y_z", "0"} {
		assert.True(t, domain.ValidPartition(v), v)
	}
	long := make([]byte, 129)
	for i := range long {
		long[i] = 'a'
	}
	for _, v := range []string{"", "-lead", ".x", "has space", "slash/no", string(long)} {
		assert.False(t, domain.ValidPartition(v), v)
	}
	assert.True(t, domain.ValidPartition(string(long[:128])))
}

func TestManifestPartitionNamesAStringInput(t *testing.T) {
	m := partitionManifest(t, "campaign")
	assert.Equal(t, "campaign", m.PartitionInput())

	for name, tc := range map[string]struct{ by, code string }{
		"unknown input": {"world", "unknown_input"},
		"not a string":  {"level", "not_string"},
	} {
		_, err := domain.ParseManifest(json.RawMessage(`{"app": "rpg", "roots": ["table"], "agents": {"table": {"modules": {}}},
			"inputs": {"campaign": "string", "level": "integer"}, "session": {"partition": {"by": "` + tc.by + `"}, "exposed": ["table"]}}`))
		require.Error(t, err, name)
		assert.True(t, hasDetail(err, "session.partition.by", tc.code), "%s: %v", name, domain.As(err).Details)
	}
}

func TestResolvePartition(t *testing.T) {
	m := partitionManifest(t, "campaign")
	operator := domain.Identity{Subject: "op", Audience: "employee", Scopes: []string{domain.ScopeAdminRead, domain.ScopeSessionsReadAll}}
	service := domain.Identity{Subject: "svc", Audience: domain.AudienceService}
	player := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"redmoor"}}}

	t.Run("no partition declared", func(t *testing.T) {
		v, in, err := domain.ResolvePartition(partitionManifest(t, ""), "", domain.AppCaller(domain.Anonymous(), "tale"), json.RawMessage(`{"campaign": "x"}`))
		require.NoError(t, err)
		assert.Equal(t, "", v)
		assert.JSONEq(t, `{"campaign": "x"}`, string(in))
	})
	t.Run("input, by an operator or a service", func(t *testing.T) {
		for _, id := range []domain.Identity{operator, service} {
			v, in, err := domain.ResolvePartition(m, "", domain.AppCaller(id, "tale"), json.RawMessage(`{"campaign": "ashfall"}`))
			require.NoError(t, err)
			assert.Equal(t, "ashfall", v)
			assert.JSONEq(t, `{"campaign": "ashfall"}`, string(in))
		}
	})
	t.Run("input, by anyone else, is forbidden", func(t *testing.T) {
		for _, id := range []domain.Identity{domain.Anonymous(), player} {
			_, _, err := domain.ResolvePartition(m, domain.PartitionSource("input"), domain.AppCaller(id, "tale"), json.RawMessage(`{"campaign": "ashfall"}`))
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		}
	})
	t.Run("input missing or malformed", func(t *testing.T) {
		_, _, err := domain.ResolvePartition(m, "", domain.AppCaller(operator, "tale"), json.RawMessage(`{}`))
		assert.True(t, hasDetail(err, "params.campaign", "required"), "%v", err)
		_, _, err = domain.ResolvePartition(m, "", domain.AppCaller(operator, "tale"), json.RawMessage(`{"campaign": "no spaces"}`))
		assert.True(t, hasDetail(err, "params.campaign", "format.partition"), "%v", err)
		_, _, err = domain.ResolvePartition(m, "", domain.AppCaller(operator, "tale"), json.RawMessage(`{"campaign": 7}`))
		assert.True(t, hasDetail(err, "params.campaign", "format.string"), "%v", err)
	})
	t.Run("identity attribute overrides the input", func(t *testing.T) {
		v, in, err := domain.ResolvePartition(m, domain.PartitionSource("identity.attr:campaign"), domain.AppCaller(player, "tale"), json.RawMessage(`{"campaign": "ashfall"}`))
		require.NoError(t, err)
		assert.Equal(t, "redmoor", v)
		assert.JSONEq(t, `{"campaign": "redmoor"}`, string(in))
	})
	t.Run("identity subject", func(t *testing.T) {
		v, _, err := domain.ResolvePartition(m, domain.PartitionSource("identity.subject"), domain.AppCaller(player, "tale"), nil)
		require.NoError(t, err)
		assert.Equal(t, "pat", v)
	})
	t.Run("identity without the value, or anonymous", func(t *testing.T) {
		_, _, err := domain.ResolvePartition(m, domain.PartitionSource("identity.attr:tenant"), domain.AppCaller(player, "tale"), nil)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		_, _, err = domain.ResolvePartition(m, domain.PartitionSource("identity.subject"), domain.AppCaller(domain.Anonymous(), "tale"), nil)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	})
}

func TestPartitionSourceValidates(t *testing.T) {
	for from, ok := range map[string]bool{"": true, "input": true, "identity.subject": true, "identity.attr:campaign": true, "identity.partition": true, "identity.attr:": false, "header": false} {
		src := domain.PartitionSource(from)
		assert.Equal(t, ok, src.Valid(), from)
	}
	_, err := domain.ParseManifest(json.RawMessage(`{"app": "rpg", "roots": ["table"], "agents": {"table": {"modules": {}}},
		"inputs": {"campaign": "string"}, "session": {"partition": {"by": "campaign", "from": "cookie"}, "exposed": ["table"]}}`))
	require.Error(t, err)
	assert.True(t, hasDetail(err, "session.partition.from", "enum"), "%v", domain.As(err).Details)
}

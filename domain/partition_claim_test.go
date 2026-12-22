package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The partition claim (docs/2026-10-04-design-access.md §6): a token bound to a
// partition stands in that partition and nowhere else; a token without one
// stands wherever it did before.
func TestIdentityStandsIn(t *testing.T) {
	free := domain.Identity{Subject: "pat", Audience: "player"}
	bound := domain.Identity{Subject: "pat", Audience: "player", Partition: "acme"}
	operator := domain.Identity{Subject: "op", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll, domain.ScopeAdminWrite}, Partition: "acme"}

	for _, p := range []string{"", "acme", "globex"} {
		assert.NoError(t, free.StandsIn(p), "no claim stands anywhere: %q", p)
	}
	assert.NoError(t, bound.StandsIn("acme"))
	for _, p := range []string{"globex", ""} {
		err := bound.StandsIn(p)
		require.Error(t, err, p)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		assert.True(t, hasDetail(err, "partition", domain.CodePartitionClaim), "%v", domain.As(err).Details)
	}
	// the claim is a fact about the token, not a scope: an operator's is
	// binding too
	assert.True(t, domain.HasCode(operator.StandsIn("globex"), domain.CodeForbidden))
	assert.NoError(t, operator.StandsIn("acme"))
}

func TestDelegatedKeepsTheActorsClaim(t *testing.T) {
	person := domain.Identity{Subject: "pat", Audience: "player"}
	bff := domain.Identity{Subject: "bff", Audience: domain.AudienceService, Partition: "acme"}
	got := domain.Delegated(person, bff)
	assert.Equal(t, "acme", got.Partition, "a bound service acting for someone stays bound")
	assert.Equal(t, "", domain.Delegated(person, domain.Identity{Subject: "bff", Audience: domain.AudienceService}).Partition)
}

func TestResolvePartitionFromTheClaim(t *testing.T) {
	m := partitionManifest(t, "campaign")
	src := domain.PartitionSource(domain.PartitionFromClaim)
	bound := domain.Identity{Subject: "pat", Audience: "player", Partition: "redmoor"}

	assert.True(t, src.Valid())
	assert.True(t, src.FromIdentity())

	t.Run("the claim is the partition", func(t *testing.T) {
		v, in, err := domain.ResolvePartition(m, src, domain.AppCaller(bound, "tale"), json.RawMessage(`{"level": 2}`))
		require.NoError(t, err)
		assert.Equal(t, "redmoor", v)
		assert.JSONEq(t, `{"campaign": "redmoor", "level": 2}`, string(in))
	})
	t.Run("an input naming the same partition is fine", func(t *testing.T) {
		v, _, err := domain.ResolvePartition(m, src, domain.AppCaller(bound, "tale"), json.RawMessage(`{"campaign": "redmoor"}`))
		require.NoError(t, err)
		assert.Equal(t, "redmoor", v)
	})
	t.Run("an input naming another partition is refused on the input", func(t *testing.T) {
		_, _, err := domain.ResolvePartition(m, src, domain.AppCaller(bound, "tale"), json.RawMessage(`{"campaign": "ashfall"}`))
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
		assert.True(t, hasDetail(err, "params.campaign", domain.CodePartitionClaim), "%v", domain.As(err).Details)
	})
	t.Run("a caller without the claim is forbidden, naming the source", func(t *testing.T) {
		for _, id := range []domain.Identity{{Subject: "pat", Audience: "player"}, domain.Anonymous(), {Subject: "op", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}} {
			_, _, err := domain.ResolvePartition(m, src, domain.AppCaller(id, "tale"), nil)
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
			found := false
			for _, d := range domain.As(err).Details {
				found = found || d.Field == "partition.from" && d.Value == domain.PartitionFromClaim
			}
			assert.True(t, found, "%v", domain.As(err).Details)
		}
	})
}

func TestResolvePartitionTheClaimNarrowsEverySource(t *testing.T) {
	m := partitionManifest(t, "campaign")
	operator := domain.Identity{Subject: "op", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}, Partition: "redmoor"}
	player := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"ashfall"}}, Partition: "redmoor"}

	// from the input, an operator bound to redmoor chooses only redmoor
	v, _, err := domain.ResolvePartition(m, "", domain.AppCaller(operator, "tale"), json.RawMessage(`{"campaign": "redmoor"}`))
	require.NoError(t, err)
	assert.Equal(t, "redmoor", v)
	_, _, err = domain.ResolvePartition(m, "", domain.AppCaller(operator, "tale"), json.RawMessage(`{"campaign": "ashfall"}`))
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)

	// from an attribute that names another partition than the claim
	_, _, err = domain.ResolvePartition(m, domain.PartitionSource("identity.attr:campaign"), domain.AppCaller(player, "tale"), nil)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)

	// an app with no partition is outside every claim
	_, _, err = domain.ResolvePartition(partitionManifest(t, ""), "", domain.AppCaller(player, "tale"), nil)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

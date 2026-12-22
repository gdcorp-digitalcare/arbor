package catalogtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func pf(v float64) *float64 { return &v }

// cfProvider is a provider with every field set.
func cfProvider() catalog.Provider {
	return catalog.Provider{
		Name: "cf", API: "chat", BaseURL: "https://gw.example/v1/${ACCOUNT}/compat", APIKey: "${CF_KEY}",
		Headers: map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}"},
		Note:    "the fleet's gateway",
		Models: []catalog.ProviderModel{
			{ID: "llama-3.3", Price: &domain.ModelPrice{Input: pf(0.3), Output: pf(0.6), CacheRead: pf(0), CacheWrite: pf(0)}},
			{ID: "qwen3.8-27b", Offered: true, Note: "cheap, fast", Reasoning: "low"},
		},
		Listing: catalog.ListingUnavailable, ListedAt: T0.Add(-time.Hour), UpdatedAt: T0, UpdatedBy: "ops@example",
	}
}

func normProvider(p catalog.Provider) catalog.Provider {
	p.ListedAt, p.UpdatedAt = p.ListedAt.UTC(), p.UpdatedAt.UTC()
	return p
}

// testProviders: none is not_found.provider and an empty list; a put is
// read back field for field; a second put of the name replaces it; the
// caller's maps and lists are theirs, and a reader's are the reader's.
func testProviders(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetProvider(ctx, "cf")
	assert.True(t, domain.HasCode(err, "not_found.provider"), "%v", err)
	all, err := s.ListProviders(ctx)
	require.NoError(t, err)
	assert.NotNil(t, all)
	assert.Empty(t, all)

	p := cfProvider()
	require.NoError(t, s.PutProvider(ctx, p))
	p.Headers["cf-aig-authorization"] = "changed"
	p.Models[1].Offered = false
	got, err := s.GetProvider(ctx, "cf")
	require.NoError(t, err)
	assert.Equal(t, cfProvider(), normProvider(got), "stored as given, every field")
	got.Headers["x"] = "y"
	got.Models[0].ID = "mutated"
	again, err := s.GetProvider(ctx, "cf")
	require.NoError(t, err)
	assert.Equal(t, cfProvider(), normProvider(again), "a reader's copy is the reader's")

	bare := catalog.Provider{Name: "cf", API: "anthropic", UpdatedAt: T0.Add(time.Minute)}
	require.NoError(t, s.PutProvider(ctx, bare))
	got, err = s.GetProvider(ctx, "cf")
	require.NoError(t, err)
	assert.Equal(t, "anthropic", got.API, "a put replaces the record")
	assert.Empty(t, got.Headers)
	assert.Empty(t, got.Models)
	assert.True(t, got.ListedAt.IsZero())
	assert.True(t, got.UpdatedAt.Equal(T0.Add(time.Minute)))
}

// testListProviders: every provider, ordered by name.
func testListProviders(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	for _, name := range []string{"local", "anthropic", "cf"} {
		p := cfProvider()
		p.Name = name
		require.NoError(t, s.PutProvider(ctx, p))
	}
	all, err := s.ListProviders(ctx)
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{"anthropic", "cf", "local"}, []string{all[0].Name, all[1].Name, all[2].Name})
	want := cfProvider()
	want.Name = "local"
	assert.Equal(t, want, normProvider(all[2]), "listed whole")
}

// testDeleteProvider: a delete removes the one named and says so; a name
// not there is false, not an error.
func testDeleteProvider(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutProvider(ctx, cfProvider()))
	other := cfProvider()
	other.Name = "local"
	require.NoError(t, s.PutProvider(ctx, other))
	deleted, err := s.DeleteProvider(ctx, "cf")
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = s.DeleteProvider(ctx, "cf")
	require.NoError(t, err)
	assert.False(t, deleted, "already gone")
	_, err = s.GetProvider(ctx, "cf")
	assert.True(t, domain.HasCode(err, "not_found.provider"), "%v", err)
	all, err := s.ListProviders(ctx)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "local", all[0].Name)
}

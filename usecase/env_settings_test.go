package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// views/settings: where the configuration came from (the newest put), the
// providers with their open circuits, each model's price and its source,
// the audiences with their scopes and rows' origin, the identities apart
// from the pending invites, the tunables, the reference.
func TestEnvSettings_OneReadOfTheSettingsPage(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	one := 1.0
	price := domain.ModelPrice{Input: &one}
	views := usecase.EnvViews{Clock: fixedClock{now},
		Nodes: func(context.Context) ([]usecase.NodeStatus, error) {
			return []usecase.NodeStatus{{NodeReflection: domain.NodeReflection{ID: "n1", Seen: now, StartedAt: now.Add(-time.Hour), Version: domain.NodeVersion{Version: "0.4.0"},
				Circuits: []domain.NodeCircuit{{Key: "abc|m1", State: "open", Since: now.Add(-time.Minute)}}}}}, nil
		},
		Settings: usecase.EnvSettingsReads{
			Providers: func(context.Context) ([]usecase.ProviderView, error) {
				return []usecase.ProviderView{{Provider: catalog.Provider{Name: "cf", API: "chat", UpdatedAt: now.Add(-2 * time.Hour), UpdatedBy: "ops"},
					Models: []usecase.ProviderModelView{{ProviderModel: catalog.ProviderModel{ID: "m1"}, SheetPrice: &price}, {ProviderModel: catalog.ProviderModel{ID: "m2", Price: &price}}, {ProviderModel: catalog.ProviderModel{ID: "m3"}}}}}, nil
			},
			PriceSheet: func(context.Context) (usecase.PriceSheetResult, error) {
				return usecase.PriceSheetResult{Version: "v3", UpdatedAt: now.Add(-3 * time.Hour), By: "cfo"}, nil
			},
			Config: func(context.Context) (usecase.ConfigView, error) {
				return usecase.ConfigView{Writable: true, Keys: []usecase.ConfigKey{{Tunable: domain.Tunable{Key: "poll", Type: domain.TunableDuration, Default: "1s", Live: true}, Value: "2s", Set: true, UpdatedAt: now.Add(-time.Hour), By: "ana"}}}, nil
			},
			Identities: func(context.Context) ([]directory.ManagedIdentity, error) {
				r, lapses := now.Add(-time.Hour), now.Add(48*time.Hour)
				return []directory.ManagedIdentity{{Subject: "ana", Audience: domain.AudienceEmployee, RedeemedAt: &r}, {Subject: "bo", Audience: domain.AudienceEmployee, InviteExpiresAt: &lapses}}, nil
			},
			Capabilities: func(context.Context) domain.Capabilities {
				return domain.Capabilities{Auth: domain.AuthCapabilities{Chain: []string{"jwt"}}, Features: []domain.Capability{{Name: "fork"}}, Modules: []domain.ModuleInfo{{Name: "memory"}}}
			},
			Access: usecase.EnvAccessConfig{Operators: []domain.Audience{domain.AudienceEmployee}, Flagged: map[domain.Audience][]string{"staff": {"sessions:read"}},
				Resolved: map[domain.Audience][]string{domain.AudienceEmployee: {"admin:read"}, "staff": {"sessions:read"}, domain.AudienceAnonymous: {}}, BuiltIn: true},
			SettingsFile: []string{"settings.yaml"}, HTTPAllow: []string{"10.0.0.0/8"}, SchemaKeys: func() int { return 42 },
		}}
	v, err := views.SettingsView(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"settings.yaml"}, v.Source.Files)
	assert.Equal(t, now.Add(-time.Hour), *v.Source.BootedAt)
	assert.Equal(t, &usecase.EnvSettingsPut{At: now.Add(-time.Hour), By: "ana", What: "tunable:poll"}, v.Source.Changed, "the newest put")
	require.Len(t, v.Providers, 1)
	require.Len(t, v.Providers[0].Circuits, 1, "m1's circuit is open")
	assert.Equal(t, []usecase.EnvPriceRow{{Provider: "cf", Model: "m1", Price: &price, From: "sheet"}, {Provider: "cf", Model: "m2", Price: &price, From: "provider"}, {Provider: "cf", Model: "m3", From: "unpriced"}}, v.Prices.Rows)
	assert.Equal(t, []usecase.EnvAudience{{Audience: domain.AudienceAnonymous, Scopes: []string{}, From: "reserved"}, {Audience: domain.AudienceEmployee, Scopes: []string{"admin:read"}, Operator: true, From: "default"}, {Audience: "staff", Scopes: []string{"sessions:read"}, From: "flag"}}, v.Access.Audiences)
	require.Len(t, v.Access.Identities, 1)
	require.Len(t, v.Access.Invites, 1)
	assert.Equal(t, "bo", v.Access.Invites[0].Subject)
	if assert.NotNil(t, v.Access.Invites[0].InviteExpiresAt, "an invite says when it lapses") {
		assert.Equal(t, now.Add(48*time.Hour), *v.Access.Invites[0].InviteExpiresAt)
	}
	assert.Equal(t, &usecase.EnvSettingsPut{At: now.Add(-3 * time.Hour), By: "cfo", What: "price_sheet"}, v.Prices.Put, "the price sheet's put names who put it")
	assert.True(t, v.Access.Issuer.BuiltIn)
	assert.True(t, v.Tunables.Writable)
	require.Len(t, v.Tunables.Rows, 1)
	assert.Equal(t, usecase.EnvReference{Modules: []usecase.EnvModule{{Name: "memory", Kind: "resource"}}, Features: []string{"fork"}, HTTPAllow: []string{"10.0.0.0/8"}, SchemaKeys: 42}, v.Reference)
}

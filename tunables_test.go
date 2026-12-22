package arbor_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/runtime"
)

// The registry's defaults are the runtime's and the loop's own: a knob
// nobody set reads the same in the settings page as in the code.
func TestTunableDefaultsMatchTheCode(t *testing.T) {
	reg := domain.TunableKeys()
	def := func(k string) string {
		tk, ok := reg.Lookup(k)
		require.True(t, ok, k)
		return tk.Default
	}
	rc := runtime.DefaultConfig("n")
	assert.Equal(t, rc.IdleHibernate.String(), def(domain.TunableIdleHibernate))
	assert.Equal(t, strconv.Itoa(rc.MaxResidents), def(domain.TunableMaxResidents))
	assert.Equal(t, rc.StallTimeout.String(), def(domain.TunableStallTimeout))
	assert.Equal(t, rc.MaxTurnDuration.String(), def(domain.TunableMaxTurnDuration))
	assert.Equal(t, rc.PollInterval.String(), def(domain.TunablePollInterval))
	assert.Equal(t, rc.LeaseTTL.String(), def(domain.TunableLeaseTTL))
	assert.Equal(t, rc.ReflectInterval.String(), def(domain.TunableReflectInterval))
	assert.Equal(t, rc.StoreWait.String(), def(domain.TunableStoreWait))
	assert.Equal(t, strconv.Itoa(loop.DefaultMaxParallelTools), def(domain.TunableMaxParallelTool))
	assert.Equal(t, strconv.Itoa(loop.DefaultMaxCalls), def(domain.TunableMaxCalls))
	assert.Equal(t, "stream", def(domain.TunableNodeEvents))
	assert.Equal(t, "artifacts", def(domain.TunableExchanges))
}

// Build wires the fleet store by default, static on request, another
// with WithTunables; the node boots its event and exchange knobs from
// the flags; and the version comes from the describer.
func TestBuildWiresTunablesAndVersion(t *testing.T) {
	ctx := context.Background()
	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Secret: "test", NodeEvents: "off", Exchanges: "off"},
		arbor.WithDescriber(func(context.Context) domain.NodeVersion {
			return domain.NodeVersion{Version: "v-described", Provider: "test"}
		}))
	require.NoError(t, err)
	assert.True(t, a.Tunables.Writable(), "fleet by default")
	assert.Equal(t, "off", a.Node.Tunable(domain.TunableNodeEvents))
	assert.Equal(t, "off", a.Node.Tunable(domain.TunableExchanges))
	assert.Equal(t, domain.NodeVersion{Version: "v-described", Provider: "test"}, a.Node.Reflection().Version)
	assert.Equal(t, "30s", a.Node.Reflection().Config[domain.TunableLeaseTTL])

	ctx = domain.WithIdentity(ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}})
	row, err := a.SetConfig.Do(ctx, domain.TunableMaxCalls, "10")
	require.NoError(t, err)
	assert.Equal(t, "10", row.Value)
	view, err := a.ReadConfig.Do(ctx)
	require.NoError(t, err)
	assert.True(t, view.Writable)

	s, err := arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test", Tunables: "static"})
	require.NoError(t, err)
	assert.False(t, s.Tunables.Writable())
	_, err = s.SetConfig.Do(ctx, domain.TunableMaxCalls, "10")
	assert.True(t, domain.HasCode(err, domain.CodeReadOnly), err.Error())

	own := domain.NewStaticTunables(map[string]string{domain.TunableMaxCalls: "7"})
	f, err := arbor.New(ctx, arbor.Config{InMemory: true, Secret: "test"}, arbor.WithTunables(own))
	require.NoError(t, err)
	assert.Same(t, own, f.Tunables.(*domain.StaticTunables))

	_, err = arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test", Tunables: "etcd"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "unknown store")
	_, err = arbor.Build(ctx, arbor.Config{InMemory: true, Secret: "test", NodeEvents: "kafka"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "unknown node-events mode")
}

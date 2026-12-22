package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/tunablestest"
)

func TestStaticTunables_Contract(t *testing.T) {
	tunablestest.Run(t, func(t *testing.T, seed map[string]string) domain.Tunables {
		return domain.NewStaticTunables(seed)
	})
}

// The registry validates by type and canonicalizes, so "3m" and "180s"
// are the same setting; an unknown key is not_found, a bad value is
// req.invalid on field "value".
func TestTunableRegistryCanonical(t *testing.T) {
	reg := domain.TunableKeys()
	for _, c := range []struct{ key, in, want string }{
		{domain.TunableIdleHibernate, "3m", "3m0s"},
		{domain.TunableIdleHibernate, " 180s ", "3m0s"},
		{domain.TunableMaxResidents, "064", "64"},
		{domain.TunableNodeEvents, "off", "off"},
		{domain.TunableExchanges, "artifacts", "artifacts"},
		{domain.TunableStoreWait, "0.5s", "500ms"},
	} {
		got, err := reg.Canonical(c.key, c.in)
		require.NoError(t, err, c.key+"="+c.in)
		assert.Equal(t, c.want, got, c.key+"="+c.in)
	}
	for _, c := range []struct{ key, in, rule string }{
		{domain.TunableIdleHibernate, "soon", "duration"},
		{domain.TunableIdleHibernate, "0s", "positive"},
		{domain.TunableMaxResidents, "many", "int"},
		{domain.TunableMaxResidents, "-1", "positive"},
		{domain.TunableNodeEvents, "kafka", "enum"},
		{domain.TunableStoreWait, "0s", "positive"},
		{domain.TunableStoreWait, "soon", "duration"},
	} {
		_, err := reg.Canonical(c.key, c.in)
		require.Error(t, err, c.key+"="+c.in)
		assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
		de := domain.As(err)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "value", de.Details[0].Field)
		assert.Equal(t, c.rule, de.Details[0].Code)
	}
	_, err := reg.Canonical("runtime.nope", "1")
	assert.True(t, domain.HasCode(err, "not_found.tunable"), err.Error())
}

// Every default is canonical, keys are unique, and the order is stable.
func TestTunableKeysAreWellFormed(t *testing.T) {
	reg := domain.TunableKeys()
	all := reg.All()
	require.NotEmpty(t, all)
	assert.Equal(t, domain.TunableIdleHibernate, all[0].Key, "registry order is display order")
	for _, k := range all {
		got, ok := reg.Lookup(k.Key)
		require.True(t, ok)
		assert.Equal(t, k.Key, got.Key)
		c, err := k.Canonical(k.Default)
		require.NoError(t, err, k.Key)
		assert.Equal(t, k.Default, c, k.Key)
		assert.NotEmpty(t, k.Description, k.Key)
	}
	assert.Panics(t, func() {
		domain.NewTunableRegistry(domain.Tunable{Key: "a", Type: domain.TunableInt, Default: "1"}, domain.Tunable{Key: "a", Type: domain.TunableInt, Default: "1"})
	})
	assert.Panics(t, func() {
		domain.NewTunableRegistry(domain.Tunable{Key: "a", Type: domain.TunableDuration, Default: "5m"})
	}, "a non-canonical default")
}

// The store_wait threshold: 250ms unless set, live, a positive duration.
func TestTheStoreWaitTunable(t *testing.T) {
	k, ok := domain.TunableKeys().Lookup(domain.TunableStoreWait)
	require.True(t, ok)
	assert.Equal(t, "runtime.store_wait", k.Key)
	assert.Equal(t, domain.TunableDuration, k.Type)
	assert.Equal(t, "250ms", k.Default)
	assert.True(t, k.Live, "the node hands it to the store at every reflect tick")
}

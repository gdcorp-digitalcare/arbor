// Package tunablestest is the contract test suite for domain.Tunables: the
// static store and the fleet store over every ephemeral store run it.
package tunablestest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Factory builds a fresh store holding seed (its values; a static store
// keeps no metadata) for one test.
type Factory func(t *testing.T, seed map[string]string) domain.Tunables

var t0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

// T0 is the suite's clock origin; a factory over a clock starts it here.
func T0() time.Time { return t0 }

// Run executes the suite against stores built by f. The write scenarios
// branch on Writable: a writable store must take writes, a read-only one
// must refuse every write and change nothing.
func Run(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Factory){
		"ReadsWhatItHolds":         testReads,
		"WritesOrRefusesByHint":    testWrites,
		"UnsetOfAnUnsetKeyIsQuiet": testUnsetMissing,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f) })
	}
}

var ctx = context.Background()

func testReads(t *testing.T, f Factory) {
	s := f(t, map[string]string{domain.TunableIdleHibernate: "3m0s", domain.TunableMaxResidents: "64"})
	v, ok, err := s.Get(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "3m0s", v.Value)

	_, ok, err = s.Get(ctx, domain.TunableMaxCalls)
	require.NoError(t, err)
	assert.False(t, ok, "a key nobody set is not set")

	all, err := s.All(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	assert.Equal(t, "64", all[domain.TunableMaxResidents].Value)

	empty := f(t, nil)
	all, err = empty.All(ctx)
	require.NoError(t, err)
	assert.Empty(t, all, "an empty store lists nothing (and not nil-panics)")
}

func testWrites(t *testing.T, f Factory) {
	s := f(t, map[string]string{domain.TunableMaxResidents: "64"})
	at := t0.Add(time.Minute)
	err := s.Set(ctx, domain.TunableIdleHibernate, domain.TunableValue{Value: "90s", UpdatedAt: at, By: "ops@example"})
	if !s.Writable() {
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeReadOnly), err.Error())
		err = s.Unset(ctx, domain.TunableMaxResidents)
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeReadOnly), err.Error())
		all, err := s.All(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{domain.TunableMaxResidents: "64"}, values(all), "a refused write changes nothing")
		return
	}
	require.NoError(t, err)
	v, ok, err := s.Get(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "90s", v.Value, "the store keeps what it is given; canonicalizing is the caller's")
	assert.True(t, v.UpdatedAt.Equal(at), "updated_at round-trips: %v", v.UpdatedAt)
	assert.Equal(t, "ops@example", v.By)

	// A second set replaces value and metadata.
	require.NoError(t, s.Set(ctx, domain.TunableIdleHibernate, domain.TunableValue{Value: "2m0s", UpdatedAt: at.Add(time.Minute), By: "ops2"}))
	v, _, err = s.Get(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	assert.Equal(t, "2m0s", v.Value)
	assert.Equal(t, "ops2", v.By)

	all, err := s.All(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{domain.TunableMaxResidents: "64", domain.TunableIdleHibernate: "2m0s"}, values(all))
	assert.Equal(t, "ops2", all[domain.TunableIdleHibernate].By)

	require.NoError(t, s.Unset(ctx, domain.TunableMaxResidents))
	_, ok, err = s.Get(ctx, domain.TunableMaxResidents)
	require.NoError(t, err)
	assert.False(t, ok, "unset removes the value")
	all, err = s.All(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{domain.TunableIdleHibernate: "2m0s"}, values(all))
}

func testUnsetMissing(t *testing.T, f Factory) {
	s := f(t, nil)
	if !s.Writable() {
		t.Log("read-only store: the refusal is covered by WritesOrRefusesByHint")
		return
	}
	require.NoError(t, s.Unset(ctx, domain.TunableMaxCalls))
}

func values(m map[string]domain.TunableValue) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v.Value
	}
	return out
}

package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

type nodesFn func(context.Context) ([]usecase.NodeStatus, error)

func (f nodesFn) Do(ctx context.Context) ([]usecase.NodeStatus, error) { return f(ctx) }

func fleetOf(nodes ...usecase.NodeStatus) nodesFn {
	return func(context.Context) ([]usecase.NodeStatus, error) { return nodes, nil }
}

func node(id string, stale bool, cfg map[string]string) usecase.NodeStatus {
	return usecase.NodeStatus{NodeReflection: domain.NodeReflection{ID: id, Config: cfg}, Stale: stale}
}

func keyOf(t *testing.T, v usecase.ConfigView, key string) usecase.ConfigKey {
	t.Helper()
	for _, k := range v.Keys {
		if k.Key == key {
			return k
		}
	}
	t.Fatalf("no key %s", key)
	return usecase.ConfigKey{}
}

// ReadConfig lists every registered knob with the fleet's value (and who
// set it when), every fresh node's effective value, and whether they
// drifted: a node off the fleet's value, or nodes that disagree.
func TestReadConfigShowsValuesNodesAndDrift(t *testing.T) {
	clock := memory.NewClock(T0)
	store := catalog.Tunables(catmem.New(), clock)
	ctx := as(employee)
	require.NoError(t, store.Set(ctx, domain.TunableIdleHibernate, domain.TunableValue{Value: "3m0s", UpdatedAt: T0, By: "ops"}))
	require.NoError(t, store.Set(ctx, domain.TunablePollInterval, domain.TunableValue{Value: "5s", UpdatedAt: T0, By: "ops"}))

	u := usecase.ReadConfig{Tunables: store, Nodes: fleetOf(
		node("node-a", false, map[string]string{domain.TunableIdleHibernate: "3m0s", domain.TunablePollInterval: "1s", domain.TunableMaxResidents: "256"}),
		node("node-b", false, map[string]string{domain.TunableIdleHibernate: "3m0s", domain.TunablePollInterval: "1s", domain.TunableMaxResidents: "64"}),
		node("node-z", true, map[string]string{domain.TunableIdleHibernate: "9m0s"}),
	)}
	v, err := u.Do(ctx)
	require.NoError(t, err)
	assert.True(t, v.Writable)
	require.Len(t, v.Keys, len(domain.TunableKeys().All()), "every registered key, in registry order")
	assert.Equal(t, domain.TunableIdleHibernate, v.Keys[0].Key)

	idle := keyOf(t, v, domain.TunableIdleHibernate)
	assert.True(t, idle.Set)
	assert.Equal(t, "3m0s", idle.Value)
	assert.Equal(t, "ops", idle.By)
	assert.True(t, idle.UpdatedAt.Equal(T0))
	assert.True(t, idle.Live)
	assert.Equal(t, "5m0s", idle.Default)
	assert.Equal(t, map[string]string{"node-a": "3m0s", "node-b": "3m0s"}, idle.Nodes, "stale nodes are left out")
	assert.False(t, idle.Drift)

	poll := keyOf(t, v, domain.TunablePollInterval)
	assert.False(t, poll.Live)
	assert.True(t, poll.Drift, "boot-only: the fleet says 5s, the nodes still run 1s")

	maxRes := keyOf(t, v, domain.TunableMaxResidents)
	assert.False(t, maxRes.Set)
	assert.Equal(t, "", maxRes.Value)
	assert.True(t, maxRes.Drift, "nothing set, but the nodes disagree")

	calls := keyOf(t, v, domain.TunableMaxCalls)
	assert.Equal(t, map[string]string{}, calls.Nodes, "nodes that did not report a key are left out of it")
	assert.False(t, calls.Drift)

	enum := keyOf(t, v, domain.TunableNodeEvents)
	assert.Equal(t, []string{"stream", "off"}, enum.Enum)
}

// SetConfig validates through the registry, stores the canonical value with
// the caller and the time, and answers the key's row; UnsetConfig removes
// it. A read-only store refuses both with conflict.read_only.
func TestSetAndUnsetConfig(t *testing.T) {
	clock := memory.NewClock(T0)
	store := catalog.Tunables(catmem.New(), clock)
	read := usecase.ReadConfig{Tunables: store, Nodes: fleetOf(node("node-a", false, map[string]string{domain.TunableIdleHibernate: "5m0s"}))}
	set := usecase.SetConfig{Tunables: store, Clock: clock, Read: read}
	unset := usecase.UnsetConfig{Tunables: store, Read: read}
	ctx := as(employee)

	clock.Advance(time.Minute)
	row, err := set.Do(ctx, domain.TunableIdleHibernate, "3m")
	require.NoError(t, err)
	assert.Equal(t, "3m0s", row.Value, "canonical")
	assert.True(t, row.Set)
	assert.Equal(t, employee.Subject, row.By)
	assert.True(t, row.UpdatedAt.Equal(T0.Add(time.Minute)))
	assert.True(t, row.Drift, "the node has not picked it up yet")
	stored, ok, err := store.Get(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "3m0s", stored.Value)

	_, err = set.Do(ctx, domain.TunableIdleHibernate, "soon")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err.Error())
	assert.Equal(t, "value", domain.As(err).Details[0].Field)

	_, err = set.Do(ctx, "runtime.nope", "1")
	assert.True(t, domain.HasCode(err, "not_found.tunable"), err.Error())

	row, err = unset.Do(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	assert.False(t, row.Set)
	assert.Equal(t, "", row.Value)
	_, ok, err = store.Get(ctx, domain.TunableIdleHibernate)
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = unset.Do(ctx, "runtime.nope")
	assert.True(t, domain.HasCode(err, "not_found.tunable"), err.Error())

	static := domain.NewStaticTunables(nil)
	sread := usecase.ReadConfig{Tunables: static, Nodes: fleetOf()}
	v, err := sread.Do(ctx)
	require.NoError(t, err)
	assert.False(t, v.Writable)
	_, err = usecase.SetConfig{Tunables: static, Clock: clock, Read: sread}.Do(ctx, domain.TunableIdleHibernate, "3m")
	assert.True(t, domain.HasCode(err, domain.CodeReadOnly), err.Error())
	_, err = usecase.UnsetConfig{Tunables: static, Read: sread}.Do(ctx, domain.TunableIdleHibernate)
	assert.True(t, domain.HasCode(err, domain.CodeReadOnly), err.Error())
}

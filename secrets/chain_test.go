package secrets_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
)

// fallback is the node's environment as a test controls it.
type fallback map[string]string

func (f fallback) Resolve(_ context.Context, ref string) (string, error) {
	if v, ok := f[ref]; ok {
		return v, nil
	}
	return "", domain.NotFound("secret", ref)
}

func put(t *testing.T, p *secrets.Plane, scope domain.ScopeKey, name, value string) {
	t.Helper()
	_, err := p.Put(context.Background(), scope, name, value, "ops")
	require.NoError(t, err)
}

// A reference resolves most specific first: the participant's, the
// partition's, the app's, the environment's record, then the node's
// environment; with no context, the environment's scope alone.
func TestTheChainResolvesMostSpecificFirst(t *testing.T) {
	ctx := context.Background()
	p, _, clock := newPlane(t, &sealer{})
	c := secrets.NewChain(p, fallback{"jira": "from-process", "only_env_var": "process"}, clock, time.Minute, nil)
	in := domain.SecretContext{App: "support", Partition: "acme", Subject: "u_1"}

	v, err := c.ResolveIn(ctx, in, "jira")
	require.NoError(t, err)
	assert.Equal(t, "from-process", v, "nothing in the plane: the node's environment, as before")

	put(t, p, domain.EnvScope(), "jira", "env")
	put(t, p, domain.AppScope("support"), "jira", "app")
	put(t, p, domain.PartitionScope("support", "acme"), "jira", "partition")
	put(t, p, domain.ParticipantScope("support", "u_1"), "jira", "participant")
	for _, c2 := range []struct {
		in   domain.SecretContext
		want string
	}{
		{in, "participant"},
		{domain.SecretContext{App: "support", Partition: "acme"}, "partition"},
		{domain.SecretContext{App: "support", Partition: "other"}, "app"},
		{domain.SecretContext{App: "billing"}, "env"},
		{domain.SecretContext{}, "env"},
	} {
		v, err := c.ResolveIn(ctx, c2.in, "jira")
		require.NoError(t, err)
		assert.Equal(t, c2.want, v, "%+v", c2.in)
	}
	v, err = c.Resolve(ctx, "jira")
	require.NoError(t, err)
	assert.Equal(t, "env", v, "Resolve is the environment's scope")
	v, err = c.ResolveIn(ctx, in, "only_env_var")
	require.NoError(t, err)
	assert.Equal(t, "process", v)
	_, err = c.ResolveIn(ctx, in, "nowhere")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// A pinned reference reads its one scope and never the node's
// environment; a pin the context cannot fill is not found.
func TestAPinnedReferenceReadsItsScopeAlone(t *testing.T) {
	ctx := context.Background()
	p, _, clock := newPlane(t, nil)
	c := secrets.NewChain(p, fallback{"env/jira": "never", "jira": "process"}, clock, time.Minute, nil)
	put(t, p, domain.EnvScope(), "jira", "env")
	put(t, p, domain.AppScope("support"), "jira", "app")
	in := domain.SecretContext{App: "support"}

	v, err := c.ResolveIn(ctx, in, "env/jira")
	require.NoError(t, err)
	assert.Equal(t, "env", v)
	v, err = c.ResolveIn(ctx, in, "app/jira")
	require.NoError(t, err)
	assert.Equal(t, "app", v)
	_, err = c.ResolveIn(ctx, in, "partition/jira")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "no partition in the context: %v", err)
	_, err = c.ResolveIn(ctx, in, "participant/jira")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "no subject in the context: %v", err)
	_, err = c.ResolveIn(ctx, domain.SecretContext{App: "support", Partition: "acme"}, "partition/jira")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "pinned and absent: not the process's: %v", err)
}

// A body that names no record is the fallback's alone (an external
// manager's path).
func TestABodyThatNamesNoRecordGoesToTheFallback(t *testing.T) {
	p, _, clock := newPlane(t, nil)
	c := secrets.NewChain(p, fallback{"kv/data/jira": "vault"}, clock, time.Minute, nil)
	v, err := c.ResolveIn(context.Background(), domain.SecretContext{App: "a"}, "kv/data/jira")
	require.NoError(t, err)
	assert.Equal(t, "vault", v)
}

// The cache serves what it read for its TTL; another node's write is seen
// after it, this node's own at once (absent before included).
func TestTheCacheIsKeyedByVersionWithATTL(t *testing.T) {
	ctx := context.Background()
	p, store, clock := newPlane(t, nil)
	c := secrets.NewChain(p, fallback{}, clock, 30*time.Second, nil)
	_, err := c.Resolve(ctx, "tok")
	require.Error(t, err)
	put(t, p, domain.EnvScope(), "tok", "one")
	v, err := c.Resolve(ctx, "tok")
	require.NoError(t, err)
	assert.Equal(t, "one", v, "this node's write drops the negative entry at once")

	// another node writes (its own plane over the same database)
	other := &secrets.Plane{Store: store, Clock: clock}
	_, err = other.Put(ctx, domain.EnvScope(), "tok", "two", "ops")
	require.NoError(t, err)
	v, err = c.Resolve(ctx, "tok")
	require.NoError(t, err)
	assert.Equal(t, "one", v, "within the TTL, the cached value")
	clock.Advance(31 * time.Second)
	v, err = c.Resolve(ctx, "tok")
	require.NoError(t, err)
	assert.Equal(t, "two", v, "after it, the record's new version")

	_, err = p.Delete(ctx, domain.EnvScope(), "tok")
	require.NoError(t, err)
	_, err = c.Resolve(ctx, "tok")
	assert.Error(t, err, "a delete through this node is seen at once")
}

// A store that tells of changes drops another node's write at once.
func TestTheWatchDropsAnotherNodesWriteAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, store, clock := newPlane(t, nil)
	c := secrets.NewChain(p, fallback{}, clock, time.Hour, nil)
	put(t, p, domain.AppScope("abc"), "tok", "one")
	v, err := c.ResolveIn(ctx, domain.SecretContext{App: "abc"}, "tok")
	require.NoError(t, err)
	assert.Equal(t, "one", v)

	watching, dropped := make(chan struct{}), make(chan secrets.Change, 8)
	c.OnWatching(func() { close(watching) })
	c.OnDrop(func(ch secrets.Change) { dropped <- ch })
	go c.Watch(ctx, nil)
	select {
	case <-watching:
	case <-time.After(10 * time.Second): // a hang guard
		t.Fatal("the watch did not start")
	}
	other := &secrets.Plane{Store: store, Clock: clock}
	_, err = other.Put(ctx, domain.AppScope("abc"), "tok", "two", "ops")
	require.NoError(t, err)
	select {
	case <-dropped:
	case <-time.After(10 * time.Second): // a hang guard
		t.Fatal("no drop")
	}
	v, err = c.ResolveIn(ctx, domain.SecretContext{App: "abc"}, "tok")
	require.NoError(t, err)
	assert.Equal(t, "two", v)
}

// A store that is down is an error, never the node's environment in its
// place: a stale or wrong credential is worse than none.
func TestAStoreDownIsNotTheFallback(t *testing.T) {
	store := secretsmem.New()
	p := &secrets.Plane{Store: store, Clock: newClock()}
	c := secrets.NewChain(p, fallback{"tok": "process"}, newClock(), time.Minute, nil)
	store.Unavailable(true)
	_, err := c.Resolve(context.Background(), "tok")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}

// ResolveRef walks the chain in the call's context; a resolver that is no
// chain ignores the context.
func TestResolveRefPassesTheContext(t *testing.T) {
	ctx := context.Background()
	p, _, clock := newPlane(t, nil)
	c := secrets.NewChain(p, fallback{}, clock, time.Minute, nil)
	put(t, p, domain.AppScope("abc"), "tok", "app-a")
	v, err := secrets.ResolveRef(ctx, c, domain.SecretContext{App: "abc"}, "secret:tok")
	require.NoError(t, err)
	assert.Equal(t, "app-a", v)
	v, err = secrets.ResolveRef(ctx, fallback{"tok": "plain"}, domain.SecretContext{App: "abc"}, "secret:tok")
	require.NoError(t, err)
	assert.Equal(t, "plain", v)
	v, err = secrets.ResolveRef(ctx, c, domain.SecretContext{}, "literal")
	require.NoError(t, err)
	assert.Equal(t, "literal", v)
}

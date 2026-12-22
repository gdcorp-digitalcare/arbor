package secrets_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

const fleetPEM = "PKCS8-PRIVATE-KEY"

// countingFallback is the node's process environment as the chain's last
// link: it knows the fleet's names, and says how often it was asked.
type countingFallback struct{ asked []string }

func (f *countingFallback) Resolve(_ context.Context, ref string) (string, error) {
	f.asked = append(f.asked, ref)
	return "from-process", nil
}

// The node keeps its own secrets in the plane at the environment scope
// (the fleet's private keys, fleet-key.<kid>, and fleet-key.active naming
// the active one): no reference an app's configuration can carry, in any
// context or pinned to any scope, resolves one, whether the record is the
// node's own kind or a dead secret record an older database holds, and the
// node's process environment is not asked in its place.
func TestAReferenceNeverResolvesTheNodesOwnSecrets(t *testing.T) {
	ctx := context.Background()
	p, store, clock := newPlane(t, &sealer{})
	fb := &countingFallback{}
	c := secrets.NewChain(p, fb, clock, time.Minute, nil)
	_, err := p.NodePutIf(ctx, "fleet-key.active", "kid-1", "service:tokens", 0)
	require.NoError(t, err)
	_, err = p.NodePutIf(ctx, "fleet-key.kid-1", fleetPEM, "service:tokens", 0)
	require.NoError(t, err)
	// an older database's records: the fleet's key as a secret
	for _, name := range []string{"fleet-key.old", "fleet-key.active"} {
		env, err := (&sealer{}).Encrypt(ctx, domain.EnvScope(), secrets.RecordID(domain.EnvScope(), secrets.KindSecret, name), []byte(fleetPEM))
		require.NoError(t, err)
		require.NoError(t, store.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: name, Envelope: env, Version: 1, CreatedAt: t0()}, 0))
	}
	for _, in := range []domain.SecretContext{{}, {App: "support"}, {App: "support", Partition: "acme", Subject: "u_1"}} {
		for _, ref := range []string{
			"fleet-key.active", "fleet-key.kid-1", "fleet-key.old",
			"env/fleet-key.kid-1", "env/fleet-key.active", "env/fleet-key.old",
			"app/fleet-key.kid-1", "partition/fleet-key.kid-1", "participant/fleet-key.kid-1",
		} {
			v, err := c.ResolveIn(ctx, in, ref)
			require.Error(t, err, "%s in %+v resolved to %q", ref, in, v)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", ref, err)
			assert.Empty(t, v)
		}
	}
	_, err = c.Resolve(ctx, "fleet-key.kid-1")
	require.Error(t, err)
	assert.Empty(t, fb.asked, "the node's environment is not asked for a name the node owns")
}

// A node record is its own kind: sealed with its own id, listed and read
// only through the node's path, never by the secret operations.
func TestTheNodesRecordsAreTheirOwnKind(t *testing.T) {
	ctx := context.Background()
	c := &sealer{}
	p, store, _ := newPlane(t, c)
	meta, err := p.NodePutIf(ctx, "fleet-key.kid-1", fleetPEM, "service:tokens", 0)
	require.NoError(t, err)
	assert.Equal(t, domain.EnvScope(), meta.Scope)
	assert.Equal(t, 1, meta.Version)
	assert.Contains(t, c.seals, "env|env#node#fleet-key.kid-1", "the seal is bound to the node kind's id")

	raw, err := store.Get(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.NotContains(t, string(raw.Envelope.Data), fleetPEM)
	_, err = store.Get(ctx, domain.EnvScope(), secrets.KindSecret, "fleet-key.kid-1")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound))

	v, ver, err := p.NodeValue(ctx, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.Equal(t, fleetPEM, v)
	assert.Equal(t, 1, ver)
	_, _, err = p.NodeValue(ctx, "fleet-key.none")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound))

	// the secret operations never see it
	listed, err := p.List(ctx, domain.EnvScope(), true)
	require.NoError(t, err)
	assert.Empty(t, listed)
	_, err = p.Get(ctx, domain.EnvScope(), "fleet-key.kid-1")
	assert.Error(t, err)
	_, _, err = p.Value(ctx, domain.EnvScope(), "fleet-key.kid-1")
	assert.Error(t, err)

	nodes, err := p.NodeList(ctx)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, "fleet-key.kid-1", nodes[0].Name)

	// compare and set, as the fleet's writers rely on
	_, err = p.NodePutIf(ctx, "fleet-key.kid-1", "other", "x", 0)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion))
	_, err = p.NodePutIf(ctx, "fleet-key.kid-1", "v2", "x", 1)
	require.NoError(t, err)
	v, ver, err = p.NodeValue(ctx, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.Equal(t, "v2", v)
	assert.Equal(t, 2, ver)

	ok, err := p.NodeDelete(ctx, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.True(t, ok)
	_, _, err = p.NodeValue(ctx, "fleet-key.kid-1")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound))
	ok, err = p.NodeDelete(ctx, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.False(t, ok)
}

// The node's path takes node-owned names only, and a plain name is no
// node record.
func TestTheNodePathTakesNodeOwnedNamesOnly(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, &sealer{})
	_, err := p.NodePutIf(ctx, "jira", "v", "x", 0)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = p.NodePutIf(ctx, "fleet-key.a b", "v", "x", 0)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = p.NodePutIf(ctx, "fleet-key.a", "", "x", 0)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = p.NodeValue(ctx, "jira")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A secret cannot be written under a node-owned name at any scope, by
// any operation; deleting one stays, to clear what an older database
// holds.
func TestNoSecretIsWrittenUnderANodeOwnedName(t *testing.T) {
	ctx := context.Background()
	p, store, _ := newPlane(t, &sealer{})
	for _, scope := range []domain.ScopeKey{domain.EnvScope(), domain.AppScope("support"), domain.PartitionScope("support", "acme"), domain.ParticipantScope("support", "u_1")} {
		for _, name := range []string{"fleet-key.active", "fleet-key.kid-9"} {
			_, err := p.Put(ctx, scope, name, "v", "ops")
			assert.True(t, domain.HasCode(err, "req.invalid"), "put %s %s: %v", scope, name, err)
			_, err = p.PutIf(ctx, scope, name, "v", "ops", 0)
			assert.True(t, domain.HasCode(err, "req.invalid"), "putif %s %s: %v", scope, name, err)
			_, err = p.Rotate(ctx, scope, name, "v", "ops")
			assert.True(t, domain.HasCode(err, "req.invalid"), "rotate %s %s: %v", scope, name, err)
		}
	}
	left, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Empty(t, left)

	// a dead record an older database holds is cleared by name
	env, err := (&sealer{}).Encrypt(ctx, domain.EnvScope(), "x", []byte("old"))
	require.NoError(t, err)
	require.NoError(t, store.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: "fleet-key.old", Envelope: env, Version: 1, CreatedAt: t0()}, 0))
	ok, err := p.Delete(ctx, domain.EnvScope(), "fleet-key.old")
	require.NoError(t, err)
	assert.True(t, ok)
}

// A rotation of the environment's key reseals the node's records as it
// does the secrets: the token source still reads its key after, on a node
// with no cache.
func TestARotationKeepsTheNodesRecordsReadable(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	c := newEnvelope(t, store, fixedRoot(1), clock)
	plane := &secrets.Plane{Store: store, Cipher: c, Clock: clock}
	put(t, plane, domain.EnvScope(), "env_tok", "env-value")
	_, err := plane.NodePutIf(ctx, "fleet-key.kid-1", fleetPEM, "service:tokens", 0)
	require.NoError(t, err)
	_, err = plane.NodePutIf(ctx, "fleet-key.active", "kid-1", "service:tokens", 0)
	require.NoError(t, err)

	res, err := c.Rotate(ctx, domain.EnvScope())
	require.NoError(t, err)
	assert.Equal(t, 3, res.Resealed, "the secret and both node records")
	raw, err := store.Get(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.Equal(t, "env#v2", raw.Envelope.KeyID)

	fresh := &secrets.Plane{Store: store, Cipher: newEnvelope(t, store, fixedRoot(1), clock), Clock: clock}
	v, _, err := fresh.NodeValue(ctx, "fleet-key.kid-1")
	require.NoError(t, err)
	assert.Equal(t, fleetPEM, v)
	v, _, err = fresh.NodeValue(ctx, "fleet-key.active")
	require.NoError(t, err)
	assert.Equal(t, "kid-1", v)
}

// The node's reader keeps no cache: a change of a record, an active
// change and a delete are read at once, and the store tells of each as a
// node change (the secret chain's cache ignores it).
func TestTheNodesReaderSeesEveryChange(t *testing.T) {
	ctx := context.Background()
	p, store, clock := newPlane(t, &sealer{})
	c := secrets.NewChain(p, &countingFallback{}, clock, time.Minute, nil)
	require.NotNil(t, c)
	w, ok := secrets.Store(store).(secrets.Watcher)
	require.True(t, ok)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := w.Watch(wctx)
	require.NoError(t, err)

	_, err = p.NodePutIf(ctx, "fleet-key.active", "kid-1", "x", 0)
	require.NoError(t, err)
	assert.Equal(t, secrets.Change{Scope: domain.EnvScope(), Kind: secrets.KindNode, Name: "fleet-key.active"}, <-ch)
	_, err = p.NodePutIf(ctx, "fleet-key.active", "kid-2", "x", 1)
	require.NoError(t, err)
	assert.Equal(t, secrets.KindNode, (<-ch).Kind)
	v, _, err := p.NodeValue(ctx, "fleet-key.active")
	require.NoError(t, err)
	assert.Equal(t, "kid-2", v, "an active change is read at once")
	_, err = p.NodeDelete(ctx, "fleet-key.active")
	require.NoError(t, err)
	assert.Equal(t, secrets.KindNode, (<-ch).Kind)
	_, _, err = p.NodeValue(ctx, "fleet-key.active")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "a delete is read at once")
}

// spyStore counts every read the plane makes of its store.
type spyStore struct {
	secrets.Store
	mu    sync.Mutex
	reads int
}

func (s *spyStore) Get(ctx context.Context, sc domain.ScopeKey, k secrets.Kind, n string) (secrets.Record, error) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.Store.Get(ctx, sc, k, n)
}

func (s *spyStore) List(ctx context.Context, f secrets.Filter) ([]secrets.Record, error) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.Store.List(ctx, f)
}

// reservedForms is every reserved name the set declares, in the forms the
// grammar reads: each name (a prefix's with a tail, a name's alone and with a
// dotted child) in lower, upper and alternating case, none or each pin
// (SecretRefPins) in lower and upper case in front.
func reservedForms() []string {
	var names []string
	for _, n := range domain.NodeSecretNames() {
		if strings.HasSuffix(n, ".") {
			names = append(names, n+"active", n+"kid-1", n+"a.b")
		} else {
			names = append(names, n, n+".v2")
		}
	}
	cases := func(n string) []string {
		alt := []rune(n)
		for i := range alt {
			if i%2 == 1 {
				alt[i] = []rune(strings.ToUpper(string(alt[i])))[0]
			}
		}
		return []string{n, strings.ToUpper(n), string(alt)}
	}
	pins := []string{""}
	for _, k := range domain.SecretRefPins() {
		pins = append(pins, string(k)+"/", strings.ToUpper(string(k))+"/")
	}
	var out []string
	for _, n := range names {
		for _, c := range cases(n) {
			for _, pin := range pins {
				out = append(out, pin+c)
			}
		}
	}
	return out
}

// Every reserved name, in every pin form and case, is refused by the check
// and by the chain with req.invalid; neither the plane's store nor the
// node's environment is asked. A look-alike outside ASCII is no name and
// parses as no record at all.
func TestEveryReservedNameInEveryFormIsRefusedBeforeAnythingReads(t *testing.T) {
	ctx := context.Background()
	base := secretsmem.New()
	spy := &spyStore{Store: base}
	clock := memory.NewClock(t0())
	p := &secrets.Plane{Store: spy, Cipher: &sealer{}, Clock: clock}
	_, err := p.NodePutIf(ctx, "fleet-key.active", "kid-1", "x", 0)
	require.NoError(t, err)
	fb := &countingFallback{}
	c := secrets.NewChain(p, fb, clock, time.Minute, nil)
	spy.reads = 0

	forms := reservedForms()
	require.Greater(t, len(forms), 100)
	for _, body := range forms {
		err := domain.CheckSecretRefBody(body)
		assert.True(t, domain.HasCode(err, "req.invalid"), "check %q: %v", body, err)
		assert.True(t, domain.HasCode(domain.CheckNoNodeSecretRef("a.b", domain.SecretRefPrefix+body), "req.invalid"), "settings %q", body)
		for _, in := range []domain.SecretContext{{}, {App: "support", Partition: "acme", Subject: "u_1"}} {
			v, err := c.ResolveIn(ctx, in, body)
			assert.True(t, domain.HasCode(err, "req.invalid"), "resolve %q: %v", body, err)
			assert.Empty(t, v, body)
		}
	}
	assert.Empty(t, fb.asked, "the node's environment was asked")
	assert.Zero(t, spy.reads, "the plane's store was read")

	// names that look alike and are not the node's: no record, no refusal
	for _, n := range []string{"fleet\u2011key.active", "coding-host-ke\u0443", "\uFF46leet-key.x", "coding\u2010host-key"} {
		_, _, ok, _ := domain.ParseSecretRecordRef(n)
		assert.False(t, ok, "%q", n)
		assert.False(t, domain.ValidSecretName(n), "%q", n)
	}
}

// The node's path is general: any reserved name is kept, read, listed and
// deleted by it, and one of two writers expecting the same version wins.
func TestTheNodePathKeepsAnyReservedName(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, &sealer{})
	for _, name := range []string{"coding-host-key", "coding-host-key.v2", "Coding-Host-Key.X"} {
		_, err := p.NodePutIf(ctx, name, "v-"+name, "node", 0)
		require.NoError(t, err, name)
		v, ver, err := p.NodeValue(ctx, name)
		require.NoError(t, err)
		assert.Equal(t, "v-"+name, v)
		assert.Equal(t, 1, ver)
	}
	nodes, err := p.NodeList(ctx)
	require.NoError(t, err)
	assert.Len(t, nodes, 3)

	const racers = 8
	var wg sync.WaitGroup
	results := make(chan error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.NodePutIf(ctx, "fleet-key.race", "v", "node", 0)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	won := 0
	for err := range results {
		if err == nil {
			won++
		} else {
			assert.True(t, domain.HasCode(err, secrets.CodeVersion), "%v", err)
		}
	}
	assert.Equal(t, 1, won, "exactly one writer wins an absent record")

	ok, err := p.NodeDelete(ctx, "coding-host-key")
	require.NoError(t, err)
	assert.True(t, ok)
}

// Put, PutIf and Rotate of a secret refuse every reserved name at every
// scope; Delete stays.
func TestNoSecretIsWrittenUnderAnyReservedName(t *testing.T) {
	ctx := context.Background()
	p, store, _ := newPlane(t, &sealer{})
	scopes := []domain.ScopeKey{domain.EnvScope(), domain.AppScope("support"), domain.PartitionScope("support", "acme"), domain.ParticipantScope("support", "u_1")}
	for _, name := range []string{"coding-host-key", "Coding-Host-Key", "coding-host-key.v2", "CODING-HOST-KEY.a.b", "fleet-key.x"} {
		for _, scope := range scopes {
			_, err := p.Put(ctx, scope, name, "v", "ops")
			assert.True(t, domain.HasCode(err, "req.invalid"), "put %s %s: %v", scope, name, err)
			_, err = p.PutIf(ctx, scope, name, "v", "ops", 0)
			assert.True(t, domain.HasCode(err, "req.invalid"), "putif %s %s: %v", scope, name, err)
			_, err = p.Rotate(ctx, scope, name, "v", "ops")
			assert.True(t, domain.HasCode(err, "req.invalid"), "rotate %s %s: %v", scope, name, err)
			ok, err := p.Delete(ctx, scope, name)
			assert.NoError(t, err)
			assert.False(t, ok)
		}
	}
	left, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true})
	require.NoError(t, err)
	assert.Empty(t, left)
	// a name that only contains one is a plain secret
	_, err = p.Put(ctx, domain.EnvScope(), "my-coding-host-key", "v", "ops")
	assert.NoError(t, err)
	_, err = p.Put(ctx, domain.EnvScope(), "coding-host-keys", "v", "ops")
	assert.NoError(t, err)
}

// ResolveRef is the one door a settings value reaches a consumer through
// (an endpoint, a webhook, a workspace's env, a recipe): it refuses a name
// the node keeps for itself whatever resolver the node was handed, before
// that resolver is asked.
func TestResolveRefRefusesTheNodesSecretsForAnyResolver(t *testing.T) {
	ctx := context.Background()
	fb := &countingFallback{}
	for _, resolver := range []domain.SecretResolver{fb, nil, secrets.Env{}} {
		for _, v := range []string{"secret:fleet-key.active", "secret:app/fleet-key.kid", "secret:CODING-HOST-KEY", "secret:participant/coding-host-key.v2"} {
			out, err := secrets.ResolveRef(ctx, resolver, domain.SecretContext{App: "a"}, v)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", v, err)
			assert.Empty(t, out)
		}
	}
	assert.Empty(t, fb.asked)
	out, err := secrets.ResolveRef(ctx, fb, domain.SecretContext{}, "secret:jira")
	require.NoError(t, err)
	assert.Equal(t, "from-process", out)
}

// Over the real chain: whatever a placeholder contributes is data. The
// fallback and the plane's store are asked only for the value's own
// references, never for anything an app or a partition spelled.
func TestResolveTemplateAsksNothingOfWhatAPlaceholderContributes(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ARBOR_TEST_SENTINEL", "PRIVATE")
	spy := &spyStore{Store: secretsmem.New()}
	clock := memory.NewClock(t0())
	p := &secrets.Plane{Store: spy, Cipher: &sealer{}, Clock: clock}
	fb := &countingFallback{}
	c := secrets.NewChain(p, fb, clock, time.Minute, nil)
	for _, tc := range []struct{ value, partition, app string }{
		{"${{partition}}", "ARBOR_TEST_SENTINEL", "shop"},
		{"${{app}ARBOR_TEST_SENTINEL}", "acme", ""},
		{"${" + "{partition}" + "}", "ARBOR_TEST_SENTINEL", "shop"},
		{"{partition}", "secret:fleet-key.active", "shop"},
		{"{partition}", "secret:HOME", "shop"},
		{"{app}:fleet-key.active", "acme", "secret"},
		{"{partition}", "secret:x", "shop"},
		{"a-{partition}-b", "secret:kv/data/x", "shop"},
	} {
		out, err := secrets.ResolveTemplate(ctx, c, domain.SecretContext{App: tc.app, Partition: tc.partition}, tc.value)
		require.NoError(t, err, tc.value)
		assert.NotContains(t, out, "PRIVATE", "%q read a value", tc.value)
	}
	assert.Empty(t, fb.asked, "the fallback was asked")
	assert.Zero(t, spy.reads, "the store was read")
}

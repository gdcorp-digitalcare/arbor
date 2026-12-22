package secrets_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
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

func fixedRoot(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func newEnvelope(t *testing.T, store secrets.Store, root []byte, clock domain.Clock) *secrets.EnvelopeCipher {
	t.Helper()
	c, err := secrets.NewEnvelopeCipher(store, root, clock)
	require.NoError(t, err)
	return c
}

func keyNames(t *testing.T, s secrets.Store, scope domain.ScopeKey) []string {
	t.Helper()
	rs, err := s.List(context.Background(), secrets.Filter{Scope: scope, Kind: secrets.KindKey})
	require.NoError(t, err)
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Name+"<"+r.Envelope.KeyID)
	}
	return out
}

// A value seals under its scope's key, made on first use and wrapped by
// its parent's up to the root: the environment's under the root, an app's
// under the environment's, a partition's under its app's. The store holds
// wrapped keys and sealed values, never a value.
func TestTheEnvelopeCipherSealsUnderTheScopesKey(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	c := newEnvelope(t, store, fixedRoot(1), memory.NewClock(t0()))
	scope := domain.PartitionScope("support", "acme")
	env, err := c.Encrypt(ctx, scope, "rec-1", []byte("tok-SECRET-plain"))
	require.NoError(t, err)
	assert.Equal(t, "app/support/partition/acme#v1", env.KeyID)
	assert.Equal(t, 1, env.Version)
	assert.False(t, bytes.Contains(env.Data, []byte("tok-SECRET-plain")))

	assert.Equal(t, []string{"v1<root"}, keyNames(t, store, domain.EnvScope()))
	assert.Equal(t, []string{"v1<env#v1"}, keyNames(t, store, domain.AppScope("support")))
	assert.Equal(t, []string{"v1<app/support#v1"}, keyNames(t, store, scope))

	out, err := c.Decrypt(ctx, scope, "rec-1", env)
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET-plain", string(out))

	// another node: no cache, the same root, the same database
	other := newEnvelope(t, store, fixedRoot(1), memory.NewClock(t0()))
	out, err = other.Decrypt(ctx, scope, "rec-1", env)
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET-plain", string(out))
}

// The scope and the record's id are bound in: the seal moved to another
// record or scope does not open; nor does it under another root.
func TestTheSealIsBoundToItsScopeAndRecord(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	c := newEnvelope(t, store, fixedRoot(1), memory.NewClock(t0()))
	env, err := c.Encrypt(ctx, domain.AppScope("a"), "rec-1", []byte("v"))
	require.NoError(t, err)
	_, err = c.Decrypt(ctx, domain.AppScope("a"), "rec-2", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "another record: %v", err)
	_, err = c.Decrypt(ctx, domain.AppScope("b"), "rec-1", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "another scope: %v", err)
	_, err = c.Decrypt(ctx, domain.AppScope("a"), "rec-1", domain.Envelope{KeyID: domain.IdentityKeyID, Data: []byte("v")})
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "a value in clear is not this cipher's: %v", err)

	wrongRoot := newEnvelope(t, store, fixedRoot(2), memory.NewClock(t0()))
	_, err = wrongRoot.Decrypt(ctx, domain.AppScope("a"), "rec-1", env)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "another root opens nothing: %v", err)
}

// Destroying a partition's key leaves what it sealed unreadable, on this
// node at once and on another once its key cache lapses or the change is
// told; its sibling and its app read on.
func TestADestroyedKeysValuesNeverOpen(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	a := newEnvelope(t, store, fixedRoot(1), clock)
	b := newEnvelope(t, store, fixedRoot(1), clock)
	acme, other, app := domain.PartitionScope("s", "acme"), domain.PartitionScope("s", "other"), domain.AppScope("s")
	seal := func(scope domain.ScopeKey) domain.Envelope {
		e, err := a.Encrypt(ctx, scope, "r", []byte("v-"+string(scope)))
		require.NoError(t, err)
		return e
	}
	eAcme, eOther, eApp := seal(acme), seal(other), seal(app)
	_, err := b.Decrypt(ctx, acme, "r", eAcme)
	require.NoError(t, err, "b has the key in its cache now")

	require.NoError(t, a.Destroy(ctx, acme))
	assert.Empty(t, keyNames(t, store, acme))
	_, err = a.Decrypt(ctx, acme, "r", eAcme)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
	for scope, e := range map[domain.ScopeKey]domain.Envelope{other: eOther, app: eApp} {
		_, err := a.Decrypt(ctx, scope, "r", e)
		assert.NoError(t, err, "%s reads on", scope)
	}

	b.Drop(secrets.Change{Scope: acme})
	_, err = b.Decrypt(ctx, acme, "r", eAcme)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "told of the change, b forgets the key: %v", err)

	// a new value at the scope seals under a new key, and the old seal
	// still does not open under it
	fresh, err := a.Encrypt(ctx, acme, "r", []byte("again"))
	require.NoError(t, err)
	_, err = a.Decrypt(ctx, acme, "r", fresh)
	require.NoError(t, err)
	_, err = a.Decrypt(ctx, acme, "r", eAcme)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "the old seal is not the new key's: %v", err)
}

// A node never told of a destroy forgets the key at its cache's TTL.
func TestTheKeyCacheLapses(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	a := newEnvelope(t, store, fixedRoot(1), clock)
	b := newEnvelope(t, store, fixedRoot(1), clock)
	e, err := a.Encrypt(ctx, domain.AppScope("s"), "r", []byte("v"))
	require.NoError(t, err)
	_, err = b.Decrypt(ctx, domain.AppScope("s"), "r", e)
	require.NoError(t, err)
	require.NoError(t, a.Destroy(ctx, domain.AppScope("s")))
	_, err = b.Decrypt(ctx, domain.AppScope("s"), "r", e)
	require.NoError(t, err, "within the TTL, b's cache")
	clock.Advance(secrets.DefaultKeyTTL + time.Second)
	_, err = b.Decrypt(ctx, domain.AppScope("s"), "r", e)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "%v", err)
}

// Destroying an app's key takes every key under it.
func TestDestroyingAnAppTakesItsPartitionsAndParticipants(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	c := newEnvelope(t, store, fixedRoot(1), memory.NewClock(t0()))
	for _, s := range []domain.ScopeKey{domain.PartitionScope("s", "p"), domain.ParticipantScope("s", "u"), domain.AppScope("t")} {
		_, err := c.Encrypt(ctx, s, "r", []byte("v"))
		require.NoError(t, err)
	}
	require.NoError(t, c.Destroy(ctx, domain.AppScope("s")))
	left, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindKey})
	require.NoError(t, err)
	names := []string{}
	for _, r := range left {
		names = append(names, string(r.Scope))
	}
	assert.Equal(t, []string{"env", "app/t"}, names)
}

// A rotation makes the scope's next key, rewraps its children's keys and
// reseals the plane's records at the scope under it; every value opens
// after, on a node with no cache.
func TestARotationKeepsEveryRecordReadable(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	c := newEnvelope(t, store, fixedRoot(1), clock)
	plane := &secrets.Plane{Store: store, Cipher: c, Clock: clock}
	put(t, plane, domain.AppScope("shop"), "app_tok", "app-value")
	put(t, plane, domain.PartitionScope("shop", "p"), "p_tok", "p-value")
	put(t, plane, domain.EnvScope(), "env_tok", "env-value")
	// a row of the content program's, sealed under the app's first key
	row, err := c.Encrypt(ctx, domain.AppScope("shop"), "row-1", []byte("row-value"))
	require.NoError(t, err)

	res, err := c.Rotate(ctx, domain.AppScope("shop"))
	require.NoError(t, err)
	assert.Equal(t, secrets.Rotated{Scope: domain.AppScope("shop"), KeyID: "app/shop#v2", Rewrapped: 1, Resealed: 1}, res)
	assert.Equal(t, []string{"v1<env#v1", "v2<env#v1"}, keyNames(t, store, domain.AppScope("shop")), "the first key stays to open what it sealed")
	assert.Equal(t, []string{"v1<app/shop#v2"}, keyNames(t, store, domain.PartitionScope("shop", "p")), "the child's key is rewrapped")
	raw, err := store.Get(ctx, domain.AppScope("shop"), secrets.KindSecret, "app_tok")
	require.NoError(t, err)
	assert.Equal(t, "app/shop#v2", raw.Envelope.KeyID, "the plane's record is resealed")

	fresh := newEnvelope(t, store, fixedRoot(1), clock)
	freshPlane := &secrets.Plane{Store: store, Cipher: fresh, Clock: clock}
	for scope, want := range map[domain.ScopeKey]string{domain.AppScope("shop"): "app-value", domain.PartitionScope("shop", "p"): "p-value", domain.EnvScope(): "env-value"} {
		name := map[domain.ScopeKey]string{domain.AppScope("shop"): "app_tok", domain.PartitionScope("shop", "p"): "p_tok", domain.EnvScope(): "env_tok"}[scope]
		v, _, err := freshPlane.Value(ctx, scope, name)
		require.NoError(t, err)
		assert.Equal(t, want, v)
	}
	out, err := fresh.Decrypt(ctx, domain.AppScope("shop"), "row-1", row)
	require.NoError(t, err)
	assert.Equal(t, "row-value", string(out))
	next, err := fresh.Encrypt(ctx, domain.AppScope("shop"), "row-2", []byte("x"))
	require.NoError(t, err)
	assert.Equal(t, "app/shop#v2", next.KeyID, "a new seal takes the newest key")
}

// Two first seals at once at a new scope make one key.
func TestConcurrentFirstSealsMakeOneKey(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	var wg sync.WaitGroup
	envs := make([]domain.Envelope, 6)
	for i := range envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := secrets.NewEnvelopeCipher(store, fixedRoot(1), clock)
			if !assert.NoError(t, err) {
				return
			}
			envs[i], err = c.Encrypt(ctx, domain.PartitionScope("s", "p"), "r", []byte("v"))
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, []string{"v1<root"}, keyNames(t, store, domain.EnvScope()))
	assert.Equal(t, []string{"v1<env#v1"}, keyNames(t, store, domain.AppScope("s")))
	assert.Equal(t, []string{"v1<app/s#v1"}, keyNames(t, store, domain.PartitionScope("s", "p")))
	c := newEnvelope(t, store, fixedRoot(1), clock)
	for _, e := range envs {
		_, err := c.Decrypt(ctx, domain.PartitionScope("s", "p"), "r", e)
		assert.NoError(t, err)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// A seal with no entropy fails rather than seal with a weak nonce.
func TestNoEntropyNoSeal(t *testing.T) {
	c := newEnvelope(t, secretsmem.New(), fixedRoot(1), memory.NewClock(t0()))
	c.Entropy = brokenReader{}
	_, err := c.Encrypt(context.Background(), domain.EnvScope(), "r", []byte("v"))
	assert.True(t, domain.HasCode(err, domain.CodeInternal), "%v", err)
}

// The root is 32 bytes, base64 (standard or URL alphabet, padded or not);
// anything else is refused without echoing it.
func TestParseRootKey(t *testing.T) {
	raw := fixedRoot(7)
	for _, enc := range []string{base64.StdEncoding.EncodeToString(raw), base64.RawStdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw), " " + base64.StdEncoding.EncodeToString(raw) + "\n"} {
		got, err := secrets.ParseRootKey(enc)
		require.NoError(t, err, enc)
		assert.Equal(t, raw, got)
	}
	for _, bad := range []string{"", "not-base64!!", base64.StdEncoding.EncodeToString(raw[:16])} {
		_, err := secrets.ParseRootKey(bad)
		require.Error(t, err)
		if bad != "" {
			assert.False(t, strings.Contains(err.Error(), bad), "the error does not echo the key")
		}
	}
	_, err := secrets.NewEnvelopeCipher(secretsmem.New(), raw[:8], memory.NewClock(t0()))
	assert.Error(t, err, "a root of the wrong size")
}

// The plane over the envelope cipher: an erase destroys the scope's key.
func TestThePlanesEraseDestroysTheKey(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	clock := memory.NewClock(t0())
	c := newEnvelope(t, store, fixedRoot(1), clock)
	plane := &secrets.Plane{Store: store, Cipher: c, Clock: clock}
	put(t, plane, domain.ParticipantScope("shop", "u_1"), "jira", "person-token")
	row, err := c.Encrypt(ctx, domain.ParticipantScope("shop", "u_1"), "note-1", []byte("their note"))
	require.NoError(t, err)
	out, err := plane.Erase(ctx, domain.ParticipantScope("shop", "u_1"))
	require.NoError(t, err)
	assert.Equal(t, domain.ScopeErased{Scope: domain.ParticipantScope("shop", "u_1"), Secrets: 1, KeyDestroyed: true}, out)
	_, err = c.Decrypt(ctx, domain.ParticipantScope("shop", "u_1"), "note-1", row)
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "a backup's copy of their row never opens: %v", err)
}

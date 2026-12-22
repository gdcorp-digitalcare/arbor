package secrets_test

import (
	"bytes"
	"context"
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

func t0() time.Time { return time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC) }

// sealer is a cipher a test reads: it reverses the bytes under a key id
// of its own, and records the scope and id of every seal.
type sealer struct {
	mu        sync.Mutex
	seals     []string
	destroyed []domain.ScopeKey
}

func (s *sealer) Encrypt(_ context.Context, scope domain.ScopeKey, id string, pt []byte) (domain.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seals = append(s.seals, string(scope)+"|"+id)
	out := make([]byte, len(pt))
	for i, b := range pt {
		out[len(pt)-1-i] = b
	}
	return domain.Envelope{KeyID: "sealer:" + string(scope), Version: 1, Data: out}, nil
}

func (s *sealer) Decrypt(_ context.Context, scope domain.ScopeKey, _ string, e domain.Envelope) ([]byte, error) {
	if e.KeyID != "sealer:"+string(scope) {
		return nil, domain.New(domain.CodeCipherKey, "not mine")
	}
	out := make([]byte, len(e.Data))
	for i, b := range e.Data {
		out[len(e.Data)-1-i] = b
	}
	return out, nil
}

func (s *sealer) Destroy(_ context.Context, scope domain.ScopeKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.destroyed = append(s.destroyed, scope)
	return nil
}

func newPlane(t *testing.T, c domain.Cipher) (*secrets.Plane, *secretsmem.Store, *memory.Clock) {
	t.Helper()
	store, clock := secretsmem.New(), memory.NewClock(t0())
	return &secrets.Plane{Store: store, Cipher: c, Clock: clock, Grace: 5 * time.Minute}, store, clock
}

// A put seals the value under its scope, with the record's id bound in;
// the store holds the seal and never the value, and a read answers the
// record without it.
func TestAPutSealsTheValueUnderItsScope(t *testing.T) {
	ctx := context.Background()
	c := &sealer{}
	p, store, _ := newPlane(t, c)
	scope := domain.AppScope("support")
	rec, err := p.Put(ctx, scope, "jira_token", "tok-SECRET-1", "ops")
	require.NoError(t, err)
	assert.Equal(t, domain.SecretRecord{Scope: scope, Name: "jira_token", Version: 1, CreatedAt: t0(), CreatedBy: "ops"}, rec)
	assert.Equal(t, []string{"app/support|" + secrets.RecordID(scope, secrets.KindSecret, "jira_token")}, c.seals)

	raw, err := store.Get(ctx, scope, secrets.KindSecret, "jira_token")
	require.NoError(t, err)
	assert.False(t, bytes.Contains(raw.Envelope.Data, []byte("tok-SECRET-1")), "the store holds the seal, not the value")

	got, err := p.Get(ctx, scope, "jira_token")
	require.NoError(t, err)
	assert.Equal(t, rec, got)
	v, version, err := p.Value(ctx, scope, "jira_token")
	require.NoError(t, err)
	assert.Equal(t, "tok-SECRET-1", v)
	assert.Equal(t, 1, version)
}

// A put over a record is its next version and keeps no previous value; a
// rotation keeps the previous one readable for the grace, and no longer.
func TestARotationKeepsThePreviousValueForTheGrace(t *testing.T) {
	ctx := context.Background()
	p, _, clock := newPlane(t, &sealer{})
	scope := domain.EnvScope()
	_, err := p.Put(ctx, scope, "hook_key", "one", "ops")
	require.NoError(t, err)
	clock.Advance(time.Minute)
	rec, err := p.Put(ctx, scope, "hook_key", "two", "sam")
	require.NoError(t, err)
	at := t0().Add(time.Minute)
	assert.Equal(t, domain.SecretRecord{Scope: scope, Name: "hook_key", Version: 2, CreatedAt: t0(), CreatedBy: "ops", RotatedAt: &at, RotatedBy: "sam"}, rec)
	_, err = p.Open(ctx, scope, "hook_key", 1)
	assert.True(t, domain.HasCode(err, "not_found.secret_version"), "a put keeps no previous value: %v", err)

	clock.Advance(time.Minute)
	rec, err = p.Rotate(ctx, scope, "hook_key", "three", "ops")
	require.NoError(t, err)
	until := t0().Add(7 * time.Minute)
	assert.Equal(t, 3, rec.Version)
	assert.Equal(t, 2, rec.PreviousVersion)
	assert.Equal(t, &until, rec.PreviousUntil)
	v, err := p.Open(ctx, scope, "hook_key", 2)
	require.NoError(t, err)
	assert.Equal(t, "two", v)
	v, err = p.Open(ctx, scope, "hook_key", 3)
	require.NoError(t, err)
	assert.Equal(t, "three", v)

	clock.Advance(5 * time.Minute)
	_, err = p.Open(ctx, scope, "hook_key", 2)
	assert.True(t, domain.HasCode(err, "not_found.secret_version"), "the grace is over: %v", err)
	got, err := p.Get(ctx, scope, "hook_key")
	require.NoError(t, err)
	assert.Zero(t, got.PreviousVersion, "a read no longer names it")
	assert.Nil(t, got.PreviousUntil)

	_, err = p.Rotate(ctx, scope, "nothing_here", "x", "ops")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "a rotation needs a record: %v", err)
}

func TestAWriteRefusesWhatIsNotASecret(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, nil)
	for _, c := range []struct {
		scope       domain.ScopeKey
		name, value string
		field       string
	}{
		{"app/", "a", "v", "scope"},
		{domain.EnvScope(), "not a name", "v", "name"},
		{domain.EnvScope(), "a", "", "value"},
		{domain.EnvScope(), "a", string(make([]byte, secrets.MaxValueBytes+1)), "value"},
	} {
		_, err := p.Put(ctx, c.scope, c.name, c.value, "ops")
		require.Error(t, err)
		e := domain.As(err)
		require.NotNil(t, e)
		assert.Equal(t, domain.CodeInvalidParams, e.Code)
		require.NotEmpty(t, e.Details)
		assert.Equal(t, c.field, e.Details[0].Field)
	}
}

// Two writers at once each land a version of their own.
func TestConcurrentPutsEachLandAVersion(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, nil)
	var wg sync.WaitGroup
	versions := make([]int, 4)
	for i := range versions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, err := p.Put(ctx, domain.EnvScope(), "tok", "v", "ops")
			if assert.NoError(t, err) {
				versions[i] = rec.Version
			}
		}()
	}
	wg.Wait()
	assert.ElementsMatch(t, []int{1, 2, 3, 4}, versions)
}

func TestListAndDelete(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, nil)
	for _, s := range []domain.ScopeKey{domain.EnvScope(), domain.AppScope("abc"), domain.PartitionScope("abc", "p")} {
		_, err := p.Put(ctx, s, "tok", "v", "ops")
		require.NoError(t, err)
	}
	all, err := p.List(ctx, domain.AppScope("abc"), true)
	require.NoError(t, err)
	assert.Len(t, all, 2)
	only, err := p.List(ctx, domain.AppScope("abc"), false)
	require.NoError(t, err)
	assert.Len(t, only, 1)
	ok, err := p.Delete(ctx, domain.AppScope("abc"), "tok")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = p.Delete(ctx, domain.AppScope("abc"), "tok")
	require.NoError(t, err)
	assert.False(t, ok)
}

// An erase removes the scope's secrets and everything below it, and has
// the cipher destroy the scope's key when it can; the identity cipher has
// none to destroy, and the result says so.
func TestEraseDestroysTheScopesKey(t *testing.T) {
	ctx := context.Background()
	c := &sealer{}
	p, store, _ := newPlane(t, c)
	for _, s := range []domain.ScopeKey{domain.AppScope("abc"), domain.PartitionScope("abc", "p"), domain.PartitionScope("abc", "q")} {
		_, err := p.Put(ctx, s, "tok", "v", "ops")
		require.NoError(t, err)
	}
	out, err := p.Erase(ctx, domain.PartitionScope("abc", "p"))
	require.NoError(t, err)
	assert.Equal(t, domain.ScopeErased{Scope: domain.PartitionScope("abc", "p"), Secrets: 1, KeyDestroyed: true}, out)
	assert.Equal(t, []domain.ScopeKey{domain.PartitionScope("abc", "p")}, c.destroyed)
	left, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Len(t, left, 2)

	plain, _, _ := newPlane(t, nil)
	_, err = plain.Put(ctx, domain.ParticipantScope("abc", "u"), "tok", "v", "ops")
	require.NoError(t, err)
	out, err = plain.Erase(ctx, domain.ParticipantScope("abc", "u"))
	require.NoError(t, err)
	assert.Equal(t, domain.ScopeErased{Scope: domain.ParticipantScope("abc", "u"), Secrets: 1}, out)
}

func newClock() *memory.Clock { return memory.NewClock(t0()) }

// PutIf writes only at the version the caller read (0: no record), with
// no retry: of two writers expecting the same version exactly one wins,
// the other conflict.secret_version (the token source's fleet keys put if
// absent, docs/2026-11-11-design-identity.md §9.2).
func TestPutIfWritesOnlyAtTheVersionRead(t *testing.T) {
	ctx := context.Background()
	p, store, _ := newPlane(t, &sealer{})
	env := domain.EnvScope()
	rec, err := p.PutIf(ctx, env, "signing_active", "kid-a", "test", 0)
	require.NoError(t, err)
	assert.Equal(t, 1, rec.Version)
	_, err = p.PutIf(ctx, env, "signing_active", "kid-b", "test", 0)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "a record is there: got %v", err)
	v, ver, err := p.Value(ctx, env, "signing_active")
	require.NoError(t, err)
	assert.Equal(t, "kid-a", v, "the first write stands")
	rec, err = p.PutIf(ctx, env, "signing_active", "kid-b", "test", ver)
	require.NoError(t, err)
	assert.Equal(t, 2, rec.Version)
	_, err = p.PutIf(ctx, env, "signing_active", "kid-c", "test", ver)
	assert.True(t, domain.HasCode(err, secrets.CodeVersion), "a stale version: got %v", err)
	raw, err := store.Get(ctx, env, secrets.KindSecret, "signing_active")
	require.NoError(t, err)
	assert.Nil(t, raw.Previous, "no previous value kept")
	assert.NotEqual(t, "kid-b", string(raw.Envelope.Data), "sealed by the cipher")

	errs := make(chan error, 2)
	for _, v := range []string{"x", "y"} {
		go func() { _, err := p.PutIf(ctx, env, "race", v, "test", 0); errs <- err }()
	}
	var won, lost int
	for range 2 {
		if err := <-errs; err == nil {
			won++
		} else if domain.HasCode(err, secrets.CodeVersion) {
			lost++
		}
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, 1, lost)
	_, err = p.PutIf(ctx, env, "bad name!", "v", "test", 0)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams))
}

// A secret written under an app's scope names an app, so the app's name
// follows the one rule (domain.ValidAppName); a read of such a scope is a
// lookup and stays not found.
func TestAWriteUnderAnAppsScopeHoldsTheAppToItsNameRule(t *testing.T) {
	ctx := context.Background()
	p, _, _ := newPlane(t, &sealer{})
	for _, scope := range []domain.ScopeKey{
		domain.AppScope("ab"), domain.AppScope("My.App"), domain.AppScope("desk-"), domain.AppScope("a--b"),
		domain.PartitionScope("x", "acme"), domain.ParticipantScope("under_score", "u_sam"),
	} {
		_, err := p.Put(ctx, scope, "API_KEY", "v", "ops")
		require.True(t, domain.HasCode(err, "req.invalid"), "put at %s: %v", scope, err)
		assert.Equal(t, "app", domain.As(err).Details[0].Field, "%s", scope)
		_, err = p.Rotate(ctx, scope, "API_KEY", "v", "ops")
		assert.True(t, domain.HasCode(err, "req.invalid"), "rotate at %s: %v", scope, err)

		_, err = p.Get(ctx, scope, "API_KEY")
		assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "a read at %s is a lookup: %v", scope, err)
	}
	_, err := p.Put(ctx, domain.EnvScope(), "API_KEY", "v", "ops")
	require.NoError(t, err, "the environment's scope names no app")
	_, err = p.Put(ctx, domain.PartitionScope("support", "acme"), "API_KEY", "v", "ops")
	require.NoError(t, err)
}

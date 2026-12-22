package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A scope key is the scope's path, and each one's parent is the scope it
// sits under (docs/configuration-model.md §7, the keys per scope).
func TestScopeKeysAreTheScopesPaths(t *testing.T) {
	cases := []struct {
		key    domain.ScopeKey
		path   string
		kind   domain.ScopeKind
		app    string
		holder string
		parent domain.ScopeKey
	}{
		{domain.EnvScope(), "env", domain.ScopeEnv, "", "", ""},
		{domain.AppScope("support"), "app/support", domain.ScopeApp, "support", "", domain.EnvScope()},
		{domain.PartitionScope("support", "acme"), "app/support/partition/acme", domain.ScopePartition, "support", "acme", domain.AppScope("support")},
		{domain.ParticipantScope("support", "u_42"), "app/support/participant/u_42", domain.ScopeParticipant, "support", "u_42", domain.AppScope("support")},
	}
	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			assert.Equal(t, c.path, string(c.key))
			assert.Equal(t, c.kind, c.key.Kind())
			assert.Equal(t, c.app, c.key.App())
			assert.Equal(t, c.holder, c.key.Holder())
			parent, ok := c.key.Parent()
			assert.Equal(t, c.parent != "", ok)
			assert.Equal(t, c.parent, parent)
			parsed, err := domain.ParseScopeKey(c.path)
			require.NoError(t, err)
			assert.Equal(t, c.key, parsed)
		})
	}
}

// A participant's subject is the rest of the path, slashes and all: a
// subject is the authenticator's, not Arbor's to shape.
func TestAParticipantScopesSubjectIsTheRestOfThePath(t *testing.T) {
	k, err := domain.ParseScopeKey("app/support/participant/okta|00u/abc")
	require.NoError(t, err)
	assert.Equal(t, domain.ScopeParticipant, k.Kind())
	assert.Equal(t, "okta|00u/abc", k.Holder())
}

func TestParseScopeKeyRefusesWhatIsNotAScope(t *testing.T) {
	for _, bad := range []string{"", "envs", "env/x", "app", "app/", "app/a/b", "app/a/partition", "app/a/partition/",
		"app/a/partition/not a key", "app/a/participant/", "app/a b", "app/a/tenant/x", "app/a/partition/p/q", "app/a\x00b"} {
		_, err := domain.ParseScopeKey(bad)
		assert.Truef(t, domain.HasCode(err, domain.CodeInvalidParams), "%q: %v", bad, err)
	}
}

// Covers is the scope and every scope below it: an app's covers its
// partitions and participants, the environment's everything, a leaf only
// itself; a name that only starts the same is not under.
func TestCovers(t *testing.T) {
	app := domain.AppScope("support")
	assert.True(t, app.Covers(app))
	assert.True(t, app.Covers(domain.PartitionScope("support", "acme")))
	assert.True(t, app.Covers(domain.ParticipantScope("support", "u")))
	assert.False(t, app.Covers(domain.AppScope("supportive")))
	assert.False(t, app.Covers(domain.PartitionScope("supportive", "acme")))
	assert.False(t, app.Covers(domain.EnvScope()))
	assert.True(t, domain.EnvScope().Covers(domain.ParticipantScope("x", "y")))
	p := domain.PartitionScope("support", "acme")
	assert.True(t, p.Covers(p))
	assert.False(t, p.Covers(domain.PartitionScope("support", "acme2")))
}

// The identity cipher is an unencrypted node: the envelope holds the
// plaintext as given, says so in its key id, and opens only its own.
func TestTheIdentityCipherStoresInClear(t *testing.T) {
	ctx := context.Background()
	var c domain.Cipher = domain.IdentityCipher{}
	scope := domain.PartitionScope("support", "acme")
	env, err := c.Encrypt(ctx, scope, "rec-1", []byte("plain"))
	require.NoError(t, err)
	assert.Equal(t, domain.IdentityKeyID, env.KeyID)
	assert.Equal(t, []byte("plain"), env.Data)
	assert.True(t, domain.IsIdentityEnvelope(env))

	out, err := c.Decrypt(ctx, scope, "rec-1", env)
	require.NoError(t, err)
	assert.Equal(t, []byte("plain"), out)

	_, err = c.Decrypt(ctx, scope, "rec-1", domain.Envelope{KeyID: "app/support#v1", Version: 1, Data: []byte{1, 2, 3}})
	assert.True(t, domain.HasCode(err, domain.CodeCipherKey), "an envelope another cipher sealed is not the identity cipher's to open: %v", err)

	_, isDestroyer := c.(domain.Destroyer)
	assert.False(t, isDestroyer, "the identity cipher has no keys to destroy")
}

// The cipher refuses a scope that is not one, so a caller's typo never
// seals under a key nobody can name.
func TestTheIdentityCipherRefusesABadScope(t *testing.T) {
	_, err := domain.IdentityCipher{}.Encrypt(context.Background(), domain.ScopeKey("app/"), "id", []byte("x"))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

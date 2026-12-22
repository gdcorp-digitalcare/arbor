package tokens_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tokens"
)

// Enrolment and rotation of the fleet's key (docs/2026-11-11-design-identity.md §9.2,
// §9.3, §11 ID7): the thumbprint, the first key ensured, a pending key
// left by a failed activation, and the operations the fleet-key commands
// run.

// The kid is RFC 7638's thumbprint: for an EC key, SHA-256 over the
// canonical JSON of its required members (crv, kty, x, y, in that order,
// no whitespace), in base64url without padding. The key is RFC 7517
// appendix A.1's P-256 key; the expected value is computed here from the
// canonical form with the standard library alone, never by go-jose.
func TestTheThumbprintIsRFC7638s(t *testing.T) {
	const x, y = "MKBCTNIcKUSDii11ySs3526iDZ8AiTo7Tu6KPAqv7D4", "4Etl6SRW2YiLUrN5vfvVHuhp7x8PxltmWWlbbM4IFyM"
	coord := func(s string) *big.Int {
		b, err := base64.RawURLEncoding.DecodeString(s)
		require.NoError(t, err)
		return new(big.Int).SetBytes(b)
	}
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: coord(x), Y: coord(y)}
	canonical := `{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`
	sum := sha256.Sum256([]byte(canonical))
	want := base64.RawURLEncoding.EncodeToString(sum[:])

	got, err := tokens.Thumbprint(pub)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Len(t, got, 43)
}

// A fleet key's kid never begins with "-": it is an argument of arbor admin
// fleet-key, and a command line reads such a word as a flag. One thumbprint
// in sixty-four begins so; the generator draws again.
func TestAFleetKeysKidNeverBeginsWithADash(t *testing.T) {
	var dashed *ecdsa.PrivateKey
	for dashed == nil {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		kid, err := tokens.Thumbprint(&priv.PublicKey)
		require.NoError(t, err)
		if strings.HasPrefix(kid, "-") {
			dashed = priv
		}
	}
	draws := 0
	k, err := tokens.NewKeyFrom(func() (*ecdsa.PrivateKey, error) {
		if draws++; draws <= 2 {
			return dashed, nil
		}
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	})
	require.NoError(t, err)
	assert.False(t, strings.HasPrefix(k.Kid, "-"), "kid %s", k.Kid)
	assert.GreaterOrEqual(t, draws, 3, "the dashed keys were drawn again")
	require.NoError(t, tokens.CheckKey(k), "still the key's thumbprint")
}

// EnsureKey makes the first key (put, then made active) when the fleet
// has none, and reads the active key when it has one, making nothing.
func TestEnsureKeyMakesTheFirstKeyOnceAndReadsItAfter(t *testing.T) {
	ctx := context.Background()
	keys := tokens.NewMemoryKeys()
	l := &logs{}
	k, err := tokens.EnsureKey(ctx, keys, slog.New(l))
	require.NoError(t, err)
	assert.True(t, k.Active)
	again, err := tokens.EnsureKey(ctx, keys, slog.New(l))
	require.NoError(t, err)
	assert.Equal(t, k.Kid, again.Kid)
	assert.Equal(t, 1, keys.Calls(tokens.OpPut), "made once")
	assert.Equal(t, 1, l.count(slog.LevelInfo, "fleet's key was made"))
	held, err := keys.List(ctx)
	require.NoError(t, err)
	assert.Len(t, held, 1)
}

// A first activation that fails after its put leaves a key in the store
// that is not active and never signs: it lists as pending beside the key
// a later ensure made active, and is removed like any other.
func TestAFailedActivationLeavesAPendingKeyThatListsAndIsRemoved(t *testing.T) {
	ctx := context.Background()
	keys := tokens.NewMemoryKeys()
	keys.FailNext(tokens.OpSetActive)
	_, err := tokens.EnsureKey(ctx, keys, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	held, err := keys.List(ctx)
	require.NoError(t, err)
	require.Len(t, held, 1)
	orphan := held[0]
	assert.Equal(t, tokens.StatePending, orphan.State())

	active, err := tokens.EnsureKey(ctx, keys, nil)
	require.NoError(t, err)
	assert.NotEqual(t, orphan.Kid, active.Kid)
	held, err = keys.List(ctx)
	require.NoError(t, err)
	states := map[string]string{}
	for _, k := range held {
		states[k.Kid] = k.State()
	}
	assert.Equal(t, map[string]string{orphan.Kid: tokens.StatePending, active.Kid: tokens.StateActive}, states)

	require.NoError(t, tokens.RemoveKey(ctx, keys, orphan.Kid))
	held, err = keys.List(ctx)
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, active.Kid, held[0].Kid)
}

// The operations the fleet-key commands run: add makes a pending key;
// activate makes it the active one, the one before pending; remove
// refuses the active key and an unknown one; activate refuses an unknown
// kid.
func TestAddActivateAndRemove(t *testing.T) {
	ctx := context.Background()
	keys := tokens.NewMemoryKeys()
	first, err := tokens.EnsureKey(ctx, keys, nil)
	require.NoError(t, err)

	added, err := tokens.AddKey(ctx, keys)
	require.NoError(t, err)
	assert.Equal(t, tokens.StatePending, added.State())
	held, err := keys.List(ctx)
	require.NoError(t, err)
	assert.Len(t, held, 2)

	err = tokens.RemoveKey(ctx, keys, first.Kid)
	assert.Equal(t, tokens.CodeActiveChanged, domain.CodeOf(err), "the active key is refused")

	now, err := tokens.ActivateKey(ctx, keys, added.Kid)
	require.NoError(t, err)
	assert.Equal(t, added.Kid, now.Kid)
	assert.True(t, now.Active)
	old, err := keys.Get(ctx, first.Kid)
	require.NoError(t, err)
	assert.Equal(t, tokens.StatePending, old.State(), "the key that was active becomes pending")

	require.NoError(t, tokens.RemoveKey(ctx, keys, first.Kid))
	err = tokens.RemoveKey(ctx, keys, first.Kid)
	assert.Equal(t, tokens.CodeKeyNotFound, domain.CodeOf(err), "gone")

	_, err = tokens.ActivateKey(ctx, keys, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	assert.Equal(t, tokens.CodeKeyNotFound, domain.CodeOf(err))
}

// A concurrent change is the conflict the store answers: an activation
// whose expected active key moved under it is refused.
func TestActivateIsRefusedWhenTheActiveKeyMovesUnderIt(t *testing.T) {
	ctx := context.Background()
	keys := &movingKeys{MemoryKeys: tokens.NewMemoryKeys()}
	_, err := tokens.EnsureKey(ctx, keys, nil)
	require.NoError(t, err)
	a, err := tokens.AddKey(ctx, keys)
	require.NoError(t, err)
	b, err := tokens.AddKey(ctx, keys)
	require.NoError(t, err)
	keys.before = func() { require.NoError(t, keys.MemoryKeys.SetActive(ctx, b.Kid, keys.activeKid(t))) }
	_, err = tokens.ActivateKey(ctx, keys, a.Kid)
	assert.Equal(t, tokens.CodeActiveChanged, domain.CodeOf(err))
}

// movingKeys runs before once, ahead of the next SetActive: another
// writer's change landing between the read and the write.
type movingKeys struct {
	*tokens.MemoryKeys
	before func()
}

func (m *movingKeys) activeKid(t *testing.T) string {
	k, err := m.MemoryKeys.Active(context.Background())
	require.NoError(t, err)
	return k.Kid
}

func (m *movingKeys) SetActive(ctx context.Context, kid, prev string) error {
	if f := m.before; f != nil {
		m.before = nil
		f()
	}
	return m.MemoryKeys.SetActive(ctx, kid, prev)
}

// The source's Kid is the active key's kid as it last read it: none
// before, the ensured key's after Ensure (no request sent), and a new
// active key's once the source signs its next assertion.
func TestTheSourcesKidIsTheActiveKeyItLastRead(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	keys := tokens.NewMemoryKeys()
	src := r.source(t, keys, "")
	assert.Empty(t, src.Kid())
	k, err := src.Ensure(ctx)
	require.NoError(t, err)
	assert.Equal(t, k.Kid, src.Kid())
	assert.Zero(t, r.fake.Fetches(fakeissuer.Token), "Ensure sends nothing")
	r.register(t, k)

	_, err = src.Token(ctx, uplink)
	require.NoError(t, err)
	next, err := tokens.AddKey(ctx, keys)
	require.NoError(t, err)
	r.register(t, next)
	_, err = tokens.ActivateKey(ctx, keys, next.Kid)
	require.NoError(t, err)
	assert.Equal(t, k.Kid, src.Kid(), "unchanged until the source signs again")
	_, err = src.Token(ctx, uplink)
	require.NoError(t, err)
	assert.Equal(t, k.Kid, src.Kid(), "a cached token signs nothing")
	_, err = src.Token(ctx, blobs)
	require.NoError(t, err)
	assert.Equal(t, next.Kid, src.Kid())
}

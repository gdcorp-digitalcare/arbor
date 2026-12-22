package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// NamesRootKey says whether a reference names --master-key-ref in any
// spelling; a near miss is not the root key.
func TestNamesRootKeyOverTheSpellings(t *testing.T) {
	cases := []struct {
		root string
		hits []string
		miss []string
	}{
		{
			root: "secret:kv/data/root",
			hits: []string{"kv/data/root", "secret:kv/data/root", " secret:kv/data/root ", "secret: kv/data/root", "KV/Data/Root", "secret:KV/DATA/ROOT",
				"secret:kv//data/root", "kv/data/root/", "/kv/data/root", "secret:/kv/data/root/", "secret:secret:kv/data/root", "\tkv/data/root\n"},
			miss: []string{"", "kv/data", "kv/data/root/x", "kv/data/root:latest", "kv/data/./root", "kv/data/root2", "kv/data/roo", "data/root", "root", "secret:", "secret:kv/data/other", "kv/data/rootkey", "x/kv/data/root"},
		},
		{
			root: "${ROOTKEY_TEST}",
			hits: []string{"${ROOTKEY_TEST}", "ROOTKEY_TEST", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST", " ${ROOTKEY_TEST} ", "Bearer ${ROOTKEY_TEST}", "x-${ROOTKEY_TEST}-y", "a ${OTHER} ${ROOTKEY_TEST}",
				"${rootkey_test}", "secret:rootkey_test", "secret:ENV/ROOTKEY_TEST", "secret: ROOTKEY_TEST ", "secret:${ROOTKEY_TEST}", "secret:env/${ROOTKEY_TEST}"},
			miss: []string{"", "ROOTKEY_TES", "ROOTKEY_TEST2", "secret:ROOTKEY", "${OTHER}", "secret:app/ROOTKEY_TEST_X", "$ROOTKEY_TEST", "${ROOTKEY_TEST", "secret:kv/ROOTKEY_TEST", "Bearer ${ROOTKEY_TEST2}"},
		},
		{
			root: "ROOTKEY_TEST",
			hits: []string{"${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "ROOTKEY_TEST"},
			miss: []string{"ROOTKEY"},
		},
		{
			root: "  secret:env/ROOTKEY_TEST ",
			hits: []string{"${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST", "env/ROOTKEY_TEST"},
			miss: []string{"secret:app/ROOTKEY_TEST_2"},
		},
		{
			root: "",
			miss: []string{"", "root", "secret:env/root", "${X}", "kv/data/root"}, // the bare function: an empty root names nothing (the policy supplies the convention)
		},
		{
			root: "   ",
			miss: []string{"", "   ", "secret:", "${X}"},
		},
	}
	for _, c := range cases {
		for _, h := range c.hits {
			assert.True(t, domain.NamesRootKey(h, c.root), "root %q: %q should name it", c.root, h)
		}
		for _, m := range c.miss {
			assert.False(t, domain.NamesRootKey(m, c.root), "root %q: %q is not it", c.root, m)
		}
	}
}

// The policy carries --master-key-ref, and the writers' check refuses a value
// that names it, at its field, naming the flag and never the reference.
func TestEnvRefDetailsRefusesTheRootKeyInAnySpelling(t *testing.T) {
	for _, root := range []string{"secret:kv/data/root", "${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST"} {
		p, err := domain.NewEnvRefPolicy("LISTED", root)
		assert.NoError(t, err)
		values := []string{"secret:kv/data/root", "${ROOTKEY_TEST}", "Bearer ${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret: KV/DATA/ROOT"}
		for _, v := range values {
			if !p.NamesRootKey(v) {
				continue
			}
			ds := domain.EnvRefDetails(p, "http.x.credential", v)
			if assert.NotEmpty(t, ds, "%q against %q", v, root) {
				assert.Equal(t, "http.x.credential", ds[0].Field)
				assert.Equal(t, "root_key", ds[0].Code)
				assert.Contains(t, ds[0].Message, domain.RootKeyFlag)
				assert.NotContains(t, ds[0].Message, "ROOTKEY_TEST")
				assert.NotContains(t, ds[0].Message, "kv/data")
			}
		}
		assert.Empty(t, domain.EnvRefDetails(p, "f", "${LISTED}"))
		assert.Empty(t, domain.EnvRefDetails(p, "f", "secret:anything-else"))
	}
	zero, _ := domain.NewEnvRefPolicy("", "")
	assert.Empty(t, domain.EnvRefDetails(zero, "f", "secret:kv/data/root"))
}

// A policy built with no --master-key-ref guards the convention the node
// reads instead (secret:env/root, RootKeyConvention): every spelling of it
// is the root key's (review B1).
func TestThePolicyWithNoMasterKeyRefGuardsTheConvention(t *testing.T) {
	p, err := domain.NewEnvRefPolicy("LISTED", "")
	assert.NoError(t, err)
	for _, ref := range []string{"secret:env/root", "env/root", "root", "ROOT", "secret:root", " secret:env/root "} {
		assert.True(t, p.NamesRootKey(ref), "%q", ref)
	}
	assert.False(t, p.NamesRootKey("secret:env/rooted"))
}

// The variable the root key reads is reserved however the flag spells it,
// secret:env/X included (review S1).
func TestTheRootKeysVariableIsReservedInEverySpellingOfTheFlag(t *testing.T) {
	for _, root := range []string{"${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST", "secret:ENV/rootkey_test"} {
		p, err := domain.NewEnvRefPolicy("LISTED", root)
		assert.NoError(t, err)
		assert.True(t, p.Reserved("ROOTKEY_TEST"), "%q", root)
		assert.False(t, p.Allows("ROOTKEY_TEST"), "%q", root)
	}
}

// Only a control character is refused in a body; any other character is the
// embedder's, so a 1Password or URL-shaped reference stays usable.
func TestOnlyAControlCharacterIsUnsafeInASecretBody(t *testing.T) {
	for _, b := range []string{"kv/data/root\x00", "a\nb", "a\x7fb", "a\tb"} {
		assert.True(t, domain.UnsafeSecretRefBody(b), "%q", b)
	}
	for _, b := range []string{"op://vault/item name/field", "kv%2Fdata", "x?version=3", "a#b", "ｋｖ", "arn:aws:ssm:us-east-1:1:parameter/x", "${X}"} {
		assert.False(t, domain.UnsafeSecretRefBody(b), "%q", b)
	}
}

// A leading slash is folded as a trailing one: an SSM-style root "/prod/root"
// and an app's "prod/root" are the same reference (the conductor's N1).
func TestALeadingSlashIsFolded(t *testing.T) {
	assert.True(t, domain.NamesRootKey("prod/root", "secret:/prod/root"))
	assert.True(t, domain.NamesRootKey("secret:/prod/root", "secret:prod/root"))
	assert.False(t, domain.NamesRootKey("/prod/root2", "secret:/prod/root"))
}

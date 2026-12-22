package jsonmerge_test

import (
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/jsonmerge"
)

// Diff is the inverse of Apply: the patch it makes from a to b takes a to
// b whenever b has no null member (exact), and says it is not exact
// otherwise.
func TestPropDiffIsApplysInverse(t *testing.T) {
	seed, n := propSeed(t, 0x64696666), propN(t, 5000)
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		a := genValue(r, 3, true)
		b := genValue(r, 3, false)
		if r.IntN(2) == 0 {
			b = genObject(r, 3, false)
		}
		A, B := enc(t, a), enc(t, b)
		patch, exact, err := jsonmerge.Diff(A, B)
		require.NoError(t, err, "seed %d case %d", seed, i)
		require.True(t, exact, "seed %d case %d: b has no null member: %s", seed, i, B)
		got, err := jsonmerge.Apply(A, patch)
		require.NoError(t, err)
		if !same(dec(t, got), dec(t, B)) {
			t.Fatalf("seed %d case %d: Apply(a, Diff(a, b)) != b\n  a=%s\n  b=%s\n  patch=%s\n  got=%s", seed, i, A, B, patch, got)
		}
	}
}

func TestDiff(t *testing.T) {
	patch, exact, err := jsonmerge.Diff([]byte(`{"hp":10,"bag":["rope"],"who":{"name":"Ana","lvl":1},"gone":true}`),
		[]byte(`{"hp":7,"bag":["rope","lamp"],"who":{"name":"Ana","lvl":2}}`))
	require.NoError(t, err)
	assert.True(t, exact)
	assert.JSONEq(t, `{"hp":7,"bag":["rope","lamp"],"who":{"lvl":2},"gone":null}`, string(patch))

	same, exact, err := jsonmerge.Diff([]byte(`{"a":1}`), []byte(`{ "a" : 1 }`))
	require.NoError(t, err)
	assert.True(t, exact)
	assert.JSONEq(t, `{}`, string(same))

	_, exact, err = jsonmerge.Diff([]byte(`{"a":1}`), []byte(`{"a":null}`))
	require.NoError(t, err)
	assert.False(t, exact, "a merge patch cannot set a member to null")

	whole, exact, err := jsonmerge.Diff(nil, []byte(`[1,2]`))
	require.NoError(t, err)
	assert.True(t, exact)
	assert.JSONEq(t, `[1,2]`, string(whole))
}

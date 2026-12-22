package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestSeededRandomIsReproducible(t *testing.T) {
	a, b := domain.SeededRandom(42), domain.SeededRandom(42)
	for range 100 {
		require.Equal(t, a.Intn(1000), b.Intn(1000))
	}
	c := domain.SeededRandom(43)
	same := true
	a = domain.SeededRandom(42)
	for range 20 {
		if a.Intn(1<<30) != c.Intn(1<<30) {
			same = false
		}
	}
	assert.False(t, same, "a different seed draws a different sequence")
}

func TestRandomDrawsInRange(t *testing.T) {
	for _, r := range []domain.Random{domain.SeededRandom(1), domain.NewRandom()} {
		for range 1000 {
			n := r.Intn(6)
			require.GreaterOrEqual(t, n, 0)
			require.Less(t, n, 6)
			f := domain.Float64(r)
			require.GreaterOrEqual(t, f, 0.0)
			require.Less(t, f, 1.0)
		}
	}
}

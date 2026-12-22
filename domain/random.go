package domain

import (
	crand "crypto/rand"
	"encoding/binary"
	"math/rand/v2"
	"sync"
)

// Random is the injected source of randomness (CLAUDE.md: clock, ids and
// randomness are injected): dice, a script's Math.random, any tool that
// draws (ToolCall.Random). Tests run on SeededRandom, so a draw is reproducible.
type Random interface {
	// Intn is a uniform draw from [0, n); n must be positive.
	Intn(n int) int
}

// Float64 is a uniform draw from [0, 1) on r (53 bits, as Math.random).
func Float64(r Random) float64 {
	return float64(r.Intn(1<<53)) / (1 << 53)
}

// lockedRand is a math/rand/v2 generator behind a mutex: a Random shared by
// every agent of a node.
type lockedRand struct {
	mu sync.Mutex
	r  *rand.Rand
}

func (l *lockedRand) Intn(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.r.IntN(n)
}

// SeededRandom is a deterministic Random: the same seed draws the same
// sequence. Safe for concurrent use.
func SeededRandom(seed uint64) Random {
	return &lockedRand{r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

// NewRandom is the production Random: a fast generator seeded once from
// crypto/rand. Safe for concurrent use.
func NewRandom() Random {
	var b [16]byte
	if _, err := crand.Read(b[:]); err != nil {
		// crypto/rand never fails on supported platforms; fall back to the
		// runtime-seeded generator rather than a fixed seed.
		return &lockedRand{r: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	}
	return &lockedRand{r: rand.New(rand.NewPCG(binary.LittleEndian.Uint64(b[:8]), binary.LittleEndian.Uint64(b[8:])))}
}

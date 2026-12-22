package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// K-57: a burst of work notices larger than the store's old 256-slot watch
// buffer, for distinct actors, reaches the dispatcher whole. The dispatcher
// is held on its first notice (the notice hook runs in its goroutine) while
// every actor is posted a message, so the burst piles up in the watch; when
// it is let go it takes each actor's notice. A full node (MaxResidents 1)
// keeps the turns of 500 actors out of the test: each notice after the first
// is deferred to the poll, and counted.
func TestADispatcherUnderABurstTakesEveryDistinctActorsNotice(t *testing.T) {
	const actors = 500 // more than the old buffer of 256
	h := newHarness(t, func(c *Config) { c.MaxResidents = 1 })
	var forests []forest
	for i := 0; i < actors; i++ {
		f := h.createForest(nil)
		h.bootDirect(f)
		forests = append(forests, f)
	}
	gate := make(chan struct{})
	first := make(chan struct{})
	taken := make(chan string, 4*actors)
	held := false
	h.node.hooks.notice = func(agentID, outcome, state string) {
		if !held {
			held = true // the dispatcher's goroutine alone calls the hook
			close(first)
			<-gate
		}
		taken <- agentID
	}
	h.start()
	h.post(forests[0], "p", h.clock.Now())
	recv(t, first, "the dispatcher on its first notice")
	for _, f := range forests[1:] {
		h.post(f, "p", h.clock.Now())
	}
	close(gate)

	heard := map[string]bool{}
	for len(heard) < actors {
		heard[recv(t, taken, "a notice of the burst")] = true
	}
	for _, f := range forests {
		assert.True(t, heard[f.root.ID], "the notice of %s", f.root.ID)
	}
	require.Len(t, heard, actors)
}

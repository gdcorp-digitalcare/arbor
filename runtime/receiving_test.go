package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// receiving is a turn running (domain.Receiving), not the lease: mid-turn
// the actor reads true; once the turn's final step commits, the resident
// keeps its lease and reads false; when its node dies mid-turn, the actor
// reads false once the lease lapses and before anything resumes it.
func TestReceivingIsATurnRunningNotTheLease(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()

	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	assert.True(t, domain.Receiving(h.agent(f.root.ID), h.clock.Now()), "mid-turn")
	close(call.Release)
	end := recv(t, h.turnEnds, "turn end")
	require.Equal(t, exitFinal, end.Outcome)

	a := h.agent(f.root.ID)
	require.Equal(t, nodeA, a.LeaseHolder, "resident after the turn")
	assert.True(t, a.LeaseLive(h.clock.Now()))
	assert.False(t, domain.Receiving(a, h.clock.Now()), "between turns, its lease live")

	// the next turn's step stays in flight; read past its lease, it is a
	// node that died mid-turn (nothing renews a clock that does not move)
	h.post(f, "again", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call = recv(t, h.beh.steps, "step 1 of the second turn")
	assert.True(t, domain.Receiving(h.agent(f.root.ID), h.clock.Now()), "the second turn")
	later := h.clock.Now().Add(ttl + time.Second)
	assert.False(t, domain.Receiving(h.agent(f.root.ID), later), "after the crash, before a resume")
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

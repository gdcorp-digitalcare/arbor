package runtime

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Found by the soak rerun (2026-10-02): three "lease not renewed; resident
// is a zombie" warnings for closed researchers. A resident that closes
// itself (idle, budget pressure) in a final step stays resident and idle
// (model.md's idle window), since idleFor does not special-case a closed
// agent; the renewal loop then finds RenewLeases will not renew a closed
// agent's lease (it is no longer Claimable) and, before this fix, logged it
// as a zombie every renewal until the idle window ran out. A closed agent
// is not a zombie (no one stole its lease; nothing is wrong), so it
// unregisters quietly: an Info log, no lease-lost node event, the resident
// gone.
func TestSoakRerunAClosedResidentDoesNotLogAsAZombie(t *testing.T) {
	// the node logs from its own goroutines while this test reads the
	// buffer: a plain bytes.Buffer is a data race (seen in CI under -race)
	var logs lockedBuffer
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()

	// The sweeper (or budget pressure; the same shape either way from the
	// renewal loop's point of view) closes the agent: Closing, then the
	// resident's own turn on the terminate message commits Closed.
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	recv(t, h.beh.started, "Receive on the terminate")
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "closed").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)

	// Closed by this node's own step: its host stands down at once, so no
	// renewal ever finds a closed agent's lease unrenewed and nothing logs a
	// zombie (the renewal's quiet Info path remains for a close this node did
	// not commit, which no close of the node's own reaches now).
	recv(t, h.unregistered, "the closed resident unregisters")
	assert.Equal(t, 0, h.node.Residents())
	h.clock.Advance(ttl/3 + time.Second)
	h.timers.Fire()
	assert.NotContains(t, logs.String(), "zombie", "a closed agent's lease is not renewed on purpose; it is not a zombie")

	a, err := h.coord.GetAgent(context.Background(), f.root.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, a.Status)
}

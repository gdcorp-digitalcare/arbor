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

// A closed actor needs no resident: the close's commit cleared its lease,
// nothing can come due for it (an insert refuses it), and what the commit
// carried (the outbox pump, the session's close notice) was done before the
// commit returned. The host stands down at once, before any renewal, where
// it used to hold the actor idle until a renewal found it closed (up to a
// third of the lease; docs/wake-path.md §9, C11, W22).
func TestTheCloseStandsItsResidentDownAtOnce(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Done: true},
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})

	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the turn").Outcome)
	require.Equal(t, 1, h.node.Residents(), "an idle resident between turns")

	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	recv(t, h.beh.started, "the close's Receive")
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the closing turn").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "the closed actor's resident stands down, no renewal having run"))
	assert.Equal(t, 0, h.node.Residents())
	select {
	case id := <-h.hibernates:
		t.Fatalf("%s hibernated: a closed actor's lease is not released", id)
	default:
	}
}

// An actor closed by a hand other than this node's step is not told to the
// host by a commit. A kill's close evicts, and the evict normally comes
// first; here the watches are lost before the kill, so the evict notice
// reaches no one, and the renewal is the only way the node learns of it: the
// resident leaves quietly, at Info, with no zombie warning and no
// lease_lost event (the closed-agent branch of the renewal).
func TestARenewalStillFindsAnActorClosedByAnotherHand(t *testing.T) {
	var logs lockedBuffer
	rec := &recordingActivity{}
	states := make(chan string, 16)
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		d.Activity = rec
	})
	h.node.hooks.watch = func(name, state string) { states <- name + " " + state }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	// the watches end, and the kill's evict notice finds no listener
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	_, err := h.coord.KillSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	require.Equal(t, 1, h.node.Residents(), "nothing told the host")

	// the renewal's tick (the watches come back with it; a notice lost is
	// not replayed)
	h.clock.Advance(ttl/3 + time.Second)
	h.timers.Fire()
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "the renewal finds it closed"))
	assert.Equal(t, 0, h.node.Residents())
	assert.Contains(t, logs.String(), "agent closed; lease not renewed", "the operator sees it at Info")
	assert.NotContains(t, logs.String(), "zombie", "a closed agent's lease is not renewed on purpose; it is not a zombie")
	h.node.FlushEvents()
	assert.Empty(t, rec.of(domain.NodeEventLeaseLost), "nothing was lost")
	assert.Empty(t, rec.of(domain.NodeEventEvicted), "no evict reached the host")
}

// A close whose commit applied with its reply lost: the node does not know
// the step committed, so the turn ends as a crash, which forgets the resident
// (the close's stand-down is for a commit the node saw); the agent is closed
// and no resident holds it, none waiting on a renewal.
func TestACloseThatAppliedWithItsReplyLost(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})
	// armed before the terminate: its notice can start the close's turn at
	// once, and a commit made before the fault was armed would be heard
	h.coord.FailCommitAfterApply(nil)
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	h.clock.Advance(h.cfg.PollInterval)
	h.timers.Fire()
	recv(t, h.beh.started, "the close's Receive")
	assert.Equal(t, ended(domain.TurnEndCrash), h.turnEndOf(f.root.ID, "the turn whose commit's reply was lost").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status, "the close applied")
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "the crashed turn's resident is forgotten"))
	assert.Equal(t, 0, h.node.Residents())
}

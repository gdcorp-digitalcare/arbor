package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: a store call that applied whose reply was lost (the commit
// reached the database, the connection dropped before its answer: the
// memory store's FailCommitAfterApply and FailNextAfterApply). The node
// cannot tell it from a call that failed; what it may cost is bounded.

// A final commit that applied, its reply lost: the step stands, once (the
// crash marker the node then tries is refused, the turn being final), so
// the next message runs a fresh turn; the reply, committed but never
// pumped, reaches the stream at the sweep's re-pump, which is a small
// multiple of the lease TTL (RepumpAge, 2 × LeaseTTL by default), not the
// stream's TTL.
func TestACommitThatAppliedWithItsReplyLost(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	require.Equal(t, 2*ttl, h.node.cfg.RepumpAge, "the default re-pump age")

	h.beh.script(f.root.ID, reply("hello"))
	h.coord.FailCommitAfterApply(nil)
	seq := h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.turnEnds, "the turn whose commit's reply was lost")
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "the step stands, once: no crash marker over it")
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed)
	assert.Empty(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)), "the node did not pump what it did not know committed")

	h.clock.Advance(h.node.cfg.RepumpAge + time.Second)
	h.node.Sweep()
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1, "the re-pump delivers the reply")
	assert.Equal(t, "reply", entries[0].Fields["kind"])

	h.clock.Advance(ttl) // whatever lease the turn left
	h.post(f, "again", h.clock.Now())
	h.node.Kick()
	next := recv(t, h.beh.started, "the next message's turn")
	assert.Greater(t, next.Agent.Epoch, tc.Agent.Epoch)
	assert.Empty(t, unfinishedOf(t, next), "nothing to resume: the turn was final")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "it ends").Outcome)
}

// A claim that applied, its reply lost: the lease is the node's at the new
// epoch, held by no resident, so no node takes the actor until the lease
// expires (another claim of the node's own is refused nothing, but none is
// made: the notice was spent); then the poll claims it and the message is
// handled, not resumed (the claim committed no step).
func TestAClaimThatAppliedWithItsReplyLost(t *testing.T) {
	claims := make(chan error, 16)
	h := newHarnessDeps(t, func(c *Config) { c.PollInterval = time.Hour }, func(d *Deps) {
		d.Coord = &claimSpy{Store: d.Coord, claims: claims}
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	before := h.agent(f.root.ID)

	h.coord.FailNextAfterApply("ClaimAgent", nil)
	h.post(f, "hi", h.clock.Now())
	require.Error(t, recv(t, claims, "the notice's claim, its reply lost"))
	lost := h.agent(f.root.ID)
	assert.Greater(t, lost.Epoch, before.Epoch)
	assert.Equal(t, nodeA, lost.LeaseHolder, "the claim stood")
	assert.Equal(t, 0, h.node.Residents(), "but no resident holds it")
	select {
	case tc := <-h.beh.started:
		t.Fatalf("a turn ran on a claim whose reply was lost (epoch %d)", tc.Agent.Epoch)
	default:
	}

	h.clock.Advance(ttl + time.Second) // the stranded lease expires
	h.node.Kick()
	tc := recv(t, h.beh.started, "the poll claims it once the lease expired")
	assert.Greater(t, tc.Agent.Epoch, lost.Epoch)
	assert.Empty(t, unfinishedOf(t, tc), "nothing to resume")
	assert.Len(t, tc.Batch, 1, "the message")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "it ends").Outcome)
	assert.Zero(t, h.agent(f.root.ID).FailedTurns, "a lost claim is no failed turn")
}

// claimSpy signals every ClaimAgent the node makes, with its error.
type claimSpy struct {
	Store
	claims chan error
}

func (s *claimSpy) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	c, ok, err := s.Store.ClaimAgent(ctx, agentID, node, ttl, now)
	s.claims <- err
	return c, ok, err
}

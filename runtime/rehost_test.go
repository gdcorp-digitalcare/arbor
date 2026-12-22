package runtime

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A re-host waits for the agent's previous host on this node to leave the
// behavior (hostAlone, TestRehostWaitsForTheOldTurnToLeave): one actor's
// behavior never runs twice at once on a node. These are the two ways a
// waiting re-host gives up, each with what must still hold after it: the
// next host waits for the call still in the behavior, and once that call
// has returned nothing is left that blocks a later host.
//
// Each runs in a synctest bubble: synctest.Wait returns once every
// goroutine of the node is durably blocked, so "the re-host has not entered
// the behavior" is read after the node has done all it would do, never
// raced against it.

// rehostRig is a node with a step stuck in the behavior (it ignores its
// context) and the hook that says a re-host started waiting for it.
type rehostRig struct {
	h       *harness
	f       forest
	stuck   stepCall
	waiting chan string
}

func newRehostRig(t *testing.T, deps func(*Deps)) *rehostRig {
	g := &rehostRig{waiting: make(chan string, 8)}
	g.h = newHarnessDeps(t, nil, deps)
	g.h.node.hooks.waitingAlone = func(agentID string) { g.waiting <- agentID }
	g.f = g.h.createForest(nil)
	g.h.bootDirect(g.f)
	g.h.beh.set(func(b *fakeBehavior) { b.gated = true })
	g.h.start()
	g.h.post(g.f, "one", g.h.clock.Now())
	recv(t, g.h.beh.started, "Receive")
	g.stuck = recv(t, g.h.beh.steps, "step 1, stuck in the behavior")
	return g
}

// rehost lets the resident's lease lapse unrenewed (no timer fires) and has
// a poll claim the agent again: the claim is re-hosted and waits.
func (g *rehostRig) rehost(t *testing.T, by time.Duration, text string) {
	t.Helper()
	g.h.clock.Advance(by)
	g.h.post(g.f, text, g.h.clock.Now())
	g.h.node.Kick()
	assert.Equal(t, g.f.root.ID, recv(t, g.waiting, "the re-host waits for the stuck call"))
}

// noEntry fails if any turn entered the behavior once the node settled.
func (g *rehostRig) noEntry(t *testing.T, what string) {
	t.Helper()
	synctest.Wait()
	select {
	case tc := <-g.h.beh.started:
		t.Fatalf("%s: a turn (epoch %d) entered the behavior while the stuck call was still in it", what, tc.Agent.Epoch)
	default:
	}
}

// A re-host that gives up its wait because its own lease lapsed (it is
// never renewed while it waits) leaves the wait to the next host: that one
// too enters the behavior only once the stuck call has returned, and then
// it does.
func TestAReHostThatGaveUpLeavesTheWaitToTheNextHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newRehostRig(t, nil)
		h := g.h
		g.rehost(t, time.Minute, "two") // the first re-host, its lease to t0+90s
		recv(t, g.stuck.Ctx.Done(), "the stuck turn is cancelled")

		// a renewal tick at t0+80s: the waiting re-host is not renewed and
		// its lease can no longer be proven, so it is given up
		h.clock.Advance(20 * time.Second)
		h.timers.Fire()
		synctest.Wait() // the tick's poll and renewal have run, at t0+80s
		assert.Equal(t, g.f.root.ID, recv(t, h.unregistered, "the first re-host gives up its wait"))

		g.rehost(t, 11*time.Second, "three") // past its lease: a second re-host
		g.noEntry(t, "the second re-host")

		h.beh.set(func(b *fakeBehavior) { b.gated = false }) // the steps from here on
		close(g.stuck.Release)                               // the stuck call returns at last
		assert.Equal(t, ended(domain.TurnEndLeaseLost), h.turnEndOf(g.f.root.ID, "the stuck turn ends").Outcome)
		tc := recv(t, h.beh.started, "the second re-host enters once the stuck call has left")
		recv(t, h.beh.steps, "its step")
		assert.Equal(t, exitFinal, h.turnEndOf(g.f.root.ID, "the second re-host's turn").Outcome)
		assert.Greater(t, tc.Agent.Epoch, g.stuck.Epoch)
	})
}

// A re-host whose renewal after its wait finds the actor taken by another
// node (the evict notice lost) gives the actor up without entering the
// behavior and leaves the table; nothing of it is left to block the host
// that next claims the actor here.
func TestAReHostThatFindsTheActorTakenGivesItUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newRehostRig(t, func(d *Deps) { d.Coord = deafCoord{d.Coord} })
		h := g.h
		g.rehost(t, time.Minute, "two") // the re-host's lease to t0+90s
		recv(t, g.stuck.Ctx.Done(), "the stuck turn is cancelled")

		h.clock.Advance(31 * time.Second)
		_, ok, err := h.coord.ClaimAgent(context.Background(), g.f.root.ID, nodeB, ttl, h.clock.Now())
		require.NoError(t, err)
		require.True(t, ok, "node-b claims the expired lease")

		close(g.stuck.Release) // the stuck call returns; the re-host renews and is refused
		assert.Equal(t, ended(domain.TurnEndLeaseLost), h.turnEndOf(g.f.root.ID, "the stuck turn ends").Outcome)
		assert.Equal(t, g.f.root.ID, recv(t, h.unregistered, "the re-host leaves the table"))
		g.noEntry(t, "the re-host whose actor was taken")
		assert.Equal(t, 0, h.node.Residents())
		assert.Equal(t, nodeB, h.agent(g.f.root.ID).LeaseHolder, "node-b's lease is untouched")

		// node-b goes away; this node claims the actor again and runs it at once
		h.clock.Advance(ttl + time.Second)
		h.beh.set(func(b *fakeBehavior) { b.gated = false })
		h.post(g.f, "three", h.clock.Now())
		h.node.Kick()
		tc := recv(t, h.beh.started, "a later host enters without waiting")
		recv(t, h.beh.steps, "its step")
		assert.Equal(t, exitFinal, h.turnEndOf(g.f.root.ID, "its turn").Outcome)
		assert.Equal(t, domain.AgentRunning, tc.Agent.Status)
		select {
		case id := <-g.waiting:
			t.Fatalf("the later host of %s waited for a host that had left", id)
		default:
		}
	})
}

// hangRenew is a store whose renewals, once armed, hang until their context
// ends.
type hangRenew struct {
	Store
	armed chan struct{}
}

func (s *hangRenew) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	select {
	case <-s.armed:
		<-ctx.Done()
		return nil, domain.Unavailable("the renewal hung", ctx.Err())
	default:
		return s.Store.RenewLeases(ctx, node, ids, ttl, now)
	}
}

// A re-host's one renewal after its wait has the renewal tick's deadline
// (renewDeadline): a renewal that hangs fails at it, and the re-host enters
// the behavior (the fence still guards its commits), never held outside it
// for as long as the store does not answer.
func TestAReHostsRenewalThatHangsEndsAtTheTicksDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hang := &hangRenew{armed: make(chan struct{})}
		g := newRehostRig(t, func(d *Deps) { hang.Store = d.Coord; d.Coord = hang })
		h := g.h
		g.rehost(t, time.Minute, "two")
		recv(t, g.stuck.Ctx.Done(), "the stuck turn is cancelled")
		close(hang.armed) // every renewal from here hangs
		h.beh.set(func(b *fakeBehavior) { b.gated = false })
		close(g.stuck.Release) // the stuck call returns: the re-host renews, and the renewal hangs
		synctest.Wait()
		select {
		case <-h.beh.started:
			t.Fatal("the re-host entered the behavior before its renewal answered or its deadline passed")
		default:
		}
		h.clock.Advance(renewCallDeadline(ttl))
		h.timers.Fire()
		recv(t, h.beh.started, "the re-host enters the behavior once its renewal's deadline ends it")
	})
}

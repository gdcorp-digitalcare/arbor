package runtime

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// K-59: a wake that is late is counted (arbor.runtime.wake.late) by a cause
// the node can tell apart from what it already read: a message that came due
// while its resident held the lease and that the resident never read, found
// by the claim after the hold (hold_ended_with_due), and a message that came
// due between the policy's read and the hold's (missed_due, caught in place).
// A metric only: no read is added, and nothing below changes a wake.

var wakeLateCauses = []string{telemetry.WakeLateHoldEnded, telemetry.WakeLateMissedDue}

// wakeLate is the late wakes counted so far, by cause; it fails on a series
// that carries a dimension other than the cause and the node.
func wakeLate(t *testing.T, h *harness, tel *telemetry.Telemetry) map[string]float64 {
	t.Helper()
	m := tel.Instruments()
	now := h.clock.Now()
	require.NoError(t, m.Sample(context.Background(), now))
	got := map[string]float64{}
	for _, c := range wakeLateCauses {
		got[c] = 0
	}
	for _, w := range m.Window(now.Add(-24 * time.Hour)) {
		if w.Name != telemetry.MetricRuntimeWakeLate {
			continue
		}
		assert.Equal(t, telemetry.KindCounter, w.Kind)
		for k := range w.Attributes {
			assert.Contains(t, []string{string(telemetry.KeyWakeLateCause), string(telemetry.KeyNodeID)}, k)
		}
		assert.Equal(t, nodeA, w.Attributes[string(telemetry.KeyNodeID)])
		got[w.Attributes[string(telemetry.KeyWakeLateCause)]] += w.Value
	}
	return got
}

// slowPoll keeps the poll off the idle hold (3m, the poll armed at the start):
// its claim must not find the agent at an instant the test does not choose.
// It stays under the hold's own length so that a poll after the give-back is
// still within what the node remembers of it (pruneGaveBack).
func slowPoll(c *Config) { c.PollInterval = 200 * time.Second }

// holdOut moves the clock past the idle hold in steps shorter than the lease,
// each through the tick handle so the renewal runs and the resident's lease
// never lapses (a lapsed lease lets a claim re-host the resident before the
// hold ends: not the path these tests are about), and returns when the hold's
// end has fired. The clock is one second past the resident's last turn.
func holdOut(t *testing.T, h *harness) {
	t.Helper()
	step := ttl / 2
	for elapsed := time.Second; elapsed <= 3*time.Minute; elapsed += step {
		h.clock.Advance(step)
		h.ticks.Fire()
	}
	recv(t, h.hibernates, "hibernated, the message unread")
}

func wantWakeLate(t *testing.T, h *harness, tel *telemetry.Telemetry, want map[string]float64) {
	t.Helper()
	exp := map[string]float64{}
	for _, c := range wakeLateCauses {
		exp[c] = want[c]
	}
	assert.Equal(t, exp, wakeLate(t, h, tel))
}

// A notice dropped for an idle resident: the message waits out the hold, the
// hold ends, and the poll's claim finds it due before the lease was given
// back and never read (W1).
func TestAWakeLostForAnIdleResidentIsCountedWhenTheHoldEnds(t *testing.T) {
	h, tel := metricsHarness(t, slowPoll)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.clock.Advance(time.Second)
	h.coord.DropWorkNotices(1)
	two := h.post(f, "two", h.clock.Now()) // its notice reaches nobody
	holdOut(t, h)

	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire() // the poll
	tc := recv(t, h.beh.started, "Receive 2, by the poll")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, two, tc.Batch[0].Seq)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	wantWakeLate(t, h, tel, map[string]float64{telemetry.WakeLateHoldEnded: 1})
}

// The same lost notice found by the next notice's claim instead of the poll:
// the earlier message was due before the lease was given back, unread.
func TestALostWakeFoundByALaterNoticeIsCountedOnce(t *testing.T) {
	h, tel := metricsHarness(t, slowPoll)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.clock.Advance(time.Second)
	h.coord.DropWorkNotices(1)
	h.post(f, "two", h.clock.Now())
	holdOut(t, h)

	h.clock.Advance(time.Second)
	h.post(f, "three", h.clock.Now()) // its notice claims the actor, both are due
	tc := recv(t, h.beh.started, "Receive 2, by the notice")
	require.NotEmpty(t, tc.Batch)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	wantWakeLate(t, h, tel, map[string]float64{telemetry.WakeLateHoldEnded: 1})
}

// A normal notice wakes the resident in place, a normal hibernation is
// followed by a message that came after it: nothing is late.
func TestANormalWakeIsNotCountedLate(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.clock.Advance(time.Second)
	h.post(f, "two", h.clock.Now()) // its notice wakes the resident
	recv(t, h.beh.started, "Receive 2, by the notice")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	recv(t, h.idles, "idle again")

	h.clock.Advance(3 * time.Minute)
	h.timers.Fire()
	recv(t, h.hibernates, "hibernated, nothing waiting")
	h.clock.Advance(time.Second)
	h.coord.DropWorkNotices(1)
	h.post(f, "three", h.clock.Now()) // after the release: the poll's, not a late one
	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire()
	recv(t, h.beh.started, "Receive 3, by the poll")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 3")
	wantWakeLate(t, h, tel, nil)
}

// An actor that was never resident is found by the poll after a dropped
// notice, as always: no residency was waiting, nothing is counted.
func TestAPollClaimOfANonResidentIsNotCountedLate(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.coord.DropWorkNotices(1)
	h.post(f, "one", h.clock.Now())
	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire()
	recv(t, h.beh.started, "Receive 1, by the poll")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 1")
	wantWakeLate(t, h, tel, nil)
}

// A message that came due between the policy's read and the hold's, whose
// notice was lost, is found in place (idleFor's missed) and counted.
func TestAMessageDueBetweenTheAskAndTheHoldIsCountedMissed(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	var once atomic.Bool
	h.node.hooks.asked = func(string) { // the ask found nothing; the hold is next
		if !once.CompareAndSwap(false, true) {
			return
		}
		h.clock.Advance(2 * time.Second)
		h.coord.DropWorkNotices(1)
		due := h.clock.Now()
		_, _, err := h.store.InsertMessage(context.Background(), domain.Message{
			ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
			Payload: raw(`{"text":"b"}`), DeliverAt: due, CreatedAt: due,
		}, h.clock.Now())
		assert.NoError(t, err)
	}
	h.start()
	h.clock.Advance(time.Minute)
	h.post(f, "a", h.clock.Now())
	recv(t, h.turnEnds, "first turn end")
	recv(t, h.turnEnds, "second turn end")
	wantWakeLate(t, h, tel, map[string]float64{telemetry.WakeLateMissedDue: 1})
}

// A lost work watch is found by the poll tick's re-read of the residents
// (W13): the resident reads the message while it holds the lease, so it is
// not a hold that ended with a message due: nothing is counted. (What the
// count cannot tell is how late that read was; the notices counter against
// what the store sent shows the loss.)
func TestAMessageFoundByTheResidentsReReadWithTheWatchLostIsNotCountedLate(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	states := make(chan string, 16)
	h.node.hooks.watch = func(name, state string) { states <- name + " " + state }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.clock.Advance(h.cfg.PollInterval / 2)
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	two := h.post(f, "two", h.clock.Now()) // its notice reaches nobody
	h.clock.Advance(h.cfg.PollInterval / 2)
	h.timers.Fire() // the poll tick: the residents read again
	tc := recv(t, h.beh.started, "Receive 2, by the resident's re-read")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, two, tc.Batch[0].Seq)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	wantWakeLate(t, h, tel, nil)
}

// A batch the wake policy read and declined waits for its hold to end by
// design: the resident read it, so the claim that follows the hold finds a
// message due at or before the resident's last read, and nothing is counted.
func TestABatchThePolicyDeclinedIsNotCountedLate(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	h.node.d.Policy = holdPolicy{}
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.coord.DropWorkNotices(1)
	h.post(f, "hold", h.clock.Now())
	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire() // the poll claims the actor and the policy declines its batch
	recv(t, h.idles, "held by the policy")
	h.clock.Advance(3 * time.Minute)
	// the hold alone: the poll's tick is due too after the advance, and
	// fired with it may go first, finding the lease lapsed and re-hosting
	// the actor in a hold of its own, so the hold awaited never ends
	h.ticks.FireOthers()
	recv(t, h.hibernates, "hibernated, the declined batch still due")

	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire() // the poll claims it again and the policy declines it again
	recv(t, h.idles, "held again")
	wantWakeLate(t, h, tel, nil)
}

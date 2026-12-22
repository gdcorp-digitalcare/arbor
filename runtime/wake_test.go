package runtime

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// wakeStat is one route's account of the wake histogram.
type wakeStat struct {
	count int
	sum   float64
}

// wakeSeries reads the wake histogram by turn.via, and fails on any series
// that carries a dimension other than turn.via and the node.
func wakeSeries(t *testing.T, h *harness, tel *telemetry.Telemetry) map[string]wakeStat {
	t.Helper()
	m := tel.Instruments()
	now := h.clock.Now()
	require.NoError(t, m.Sample(context.Background(), now))
	out := map[string]wakeStat{}
	for _, w := range m.Window(now.Add(-24 * time.Hour)) {
		if w.Name != telemetry.MetricRuntimeWakeTime {
			continue
		}
		assert.Equal(t, "s", w.Unit)
		assert.Equal(t, telemetry.KindHistogram, w.Kind)
		for k := range w.Attributes {
			assert.Contains(t, []string{string(telemetry.KeyTurnVia), string(telemetry.KeyNodeID)}, k, "the wake series carries only the route and the node")
		}
		assert.Equal(t, nodeA, w.Attributes[string(telemetry.KeyNodeID)])
		s := out[w.Attributes[string(telemetry.KeyTurnVia)]]
		s.count += int(w.Value)
		s.sum += w.Sum
		out[w.Attributes[string(telemetry.KeyTurnVia)]] = s
	}
	return out
}

func wakeTotal(m map[string]wakeStat) wakeStat {
	var s wakeStat
	for _, v := range m {
		s.count += v.count
		s.sum += v.sum
	}
	return s
}

const wakeWait = 250 * time.Millisecond

// A turn the poll starts records the wait from its message's due instant.
func TestWakeWaitByThePoll(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "later", h.clock.Now().Add(time.Minute)) // a timer; no notice
	h.clock.Advance(time.Minute + wakeWait)
	h.node.Kick()
	recv(t, h.turnEnds, "turn end")

	got := wakeSeries(t, h, tel)
	assert.Equal(t, map[string]wakeStat{"poll": {1, wakeWait.Seconds()}}, got)
}

// A turn a notice starts records the wait from its message's due instant.
func TestWakeWaitByANotice(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.clock.Advance(time.Minute)
	h.post(f, "due a moment ago", h.clock.Now().Add(-wakeWait))
	recv(t, h.turnEnds, "turn end")

	got := wakeSeries(t, h, tel)
	assert.Equal(t, map[string]wakeStat{"notice": {1, wakeWait.Seconds()}}, got)
}

// A resident whose work was already waiting at its turn's end (it read
// without waiting) starts the next turn: the wait is
// from the end of the previous turn, not from the due instant of a message
// that came due while that turn ran (the later of the two).
func TestWakeWaitByAResidentFromThePreviousTurnsEnd(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	var once atomic.Bool
	h.node.hooks.asking = func(string) {
		if !once.CompareAndSwap(false, true) {
			return
		}
		// the previous turn ended at the clock's now; a message came due
		// two seconds before that, and a moment passes before the read
		due := h.clock.Now().Add(-2 * time.Second)
		h.clock.Advance(wakeWait)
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

	got := wakeSeries(t, h, tel)
	assert.Equal(t, wakeStat{1, 0}, got["notice"], "the first turn: due as it began")
	assert.Equal(t, wakeStat{1, wakeWait.Seconds()}, got["resident_asking"], "from the previous turn's end, not from the due instant")
	assert.Len(t, got, 2)
}

// A resident in its idle hold, woken by a notice and then reading, records
// the wait from the message's due instant, under its own value.
func TestWakeWaitOfAResidentWokenInItsIdleHold(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "a", h.clock.Now())
	recv(t, h.turnEnds, "first turn end")
	recv(t, h.idles, "idle hold armed")
	h.clock.Advance(time.Minute)
	h.post(f, "b", h.clock.Now().Add(-wakeWait)) // due a moment ago; its notice wakes the resident
	recv(t, h.turnEnds, "second turn end")

	got := wakeSeries(t, h, tel)
	assert.Equal(t, wakeStat{1, wakeWait.Seconds()}, got["resident_woken"])
	assert.Equal(t, wakeStat{1, 0}, got["notice"])
	assert.Len(t, got, 2, "nothing under resident_asking")
}

// A resident that was asking when the message came (its read had found
// nothing yet) is woken the same way: the notice buffered during the ask
// wakes its hold at once.
func TestWakeWaitOfAResidentWokenWhileAsking(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	var once atomic.Bool
	h.node.hooks.asked = func(string) { // the ask found nothing; the hold is next
		if !once.CompareAndSwap(false, true) {
			return
		}
		due := h.clock.Now()
		h.clock.Advance(wakeWait)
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

	got := wakeSeries(t, h, tel)
	assert.Equal(t, wakeStat{1, wakeWait.Seconds()}, got["resident_woken"])
	assert.Len(t, got, 2, "nothing under resident_asking")
}

// The wait is from the earliest due instant of the batch, not the first
// message by seq: a timer posted first comes due last.
func TestWakeWaitIsFromTheEarliestDueNotTheFirstBySeq(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	start := h.clock.Now()
	h.post(f, "timer, posted first", start.Add(60*time.Second))
	h.post(f, "posted second, due first", start.Add(30*time.Second))
	h.clock.Advance(100 * time.Second)
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive")
	require.Len(t, tc.Batch, 2)
	recv(t, h.turnEnds, "turn end")

	assert.Equal(t, map[string]wakeStat{"poll": {1, 70}}, wakeSeries(t, h, tel))
}

// A first turn (the actor has had none) is measured from the due instant
// alone.
func TestWakeWaitOfAFirstTurn(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	h.createForest(nil) // booted by the node, not bootDirect: no LastTurnAt
	h.clock.Advance(wakeWait)
	h.start()
	h.node.Kick()
	recv(t, h.turnEnds, "the boot turn's end")

	got := wakeTotal(wakeSeries(t, h, tel))
	assert.Equal(t, wakeStat{1, wakeWait.Seconds()}, got)
}

// An end of the previous turn stamped by a clock ahead of this node's makes
// a negative wait: one observation, of zero.
func TestWakeWaitNeverNegative(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	ctx := context.Background()
	ahead := h.clock.Now().Add(time.Hour) // another node's clock
	c, ok, err := h.store.ClaimAgent(ctx, f.root.ID, nodeB, ttl, ahead)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, h.store, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs, Status: domain.AgentRunning, Done: true}}, ahead))
	require.NoError(t, h.store.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.turnEnds, "turn end")

	assert.Equal(t, wakeStat{1, 0}, wakeTotal(wakeSeries(t, h, tel)))
}

// A resumed turn is not recorded (a cut turn's wait is the crash and the
// lapse): only the first turn is.
func TestWakeWaitNotRecordedForAResumedTurn(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	h.cutThenResume(f, domain.NoReceive("root")) // returns once the resumed turn began
	recv(t, h.turnEnds, "the resumed turn's end")

	assert.Equal(t, wakeStat{1, 0}, wakeTotal(wakeSeries(t, h, tel)), "the cut turn's own start alone")
}

// A session whose clock was advanced is not recorded: its instants are not
// the node's.
func TestWakeWaitNotRecordedForAnAdvancedClock(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "the post's turn")
	recv(t, h.turnEnds, "turn end")
	at := h.clock.Now()
	timer := h.timer(f, at.Add(time.Hour))
	_, err := h.store.AdvanceClock(context.Background(), f.session.ID, time.Hour, at)
	require.NoError(t, err)
	tc := recv(t, h.beh.started, "the timer's turn")
	require.Equal(t, timer, tc.Batch[0].Seq)
	recv(t, h.turnEnds, "turn end")

	assert.Equal(t, wakeStat{1, 0}, wakeTotal(wakeSeries(t, h, tel)), "the first turn alone")
}

// A turn with nothing to consume is not recorded. (Such a claim comes only
// with a resume, held by the resumed test above; this calls the recording
// as the turn would.)
func TestWakeWaitNotRecordedWithNothingToConsume(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(nil)
	h.stopped = true // the node never runs
	h.node.recordWake(context.Background(), viaPoll, domain.Claim{Agent: f.root}, f.session, nil, h.clock.Now())
	assert.Empty(t, wakeSeries(t, h, tel))
}

// An unpark turn measures the unpark message, not what waited behind the
// park.
func TestWakeWaitOfAnUnparkIsTheUnparksOwn(t *testing.T) {
	h, tel := metricsHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.parkRoot(f) // one observation, of zero
	h.post(f, "waited behind the park", h.clock.Now())
	h.clock.Advance(time.Minute)
	due := h.clock.Now().Add(-5 * time.Second)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: f.session.ID, ToAgent: f.root.ID,
		Kind: domain.KindUnpark, Payload: raw(`{"by":"operator","reason":"max_retries"}`), DeliverAt: due, CreatedAt: due}, h.clock.Now())
	require.NoError(t, err)
	h.node.Kick()
	recv(t, h.turnEnds, "the unpark turn's end")
	recv(t, h.turnEnds, "the turn after it, over what waited")

	// the park's turn (0), the unpark's (5 s: the 60 s of what waited behind
	// the park would show here), and the turn after it, whose message came
	// due before the unpark turn ended (0)
	assert.Equal(t, wakeStat{3, 5}, wakeTotal(wakeSeries(t, h, tel)))
}

// The defaults' poll interval, lease and idle hold plus a poll fall in three
// different buckets of the wake histogram, none in the overflow: a rising
// tail near each says a different thing (docs/model.md).
func TestWakeBoundsSeparateTheWaitsTheModelNames(t *testing.T) {
	cfg := DefaultConfig(nodeA)
	bounds := telemetry.WakeBounds()
	bucket := func(d time.Duration) int {
		for i, b := range bounds {
			if d.Seconds() <= b {
				return i
			}
		}
		return len(bounds)
	}
	waits := []time.Duration{cfg.PollInterval, cfg.LeaseTTL, cfg.IdleHibernate + cfg.PollInterval}
	seen := map[int]bool{}
	for _, d := range waits {
		b := bucket(d)
		assert.Less(t, b, len(bounds), "%s is in the overflow", d)
		assert.False(t, seen[b], "%s shares a bucket", d)
		seen[b] = true
	}
}

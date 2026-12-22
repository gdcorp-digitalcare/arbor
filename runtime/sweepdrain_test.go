package runtime

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The sweeper's pass drains the backlog (docs/read-write.md §4.6, K-33):
// these tests are its bounds and its order, each on the memory stores with
// the fake clock; the budget is moved by the test through the drained hook,
// never waited for.

// readLog counts the sweeper's reads (the ones that name no session: a
// turn's pump reads one session's) and lets a test act after one returns.
type readLog struct {
	Store
	mu    sync.Mutex
	qs    []domain.StreamQuery
	after func(read int, got []domain.StreamEntry)
}

func (r *readLog) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	got, err := r.Store.StreamBacklog(ctx, q)
	if q.Session != "" {
		return got, err
	}
	r.mu.Lock()
	r.qs = append(r.qs, q)
	n := len(r.qs)
	r.mu.Unlock()
	if r.after != nil {
		r.after(n, got)
	}
	return got, err
}

func (r *readLog) reads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.qs)
}

// deadStreams refuses every append to the streams a test kills, as a
// stream store does that is down for one key.
type deadStreams struct {
	Streams
	mu   sync.Mutex
	dead map[domain.Key]bool
}

func (d *deadStreams) kill(k domain.Key, dead bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dead[k] = dead
}

func (d *deadStreams) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	d.mu.Lock()
	dead := d.dead[key]
	d.mu.Unlock()
	if dead {
		return domain.StreamID{}, domain.Unavailable("stream store down for this key (injected)", nil)
	}
	return d.Streams.AppendStream(ctx, key, id, fields, opts, now)
}

type drainHarness struct {
	*harness
	log  *readLog
	dead *deadStreams
}

func newDrainHarness(t *testing.T, mod func(*Config)) *drainHarness {
	t.Helper()
	d := &drainHarness{}
	d.harness = newHarnessDeps(t, func(c *Config) {
		c.RepumpAge = time.Minute
		c.SweepInterval = 10 * time.Second
		c.OutboxMaxLen = 1 << 20
		if mod != nil {
			mod(c)
		}
	}, func(dp *Deps) {
		d.log = &readLog{Store: dp.Coord}
		dp.Coord = d.log
		d.dead = &deadStreams{Streams: dp.Streams, dead: map[domain.Key]bool{}}
		dp.Streams = d.dead
	})
	return d
}

// replies commits one step of f's root that sends n replies to the outside:
// n outbox rows nobody pumps, since no node ran the step.
func (h *harness) replies(f forest, n int) {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.store.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
	require.NoError(h.t, err)
	require.True(h.t, ok)
	sends := make([]domain.Send, n)
	for i := range sends {
		sends[i] = domain.OutboxSend(domain.OutboxEvent{Kind: "reply", Payload: raw(`{"text":"r"}`)})
	}
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.store, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: sends, Status: domain.AgentRunning, Done: true}}, h.clock.Now()))
	require.NoError(h.t, h.store.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
}

// backlog makes one booted exposed session for each size, and writes their
// replies in two rounds, so the positions of the sessions interleave; then
// it ages every row past the repump age.
func (d *drainHarness) backlog(sizes ...int) []forest {
	d.t.Helper()
	var fs []forest
	for range sizes {
		f := bootedForest(d.harness, exposed())
		fs = append(fs, f)
	}
	for round := 0; round < 2; round++ {
		for i, f := range fs {
			part := sizes[i] / 2
			if round == 1 {
				part = sizes[i] - part
			}
			d.replies(f, part)
		}
	}
	d.clock.Advance(2 * time.Minute)
	return fs
}

// wanted is every unpumped row's position, by the stream it belongs on.
func (h *harness) wanted() map[domain.Key][]int64 {
	h.t.Helper()
	out := map[domain.Key][]int64{}
	for _, e := range h.unpumped() {
		k := domain.OutboxStreamKey(e.SessionID, e.Stream)
		out[k] = append(out[k], e.Pos)
	}
	return out
}

// positions is the stream's entries' positions, in the stream's order.
func (h *harness) positions(key domain.Key) []int64 {
	h.t.Helper()
	b, err := h.eph.ReadStreams(context.Background(), []domain.StreamRead{{Key: key}}, 1<<20, false, h.clock.Now())
	require.NoError(h.t, err)
	var out []int64
	for _, batch := range b {
		for _, e := range batch.Entries {
			out = append(out, e.ID.Major)
		}
	}
	return out
}

func streamOf(f forest) domain.Key { return domain.OutboxStreamKey(f.session.ID, f.root.ID) }

// An outage of the stream store that has ended leaves several batches and
// a remainder over several sessions: one pass delivers all of it, each
// entry once and in its stream's own order, in as many reads as the rows
// fill (2,100 rows: four full reads and a short one).
func TestASweepDrainsAnOutageBacklogInOnePass(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100, 300, 700)
	d.eph.Unavailable(true)
	d.start()
	d.eph.Unavailable(false) // the outage is over
	want := d.wanted()
	require.Len(t, d.unpumped(), 2100)

	d.node.Sweep()

	assert.Empty(t, d.unpumped(), "one pass delivered the whole backlog")
	for _, f := range fs {
		assert.Equal(t, want[streamOf(f)], d.positions(streamOf(f)), "each entry once, in the stream's own order")
	}
	assert.Equal(t, 5, d.log.reads(), "four full batches and the short one")
}

// A pass against a stream store that is still down stops after a fixed
// number of reads, whatever the backlog's size; nothing is lost, and the
// pass after the store returns delivers all of it. Here three reads, fewer
// than sweepStallBatches since K-32 (a): the first read's 500 rows are the
// first stream's and stop it, the second's stop the other two, and the third
// skips all three (StreamQuery.Skip), finds nothing, and the pass ends
// before the stall rule would (TestTheStallRuleStillEndsAPassOfDeadStreams
// is the case where it binds).
func TestASweepAgainstAStreamStoreStillDownReadsAFixedNumberOfBatches(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100, 300, 700)
	d.start()
	d.eph.Unavailable(true)
	want := d.wanted()

	d.node.Sweep()
	assert.Equal(t, 3, d.log.reads(), "two reads stop every stream, the third skips them all and finds nothing")
	assert.Len(t, d.unpumped(), 2100, "nothing lost, nothing delivered")

	d.eph.Unavailable(false)
	d.node.Sweep()
	assert.Empty(t, d.unpumped())
	assert.Equal(t, 3+5, d.log.reads(), "the next pass drains it in the reads it fills")
	for _, f := range fs {
		assert.Equal(t, want[streamOf(f)], d.positions(streamOf(f)))
	}
}

// The stall rule still ends a pass against a stream store that is down
// when every batch brings a stream not yet stopped: six streams of a batch
// each, in position order, each read stops one and delivers nothing, and
// the pass ends after sweepStallBatches reads, the rows of the streams it
// never reached left for the pass after (the bound K-32 (a)'s skip leaves in
// place for the wholly-down store).
func TestTheStallRuleStillEndsAPassOfDeadStreams(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(pumpBatch, pumpBatch, pumpBatch, pumpBatch, pumpBatch, pumpBatch)
	require.Greater(t, len(fs), sweepStallBatches)
	d.start()
	d.eph.Unavailable(true)
	want := d.wanted()

	d.node.Sweep()
	assert.Equal(t, sweepStallBatches, d.log.reads(), "one stream stopped a read, and the stall rule ends the pass")
	assert.Len(t, d.unpumped(), len(fs)*pumpBatch, "nothing lost, nothing delivered")

	d.eph.Unavailable(false)
	d.node.Sweep()
	assert.Empty(t, d.unpumped())
	for _, f := range fs {
		assert.Equal(t, want[streamOf(f)], d.positions(streamOf(f)))
	}
}

// One session's stream is down and its rows, 1,100 of them, are ahead (by
// position) of the others': the pass reads past them, delivers the others,
// and leaves the dead stream's rows, all of them, for the pass after.
func TestASweepPastADeadStreamDeliversTheOthers(t *testing.T) {
	d := newDrainHarness(t, nil)
	a := bootedForest(d.harness, exposed())
	b := bootedForest(d.harness, exposed())
	c := bootedForest(d.harness, exposed())
	d.replies(a, 1100) // the dead one's rows come first
	d.replies(b, 300)
	d.replies(c, 200)
	d.clock.Advance(2 * time.Minute)
	d.start()
	want := d.wanted()
	d.dead.kill(streamOf(a), true)

	d.node.Sweep()

	assert.Equal(t, want[streamOf(b)], d.positions(streamOf(b)), "the live streams are delivered in the same pass")
	assert.Equal(t, want[streamOf(c)], d.positions(streamOf(c)))
	assert.Empty(t, d.positions(streamOf(a)))
	left := d.unpumped()
	require.Len(t, left, 1100, "exactly the dead stream's rows are left")
	for _, e := range left {
		assert.Equal(t, a.root.ID, e.Stream)
	}

	d.dead.kill(streamOf(a), false)
	d.node.Sweep()
	assert.Empty(t, d.unpumped())
	assert.Equal(t, want[streamOf(a)], d.positions(streamOf(a)), "the pass after delivers it whole, in order")
}

// A row of a stream whose append failed is never overtaken by a later row
// of that stream in a later batch of the pass: its id would be older than
// the stream's last, the append refused as already delivered, and the
// failed row counted delivered and lost. The failure is one append, once.
func TestASweepNeverLetsALaterBatchOvertakeAFailedRow(t *testing.T) {
	d := newDrainHarness(t, nil)
	a := bootedForest(d.harness, exposed())
	b := bootedForest(d.harness, exposed())
	d.replies(a, 1100)
	d.replies(b, 100)
	d.clock.Advance(2 * time.Minute)
	d.start()
	want := d.wanted()
	d.eph.FailWhen("AppendStream", func(k domain.Key) bool { return k == streamOf(a) }, nil)

	d.node.Sweep()
	assert.Empty(t, d.positions(streamOf(a)), "no row of the stream landed after the one that failed")
	assert.Equal(t, want[streamOf(b)], d.positions(streamOf(b)))
	assert.Len(t, d.unpumped(), 1100)

	d.node.Sweep()
	assert.Equal(t, want[streamOf(a)], d.positions(streamOf(a)), "every row, once, in order")
	assert.Empty(t, d.unpumped())
}

// A pass stops at its budget, measured on the node's clock, and leaves the
// rest; each tick after continues where the backlog stands.
func TestASweepStopsAtItsBudgetAndTheNextTickContinues(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100, 300, 700)
	d.start()
	want := d.wanted()
	d.node.hooks.drained = func(batch int) {
		if batch == 2 {
			d.clock.Advance(d.node.sweepBudget()) // the pass's budget is spent
		}
	}
	assert.Equal(t, 5*time.Second, d.node.sweepBudget(), "half the default interval")

	d.node.Sweep()
	assert.Equal(t, 2, d.log.reads(), "two batches, then the budget")
	assert.Len(t, d.unpumped(), 1100, "the rest is left")

	d.ticks.TickLoop(d.cfg.SweepInterval, loopSweeper)
	assert.Equal(t, 4, d.log.reads(), "the next tick reads two batches more")
	assert.Len(t, d.unpumped(), 100)

	d.ticks.TickLoop(d.cfg.SweepInterval, loopSweeper)
	assert.Equal(t, 5, d.log.reads(), "and the tick after it the short one")
	assert.Empty(t, d.unpumped())
	for _, f := range fs {
		assert.Equal(t, want[streamOf(f)], d.positions(streamOf(f)), "each entry once, in order, across the three passes")
	}
}

// While a pass is between batches nothing of the node is held: a turn of
// another session commits and its own pump delivers its reply (shown by
// the order of what happened, not by time).
func TestATurnCommitsAndPumpsWhileASweepDrains(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100)
	other := bootedForest(d.harness, exposed())
	d.start()
	var order []string
	d.node.hooks.drained = func(batch int) {
		order = append(order, "batch "+itoa(int64(batch)))
		if batch != 1 {
			return
		}
		d.beh.script(other.root.ID, reply("hello"))
		d.post(other, "hi", d.clock.Now())
		recv(t, d.turnEnds, "the other session's turn end")
		order = append(order, "turn committed")
		if len(d.positions(streamOf(other))) == 1 {
			order = append(order, "turn pumped")
		}
	}
	want := d.wanted()

	d.node.Sweep()

	assert.Equal(t, []string{"batch 1", "turn committed", "turn pumped", "batch 2", "batch 3"}, order)
	assert.Equal(t, want[streamOf(fs[0])], d.positions(streamOf(fs[0])))
	assert.Empty(t, d.unpumped())
}

// The node's context done between two batches ends the pass at once.
func TestASweepEndsWhenTheNodeStopsBetweenBatches(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100, 500)
	d.start()
	d.node.hooks.drained = func(batch int) {
		if batch == 1 {
			d.cancel()
		}
	}

	d.node.Sweep()

	assert.Equal(t, 1, d.log.reads(), "no read after the stop")
	assert.Len(t, d.unpumped(), 1100, "the first batch's 500 rows are delivered, the rest left")
	assert.Len(t, d.positions(streamOf(fs[0])), 500)
	assert.Empty(t, d.positions(streamOf(fs[1])))
}

// Two nodes on one store and one stream store sweep the same backlog: node
// B's whole pass runs between node A's first read and its delivery of that
// page, so A appends rows B already delivered (each refused as an id the
// stream holds, and marked), and every entry is in its stream once, in
// order. A reads twice (its page, then past it); B reads the backlog's
// five pages.
func TestTwoNodesSweepingOneBacklogDeliverEveryEntryOnce(t *testing.T) {
	d := newDrainHarness(t, nil)
	fs := d.backlog(1100, 300, 700)
	d.start()
	want := d.wanted()

	cfgB := d.cfg
	cfgB.NodeID = nodeB
	logB := &readLog{Store: d.coord}
	nb := New(cfgB, Deps{Coord: logB, Streams: d.eph, Fleet: d.eph, Behavior: d.beh, Clock: d.clock, Timers: d.timers,
		Logger: slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	ctxB, cancelB := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- nb.Run(ctxB) }()
	t.Cleanup(func() {
		cancelB()
		recv(t, doneB, "node b stopped")
	})
	recv(t, nb.Ready(), "node b ready")

	d.log.after = func(read int, _ []domain.StreamEntry) {
		if read == 1 {
			nb.Sweep()
		}
	}
	d.node.Sweep()

	assert.Empty(t, d.unpumped())
	for _, f := range fs {
		assert.Equal(t, want[streamOf(f)], d.positions(streamOf(f)), "every entry once, in order")
	}
	assert.Equal(t, 2, d.log.reads(), "node a: its page, then the read past it that found nothing")
	assert.Equal(t, 5, logB.reads(), "node b: the five pages")
}

// What the reflection and the sweep event say after a pass of several
// reads: the account is the pass's first read's (the rows older than the
// repump age as the pass found them, capped at a batch), the event's count
// is every row the pass read.
func TestTheBacklogAccountAndTheSweepEventAfterAPassOfSeveralReads(t *testing.T) {
	d := newDrainHarness(t, nil)
	rec := &recordingActivity{}
	d.node.d.Activity = rec
	d.backlog(1100, 300, 700)
	d.start()
	all := d.unpumped()
	swept := d.clock.Now()

	d.node.Sweep()
	d.node.FlushEvents()

	assert.Empty(t, d.unpumped())
	b := d.node.Reflection().Backlog
	require.NotNil(t, b)
	assert.Equal(t, domain.BacklogOf(all[:pumpBatch], swept, swept.Add(-time.Minute), pumpBatch), b, "the first read's")
	assert.True(t, b.Capped)
	ev := rec.of(domain.NodeEventSweep)
	require.Len(t, ev, 1, "one event for the pass")
	assert.Equal(t, "2100", ev[0].Fields[domain.NodeFieldRepumped], "every row the pass read")

	d.node.Sweep()
	assert.Nil(t, d.node.Reflection().Backlog, "a pass that found none clears it")
	assert.Len(t, rec.of(domain.NodeEventSweep), 1, "and is no event")
}

// A dead stream with more undelivered rows ahead, by position, than the
// pass reads before it gives up on batches that deliver nothing
// (sweepStallBatches × pumpBatch) does not hold the live streams' rows
// behind them: they are delivered while it is still dead (K-32 (a)).
func TestASweepPastALongDeadStreamDeliversTheLiveOnesBehindIt(t *testing.T) {
	d := newDrainHarness(t, nil)
	a := bootedForest(d.harness, exposed())
	b := bootedForest(d.harness, exposed())
	c := bootedForest(d.harness, exposed())
	ahead := sweepStallBatches*pumpBatch + 600
	d.replies(a, ahead) // the dead one's rows come first, more than the stall reads
	d.replies(b, 300)
	d.replies(c, 200)
	d.clock.Advance(2 * time.Minute)
	d.start()
	want := d.wanted()
	d.dead.kill(streamOf(a), true)

	const passes = 3
	for range passes {
		d.node.Sweep()
	}
	t.Logf("after %d passes with %d dead rows ahead: live b delivered %d of %d, live c %d of %d; reads %d",
		passes, ahead, len(d.positions(streamOf(b))), len(want[streamOf(b)]), len(d.positions(streamOf(c))), len(want[streamOf(c)]), d.log.reads())
	assert.Equal(t, want[streamOf(b)], d.positions(streamOf(b)), "the live streams are delivered while the dead one is down")
	assert.Equal(t, want[streamOf(c)], d.positions(streamOf(c)))
	assert.Empty(t, d.positions(streamOf(a)))
}

// What a pass skips it does not lose: the dead stream's 2,600 rows are
// read past while it is down, and when it returns the passes after deliver
// every one, once, in position order, and nothing is left.
func TestASkippedStreamIsDeliveredWholeWhenItReturns(t *testing.T) {
	d := newDrainHarness(t, nil)
	a := bootedForest(d.harness, exposed())
	b := bootedForest(d.harness, exposed())
	c := bootedForest(d.harness, exposed())
	ahead := sweepStallBatches*pumpBatch + 600
	d.replies(a, ahead)
	d.replies(b, 300)
	d.replies(c, 200)
	d.clock.Advance(2 * time.Minute)
	d.start()
	want := d.wanted()
	d.dead.kill(streamOf(a), true)

	for range 3 {
		d.node.Sweep()
	}
	require.Equal(t, want[streamOf(b)], d.positions(streamOf(b)))
	require.Equal(t, want[streamOf(c)], d.positions(streamOf(c)))
	require.Empty(t, d.positions(streamOf(a)))

	d.dead.kill(streamOf(a), false)
	for i := 0; i < 10 && len(d.unpumped()) > 0; i++ {
		d.node.Sweep()
	}
	assert.Empty(t, d.unpumped(), "nothing is left")
	require.Len(t, want[streamOf(a)], ahead)
	assert.Equal(t, want[streamOf(a)], d.positions(streamOf(a)), "every row once, in position order")
	assert.Equal(t, want[streamOf(b)], d.positions(streamOf(b)), "the live streams are not delivered twice")
	assert.Equal(t, want[streamOf(c)], d.positions(streamOf(c)))
}

// The skip list is the pass's own stopped set: a binding stopped in one pass
// is read again in the next. A stream that fails in pass 1 and recovers
// before pass 2 is delivered in pass 2, and pass 2's first read, at the
// store call, skips nothing.
func TestAStoppedBindingIsReadAgainInTheNextPass(t *testing.T) {
	d := newDrainHarness(t, nil)
	a := bootedForest(d.harness, exposed())
	b := bootedForest(d.harness, exposed())
	d.replies(a, 2*pumpBatch+100)
	d.replies(b, 100)
	d.clock.Advance(2 * time.Minute)
	d.start()
	want := d.wanted()
	d.dead.kill(streamOf(a), true)

	d.node.Sweep()
	first := d.log.reads()
	require.Greater(t, first, 1)
	assert.Empty(t, d.positions(streamOf(a)))
	assert.Equal(t, want[streamOf(b)], d.positions(streamOf(b)))
	d.log.mu.Lock()
	assert.Empty(t, d.log.qs[0].Skip, "a pass's first read skips nothing")
	assert.Len(t, d.log.qs[first-1].Skip, 1, "a later read of the pass skips the stopped binding")
	d.log.mu.Unlock()

	d.dead.kill(streamOf(a), false)
	d.node.Sweep()
	d.log.mu.Lock()
	assert.Empty(t, d.log.qs[first].Skip, "the next pass's first read names no binding")
	d.log.mu.Unlock()
	assert.Empty(t, d.unpumped())
	assert.Equal(t, want[streamOf(a)], d.positions(streamOf(a)), "the recovered stream is delivered whole in pass 2")
}

package runtime

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// A node reports its clock against the coordination store's at each renewal
// tick (docs/wake-path.md §2, W20: two nodes never run a turn of one actor at
// once only while their clocks differ by less than LeaseTTL/12): the gauge
// arbor.runtime.clock_offset_seconds, the reflection's ClockOffsetMS, and one
// warning per run past LeaseTTL/24. It refuses nothing.

func clockHarness(t *testing.T) (*lapseHarness, *telemetry.Telemetry, *lockedBuffer) {
	t.Helper()
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	logs := &lockedBuffer{}
	l := newLapseHarness(t, nil, func(d *Deps) {
		d.Metrics = tel.Instruments()
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	l.coord.SetClock(l.clock)
	l.node.d.StoreClock = l.coord
	l.start()
	return l, tel, logs
}

func clockGauge(t *testing.T, l *lapseHarness, tel *telemetry.Telemetry) (float64, bool) {
	t.Helper()
	m := tel.Instruments()
	now := l.clock.Now()
	require.NoError(t, m.Sample(context.Background(), now))
	for _, w := range m.Window(now.Add(-24 * time.Hour)) {
		if w.Name == telemetry.MetricRuntimeClockOffset {
			assert.Equal(t, "s", w.Unit)
			assert.Equal(t, telemetry.KindGauge, w.Kind)
			assert.Equal(t, nodeA, w.Attributes[string(telemetry.KeyNodeID)])
			return w.Value, true
		}
	}
	return 0, false
}

func warnings(logs *lockedBuffer) int {
	return strings.Count(logs.String(), "this node's clock differs from the coordination store's")
}

func TestTheNodeReportsItsClockAgainstTheStores(t *testing.T) {
	l, tel, logs := clockHarness(t)
	assert.Nil(t, l.node.Reflection().ClockOffsetMS, "nothing read before the first tick")

	// within LeaseTTL/24: reported, not warned about
	l.coord.SetClockOffset(ttl / 48)
	l.tick(ttl/3, false)
	got, ok := clockGauge(t, l, tel)
	require.True(t, ok)
	assert.InDelta(t, (ttl / 48).Seconds(), got, 1e-9)
	require.NotNil(t, l.node.Reflection().ClockOffsetMS)
	assert.Equal(t, (ttl / 48).Milliseconds(), *l.node.Reflection().ClockOffsetMS)
	assert.Zero(t, warnings(logs))

	// past it (the store ahead of the node): the gauge, the reflection and one warning for two ticks
	l.coord.SetClockOffset(ttl / 10)
	l.tick(ttl/3, false)
	l.tick(ttl/3, false)
	got, _ = clockGauge(t, l, tel)
	assert.InDelta(t, (ttl / 10).Seconds(), got, 1e-9)
	assert.Equal(t, (ttl / 10).Milliseconds(), *l.node.Reflection().ClockOffsetMS)
	assert.Equal(t, 1, warnings(logs), "one warning per run:\n%s", logs.String())

	// behind, and well past the margin again: signed, still the one warning
	l.coord.SetClockOffset(-ttl / 10)
	l.tick(ttl/3, false)
	got, _ = clockGauge(t, l, tel)
	assert.InDelta(t, -(ttl / 10).Seconds(), got, 1e-9)
	assert.Equal(t, 1, warnings(logs))
}

func TestAStoreClockThatFailsKeepsTheLastOffset(t *testing.T) {
	l, tel, logs := clockHarness(t)
	l.coord.SetClockOffset(ttl / 10)
	l.tick(ttl/3, false)
	want := (ttl / 10).Milliseconds()
	require.Equal(t, want, *l.node.Reflection().ClockOffsetMS)

	l.coord.SetClockOffset(0)
	l.coord.FailNext("StoreNow", nil)
	l.tick(ttl/3, false)
	require.NotNil(t, l.node.Reflection().ClockOffsetMS)
	assert.Equal(t, want, *l.node.Reflection().ClockOffsetMS, "the last offset stands")
	got, _ := clockGauge(t, l, tel)
	assert.InDelta(t, (ttl / 10).Seconds(), got, 1e-9)
	assert.Contains(t, logs.String(), "store clock not read")
	assert.Equal(t, 1, warnings(logs))

	l.tick(ttl/3, false)
	assert.Zero(t, *l.node.Reflection().ClockOffsetMS, "read again at the next tick")
}

func TestANodeWithNoStoreClockComparesNothing(t *testing.T) {
	l := newLapseHarness(t, nil, nil)
	l.start()
	l.tick(ttl/3, false)
	assert.Nil(t, l.node.Reflection().ClockOffsetMS)
}

// The lapse margin widens with the measured skew (bugs.md, the skew margin),
// up to skewCap (T/24), so one missed renewal is still survived. With the
// harness's TTL of 30s (ticks every 10s, the margin T/6 = 5s, the cap 1.25s):
// a resident claimed at the tick at 10s, its lease ending at 40s, has 20s
// left at the failed renewal at 20s, against a line of 15s plus the widening,
// at most 16.25s, so it is kept, and at the second failed renewal (30s, 10s
// left) it is given up; whatever the skew, below the cap, at it and past it.
func TestOneMissedRenewalIsSurvivedWhateverTheSkew(t *testing.T) {
	for _, off := range []time.Duration{0, time.Second, -time.Second, ttl / 24, 20 * time.Second} {
		t.Run(off.String(), func(t *testing.T) {
			h, f := skewHarness(t, off)
			call := h.claimAt(f)
			h.coord.FailNext("RenewLeases", nil)
			h.tick(ttl/3, true)
			assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), "one missed renewal is survived")
			notDone(t, call.Ctx, "kept at the first failed renewal")
			h.coord.FailNext("RenewLeases", nil)
			h.tick(ttl/3, true)
			ev := h.lost(f.root.ID, domain.LeaseLostCauseLapsed)
			require.Len(t, ev, 1, "given up at the second")
			assert.Equal(t, t0.Add(ttl), ev[0].At)
			recv(t, call.Ctx.Done(), "the turn is cancelled")
			close(call.Release)
		})
	}
}

// The widening gives a resident claimed between two ticks up a tick sooner:
// claimed at 15s, its lease ending at 45s, it has 15s left at the failed
// renewal at 30s. With no skew the line is 15s and the end is not before it,
// so it is kept until 40s; with a skew of 1s either way the line is 16s and it
// is given up at 30s.
func TestTheLapseMarginWidensWithTheMeasuredSkew(t *testing.T) {
	cases := []struct {
		offset time.Duration
		at     time.Duration // when it is given up
	}{{0, 4 * ttl / 3}, {time.Second, ttl}, {-time.Second, ttl}}
	for _, tc := range cases {
		t.Run(tc.offset.String(), func(t *testing.T) {
			h, f := skewHarness(t, tc.offset)
			h.clock.Advance(ttl / 6) // between ticks: the claim at 15s
			call := h.claimAt(f)
			for i := 0; i < 3; i++ {
				h.coord.FailNext("RenewLeases", nil)
			}
			h.tick(ttl/6, true) // 20s
			h.tick(ttl/3, true) // 30s
			if tc.at > ttl {
				assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), "kept at 30s with no skew")
				h.tick(ttl/3, true) // 40s
			}
			ev := h.lost(f.root.ID, domain.LeaseLostCauseLapsed)
			require.Len(t, ev, 1)
			assert.Equal(t, t0.Add(tc.at), ev[0].At)
			recv(t, call.Ctx.Done(), "cancelled")
			close(call.Release)
		})
	}
}

// Past the cap the margin widens no further, and one warning says the
// promise no longer holds: claimed at 12s, its lease ending at 42s, a resident
// has 22s left at the failed renewal at 20s; with a skew of 20s capped at
// 1.25s the line is 16.25s and it is kept (uncapped, 35s, it would be lost).
func TestTheLapseMarginStopsAtTheCapAndSaysSo(t *testing.T) {
	h, f := skewHarness(t, 20*time.Second)
	h.clock.Advance(ttl / 15) // the claim at 12s
	call := h.claimAt(f)
	h.coord.FailNext("RenewLeases", nil)
	h.tick(ttl/3-ttl/15, true) // 20s
	assert.Empty(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), "kept: the widening stops at the cap")
	notDone(t, call.Ctx, "kept at the cap")
	close(call.Release)
	assert.Equal(t, 1, strings.Count(h.logs.String(), "by more than the cap"), "one warning past the cap:\n%s", h.logs.String())
	assert.Contains(t, h.logs.String(), "behind the store's", "the store ahead of the node: this node is the one behind")
}

// A clock read that fails keeps the last offset, and with it the margin: the
// skew of 1s read at 10s stands through a failed read at 20s, and a resident
// claimed at 25s, its lease ending at 55s, is given up at 40s (15s left, the
// line 16s), where with no skew it would be kept.
func TestAFailedClockReadKeepsTheWidenedMargin(t *testing.T) {
	h, f := skewHarness(t, time.Second)
	h.coord.SetClockOffset(0)
	h.coord.FailNext("StoreNow", nil)
	h.tick(ttl/3, false)     // at 20s: the read fails, 2s stands
	h.clock.Advance(ttl / 6) // 25s
	call := h.claimAt(f)
	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("RenewLeases", nil)
	h.coord.FailNext("StoreNow", nil)
	h.tick(ttl/6, true) // 30s
	h.coord.FailNext("StoreNow", nil)
	h.tick(ttl/3, true) // 40s
	require.Len(t, h.lost(f.root.ID, domain.LeaseLostCauseLapsed), 1, "the last offset's margin")
	recv(t, call.Ctx.Done(), "cancelled")
	close(call.Release)
}

type skewH struct {
	*lapseHarness
	logs *lockedBuffer
}

// skewHarness is a node with a store clock skewed by offset, its first
// renewal tick (at 10s, no resident) having read it, and a forest booted.
func skewHarness(t *testing.T, offset time.Duration) (*skewH, forest) {
	t.Helper()
	logs := &lockedBuffer{}
	l := newLapseHarness(t, nil, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	l.coord.SetClock(l.clock)
	l.coord.SetClockOffset(offset)
	l.node.d.StoreClock = l.coord
	f := l.createForest(nil)
	l.bootDirect(f)
	l.start()
	l.tick(ttl/3, false)
	return &skewH{lapseHarness: l, logs: logs}, f
}

// claimAt posts to the root now and holds its first step in the behavior.
func (h *skewH) claimAt(f forest) stepCall {
	h.t.Helper()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(h.t, h.beh.started, "Receive")
	call := recv(h.t, h.beh.steps, "step 1, held in the behavior")
	assert.Equal(h.t, h.clock.Now(), h.proven(f.root.ID))
	tc.Activity()
	return call
}

// Past the cap the warning says which way the node is off: a node whose clock
// is ahead of the store's can take another node's lease early (ST-19, the
// claimer-ahead trace), which nothing absorbs; one behind is covered by its
// own widened margin up to the cap.
func TestTheSkewWarningSaysWhichWay(t *testing.T) {
	h, _ := skewHarness(t, -20*time.Second)
	assert.Equal(t, 1, strings.Count(h.logs.String(), "by more than the cap"), "one warning:\n%s", h.logs.String())
	assert.Contains(t, h.logs.String(), "ahead of the store's", "the node's clock is ahead: it can take a lease early")
}

// A skew episode is logged at both ends: one warning when the offset passes
// the cap, nothing while it stays past it (either sign), one line when it is
// back within the cap, and a second warning when it drifts past again.
func TestASkewEpisodeIsLoggedWhenItBeginsAndWhenItEnds(t *testing.T) {
	l, _, logs := clockHarness(t)
	ends := func() int {
		return strings.Count(logs.String(), "this node's clock is within the cap of the coordination store's again")
	}

	l.coord.SetClockOffset(ttl / 10)
	l.tick(ttl/3, false)
	l.tick(ttl/3, false)
	l.coord.SetClockOffset(-ttl / 10)
	l.tick(ttl/3, false)
	assert.Equal(t, 1, warnings(logs), "one beginning:\n%s", logs.String())
	assert.Zero(t, ends())

	l.coord.SetClockOffset(ttl / 48)
	l.tick(ttl/3, false)
	l.tick(ttl/3, false)
	assert.Equal(t, 1, warnings(logs))
	assert.Equal(t, 1, ends(), "one ending:\n%s", logs.String())
	assert.Contains(t, logs.String(), "skewed_for=")

	l.coord.SetClockOffset(ttl / 10)
	l.tick(ttl/3, false)
	l.tick(ttl/3, false)
	assert.Equal(t, 2, warnings(logs), "a second episode warns again:\n%s", logs.String())
	assert.Equal(t, 1, ends())
}

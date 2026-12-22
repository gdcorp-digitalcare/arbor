package quality_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
)

// deadlines is a fixture's timers: the first wait longer than a minute
// (a cell's deadline) is reported on asked and fires when fire is sent
// to; every other wait never fires.
type deadlines struct {
	mu    sync.Mutex
	n     int
	asked chan time.Duration
	fire  chan time.Time
}

func newDeadlines() *deadlines {
	return &deadlines{asked: make(chan time.Duration, 10), fire: make(chan time.Time, 1)}
}

func (d *deadlines) after(wait time.Duration) <-chan time.Time {
	if wait <= time.Minute {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.n++
	d.asked <- wait
	if d.n == 1 {
		return d.fire
	}
	return nil
}

// A cell whose replay does not reach its end by the policy's cell timeout
// (field report 15) fails "timeout", on the node's clock and timer: its
// replay terminated and purged as a failed cell's is, and the run goes on
// to its other cells; under fail fast the run fails with it.
func TestACellHasADeadline(t *testing.T) {
	for name, failFast := range map[string]bool{"the run goes on": false, "fail fast": true} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := newFakeHost()
			d := newDeadlines()
			f := newRunFixtureWith(t, h, nil, &clock{t: T0}, d.after)
			c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
			require.NoError(t, err)
			c2, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 12))
			require.NoError(t, err)
			base, _ := twoArms(t, f)
			r, err := planRun(t, f, quality.Run{Cases: []string{c1.ID, c2.ID}, Arms: []quality.Arm{base},
				Policy: quality.Policy{Parallel: 1, FailFast: failFast}})
			require.NoError(t, err)
			h.setHold(true)
			_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
			require.NoError(t, err)
			replay := <-h.started
			var wait time.Duration
			select {
			case wait = <-d.asked:
			case <-time.After(10 * time.Second):
				t.Fatal("the cell set no deadline")
			}
			assert.LessOrEqual(t, wait, quality.DefaultCellTimeout, "the deadline is the default's from the replay's start")
			assert.Greater(t, wait, quality.DefaultCellTimeout-time.Minute)
			h.setHold(false) // the next replay's turns run; this one's stays held
			d.fire <- T0
			settle(t, f.m, r.ID)

			res, err := f.m.Replay(ctx, "shop", r.ID, c1.ID, base.Name)
			require.NoError(t, err)
			assert.Equal(t, quality.ReplayDone, res.State)
			assert.True(t, res.Failed)
			assert.Equal(t, "timeout: the replay did not come to rest within 5m", res.EndReason)
			assert.Empty(t, res.Session, "its replay purged")
			h.mu.Lock()
			assert.True(t, h.replays[replay].closed, "terminated")
			assert.Contains(t, h.purged, replay)
			h.mu.Unlock()

			got, err := f.m.GetRun(ctx, "shop", r.ID)
			require.NoError(t, err)
			if failFast {
				assert.Equal(t, quality.RunFailed, got.Status)
				assert.Contains(t, got.Error, "timeout: the replay did not come to rest within 5m")
				return
			}
			assert.Equal(t, quality.RunDone, got.Status, "%+v", got)
			other, err := f.m.Replay(ctx, "shop", r.ID, c2.ID, base.Name)
			require.NoError(t, err)
			assert.False(t, other.Failed, "%+v", other)
			assert.Equal(t, quality.UntilMet, other.Until)
		})
	}
}

// A node that boots again resumes a running cell under its deadline from
// the replay's start, not from the boot: a cell whose deadline passed while
// the node was down fails "timeout" at once.
func TestAResumedCellKeepsItsDeadline(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	store := evalmem.New()
	f := newRunFixtureWith(t, h, store, &clock{t: T0}, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base},
		Policy: quality.Policy{CellTimeout: domain.Duration(10 * time.Minute)}})
	require.NoError(t, err)
	h.setHold(true)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	replay := <-h.started
	f.stop()
	<-f.done

	again := newRunFixtureWith(t, h, store, &clock{t: T0.Add(time.Hour)}, nil)
	<-again.m.Ready()
	settle(t, again.m, r.ID)
	res, err := store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, "timeout: the replay did not come to rest within 10m", res.EndReason)
	h.mu.Lock()
	assert.True(t, h.replays[replay].closed, "terminated")
	h.mu.Unlock()
}

// A cell timeout below zero is refused when the run is made.
func TestACellTimeoutIsADuration(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	_, err = f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{RunBody: quality.RunBody{Policy: quality.Policy{CellTimeout: domain.Duration(-time.Second)}}})
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, fmt.Sprint(domain.As(err).Details), "policy.cell_timeout")
}

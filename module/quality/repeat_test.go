package quality_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
)

// Repeat (docs/2026-10-21-design-eval.md §10 "Repeat"): a run repeats each cell N
// times, each repeat a replay of its own under the case's seed plus its
// index; the replay record stays one per cell and holds its repeats.

// lostOnTheSecond makes a replay seeded 8 (the second repeat of a case
// seeded 7) lose the order, at a higher cost.
func lostOnTheSecond(spec quality.SessionSpec) (string, int64) {
	if spec.Seed != nil && *spec.Seed == 8 {
		return "Your order A1 is lost.", 90
	}
	return "", 0
}

func seeded(name string, seed int64) quality.Case {
	c := checked(name, 12)
	c.Seed = &seed
	return c
}

// Two repeats of two cells: each repeat a replay of its own with its own
// seed and mark, run and graded; the cell's grades are all its repeats'
// (so its mean is over the distribution), its meter their sum with its
// spread, its compare the first repeat's, and every repeat's replay is
// purged with its case.
func TestARunRepeatsItsCells(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.vary = lostOnTheSecond
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, seeded("one", 7))
	require.NoError(t, err)
	shipsEval(t, f)
	base, brief := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base, brief),
		Policy: quality.Policy{Repeat: 2}})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	run, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)

	// the replays: a repeat each, seeded from the case's seed, marked
	h.mu.Lock()
	seeds := map[string][]int64{}
	for _, spec := range h.specs {
		if spec.Labels["quality.role"] != "" {
			continue
		}
		require.NotNil(t, spec.Seed)
		seeds[spec.Labels["quality.arm"]] = append(seeds[spec.Labels["quality.arm"]], *spec.Seed)
		assert.Contains(t, []string{"0", "1"}, spec.Labels["quality.repeat"], "a repeat's mark")
	}
	h.mu.Unlock()
	assert.Equal(t, []int64{7, 8}, seeds[base.Name], "the baseline repeats too")
	assert.Equal(t, []int64{7, 8}, seeds[brief.Name])

	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayDone, res.State)
	assert.False(t, res.Failed)
	require.Len(t, res.Repeats, 2, "one result per cell, its repeats inside")
	for i, rep := range res.Repeats {
		assert.Equal(t, i, rep.Index)
		assert.Equal(t, int64(7+i), rep.Seed)
		assert.Empty(t, rep.Session, "purged with its case")
		assert.Equal(t, quality.UntilMet, rep.Until)
	}
	assert.Equal(t, int64(150), res.Repeats[0].Meter.Get(domain.CounterCostMicros))
	assert.Equal(t, int64(190), res.Repeats[1].Meter.Get(domain.CounterCostMicros))
	assert.Equal(t, 1.0, valueOf(t, quality.Replay{Grades: res.Repeats[0].Grades}, "ships"), "the first repeat shipped")
	assert.Equal(t, 0.0, valueOf(t, quality.Replay{Grades: res.Repeats[1].Grades}, "ships"), "the second lost the order")
	require.Len(t, res.Grades, 2, "the cell's grades are its repeats'")
	assert.Equal(t, int64(340), res.Meter.Get(domain.CounterCostMicros), "the meter is the repeats' sum")
	assert.Equal(t, &quality.CostSpread{Min: 150, Max: 190}, res.CostSpread)
	assert.Empty(t, res.Session)

	other, err := f.m.Replay(ctx, "shop", r.ID, c.ID, brief.Name)
	require.NoError(t, err)
	require.Len(t, other.Repeats, 2)
	assert.NotEmpty(t, other.Compare, "the first repeat compared with the baseline's first")

	h.mu.Lock()
	assert.Len(t, h.purged, 4, "four repeats' replays")
	h.mu.Unlock()

	sum := summaryOf(t, run)
	as := sum.Arms[0]
	assert.Equal(t, quality.EvalSummary{Eval: "ships", Version: 1, Count: 2, Mean: 0.5}, evalIn(as, "ships"), "the mean over every repeat")
	assert.Equal(t, &quality.CostSpread{Min: 150, Max: 190}, as.CostSpread)
	assert.Equal(t, int64(340), as.CostMicros)
	assert.Equal(t, 0.0, evalIn(sum.Arms[1], "ships").Mean)
	assert.Equal(t, 2, evalIn(sum.Arms[1], "ships").Count)
}

// A case with no seed repeats under 0, 1, ...; a run of one repeat keeps
// the case's seed as it is and writes no repeats.
func TestARepeatsSeedIsTheCasesPlusItsIndex(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("unseeded", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	runOne(t, f, quality.Policy{Repeat: 3}, []string{c.ID}, base)
	once := runOne(t, f, quality.Policy{}, []string{c.ID}, base)
	h.mu.Lock()
	var got []any
	for _, spec := range h.specs {
		if spec.Seed == nil {
			got = append(got, nil)
			continue
		}
		got = append(got, *spec.Seed)
	}
	h.mu.Unlock()
	assert.Equal(t, []any{int64(0), int64(1), int64(2), nil}, got)
	res, err := f.m.Replay(ctx, "shop", once.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Empty(t, res.Repeats, "a cell run once has no repeats")
	assert.Nil(t, res.CostSpread)
}

// A repeat that cannot start fails its cell: the repeats before it are
// kept, the later ones not run.
func TestARepeatThatCannotStartFailsItsCell(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.importErr = map[int]error{2: domain.Conflict("conflict.fork_incompatible", "the revision lacks front").WithRetryable(false)}
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	run := runOne(t, f, quality.Policy{Repeat: 3}, []string{c.ID}, base)
	assert.Equal(t, quality.RunDone, run.Status)
	res, err := f.m.Replay(ctx, "shop", run.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, "conflict.fork_incompatible: the revision lacks front", res.EndReason)
	require.Len(t, res.Repeats, 2)
	assert.False(t, res.Repeats[0].Failed)
	assert.True(t, res.Repeats[1].Failed)
	assert.Equal(t, res.EndReason, res.Repeats[1].EndReason)
	assert.Equal(t, 2, h.imports, "the third repeat is not run")
	assert.Equal(t, 1, summaryOf(t, run).Arms[0].Failed)
}

// A node that stops mid-repeat leaves the cell running on its repeat in
// flight; the node that boots again goes on with the same replay and the
// repeats after it.
func TestARepeatIsResumed(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.onImport = func(n int) {
		if n == 2 {
			h.setHold(true) // the second repeat's replay waits
		}
	}
	store := evalmem.New()
	f := newSpyFixture(t, h, store)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, seeded("one", 7))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}, Policy: quality.Policy{Repeat: 3}})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	second := <-h.started
	f.stop()
	<-f.done
	res, err := store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayRunning, res.State)
	assert.Equal(t, 1, res.Repeat, "the repeat in flight")
	assert.Equal(t, second, res.Session)
	require.Len(t, res.Repeats, 1, "the first repeat is in")

	again := newSpyFixtureOn(t, h, store, f.blobs)
	<-again.m.Ready()
	h.release()
	settle(t, again.m, r.ID)
	got, err := store.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunDone, got.Status, "%+v", got)
	res, err = store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	require.Len(t, res.Repeats, 3)
	assert.Equal(t, []int64{7, 8, 9}, []int64{res.Repeats[0].Seed, res.Repeats[1].Seed, res.Repeats[2].Seed})
	assert.Equal(t, 3, h.imports, "the second repeat's replay is the same one")
	h.mu.Lock()
	assert.Len(t, h.purged, 3)
	h.mu.Unlock()
}

// A run cancelled while a cell's second repeat runs marks the cell cancelled, its
// repeats' replays let go.
func TestACancelLandsMidRepeat(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}, Policy: quality.Policy{Repeat: 3}})
	require.NoError(t, err)
	h.onImport = func(n int) {
		if n == 2 {
			h.setHold(true)
		}
	}
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	<-h.started
	_, err = f.m.CancelRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayDone, res.State)
	assert.True(t, res.Failed)
	assert.Equal(t, quality.EndCancelled, res.EndReason)
	assert.Empty(t, res.Session)
	require.NotEmpty(t, res.Repeats)
	for _, rp := range res.Repeats {
		assert.Empty(t, rp.Session, "every repeat's replay let go")
	}
	h.mu.Lock()
	assert.Len(t, h.purged, 2)
	h.mu.Unlock()
}

// A repeated cell fed by a simulated user has a user of its own per
// repeat, each repeat keeping its conversation, the summary the users'
// cost over every repeat.
func TestASimulatedCellRepeatsWithAUserEach(t *testing.T) {
	h := newFakeHost()
	h.user = ann
	f := newRunFixture(t, h, nil)
	run, res := runSim(t, f, simCase("ann"), quality.Policy{Repeat: 2})
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)
	require.Len(t, res.Repeats, 2)
	sessions := map[string]bool{}
	var users int64
	for _, rp := range res.Repeats {
		require.NotNil(t, rp.Simulated, "repeat %d had its user", rp.Index)
		assert.Equal(t, quality.OutcomeMet, rp.Simulated.Outcome)
		assert.Equal(t, 2, rp.Simulated.Turns)
		assert.Empty(t, rp.Simulated.Session, "purged")
		users += rp.Simulated.CostMicros
		sessions[rp.Session] = true
	}
	assert.Positive(t, users)
	h.mu.Lock()
	opened := 0
	for _, tr := range h.replays {
		if isUser(tr.spec) {
			opened++
			assert.Contains(t, []string{"0", "1"}, tr.spec.Labels["quality.repeat"], "a repeat's user is marked as its replay is")
		}
	}
	h.mu.Unlock()
	assert.Equal(t, 2, opened, "a user per repeat")
	assert.Equal(t, users, summaryOf(t, run).Arms[0].UserMicros, "every repeat's user counted once")
}

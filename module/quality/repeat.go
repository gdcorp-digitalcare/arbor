package quality

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Repeat (docs/2026-10-21-design-eval.md §10 "Repeat"): reliability is a
// distribution, so a run may repeat each cell (Policy.Repeat, up to
// MaxRepeat). The repeats of a cell run one after the other in the cell's
// slot of the run's parallelism, each a replay of its own under its own
// seed (seedOf: the case's seed, 0 when it names none, plus the repeat's
// index, so a run under the same seed reproduces each repeat exactly where
// the model is recorded or answered), marked quality.repeat. Every arm
// repeats, the baseline too: a mean read off one baseline replay against
// N of a candidate's would compare a sample with a distribution. The
// first repeat is the cell as a single run's is: compared with the
// baseline cell's first.
//
// A replay record stays one per cell: Replay.Repeats holds each repeat
// once it is graded (its seed, its session, its grades, its simulated
// user, its meter, how it ended), Replay.Repeat the index of the one in
// flight (whose session Session, Point, Fed and Simulated name, so a node
// that boots again goes on with it), and once every repeat is in the
// cell's own fields are their aggregate (aggregate): its grades all of
// the repeats'. A repeat that cannot start or breaks fails its cell, the
// repeats after it not run. Every repeat's replay is purged with its
// case's others, as a cell's is.

// seedOf is the seed of a cell's repeat idx of n: the case's own (nil when
// it names none) for a cell run once, else the case's seed (0 when none)
// plus idx.
func seedOf(c *Case, idx, n int) *int64 {
	if n <= 1 {
		return c.Seed
	}
	var base int64
	if c.Seed != nil {
		base = *c.Seed
	}
	s := base + int64(idx)
	return &s
}

// repeats runs a cell's repeats from the one res is at (Replay.Repeat) to
// the last, keeping each as it is graded, and the cell's aggregate once
// all are in (or one fails).
func (m *Module) repeats(ctx context.Context, st *runState, c *Case, a Arm, baseline *cellOut, res Replay, n int) cellOut {
	var first Started
	if len(res.Repeats) > 0 {
		// resumed past the first: the session the other cells compare with
		f := res.Repeats[0]
		first = Started{Session: f.Session, Point: f.Point}
	}
	bg := context.WithoutCancel(ctx)
	for {
		idx := res.Repeat
		t, stopped, err := m.play(ctx, st, c, a, baseline, &res, idx, n)
		if stopped {
			return cellOut{stopped: true}
		}
		rep := Repeat{Index: idx, Seed: *seedOf(c, idx, n), Session: res.Session, Point: res.Point, Simulated: res.Simulated, AdvancedMS: res.AdvancedMS, Timers: res.Timers}
		if err != nil {
			rep.Failed, rep.EndReason = true, errText(err)
		} else {
			rep.Grades, rep.Meter, rep.Until, rep.EndReason = res.Grades, res.Meter, res.Until, res.EndReason
		}
		res.Repeats = append(res.Repeats, rep)
		if idx == 0 && err == nil {
			first = t
		}
		// the next repeat in flight starts with nothing of this one's
		res.Session, res.Point, res.Fed, res.Simulated, res.AdvancedMS, res.Timers = "", 0, 0, nil, 0, 0
		res.Grades, res.Meter, res.Until, res.EndReason = nil, nil, "", ""
		if err != nil || idx+1 >= n {
			aggregate(&res)
			if err != nil {
				return m.fail(ctx, st, res, err)
			}
			res.State, res.At = ReplayDone, m.d.Clock.Now().UTC()
			m.put(bg, st, res)
			m.progress(bg, st)
			return cellOut{res: res, started: first}
		}
		res.Repeat = idx + 1
		m.put(bg, st, res)
	}
}

// aggregate writes a repeated cell's own fields from its repeats: every
// repeat's grades, the meter's sum and the cost spread over the repeats
// that ran, and the first repeat's session, point, until, end and
// simulated user.
func aggregate(res *Replay) {
	reps := res.Repeats
	if len(reps) == 0 {
		return
	}
	res.Meter, res.CostSpread, res.Grades = domain.Meter{}, nil, nil
	for _, rp := range reps {
		res.Meter = res.Meter.Plus(rp.Meter)
		res.Grades = append(res.Grades, rp.Grades...)
		if rp.Failed {
			continue
		}
		res.CostSpread = spread(res.CostSpread, rp.Meter.Get(domain.CounterCostMicros))
	}
	f := reps[0]
	res.Session, res.Point, res.Until, res.EndReason, res.AdvancedMS, res.Timers = f.Session, f.Point, f.Until, f.EndReason, f.AdvancedMS, f.Timers
	res.Simulated, res.Repeat = nil, 0
	if f.Simulated != nil {
		sim := *f.Simulated
		res.Simulated = &sim
	}
}

//go:build integration

package usecase

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// The walk's fold held to the reference along every history the harness
// makes (docs/2026-11-13-design-activity-assembler.md step 4): every cut, every start,
// strides with the state moving, what it settles again, served from itself;
// and its bound. Under the integration tag, which CI's integration job runs
// (go test -tags integration ./..., no race): under -race beside the rest of
// the package they took the suite past its ninety seconds (decision 10). The
// unit suite still holds the fold at every write's end under every state
// (TestWalkEveryPrefix, TestWalkAForwardReadFollowsTheStateAndThePrefix: their books
// are the fold's), every cut of each built ledger under one named state
// (TestWalkTheWalkFoldAtEveryCutOfTheBuiltLedgers, everyCutSubset), and the
// readers' test under -race.

func TestWalkTheWalkFoldIsTheReferenceAtEveryCut(t *testing.T) {
	var cuts, served, rebuilds atomic.Int64
	for _, in := range walkInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, st := range walkGrid() {
				s := everyCut(t, in, st)
				cuts.Add(int64(len(in.rows)))
				served.Add(int64(s.served))
				rebuilds.Add(int64(s.rebuilds))
			}
		})
	}
	t.Cleanup(func() {
		t.Logf("%d cuts compared, %d served by the fold, %d walks again from the first row (the lagging read's)", cuts.Load(), served.Load(), rebuilds.Load())
	})
}

// The fold from any write's end (a cold book there, the walk from the
// first row) folded on to the next write's end, to the last row's and to
// every write's end two and three on (several writes at once), under the
// states the overlay reads and the lagging read, is the reference there.
func TestWalkTheWalkFoldFromAnyStartIsTheReference(t *testing.T) {
	var pairs atomic.Int64
	for _, in := range walkInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			ends := writeEnds(in.rows)
			for _, st := range walkGrid() {
				switch st.name {
				case "captured", "held", "parked", "receiving", "lagging":
				default:
					continue
				}
				for n, i := range ends {
					// a cold book at i, then the next write's end, then
					// three on, then the last row: one write, then several
					var targets []int
					for _, k := range []int{n + 1, n + 3} {
						if k < len(ends) && (len(targets) == 0 || ends[k] > targets[len(targets)-1]) {
							targets = append(targets, ends[k])
						}
					}
					if last := len(in.rows) - 1; last > i && (len(targets) == 0 || targets[len(targets)-1] < last) {
						targets = append(targets, last)
					}
					if len(targets) == 0 {
						continue
					}
					fold := testFold()
					from := in.rows[:i+1]
					r0 := in.readAt(st, from)
					v0, l0, _ := fold.advance(r0, from)
					r0.assembledOverGraded(from, gradesTo(in.grades, from[i].Pos), v0, l0)
					for _, j := range targets {
						rows := in.rows[:j+1]
						r := in.readAt(st, rows)
						grades := gradesTo(in.grades, rows[j].Pos)
						v, lrows, _ := fold.advance(r, rows)
						got := r.assembledOverGraded(rows, grades, v, lrows).book
						if d := in.checkBook(st, j, r, grades, got); len(d) > 0 {
							t.Fatalf("%s, state %s, from row %d to row %d (pos %d):\n  %s", in.name, st.name, i, j, rows[j].Pos, strings.Join(d, "\n  "))
						}
						pairs.Add(1)
					}
				}
			}
		})
	}
	t.Cleanup(func() { t.Logf("%d (start, cut) pairs compared", pairs.Load()) })
}

// One fold read at every s-th write's end (s from 1 to 3, every offset),
// each read under the next state of the grid and then again at the same
// head under the one after (the state alone moving): the fold is the
// reference at every read; at the second read of a head it settles again
// only what the overlay reads (nothing the walk touched is new), and an
// activity it did not settle again is the very copy the first read served.
func TestWalkTheWalkFoldAcrossStatesAndStrides(t *testing.T) {
	var reads, kept, again atomic.Int64
	grid := walkGrid()
	for _, in := range walkInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			ends := writeEnds(in.rows)
			for s := 1; s <= 3; s++ {
				for off := 0; off < s; off++ {
					fold := testFold()
					k := off
					for n := off; n < len(ends); n += s {
						rows := in.rows[:ends[n]+1]
						grades := gradesTo(in.grades, rows[len(rows)-1].Pos)
						var prev *activityBook
						for twice := 0; twice < 2; twice++ {
							st := grid[k%len(grid)]
							k++
							r := in.readAt(st, rows)
							v, lrows, _ := fold.advance(r, rows)
							before := fold.walk.stats().settles
							got := r.assembledOverGraded(rows, grades, v, lrows).book
							if d := in.checkBook(st, ends[n], r, grades, got); len(d) > 0 {
								t.Fatalf("%s, stride %d offset %d, state %s, read %d at pos %d:\n  %s", in.name, s, off, st.name, twice, rows[len(rows)-1].Pos, strings.Join(d, "\n  "))
							}
							reads.Add(1)
							if prev != nil && fold.walk.stats().rebuilds == 0 {
								ids := map[string]*activityB{}
								for _, ab := range prev.activities().Each() {
									ids[ab.a.ID] = ab
								}
								for _, ab := range got.activities().Each() {
									if ids[ab.a.ID] == ab {
										kept.Add(1)
									}
								}
								again.Add(int64(fold.walk.stats().settles - before))
							}
							prev = got
						}
					}
				}
			}
		})
	}
	t.Cleanup(func() {
		t.Logf("%d reads compared; at a head read again under another state, %d activities served as the same copy, %d settled again", reads.Load(), kept.Load(), again.Load())
	})
}

// What the fold settles again is what changed: from each write's end to
// the next, under each state of the grid, every activity whose served
// content changed (or that is new) is one the fold settled again (a stale
// copy would differ from the reference, which the every-cut test also
// shows); and every one is one the forward read from the earlier cursor
// resends (the resend sets of decision 9, which the state property holds
// as a whole). The test counts how many the fold settles beyond what
// changed, and beyond what the forward read resends.
func TestWalkTheWalkFoldSettlesAgainWhatChanged(t *testing.T) {
	var changed, resettled, resent, beyond atomic.Int64
	for _, in := range walkInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			ends := writeEnds(in.rows)
			for _, st := range stateGrid() {
				fold := testFold()
				var before map[string]string
				var held map[*activityB]bool // the last book's copies
				var cut int64
				var state string
				for _, e := range ends {
					rows := in.rows[:e+1]
					r := in.readAt(st, rows)
					r.print, r.get.Head = r.bookPrint(), rows[e].Pos
					grades := gradesTo(in.grades, rows[e].Pos)
					v, lrows, _ := fold.advance(r, rows)
					refs := fold.walk.stats().refs
					b := r.assembledOverGraded(rows, grades, v, lrows).book
					if fold.walk.stats().refs > refs {
						break // the head's open write: the reference's book, not the fold's
					}
					// settled again: a copy the last book did not hold (the
					// fold hands an activity's held copy on while nothing it
					// reads moved)
					again, copies := map[string]bool{}, map[*activityB]bool{}
					for _, ab := range b.activities().Each() {
						copies[ab] = true
						if !held[ab] {
							again[ab.a.ID] = true
						}
					}
					held = copies
					now := map[string]string{}
					var shown []*activityB
					for _, ab := range b.activities().Each() {
						if b.reaches(ab.a.Actor) {
							shown = append(shown, ab)
							now[ab.a.ID] = jsonOfAny(ab.public())
						}
					}
					st8 := viewState(r.print, grades)
					if before != nil {
						fwd := activityForward(SessionActivityView{}, rows, b, shown, cut, MaxActivityViewLimit, r.seenTo(rows), st8,
							b.overlaidActivities(r, movedSince(state, st8), cut))
						sent := map[string]bool{}
						for _, a := range fwd.Activities {
							sent[a.ID] = true
						}
						for id, text := range now {
							if before[id] == text {
								continue
							}
							changed.Add(1)
							require.True(t, again[id], "%s, state %s, at pos %d: %s changed and was not settled again", in.name, st.name, rows[e].Pos, id)
							require.True(t, sent[id], "%s, state %s, at pos %d: %s changed and the forward read did not resend it", in.name, st.name, rows[e].Pos, id)
						}
						for id := range again {
							resettled.Add(1)
							if !sent[id] {
								beyond.Add(1)
							}
						}
						resent.Add(int64(len(sent)))
					}
					before, cut, state = now, rows[e].Pos, st8
				}
			}
		})
	}
	t.Cleanup(func() {
		t.Logf("%d activities changed from one write's end to the next; the fold settled %d again (%d of them not resent by the forward read), the forward read resent %d",
			changed.Load(), resettled.Load(), beyond.Load(), resent.Load())
	})
}

// Served from the fold alone, the newest page at every write's end of every
// input under every state is the reference's, and what it settled again
// holds every activity that changed since its last read.
func TestWalkServingFromTheWalkFoldIsTheReference(t *testing.T) {
	for _, in := range walkInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, st := range walkGrid() {
				fold := testFold()
				before := map[string]string{}
				for _, e := range writeEnds(in.rows) {
					rows := in.rows[:e+1]
					r := in.readAt(st, rows)
					grades := gradesTo(in.grades, rows[e].Pos)
					v, lrows, _ := fold.advance(r, rows)
					page, again, ok := fold.walk.serve(r, rows, grades, v, lrows, MaxActivityViewLimit)
					if !ok {
						continue // the head's open write: the reference's
					}
					var want []Activity
					in.checkBook(st, e, r, grades, nil) // the reference walked once
					text, _ := references.Load(fmt.Sprintf("%s|%s|%d|%d", in.name, st.name, e, len(grades)))
					require.NoError(t, json.Unmarshal([]byte(strings.SplitN(text.(string), "\n", 2)[0]), &want))
					if d := activityDiff(want[max(len(want)-MaxActivityViewLimit, 0):], page); len(d) > 0 {
						t.Fatalf("%s, state %s, at pos %d:\n  %s", in.name, st.name, rows[e].Pos, strings.Join(d, "\n  "))
					}
					sent := map[string]bool{}
					for _, a := range again {
						sent[a.ID] = true
					}
					if fold.walk.stats().rebuilds == 0 {
						for _, a := range want {
							if text := jsonOfAny(a); before[a.ID] != text {
								require.True(t, sent[a.ID], "%s, state %s, at pos %d: %s changed and was not settled again", in.name, st.name, rows[e].Pos, a.ID)
							}
						}
					}
					before = map[string]string{}
					for _, a := range want {
						before[a.ID] = jsonOfAny(a)
					}
				}
			}
		})
	}
}

// The bound (§6, step 4): one new write at the head of a long ledger,
// folded into the kept walk with its rows, and the newest page and what
// changed served from the fold, allocates for the write and the page, not
// the session: at 10,000 rows within 1.5 times what it does at 1,000, in
// count and in bytes, under a stated figure. The book a whole view read
// makes over the fold is a version of it since step 5's remainder (see
// TestABookAtAMovedHeadAllocatesWhatMovedNotTheSessionsLength).
func TestTheWalkFoldOfANewWriteAllocatesForTheWrite(t *testing.T) {
	const maxAllocs, maxBytes = 1_000, 512 << 10 // measured: 506 allocs and 266 KB at both lengths (2026-11-14)
	const runs = 30
	figures := map[int][2]float64{}
	for _, n := range []int{1_000, 10_000} {
		in := longLedger(t, n)
		h := newWalkHead(in, oneTurnsTurnTail(in), 5, 2*runs+2)
		if h.next() == 0 {
			t.Fatal("a write serves nothing")
		}
		allocs, bytes := measure(h, runs)
		figures[n] = [2]float64{allocs, float64(bytes)}
		t.Logf("rows=%d: %.0f allocs, %d bytes (median) a write, the newest page of %d served", len(in.rows), allocs, bytes, DefaultActivityViewLimit)
		if allocs > maxAllocs {
			t.Errorf("rows=%d: %.0f allocs a write: past %d", n, allocs, maxAllocs)
		}
		if !raceEnabled && bytes > maxBytes {
			t.Errorf("rows=%d: %d bytes a write: past %d", n, bytes, maxBytes)
		}
		if n == 1_000 {
			r := in.opsRead(in.agents, in.stuck, in.now)
			whole := testing.AllocsPerRun(1, func() { r.walkOver(in.rows, nil, nil, nil) })
			t.Logf("rows=%d: the reference's walk, %.0f allocs", n, whole)
			if whole <= maxAllocs {
				t.Errorf("the reference's walk at 1,000 rows allocates %.0f, inside the bound %d: the bound proves nothing", whole, maxAllocs)
			}
		}
	}
	if a, b := figures[1_000][0], figures[10_000][0]; b > 1.5*a {
		t.Errorf("allocs a write: %.0f at 10,000 rows, past 1.5 times the %.0f at 1,000", b, a)
	}
	if a, b := figures[1_000][1], figures[10_000][1]; !raceEnabled && b > 1.5*a {
		t.Errorf("bytes a write: %.0f at 10,000 rows, past 1.5 times the %.0f at 1,000", b, a)
	}
}

// The honest limit: an open activity is settled again at every write that
// grows it, and what that costs is its own size. The same write at the
// head of an open activity of about 10 acts and of about 1,000: the
// allocations grow with the activity (and the test says by how much).
func TestALongOpenActivityCostsItsOwnSize(t *testing.T) {
	const runs = 10
	figures := map[int][2]float64{}
	for _, k := range []int{5, 500} {
		in := openActivity(k + 2*runs + 4)
		h := &walkHead{r: in.opsRead(in.agents, in.stuck, in.now), fold: testFold(), rows: in.rows, at: k * 4, size: 4}
		v, lrows, _ := h.fold.advance(h.r, h.rows[:h.at])
		_, _, ok := h.fold.walk.serve(h.r, h.rows[:h.at], nil, v, lrows, DefaultActivityViewLimit)
		require.True(t, ok)
		b := h.r.walkOver(h.rows[:h.at], nil, nil, nil).book
		require.Len(t, b.activities().Slice(), 1, "one activity, open")
		acts := len(b.activities().At(0).acts)
		allocs, bytes := measure(h, runs)
		figures[k] = [2]float64{allocs, float64(bytes)}
		t.Logf("an open activity of %d acts: %.0f allocs, %d bytes a write", acts, allocs, bytes)
	}
	require.Greater(t, figures[500][0], 10*figures[5][0], "an open activity's settle is its own size")
}

// The generator's sessions at 200 seeds of 40 writes, once
// (ARBOR_FOLD_SEEDS names how many, as for the rows' fold): the walk's fold
// carried row by row under every state of the grid and the lagging read is
// the reference at every cut.
func TestWalkTheWalkFoldOnManyGeneratedSessions(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("ARBOR_FOLD_SEEDS"))
	if n == 0 {
		t.Skip("ARBOR_FOLD_SEEDS=200 runs it")
	}
	var cuts atomic.Int64
	for _, in := range generatedInputs(n, 40) {
		in := in
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, st := range walkGrid() {
				fold := testFold()
				for k := range in.rows {
					rows := in.rows[:k+1]
					r := in.readAt(st, rows)
					v, lrows, _ := fold.advance(r, rows)
					got := r.assembledOver(rows, v, lrows).book
					if d := in.checkBook(st, k, r, nil, got); len(d) > 0 {
						t.Fatalf("%s, state %s, cut at row %d:\n  %s", in.name, st.name, k, strings.Join(d, "\n  "))
					}
					cuts.Add(1)
				}
			}
		})
	}
	t.Cleanup(func() { t.Logf("%d cuts compared", cuts.Load()) })
}

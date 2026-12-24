package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The long ledgers (docs/2026-11-13-design-activity-assembler.md §6, step 2): a
// captured fixture's writes repeated with fresh positions, seqs and
// epochs, so a session of 10,000 or 100,000 rows is made in a few
// milliseconds, the same every time; and the reference's cost on them.

// arborSeq is a model item's own message seq (arbor.seq) in a step's
// entries, which a repeated write moves with its message.
var arborSeq = regexp.MustCompile(`"seq":\s*(\d+)`)

// repeatedLedger is the input with the rows tail picks (whole writes, one
// turn of one actor) repeated after its end until the ledger holds at
// least n rows: each copy's positions fresh and consecutive, its messages'
// seqs (and the consumptions and model items that name them) theirs, its
// step's own position, its epochs past the last copy's, its instants a
// second later. The input's actors stand at the newest epoch, at rest.
func repeatedLedger(in ledgerInput, tail func(domain.LedgerEntry) bool, n int) ledgerInput {
	var turn []domain.LedgerEntry
	lo, hi := int64(-1), int64(0)
	for _, e := range in.rows {
		if tail(e) {
			turn = append(turn, e)
			if e.Step != nil {
				if lo < 0 || e.Step.Epoch < lo {
					lo = e.Step.Epoch
				}
				hi = max(hi, e.Step.Epoch)
			}
		}
	}
	turns := hi - lo + 1
	rows := append(make([]domain.LedgerEntry, 0, n+len(turn)), in.rows...)
	pos := rows[len(rows)-1].Pos
	epoch := lastEpochs(rows)
	var top int64
	for _, e := range epoch {
		top = max(top, e)
	}
	for k := int64(1); len(rows) < n; k++ {
		de := top + (k-1)*turns + 1 - lo
		dt := time.Duration(k) * time.Second
		seqs := map[int64]int64{}
		for _, e := range turn {
			pos++
			if e.Entry == "message" {
				seqs[e.Seq] = pos
			}
			e.Pos = pos
			if s, ok := seqs[e.Seq]; ok {
				e.Seq = s
			}
			if e.Epoch > 0 {
				e.Epoch += de
			}
			e.At = e.At.Add(dt)
			if e.Step != nil {
				st := *e.Step
				st.Epoch += de
				st.Pos = pos
				st.Entries = json.RawMessage(arborSeq.ReplaceAllStringFunc(string(st.Entries), func(m string) string {
					v, _ := strconv.ParseInt(arborSeq.FindStringSubmatch(m)[1], 10, 64)
					if s, ok := seqs[v]; ok {
						v = s
					}
					return `"seq":` + strconv.FormatInt(v, 10)
				}))
				e.Step = &st
			}
			rows = append(rows, e)
		}
	}
	out := in
	out.rows = rows
	out.now = rows[len(rows)-1].At.Add(time.Minute)
	epoch = lastEpochs(rows)
	out.agents = append([]domain.Agent(nil), in.agents...)
	for i := range out.agents {
		out.agents[i].Epoch, out.agents[i].FinalEpoch = epoch[out.agents[i].ID], epoch[out.agents[i].ID]
		out.agents[i].LeaseHolder, out.agents[i].LeaseExpiresAt = "", nil
	}
	return out
}

// longLedger is the one-turn fixture's customer turn (its message, its
// consumption, the model's step, the reply's step and the reply: rows 3
// and 6 to 9) repeated to n rows: one activity of the front's per copy,
// every one but the last closed.
func longLedger(t testing.TB, n int) ledgerInput {
	t.Helper()
	return repeatedLedger(*capturedNamed(t, "one-turn"), oneTurnsTurn, n)
}

func oneTurnsTurn(e domain.LedgerEntry) bool {
	return e.Pos == 3 || e.Pos >= 6
}

// A repeated ledger is a session the reference reads as the fixture's
// turns one after another: one more activity per copy, each with the same
// words as the fixture's (the times aside), ids by the epochs.
func TestARepeatedLedgerIsTheFixturesTurnsInARow(t *testing.T) {
	in := longLedger(t, 1_000)
	r := in.opsRead(in.agents, in.stuck, in.now)
	got := referenceActivities(r, in.rows, nil)
	copies := (len(in.rows) - 9) / 5
	require.Len(t, got, 2+copies, "the boot's, the fixture's turn and one a copy")
	fixture := capturedNamed(t, "one-turn")
	want := referenceActivities(fixture.opsRead(fixture.agents, fixture.stuck, fixture.now), fixture.rows, nil)
	last := want[len(want)-1]
	for _, a := range got[1:] {
		require.Equal(t, len(last.Acts), len(a.Acts))
		for i := range a.Acts {
			require.Equal(t, last.Acts[i].Kind, a.Acts[i].Kind)
			require.Equal(t, last.Acts[i].Lead, a.Acts[i].Lead)
		}
	}
	require.Equal(t, "activity-desk.00000000-0000-4000-8000-000000000002:"+strconv.Itoa(copies+2), got[len(got)-1].ID)
	require.Equal(t, int64(len(in.rows)), in.rows[len(in.rows)-1].Pos)
}

// The reference's cost: the whole assembly from the first row, and a
// view/activity read after one new write at the head (the head moving: the
// book assembled again), at 10,000 and 100,000 rows.
func BenchmarkTheActivityReference(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		in := longLedger(b, n)
		r := in.opsRead(in.agents, in.stuck, in.now)
		b.Run(fmt.Sprintf("rows=%d/from-scratch", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				r.assemble(in.rows, nil)
			}
		})
		b.Run(fmt.Sprintf("rows=%d/head-moving", n), func(b *testing.B) {
			grown := repeatedLedger(in, func(e domain.LedgerEntry) bool { return e.Pos > in.rows[len(in.rows)-5].Pos-1 }, len(in.rows)+5*(b.N+1))
			x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
			node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
			books := NewActivityBooks(0)
			books.Floor = BookFloor{} // the assembly's own cost, no floor
			u := node.views(books)
			u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
			ctx := context.Background()
			c := booksOps(in.s)
			if _, err := u.Activity(ctx, c, ActivityViewQuery{}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				node.mu.Lock()
				x.rows = grown.rows[:len(in.rows)+5*(i+1)]
				node.mu.Unlock()
				b.StartTimer()
				if _, err := u.Activity(ctx, c, ActivityViewQuery{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// heapInUse is the heap's live bytes after two forced collections.
func heapInUse() uint64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// The retained size of a book: the live heap a kept book holds (its rows,
// the book over them and the folds it is folded on from: the Ledger's rows
// and the walk's state, as ledgerBook keeps them, keptBook)
// at 10,000 rows and, outside -short, 100,000, not under the race
// detector. It only logs: whether the
// books are bounded by bytes waits on the figure (decision 8).
func TestTheRetainedSizeOfABook(t *testing.T) {
	if raceEnabled {
		t.Skip("a figure to log, and the race detector's own work slows it")
	}
	sizes := []int{10_000}
	if !testing.Short() {
		sizes = append(sizes, 100_000)
	}
	for _, n := range sizes {
		base := heapInUse()
		in := longLedger(t, n)
		withRows := heapInUse()
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		withBook := heapInUse()
		runtime.KeepAlive(e)
		runtime.KeepAlive(in)
		mb := func(a, b uint64) float64 { return float64(int64(b)-int64(a)) / 1e6 }
		t.Logf("rows=%d: the rows %.1f MB, the assembled book %.1f MB beside them, %.1f MB in all (%.0f bytes a row)", n,
			mb(base, withRows), mb(withRows, withBook), mb(base, withBook), float64(int64(withBook)-int64(base))/float64(len(in.rows)))
	}
}

// The estimate a book is kept by (bookBytes, decision 8) beside the live
// heap the book holds (as TestTheRetainedSizeOfABook measures it): the long
// ledger at 10,000 rows and, outside -short, 100,000, and every captured
// fixture (its rows copied and assembled 200 times, so the heap's noise is
// small beside them). It only logs both and their ratio: the heap a
// collector reports is no figure to assert on.
func TestTheBookEstimate(t *testing.T) {
	if raceEnabled {
		t.Skip("a figure to log, and the race detector's own work slows it")
	}
	sizes := []int{10_000}
	if !testing.Short() {
		sizes = append(sizes, 100_000)
	}
	for _, n := range sizes {
		base := heapInUse()
		in := longLedger(t, n)
		r := in.opsRead(in.agents, in.stuck, in.now)
		e := keptBook(r, in.rows)
		kept := int64(heapInUse()) - int64(base)
		runtime.KeepAlive(e)
		est := foldedEstimate(in, e)
		t.Logf("long rows=%d: kept %.1f MB, estimated %.1f MB (%.2f of kept)", len(in.rows), float64(kept)/1e6, float64(est)/1e6, float64(est)/float64(kept))
		// the guard's book: the reference's walk over the Ledger's rows' fold
		base = heapInUse()
		g := keptReferenceBook(r, in.rows)
		kept = int64(heapInUse()) - int64(base)
		runtime.KeepAlive(g)
		est = guardedEstimate(in, g)
		t.Logf("long rows=%d, the guard's book: kept %.1f MB, estimated %.1f MB (%.2f of kept)", len(in.rows), float64(kept)/1e6, float64(est)/1e6, float64(est)/float64(kept))
		gradedEstimate(t, in, r)
	}
	const copies = 200
	for _, in := range capturedInputs(t) {
		raw, err := json.Marshal(in.rows)
		require.NoError(t, err)
		r := in.opsRead(in.agents, in.stuck, in.now)
		base := heapInUse()
		held := make([]*bookEntry, copies)
		for i := range held {
			var rows []domain.LedgerEntry
			require.NoError(t, json.Unmarshal(raw, &rows))
			held[i] = keptBook(r, rows)
		}
		kept := (int64(heapInUse()) - int64(base)) / copies
		runtime.KeepAlive(held)
		est := foldedEstimate(in, held[0])
		t.Logf("%-20s rows=%4d: kept %7d bytes, estimated %7d (%.2f of kept)", in.name, len(in.rows), kept, est, float64(est)/float64(kept))
	}
}

// gradedEstimate logs, for the long ledger in: what the book keeps so that
// grades are placed over it from the book alone (bookJudge: the walk's step
// rows to the head, its actors' facts), a ledger row's share; and, for ten
// and a thousand grades (each one step of a turn of its own), what the
// graded book cached on it keeps beside the book (the swapped list and the
// judged copies), against its estimate (gradedBytesOf), and the whole
// entry's estimate with it against the whole kept.
func gradedEstimate(t *testing.T, in ledgerInput, r sessionRead) {
	t.Helper()
	base := heapInUse()
	e := keptBook(r, in.rows)
	kept := int64(heapInUse()) - int64(base)
	b := e.book
	v, th := 0.8, 0.7
	for _, g := range []int{10, 1_000} {
		var grades []LedgerGrade
		seen := map[int64]bool{}
		for _, x := range in.rows {
			if x.Entry == domain.EntryStep && x.Step != nil && !seen[x.Step.Epoch] && len(grades) < g {
				seen[x.Step.Epoch] = true
				grades = append(grades, LedgerGrade{Eval: "e", Version: 1, Actors: []string{x.Step.AgentID}, FromPos: x.Pos, ToPos: x.Pos,
					Value: &v, Threshold: &th, ID: fmt.Sprintf("g-%d", x.Pos), At: in.now})
			}
		}
		b.graded = &gradedCache{}
		before := heapInUse()
		gb, _ := b.withGrades(grades)
		held := int64(heapInUse()) - int64(before)
		runtime.KeepAlive(gb)
		est := b.graded.bytes
		whole, wholeEst := kept+held, foldedEstimate(in, e)+est
		t.Logf("long rows=%d, %d grades: the graded book keeps %.2f MB beside the book, estimated %.2f MB (%.2f of kept); the entry with it %.1f MB, estimated %.1f MB (%.2f of kept)",
			len(in.rows), len(grades), float64(held)/1e6, float64(est)/1e6, float64(est)/float64(held), float64(whole)/1e6, float64(wholeEst)/1e6, float64(wholeEst)/float64(whole))
	}
	b.graded = &gradedCache{}
	before := heapInUse()
	for _, c := range b.activities().Each() {
		c.waiting = nil
	}
	freed := int64(before) - int64(heapInUse())
	t.Logf("long rows=%d: the copies' waiting turns %.2f MB, %.0f bytes an activity", len(in.rows), float64(freed)/1e6, float64(freed)/float64(b.activities().Len()))
	nsteps, nacts := len(b.judge.steps), b.activities().Len()
	before = heapInUse()
	b.judge.steps, b.judge.facts, e.fold.walk.steps = nil, nil, nil
	freed = int64(before) - int64(heapInUse())
	t.Logf("long rows=%d: the placement's capture %.2f MB, %.0f bytes a row (%d step rows, %d activities)", len(in.rows), float64(freed)/1e6,
		float64(freed)/float64(len(in.rows)), nsteps, nacts)
	runtime.KeepAlive(e)
}

// keptReferenceBook is the entry ledgerBook keeps for rows under its guard:
// the rows, the reference's book over the Ledger's rows' fold, and that
// fold, with no walk's state.
func keptReferenceBook(r sessionRead, rows []domain.LedgerEntry) *bookEntry {
	fold := newLedgerFold()
	v, lrows, _ := fold.advance(r, rows)
	return &bookEntry{rows: rows, book: r.walkOver(rows, nil, v, lrows).book, fold: fold}
}

// keptBook is the entry ledgerBook keeps for rows: the rows, the book, and
// the fold (the Ledger's rows and the walk's state) the next is folded on
// from.
func keptBook(r sessionRead, rows []domain.LedgerEntry) *bookEntry {
	fold := testFold()
	v, lrows, _ := fold.advance(r, rows)
	return &bookEntry{rows: rows, book: r.assembledOver(rows, v, lrows).book, fold: fold}
}

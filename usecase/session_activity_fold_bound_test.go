//go:build integration

package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The walk's fold served from itself (walkFold.serve: the newest page and
// what it settled again, no book made), its bound at a moving head, the
// honest limit of a long open activity, and the views end to end.

// walkHead is a fold kept at the head of a long ledger a write at a time
// grows past: next folds the next write and serves the newest page and
// what changed, from the fold.
type walkHead struct {
	r    sessionRead
	fold *ledgerFold
	rows []domain.LedgerEntry
	at   int
	size int // the rows of one write
}

func newWalkHead(in ledgerInput, tail func(domain.LedgerEntry) bool, size, writes int) *walkHead {
	grown := repeatedLedger(in, tail, len(in.rows)+size*(writes+1))
	h := &walkHead{r: in.opsRead(in.agents, in.stuck, in.now), fold: testFold(), rows: grown.rows, at: len(in.rows), size: size}
	v, lrows, _ := h.fold.advance(h.r, h.rows[:h.at])
	if _, _, ok := h.fold.walk.serve(h.r, h.rows[:h.at], nil, v, lrows, DefaultActivityViewLimit); !ok {
		panic("the long ledger's head is not a write's end")
	}
	return h
}

func (h *walkHead) next() int {
	h.at += h.size
	v, lrows, _ := h.fold.advance(h.r, h.rows[:h.at])
	page, again, ok := h.fold.walk.serve(h.r, h.rows[:h.at], nil, v, lrows, DefaultActivityViewLimit)
	if !ok {
		panic("the fold did not serve the head")
	}
	return len(page) + len(again)
}

// measure is a head's allocations and bytes (a run's median) a write.
func measure(h *walkHead, runs int) (float64, uint64) {
	allocs := testing.AllocsPerRun(runs, func() { h.next() })
	var each []uint64
	for i := 0; i < runs; i++ {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		h.next()
		runtime.ReadMemStats(&b)
		each = append(each, b.TotalAlloc-a.TotalAlloc)
	}
	slices.Sort(each)
	return allocs, each[len(each)/2]
}

// oneTurnsTurnTail is the long ledger's repeated turn: its last five rows.
func oneTurnsTurnTail(in ledgerInput) func(domain.LedgerEntry) bool {
	from := in.rows[len(in.rows)-5].Pos
	return func(e domain.LedgerEntry) bool { return e.Pos >= from }
}

// openActivity is a session whose front holds a call no one answers and
// takes k more turns while it waits (four rows each): one activity, open,
// of about 3k acts.
func openActivity(k int) ledgerInput {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	var rows []domain.LedgerEntry
	pos := int64(0)
	add := func(e domain.LedgerEntry) {
		pos++
		e.Pos, e.At = pos, t0.Add(time.Duration(pos)*time.Second)
		if e.Entry == "message" {
			e.Seq = pos
		}
		rows = append(rows, e)
	}
	end := func() { rows[len(rows)-1].ForkPoint = true }
	p1 := &domain.Speaker{Participant: "p1", Role: "customer"}
	turn := func(epoch int64, text string, entries json.RawMessage) {
		add(domain.LedgerEntry{Entry: "message", Kind: "user_msg", ToAgent: "front-1", Payload: json.RawMessage(`{"text":"` + text + `"}`), Speaker: p1})
		end()
		seq := pos
		add(domain.LedgerEntry{Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: seq, Payload: json.RawMessage(`{"text":"` + text + `"}`), Speaker: p1})
		add(domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: "front-1", Step: &domain.TurnStep{AgentID: "front-1", Epoch: epoch, Step: 1, Final: true, Entries: entries,
			Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: json.RawMessage(`{"call_id":"wait-` + text + `","tool":"lookup","reason":"client"}`)}}}})
		add(domain.LedgerEntry{Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"waiting on ` + text + `"}`)})
		end()
	}
	call := func(id string) json.RawMessage {
		raw, _ := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCall, CallID: "wait-" + id, Name: "lookup", Arguments: `{}`}})
		return raw
	}
	for i := 1; i <= k+1; i++ {
		turn(int64(i), fmt.Sprintf("t%d", i), call(fmt.Sprintf("t%d", i)))
	}
	agents[0].Epoch, agents[0].FinalEpoch = int64(k+1), int64(k+1)
	return ledgerInput{name: fmt.Sprintf("open-%d", k), s: s, agents: agents, now: rows[len(rows)-1].At.Add(time.Minute), rows: rows}
}

// The views at a moving head, end to end through the books: one write at
// the head, then view/ledger or view/activity read forward from the head
// before it, at 10,000 and 100,000 rows, with the walk folded and (before)
// the walk from the first row; under a 1 GB budget, which keeps the
// 100,000-row book either way, and under the node's own 256 MB
// (DefaultBooksBudget), past which the 100,000-row book would be with the
// walk's state kept (about 3.5 KB a row): the books' guard assembles it by
// the reference's walk over the Ledger's rows' fold and keeps it by that
// book's estimate (guarded/read 1.0), the cost before step 4.
func BenchmarkTheViewsHeadMoving(b *testing.B) {
	budgets := map[string]int64{"1GB": 1 << 30, "256MB": DefaultBooksBudget}
	for _, n := range []int{10_000, 100_000} {
		in := longLedger(b, n)
		for _, view := range []string{"ledger", "activity"} {
			for _, walk := range []string{"reference", "fold"} {
				for _, budget := range []string{"1GB", "256MB"} {
					b.Run(fmt.Sprintf("rows=%d/%s/%s/budget=%s", n, view, walk, budget), func(b *testing.B) {
						grown := repeatedLedger(in, oneTurnsTurnTail(in), len(in.rows)+5*(b.N+1))
						x := &booksSession{s: in.s, agents: in.agents, rows: in.rows}
						node := &booksNode{sessions: map[string]*booksSession{in.s.ID: x}}
						books := NewActivityBooks(budgets[budget])
						books.Floor = BookFloor{}
						if walk == "reference" {
							books.walk = func(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) *activityBook {
								return r.walkOver(rows, nil, v, lrows).book
							}
						}
						u := node.views(books)
						u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
						ctx := context.Background()
						c := booksOps(in.s)
						read := func(after *int64) error {
							if view == "ledger" {
								_, err := u.Ledger(ctx, c, LedgerViewQuery{After: after})
								return err
							}
							_, err := u.Activity(ctx, c, ActivityViewQuery{After: after})
							return err
						}
						if err := read(nil); err != nil {
							b.Fatal(err)
						}
						b.ReportAllocs()
						b.ResetTimer()
						for i := 0; i < b.N; i++ {
							b.StopTimer()
							node.mu.Lock()
							after := x.rows[len(x.rows)-1].Pos
							x.rows = grown.rows[:len(in.rows)+5*(i+1)]
							node.mu.Unlock()
							b.StartTimer()
							if err := read(&after); err != nil {
								b.Fatal(err)
							}
						}
						b.StopTimer()
						if f := books.Reflect(); f.Oversized > 0 {
							b.ReportMetric(float64(f.Oversized)/float64(b.N+1), "oversized/read")
						}
						if f := books.Reflect(); f.Reference.Oversized > 0 {
							b.ReportMetric(float64(f.Reference.Oversized)/float64(b.N+1), "guarded/read")
						}
					})
				}
			}
		}
	}
}

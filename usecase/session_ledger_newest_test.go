package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The newest page's cost on a warm book at an unchanged head: the page the
// console opens (no after, no before_step), over sessions of 10,000 and
// 100,000 ledger rows. The books' budget is raised so that the longer
// session's book is kept (past about 75,000 rows of this kind the default
// budget holds none: oversized, assembled by the reference on every read).
func BenchmarkTheNewestPageOfTheLedger(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("rows=%d", n), func(b *testing.B) {
			node, s := turnsNode(n)
			books := NewActivityBooks(4 << 30)
			books.Floor = BookFloor{}
			u := node.views(books)
			u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
			ctx := context.Background()
			if v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{}); err != nil || v.Served.By != ServedByFold {
				b.Fatalf("%v: the book is not kept (%+v)", err, v.Served)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// ledgerWholeLedgerReference is view/ledger's page as it was cut before the
// newest page was cut from the end of the ledger in hand: the steps counted
// over the whole ledger (countSteps), the page found by stepPage reading the
// ledger from its start, the speakers of the consumed messages found in a
// map of every message of the session. Kept as the reference the served
// page is held to, for every query.
func (u SessionViews) ledgerWholeLedgerReference(ctx context.Context, c domain.Caller, q LedgerViewQuery) (SessionLedgerView, error) {
	if q.Limit == 0 {
		q.Limit = DefaultLedgerViewLimit
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionLedgerView{}, err
	}
	all, book, r, err := u.ledgerBook(ctx, c, r, true, atLeastOf(q.AtLeast), nil)
	if err != nil {
		return SessionLedgerView{}, err
	}
	if q.AroundStep != nil {
		n, total := *q.AroundStep, countSteps(all)
		if n < 1 || n > total {
			return SessionLedgerView{}, domain.NotFound("step", strconv.FormatInt(n, 10))
		}
		q.BeforeStep = max(n+int64(q.Limit/2)+1, int64(q.Limit)+1)
		if q.BeforeStep > total {
			q.BeforeStep = 0
		}
	}
	pg, err := u.inMemory(all).stepPage(ctx, c, q.BeforeStep, q.Limit)
	if err != nil {
		return SessionLedgerView{}, err
	}
	rows := pg.rows
	out := SessionLedgerView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)},
		Rows: []LedgerRow{}, Turns: []LedgerTurn{}, Grades: []LedgerGrade{}}
	steps := numberSteps(rows, pg.last)
	out.Rows = r.ledgerRows(rows, steps)
	book.linkRows(out.Rows)
	refFillSpeakers(out.Rows, all, r.get.Session.Participants)
	out.Turns = book.turnsOf(out.Rows, r.byID, nil)
	out.Actors = r.lanes(rows, steps)
	out.Next = pg.next()
	if out.Grades, err = u.ledgerGrades(ctx, r, rows, steps); err != nil {
		return SessionLedgerView{}, err
	}
	state := viewState(r.print, out.Grades)
	switch {
	case pg.last == countSteps(all):
		out.Newer = &LedgerNewer{After: r.seenTo(all), State: state}
	case len(rows) > 0:
		out.Newer = &LedgerNewer{After: rows[len(rows)-1].Pos, State: state, More: true}
	}
	out.Served = book.served
	return out, nil
}

func refFillSpeakers(rows []LedgerRow, all []domain.LedgerEntry, people []domain.Participant) {
	var speakers map[int64]*domain.Speaker
	for i := range rows {
		for j, c := range rows[i].Consumed {
			if c.Speaker != nil {
				continue
			}
			if speakers == nil {
				speakers = map[int64]*domain.Speaker{}
				for _, e := range all {
					if e.Entry == "message" && e.Speaker != nil {
						speakers[e.Pos] = e.Speaker
					}
				}
			}
			rows[i].Consumed[j].Speaker = speakerOf(speakers[c.Seq], people)
		}
	}
}

// Every query of view/ledger serves what the reference serves, byte for
// byte: the newest page, every before_step (the cured newest page among
// them: one past the last step), every around_step, at limits that cut
// inside a write and past the session, on generated sessions, from the books
// and without them.
func TestTheNewestPageEqualsTheReference(t *testing.T) {
	ctx := context.Background()
	var newest atomic.Int64
	check := func(t *testing.T, u SessionViews, c domain.Caller, q LedgerViewQuery, what string) {
		t.Helper()
		got, gerr := u.Ledger(ctx, c, q)
		want, werr := u.ledgerWholeLedgerReference(ctx, c, q)
		require.Equal(t, werr == nil, gerr == nil, what)
		if gerr != nil {
			require.Equal(t, werr.Error(), gerr.Error(), what)
			return
		}
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(want)
		if string(gb) != string(wb) {
			require.JSONEq(t, string(wb), string(gb), what)
		}
		if got.Newer != nil && !got.Newer.More {
			newest.Add(1)
		}
	}
	t.Run("sessions", func(t *testing.T) {
		for seed := int64(1); seed <= 8; seed++ {
			t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
				t.Parallel()
				s, agents, rows := genLedger(seed, 25)
				node := &booksNode{sessions: map[string]*booksSession{s.ID: {s: s, agents: agents, rows: rows}}}
				cases := []*ActivityBooks{NewActivityBooks(0)}
				if seed <= 2 {
					cases = append(cases, nil) // no books: an assembly a read
				}
				c := booksOps(s)
				for _, books := range cases {
					u := node.views(books)
					u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
					total := countSteps(rows)
					for _, limit := range []int{0, 1, 2, 3, 5, 7, 1000} {
						what := func(q string) string {
							return fmt.Sprintf("seed %d, %s, limit %d, books %v", seed, q, limit, books != nil)
						}
						check(t, u, c, LedgerViewQuery{Limit: limit}, what("newest"))
						for before := int64(1); before <= total+2; before++ {
							check(t, u, c, LedgerViewQuery{Limit: limit, BeforeStep: before}, what(fmt.Sprintf("before %d", before)))
						}
						for around := int64(0); around <= total+1; around++ {
							a := around
							check(t, u, c, LedgerViewQuery{Limit: limit, AroundStep: &a}, what(fmt.Sprintf("around %d", around)))
						}
					}
				}
			})
		}
	})
	t.Run("a session of one write per step, and the head's rows past the last write", func(t *testing.T) {
		node, s := turnsNode(500)
		x := node.sessions[s.ID]
		x.rows = x.rows[:len(x.rows)-2] // the last turn's write ends before its fork point
		u := node.views(NewActivityBooks(0))
		for _, limit := range []int{1, 4, 40, 99, 100, 101, 1000} {
			check(t, u, booksOps(s), LedgerViewQuery{Limit: limit}, fmt.Sprintf("limit %d", limit))
		}
	})
	t.Run("a session with no step", func(t *testing.T) {
		node := &booksNode{}
		s := node.add("eu.s1")
		node.sessions[s.ID].rows = node.sessions[s.ID].rows[:0]
		u := node.views(NewActivityBooks(0))
		for _, q := range []LedgerViewQuery{{}, {BeforeStep: 1}, {BeforeStep: 2}} {
			check(t, u, booksOps(s), q, fmt.Sprintf("%+v", q))
		}
	})
	require.Greater(t, newest.Load(), int64(100), "the newest page is read often")
}

// The bound: the newest page of a kept book allocates the same at 10,000
// and at 100,000 rows (the page's rows and nothing of the session's), under
// a figure the whole-ledger pass breaks: the page as it was cut is measured
// at 100,000 rows and must exceed twice it, so a read that went back to scan the
// session would fail at either length. Under the race detector the figures
// move, so only the lengths are compared there (raceEnabled).
func TestTheNewestPageAllocatesForItsPageAlone(t *testing.T) {
	ctx := context.Background()
	got := map[int]float64{}
	for _, n := range []int{10_000, 100_000} {
		node, s := turnsNode(n)
		books := NewActivityBooks(4 << 30)
		u := node.views(books)
		u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
		read := func() {
			v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
			if err != nil || len(v.Rows) != 200 || v.Served.By != ServedByFold {
				t.Fatalf("%v: %d rows, served %+v", err, len(v.Rows), v.Served)
			}
		}
		read()
		got[n] = testing.AllocsPerRun(3, read)
		t.Logf("rows=%d: %.0f allocs a read", n, got[n])
		if n == 100_000 {
			ref := testing.AllocsPerRun(1, func() {
				if _, err := u.ledgerWholeLedgerReference(ctx, booksOps(s), LedgerViewQuery{}); err != nil {
					t.Fatal(err)
				}
			})
			t.Logf("rows=%d: the whole-ledger reference, %.0f allocs", n, ref)
			if ref < got[n]*2 {
				t.Errorf("the reference allocates %.0f, the page %.0f: the bound proves nothing", ref, got[n])
			}
		}
	}
	if d := got[100_000] - got[10_000]; d > got[10_000]*0.05 || d < -got[10_000]*0.05 {
		t.Errorf("a page at 100,000 rows allocates %.0f, at 10,000 %.0f: it grows with the session", got[100_000], got[10_000])
	}
}

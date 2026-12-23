package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// turnsNode is a books node over a synthetic session of n ledger rows:
// the activity fixture's front taking turns of five rows (a customer's
// message, its consumption, a step that calls a tool (a call id of its
// own) and records its result, its reply, and a participant's join).
func turnsNode(n int) (*booksNode, domain.Session) {
	s, agents, _ := activityFixture()
	at := s.CreatedAt
	var rows []domain.LedgerEntry
	for pos := int64(1); len(rows) < n; pos += 5 {
		turn := (pos-1)/5 + 1
		id := fmt.Sprintf("k%d", turn)
		items, _ := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCall, CallID: id, Name: "lookup"}, {Type: domain.ItemFunctionCallResult, CallID: id, Name: "lookup"}, domain.AssistantText("done")})
		rows = append(rows,
			domain.LedgerEntry{Pos: pos, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: pos, Payload: json.RawMessage(`{"text":"again"}`), At: at, ForkPoint: true},
			domain.LedgerEntry{Pos: pos + 1, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: pos, Payload: json.RawMessage(`{"text":"again"}`), At: at},
			domain.LedgerEntry{Pos: pos + 2, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: turn, Step: 1, Final: true, Entries: items}},
			domain.LedgerEntry{Pos: pos + 3, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"done"}`), At: at},
			domain.LedgerEntry{Pos: pos + 4, Entry: domain.EntryEvent, Kind: domain.LedgerEventParticipantJoined, At: at, ForkPoint: true})
	}
	agents[0].Epoch = rows[len(rows)-1].Pos/5 + 1
	return &booksNode{sessions: map[string]*booksSession{s.ID: {s: s, agents: agents, rows: rows}}}, s
}

// A forward read's cost. moving: the head moved since the book was
// assembled (one new row a read: what a followed page meets, the book
// assembled again); still: at an unchanged head on a warm book.
func BenchmarkAForwardReadOfTheLedger(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		for _, moving := range []bool{true, false} {
			name := fmt.Sprintf("rows=%d/still", n)
			if moving {
				name = fmt.Sprintf("rows=%d/moving", n)
			}
			b.Run(name, func(b *testing.B) {
				node, s := turnsNode(n)
				books := NewActivityBooks(0)
				books.Floor = BookFloor{} // the assembly's own cost, no floor
				u := node.views(books)
				u.LedgerCap = 1 << 30 // the kept book is measured here, not the cold read's cap (S3b)
				ctx := context.Background()
				first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
				if err != nil {
					b.Fatal(err)
				}
				head := first.Newer.After
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if moving {
						b.StopTimer()
						x := node.sessions[s.ID]
						last := x.rows[len(x.rows)-1]
						x.rows = append(x.rows, domain.LedgerEntry{Pos: last.Pos + 1, Entry: domain.EntryEvent, Kind: domain.LedgerEventParticipantJoined, At: last.At, ForkPoint: true})
						b.StartTimer()
					}
					if _, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &head}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// The bound: a forward read of the last three turns at the head of a warm
// book allocates the same at 1,000 rows as at 10,000 (an order of
// magnitude apart; the benchmark keeps 10,000 and 100,000), under a figure
// a pass over the whole session breaks already at the shorter: the pass
// the read made before it took its rows from the book is measured beside
// it, at 1,000 rows, and must exceed the bound, so a read that went back
// to one would fail at either length. Under the race detector only the
// count is held (raceEnabled): its own allocations move the bytes.
func TestAForwardReadAllocatesForWhatIsNew(t *testing.T) {
	const maxBytes, maxAllocs = 128 << 10, 1_000 // measured: 272 to 276 allocations, 36,400 bytes at both lengths (about 395 and 86,000 to 101,000 under -race); a whole pass at 1,000 rows, 23,285
	for _, n := range []int{1_000, 10_000} {
		node, s := turnsNode(n)
		u := node.views(NewActivityBooks(0))
		ctx := context.Background()
		first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		if err != nil {
			t.Fatal(err)
		}
		after := first.Newer.After - 15
		read := func() {
			v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &after})
			if err != nil || len(v.Rows) != 3 {
				t.Fatalf("%v %d", err, len(v.Rows))
			}
		}
		read()
		allocs := testing.AllocsPerRun(5, read)
		const reads = 5
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		for i := 0; i < reads; i++ {
			read()
		}
		runtime.ReadMemStats(&b)
		bytes := (b.TotalAlloc - a.TotalAlloc) / reads
		t.Logf("rows=%d: %.0f allocs, %d bytes a read", n, allocs, bytes)
		if allocs > maxAllocs {
			t.Errorf("rows=%d: %.0f allocs a read: past %d", n, allocs, maxAllocs)
		}
		// the race detector's own allocations put a read's bytes near the
		// bound; only the count is held under it
		if !raceEnabled && bytes > maxBytes {
			t.Errorf("rows=%d: %d bytes a read: past %d", n, bytes, maxBytes)
		}
		if n == 1_000 {
			r, err := u.journal(ctx, booksOps(s))
			if err != nil {
				t.Fatal(err)
			}
			all := node.sessions[s.ID].rows
			pass := testing.AllocsPerRun(1, func() { r.ledgerRows(all, numberSteps(all, countSteps(all))) })
			t.Logf("rows=%d: a pass over the whole session, %.0f allocs", n, pass)
			if pass <= maxAllocs {
				t.Errorf("rows=%d: a whole pass allocates %.0f, inside the bound %d: the bound proves nothing", n, pass, maxAllocs)
			}
		}
	}
}

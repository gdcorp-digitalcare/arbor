package usecase

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The Ledger's rows as a fold (docs/2026-11-13-design-activity-assembler.md step 3) on
// the every-prefix harness: the fold, carried write by write as a kept
// book's is, against the reference (ledgerRows over the rows from the first)
// at every cut of every input under every state of the grid: the rows as
// served, field for field, and the index the forward reads pick rows by.

// referenceRows is the reference's rows over the whole of rows.
func referenceRows(r sessionRead, rows []domain.LedgerEntry) []LedgerRow {
	return r.ledgerRows(rows, numberSteps(rows, countSteps(rows)))
}

// servedRows is every row of a fold's book as served.
func servedRows(v *foldView, rows []LedgerRow) []LedgerRow {
	out := make([]LedgerRow, len(rows))
	for i := range rows {
		out[i] = v.served(rows, i)
	}
	return out
}

// rowsDiff is a small, readable diff of two lists of rows (each field by
// its path, at most ten), nil when their JSON is the same.
func rowsDiff(want, got []LedgerRow) []string {
	wb, _ := json.Marshal(want)
	gb, _ := json.Marshal(got)
	if string(wb) == string(gb) {
		return nil
	}
	var w, g any
	_ = json.Unmarshal(wb, &w)
	_ = json.Unmarshal(gb, &g)
	var out []string
	jsonDiff("rows", w, g, &out)
	if len(out) == 0 {
		out = []string{"(the JSON differs)"}
	}
	return out
}

// indexDiff is where the fold's index of a book differs from the
// reference's over its rows: the rows naming each call, each actor's marked
// rows, the unresolved and the parked rows (as sets).
func indexDiff(want []LedgerRow, v *foldView, rows []LedgerRow) []string {
	ref := &activityBook{}
	ref.index(want)
	got := &activityBook{rows: rows, fold: v}
	v.index(got)
	set := func(is []int) string {
		m := map[int]bool{}
		for _, i := range is {
			m[i] = true
		}
		return fmt.Sprint(pickedIndexes(m))
	}
	var out []string
	cmp := func(what string, w, g []int) {
		if set(w) != set(g) {
			out = append(out, fmt.Sprintf("%s: want %s, got %s", what, set(w), set(g)))
		}
	}
	calls, agents := map[string]bool{}, map[string]bool{}
	for _, row := range want {
		agents[row.Agent] = true
		for _, c := range row.Calls {
			calls[c.CallID] = true
		}
		for _, m := range row.Marks {
			calls[m.CallID] = true
		}
	}
	for c := range calls {
		cmp("rows naming "+c, ref.byCall[c], got.callRows(c))
	}
	for a := range agents {
		cmp("marked rows of "+a, ref.marked[a], got.markedRows(a))
	}
	cmp("unresolved", ref.unresolved, got.unresolved)
	cmp("parked", ref.parked, got.parked)
	return out
}

// cutDiff is the fold's difference from the reference at one cut: its
// rows as served and its index.
func cutDiff(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) []string {
	want := referenceRows(r, rows)
	if d := rowsDiff(want, servedRows(v, lrows)); len(d) > 0 {
		return d
	}
	return indexDiff(want, v, lrows)
}

// foldInputs is the harness's inputs and the built ledgers.
func foldInputs(t testing.TB) []*ledgerInput {
	return append(harnessInputs(t), builtFoldLedgers()...)
}

// The fold carried cut by cut from the first row, as a kept book's is from
// the one before (every row a cut: the write ends, and inside every write
// the head's open write the book holds as a layer), is the reference at
// every cut of every input under every state of the grid; and on the built
// ledgers the walk over its rows is the walk over the reference's at every
// cut (TestWalkEveryPrefix holds it at the harness's).
func TestWalkTheFoldIsTheLedgerRowsAtEveryCut(t *testing.T) {
	var cuts atomic.Int64
	for _, in := range foldInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, st := range stateGrid() {
				fold := testFold()
				for k := range in.rows {
					rows := in.rows[:k+1]
					agents, stuck := st.make(*in, rows)
					r := in.opsRead(agents, stuck, in.now)
					v, lrows, _ := fold.advance(r, rows)
					if d := cutDiff(r, rows, v, lrows); len(d) > 0 {
						t.Fatalf("%s, state %s, cut at row %d (pos %d), the head's write ended %v:\n  %s", in.name, st.name, k, rows[k].Pos, rows[k].ForkPoint, strings.Join(d, "\n  "))
					}
					cuts.Add(1)
					// and, on the built ledgers (the harness's inputs are
					// TestWalkEveryPrefix's), the walk over them the reference's
					if !strings.HasPrefix(in.name, "built-") {
						continue
					}
					if d := activityDiff(referenceActivities(r, rows, nil), shownActivities(r.assembledOver(rows, v, lrows).book)); len(d) > 0 {
						t.Fatalf("%s, state %s, cut at row %d: the activities differ:\n  %s", in.name, st.name, k, strings.Join(d, "\n  "))
					}
				}
			}
		})
	}
	t.Cleanup(func() { t.Logf("%d cuts compared", cuts.Load()) })
}

// A book from any write's end, its rows folded from the first row under
// that cut's state, folded on to a later cut under the later cut's state, is
// the reference there: every write end a starting point, to the next
// write's end and to the last row (the head's open write, where there is
// one), under the states the overlay reads.
func TestWalkTheFoldFromAnyStartIsTheReference(t *testing.T) {
	var pairs atomic.Int64
	for _, in := range foldInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			ends := writeEnds(in.rows)
			for _, st := range stateGrid() {
				if st.name != "captured" && st.name != "held" && st.name != "parked" {
					continue // the overlay's states; every state is TestWalkTheFoldIsTheLedgerRowsAtEveryCut's
				}
				read := func(rows []domain.LedgerEntry) sessionRead {
					agents, stuck := st.make(*in, rows)
					return in.opsRead(agents, stuck, in.now)
				}
				for n, i := range ends {
					targets := map[int]bool{len(in.rows) - 1: true}
					if n+1 < len(ends) {
						targets[ends[n+1]] = true
					}
					for j := range targets {
						if j <= i {
							continue
						}
						fold := testFold()
						fold.advance(read(in.rows[:i+1]), in.rows[:i+1])
						rows := in.rows[:j+1]
						r := read(rows)
						v, lrows, folded := fold.advance(r, rows)
						require.Equal(t, j-i, folded, "a book at a write's end folds only the rows past it")
						if d := cutDiff(r, rows, v, lrows); len(d) > 0 {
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

// An older book keeps its rows when the fold it shares moves on: its rows
// served after a later book's fold are what they were served before it.
func TestWalkAnOlderBookKeepsItsRowsAsTheFoldMovesOn(t *testing.T) {
	for _, in := range foldInputs(t) {
		r := in.opsRead(in.agents, in.stuck, in.now)
		fold := testFold()
		type book struct {
			v     *foldView
			rows  []LedgerRow
			given string
		}
		var books []book
		for _, k := range writeEnds(in.rows) {
			v, lrows, _ := fold.advance(r, in.rows[:k+1])
			books = append(books, book{v, lrows, jsonOf(t, servedRows(v, lrows))})
		}
		for n, b := range books {
			require.Equal(t, b.given, jsonOf(t, servedRows(b.v, b.rows)), "%s: the book at the %d-th write's end", in.name, n)
		}
	}
}

// The generator's sessions at 200 seeds of 40 writes, once (ARBOR_FOLD_SEEDS
// names how many; the suite runs the harness's six).
func TestWalkTheFoldOnManyGeneratedSessions(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("ARBOR_FOLD_SEEDS"))
	if n == 0 {
		t.Skip("ARBOR_FOLD_SEEDS=200 runs it")
	}
	for _, in := range generatedInputs(n, 40) {
		for _, st := range stateGrid() {
			fold := testFold()
			for k := range in.rows {
				rows := in.rows[:k+1]
				agents, stuck := st.make(in, rows)
				r := in.opsRead(agents, stuck, in.now)
				v, lrows, _ := fold.advance(r, rows)
				if d := cutDiff(r, rows, v, lrows); len(d) > 0 {
					t.Fatalf("%s, state %s, cut at row %d:\n  %s", in.name, st.name, k, strings.Join(d, "\n  "))
				}
			}
		}
	}
}

// builtFoldLedgers is sessions built for what the fold amends or overlays
// across writes and the generator does not make: an approval asked and
// timed out writes later (its call failed, the turn woken by its timer, the
// call's tool from an earlier write); a hold a person answers many writes
// later in another turn (the result after its turn ended); a hold served by
// a child spawned in the session, which then closes (its own closing step);
// a crash and a park in one write and the unpark in a later one; a held call
// left held; and a head whose write has not ended. Twice: as the actors
// stand, and with the snapshot behind its ledger (the child read before its
// spawn), so the names and the server the fold missed are read again.
func builtFoldLedgers() []*ledgerInput {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	ws := domain.Agent{ID: "ws-1", SessionID: s.ID, DefinitionURN: "desk:ws:1", ParentID: "front-1", Path: "/front-1/ws-1", Status: domain.AgentClosed, Epoch: 1, FinalEpoch: 1, CreatedAt: t0}
	p1 := &domain.Speaker{Participant: "p1", Role: "customer"}
	var rows []domain.LedgerEntry
	pos := int64(0)
	add := func(e domain.LedgerEntry) int64 {
		pos++
		e.Pos, e.At = pos, t0.Add(time.Duration(pos)*time.Second)
		if e.Entry == "message" {
			e.Seq = pos
		}
		rows = append(rows, e)
		return pos
	}
	end := func() { rows[len(rows)-1].ForkPoint = true }
	items := func(its ...domain.Item) json.RawMessage { b, _ := json.Marshal(its); return b }
	call := func(id, tool string) domain.Item {
		return domain.Item{Type: domain.ItemFunctionCall, CallID: id, Name: tool, Arguments: `{"q":1}`}
	}
	result := func(id, tool, out string) domain.Item {
		return domain.Item{Type: domain.ItemFunctionCallResult, CallID: id, Name: tool, Output: json.RawMessage(out)}
	}
	note := func(kind, body string) domain.Note {
		return domain.Note{Type: domain.LoopNoteType(kind), Body: json.RawMessage(body)}
	}
	step := func(agent string, epoch int64, n int, final bool, entries json.RawMessage, notes ...domain.Note) int64 {
		return add(domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: agent, Step: &domain.TurnStep{AgentID: agent, Epoch: epoch, Step: n, Final: final, Entries: entries, Notes: notes}})
	}
	consume := func(seq int64) {
		for _, e := range rows {
			if e.Pos == seq {
				add(domain.LedgerEntry{Entry: "processed", Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Seq: seq, Payload: e.Payload, Speaker: e.Speaker})
			}
		}
	}
	// a person asks; the front asks approval of a refund, spawns a
	// workspace and sets the approval's timer
	asked := add(domain.LedgerEntry{Entry: "message", Kind: "user_msg", ToAgent: "front-1", Payload: json.RawMessage(`{"text":"refund please"}`), Speaker: p1})
	end()
	consume(asked)
	step("front-1", 1, 1, false, items(call("a1", "refund")), note(domain.LedgerEventApprovalRequested, `{"call_id":"a1","tool":"refund"}`))
	add(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventSpawn, FromAgent: "front-1", Payload: json.RawMessage(`{"child":"ws-1"}`)})
	due := t0.Add(time.Hour)
	timer := add(domain.LedgerEntry{Entry: "message", Kind: string(domain.KindWake), FromAgent: "front-1", ToAgent: "front-1", DeliverAt: &due,
		Payload: json.RawMessage(`{"call_id":"a1","kind":"approval_timeout","text":"nobody answered"}`)})
	add(domain.LedgerEntry{Entry: "outbox", Kind: domain.OutboxCallWaiting, FromAgent: "front-1", Payload: json.RawMessage(`{"call_id":"a1","tool":"refund","reason":"approval"}`)})
	end()
	// the back asks a person, and the workspace for a read
	handoff := add(domain.LedgerEntry{Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Payload: json.RawMessage(`{"text":"look"}`)})
	end()
	consume(handoff)
	step("back-1", 1, 1, false, items(call("b1", "lookup"), call("b2", "ws_read")),
		note(domain.LedgerEventCallRequested, `{"call_id":"b1","tool":"lookup","reason":"client"}`),
		note(domain.LedgerEventCallRequested, `{"call_id":"b2","tool":"ws_read","correlation":"ws-1"}`))
	end()
	// the back crashes and is parked; unparked a write later
	step("back-1", 2, 1, false, items())
	add(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: "back-1"})
	add(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "back-1", Payload: json.RawMessage(`{"reason":"crash"}`)})
	end()
	add(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventUnpark, FromAgent: "back-1"})
	end()
	// the approval times out: the front's timer wakes it with the call failed
	consume(timer)
	step("front-1", 2, 1, false, items(result("a1", "refund", `{"error":"approval timed out"}`), call("c1", "lookup")),
		note(domain.LedgerEventApprovalTimedOut, `{"call_id":"a1","by":"timeout"}`),
		note(domain.LedgerEventCallRequested, `{"call_id":"c1","tool":"lookup","reason":"client"}`))
	end()
	// the person answers the back's hold, three writes after its turn
	b, _ := json.Marshal(domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: "b1", Kind: domain.AnswerApprove})
	answer := add(domain.LedgerEntry{Entry: "message", Kind: string(domain.KindClientEvent), ToAgent: "back-1", Payload: b, Speaker: p1})
	end()
	consume(answer)
	step("back-1", 3, 1, false, items(result("b1", "lookup", `{"ok":true}`)), note(domain.LedgerEventCallAnswered, `{"call_id":"b1","by":"p1"}`))
	end()
	// the workspace serves the read and closes; the back takes its result
	closing := step("ws-1", 1, 1, true, items())
	end()
	step("back-1", 3, 2, true, items(result("b2", "ws_read", `{"text":"done"}`)))
	end()
	// the head's write, not ended: a person's message and the front's step
	more := add(domain.LedgerEntry{Entry: "message", Kind: "user_msg", ToAgent: "front-1", Payload: json.RawMessage(`{"text":"and?"}`), Speaker: p1})
	end()
	consume(more)
	step("front-1", 3, 1, false, items(domain.AssistantText("working")))
	add(domain.LedgerEntry{Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"working"}`)})

	ws.ClosedPos = closing
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "lookup", Reason: domain.HoldClient, RequestedAt: t0}}}))
	agents[0].Projection, agents[0].Epoch, agents[0].FinalEpoch = held, 3, 2
	agents[1].Epoch, agents[1].FinalEpoch = 3, 3
	now := rows[len(rows)-1].At.Add(time.Minute)
	whole := &ledgerInput{name: "built-holds", s: s, agents: append(append([]domain.Agent(nil), agents...), ws), now: now, rows: rows}
	behind := &ledgerInput{name: "built-holds-behind", s: s, agents: append([]domain.Agent(nil), agents...), now: now, rows: rows}
	return []*ledgerInput{whole, behind}
}

// The built ledgers make what they are built for, as the reference reads
// them at their whole: the approval failed, the late answer's result step,
// the workspace's server and close, the park's marks, the held call open.
func TestTheBuiltLedgersMakeWhatTheyAreBuiltFor(t *testing.T) {
	ins := builtFoldLedgers()
	r := ins[0].opsRead(ins[0].agents, ins[0].stuck, ins[0].now)
	rows := referenceRows(r, ins[0].rows)
	calls := map[string]LedgerCall{}
	var served, closed, park, woke bool
	for _, row := range rows {
		for _, c := range row.Calls {
			calls[c.CallID] = c
		}
		for _, m := range row.Marks {
			served = served || m.ServedBy == "ws-1"
			park = park || m.Kind == "park"
		}
		closed = closed || row.Closed && row.Agent == "ws-1"
		woke = woke || row.Woke != nil && row.Woke.Kind == "timer" && row.Woke.Tool == "refund"
	}
	require.Equal(t, "failed", calls["a1"].State)
	require.Equal(t, "answered", calls["b1"].State)
	require.NotZero(t, calls["b1"].ResultStep)
	require.True(t, calls["c1"].Open)
	require.True(t, served && closed && park && woke, "served %v closed %v park %v woke %v", served, closed, park, woke)
	require.False(t, ins[0].rows[len(ins[0].rows)-1].ForkPoint, "the head's write has not ended")
	behind := ins[1].opsRead(ins[1].agents, ins[1].stuck, ins[1].now)
	for _, row := range referenceRows(behind, ins[1].rows) {
		for _, m := range row.Marks {
			require.Empty(t, m.ServedBy, "no workspace in the snapshot behind")
		}
	}
}

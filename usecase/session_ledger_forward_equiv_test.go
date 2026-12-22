package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The forward read as it was first built (S17): every row of the session
// built over the whole ledger in hand, the rows past the position and the
// earlier ones they resolve picked from them. Kept as the reference the
// served read is held to.
func (u SessionViews) ledgerForwardReference(ctx context.Context, r sessionRead, all []domain.LedgerEntry, book *activityBook, after int64, limit int) (SessionLedgerView, error) {
	return u.ledgerForwardFrom(ctx, r.wholePass(all), r, all, book, after, limit)
}

// refPass is the reference's pass over the whole ledger: the steps
// numbered, every row built, each step's write's end. It depends on the
// ledger alone, so a test that asks the reference at every position of one
// ledger makes it once (ledgerForwardFrom copies the rows it changes).
type refPass struct {
	steps map[int64]int64
	rows  []LedgerRow
	ends  map[int64]int64
}

func (r sessionRead) wholePass(all []domain.LedgerEntry) refPass {
	steps := numberSteps(all, countSteps(all))
	return refPass{steps: steps, rows: r.ledgerRows(all, steps), ends: refWriteEnds(all)}
}

// ledgerForwardFrom is the reference at one position over a pass made
// once: every row it hands out is a copy, down to what linkRows and
// fillSpeakers change (the consumed messages, what woke the turn).
func (u SessionViews) ledgerForwardFrom(ctx context.Context, pass refPass, r sessionRead, all []domain.LedgerEntry, book *activityBook, after int64, limit int) (SessionLedgerView, error) {
	out := SessionLedgerView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)},
		Rows: []LedgerRow{}, Turns: []LedgerTurn{}, Grades: []LedgerGrade{}}
	steps, ends := pass.steps, pass.ends
	rows := make([]LedgerRow, len(pass.rows))
	for i, row := range pass.rows {
		if row.Consumed != nil {
			row.Consumed = append(make([]LedgerConsumed, 0, len(row.Consumed)), row.Consumed...)
		}
		if row.Woke != nil {
			w := *row.Woke
			row.Woke = &w
		}
		rows[i] = row
	}
	var fresh, earlier []LedgerRow
	for _, row := range rows {
		if ends[row.Pos] > after {
			fresh = append(fresh, row)
		} else {
			earlier = append(earlier, row)
		}
	}
	newer := &LedgerNewer{After: max(after, headOf(all, 0))}
	if len(fresh) > limit {
		fresh = fresh[:limit]
		newer = &LedgerNewer{After: ends[fresh[len(fresh)-1].Pos], More: true}
	}
	var seen []domain.LedgerEntry
	for _, e := range all {
		if e.Pos > after && e.Pos <= newer.After {
			seen = append(seen, e)
		}
	}
	// and, since a step no act claimed is linked looking both ways in its
	// turn, every earlier such step of a turn a fresh row is a step of
	turns := map[turnKey]bool{}
	for _, row := range fresh {
		turns[turnKey{row.Agent, row.Epoch}] = true
	}
	unclaimed := func(row LedgerRow) bool {
		k := turnKey{row.Agent, row.Epoch}
		if !turns[k] || book.turn(k) == nil {
			return false
		}
		for _, ab := range book.activities().Each() {
			if ab.a.ID == book.turn(k).activity {
				return ab.owner[row.SessionStep] == nil
			}
		}
		return true
	}
	resent := []LedgerRow{}
	for _, row := range earlier {
		if unclaimed(row) || len(refResentRows([]LedgerRow{row}, seen)) > 0 {
			resent = append(resent, row)
		}
	}
	out.Rows = append(resent, fresh...)
	book.linkRows(out.Rows)
	fillSpeakers(out.Rows, all, r.get.Session.Participants)
	out.Turns = book.turnsOf(out.Rows, r.byID, nil)
	out.Actors = r.lanes(seen, steps)
	out.Newer = newer
	grades, err := u.ledgerGrades(ctx, r, seen, steps)
	if err != nil {
		return SessionLedgerView{}, err
	}
	out.Grades = grades
	newer.State = viewState(r.print, grades) // the state held: no row resent for it
	out.Served = book.served                 // what the read's book was made by, as Ledger sets it
	return out, nil
}

func refWriteEnds(rows []domain.LedgerEntry) map[int64]int64 {
	out := map[int64]int64{}
	var open []int64
	for _, e := range rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			open = append(open, e.Pos)
		}
		if e.ForkPoint {
			for _, p := range open {
				out[p] = e.Pos
			}
			open = nil
		}
	}
	for _, p := range open {
		out[p] = headOf(rows, p)
	}
	return out
}

func refResentRows(earlier []LedgerRow, seen []domain.LedgerEntry) []LedgerRow {
	calls := map[string]bool{}
	agents := map[string]bool{}
	name := func(id string) {
		if id != "" {
			calls[id] = true
		}
	}
	for _, e := range seen {
		if e.FromAgent != "" {
			agents[e.FromAgent] = true
		}
		if e.Entry == domain.EntryStep && e.Step != nil {
			agents[e.Step.AgentID] = true
			for _, it := range stepItems(e.Step) {
				name(it.CallID)
			}
		}
		name(callIDOf(e.Payload))
		for _, ev := range heldFacts(e) {
			name(callIDOf(ev.Payload))
		}
		m := domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload, FromAgent: e.FromAgent}
		if a, ok := domain.IsCallAnswer(m); ok {
			name(a.CallID)
		}
		if id, ok := domain.IsCallTimeout(m); ok {
			name(id)
		}
	}
	out := []LedgerRow{}
	for _, row := range earlier {
		if refTouched(row, calls, agents) {
			out = append(out, row)
		}
	}
	return out
}

func refTouched(row LedgerRow, calls, agents map[string]bool) bool {
	for _, c := range row.Calls {
		if calls[c.CallID] {
			return true
		}
	}
	for _, m := range row.Marks {
		if m.CallID != "" && calls[m.CallID] {
			return true
		}
		switch m.Kind {
		case "held", "park", "failed":
			if agents[row.Agent] {
				return true
			}
		}
	}
	return false
}

// genLedger is a session of front and back taking turns at random: a
// person's messages, steps that call tools (answered in the step, in a
// later step, or held and answered by a client event many writes later),
// peer sends and replies, crashes and parks, turns of several steps, and
// a head whose last write may not have ended.
func genLedger(seed int64, writes int) (domain.Session, []domain.Agent, []domain.LedgerEntry) {
	s, agents, _ := activityFixture()
	rnd := rand.New(rand.NewSource(seed))
	at := s.CreatedAt
	p1 := &domain.Speaker{Participant: "p1", Role: "customer"}
	var rows []domain.LedgerEntry
	pos := int64(0)
	next := func() int64 { pos++; return pos }
	ids := []string{"front-1", "back-1"}
	pending := map[string][]domain.LedgerEntry{}
	open := map[string][]string{} // an actor's calls with no result yet
	held := map[string][]string{} // its held calls, by a client's answer
	epoch := map[string]int64{"front-1": 0, "back-1": 0}
	stepN := map[string]int{}
	calls := 0
	for w := 0; w < writes; w++ {
		switch k := rnd.Intn(10); {
		case k < 2:
			p := next()
			rows = append(rows, domain.LedgerEntry{Pos: p, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: p, Payload: json.RawMessage(fmt.Sprintf(`{"text":"say %d"}`, p)), At: at, Speaker: p1, ForkPoint: true})
			pending["front-1"] = append(pending["front-1"], rows[len(rows)-1])
		case k < 3 && (len(held["front-1"]) > 0 || len(held["back-1"]) > 0):
			to := ids[rnd.Intn(2)]
			if len(held[to]) == 0 {
				to = ids[1-indexOf(ids, to)]
			}
			id := held[to][0]
			held[to] = held[to][1:]
			b, _ := json.Marshal(domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: id, Kind: domain.AnswerApprove})
			p := next()
			rows = append(rows, domain.LedgerEntry{Pos: p, Entry: "message", Kind: string(domain.KindClientEvent), ToAgent: to, Seq: p, Payload: b, At: at, Speaker: p1, ForkPoint: true})
			pending[to] = append(pending[to], rows[len(rows)-1])
		default:
			a := ids[rnd.Intn(2)]
			for _, m := range pending[a] {
				rows = append(rows, domain.LedgerEntry{Pos: next(), Entry: "processed", Kind: m.Kind, FromAgent: m.FromAgent, ToAgent: a, Seq: m.Seq, Payload: m.Payload, At: at, Speaker: m.Speaker})
			}
			pending[a] = nil
			if stepN[a] == 0 || rnd.Intn(2) == 0 {
				epoch[a]++
				stepN[a] = 0
			}
			stepN[a]++
			var items []domain.Item
			var notes []domain.Note
			for len(open[a]) > 0 && rnd.Intn(2) == 0 {
				items = append(items, domain.Item{Type: domain.ItemFunctionCallResult, CallID: open[a][0], Name: "lookup", Output: json.RawMessage(`{"ok":true}`)})
				// a call with its result is held no more: a snapshot clears a
				// hold in the commit that records its result
				held[a] = slices.DeleteFunc(held[a], func(id string) bool { return id == open[a][0] })
				open[a] = open[a][1:]
			}
			for n := rnd.Intn(3); n > 0; n-- {
				calls++
				id := fmt.Sprintf("k%d", calls)
				items = append(items, domain.Item{Type: domain.ItemFunctionCall, CallID: id, Name: "lookup", Arguments: `{"q":1}`})
				switch rnd.Intn(3) {
				case 0:
					items = append(items, domain.Item{Type: domain.ItemFunctionCallResult, CallID: id, Name: "lookup", Output: json.RawMessage(`{"ok":true}`)})
				case 1:
					open[a] = append(open[a], id)
				default:
					held[a] = append(held[a], id)
					open[a] = append(open[a], id)
					notes = append(notes, domain.Note{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: json.RawMessage(fmt.Sprintf(`{"call_id":%q,"tool":"lookup","reason":"client"}`, id))})
				}
			}
			if rnd.Intn(3) == 0 {
				items = append(items, domain.AssistantText("done"))
			}
			entries, _ := json.Marshal(items)
			final := rnd.Intn(2) == 0
			sp := next()
			rows = append(rows, domain.LedgerEntry{Pos: sp, Entry: domain.EntryStep, FromAgent: a, At: at, Step: &domain.TurnStep{AgentID: a, Epoch: epoch[a], Step: stepN[a], Pos: sp, Entries: entries, Notes: notes, Final: final}})
			if final {
				stepN[a] = 0
			}
			if rnd.Intn(2) == 0 {
				to := ids[1-indexOf(ids, a)]
				p := next()
				rows = append(rows, domain.LedgerEntry{Pos: p, Entry: "message", Kind: "handoff", FromAgent: a, ToAgent: to, Seq: p, Payload: json.RawMessage(`{"text":"over"}`), At: at})
				pending[to] = append(pending[to], rows[len(rows)-1])
			}
			if a == "front-1" && rnd.Intn(2) == 0 {
				rows = append(rows, domain.LedgerEntry{Pos: next(), Entry: "outbox", Kind: "reply", FromAgent: a, Payload: json.RawMessage(`{"text":"ok"}`), At: at})
			}
			if rnd.Intn(6) == 0 {
				rows = append(rows, domain.LedgerEntry{Pos: next(), Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: a, At: at},
					domain.LedgerEntry{Pos: next(), Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: a, At: at})
			}
			if w < writes-1 || rnd.Intn(2) == 0 {
				rows[len(rows)-1].ForkPoint = true
			}
		}
	}
	// the actors as they stand: their held calls, back parked at times
	for i, id := range ids {
		agents[i].Epoch = epoch[id]
		if len(held[id]) > 0 {
			var hs []domain.HeldCall
			for _, c := range held[id] {
				hs = append(hs, domain.HeldCall{CallID: c, Tool: "lookup", Reason: domain.HoldClient, RequestedAt: at})
			}
			agents[i].Projection = domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: hs}))
		}
	}
	if rnd.Intn(2) == 0 {
		agents[1].Status = domain.AgentParked
	}
	return s, agents, rows
}

func indexOf(xs []string, x string) int {
	for i, y := range xs {
		if y == x {
			return i
		}
	}
	return -1
}

// The forward read serves exactly what the reference serves, for every
// position and limits that cut, on generated sessions, from the books and
// without them. Each session is its own subtest, run in parallel.
func TestWalkAForwardReadEqualsTheReference(t *testing.T) {
	ctx := context.Background()
	var resent, more atomic.Int64
	t.Run("sessions", func(t *testing.T) {
		for seed := int64(1); seed <= 8; seed++ {
			t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
				t.Parallel()
				s, agents, rows := genLedger(seed, 25)
				node := &booksNode{sessions: map[string]*booksSession{s.ID: {s: s, agents: agents, rows: rows}}}
				cases := []*ActivityBooks{NewActivityBooks(0)}
				if seed == 1 {
					cases = append(cases, nil) // no books: an assembly a read
				}
				for _, books := range cases {
					u := node.views(books)
					c := booksOps(s)
					head := rows[len(rows)-1].Pos
					// the reference's inputs at this head, read once: the
					// head does not move, so every position reads the same
					// session, ledger and book, and the reference's whole
					// pass is the same
					r, err := u.journal(ctx, c)
					require.NoError(t, err)
					all, book, r, err := u.ledgerBook(ctx, c, r, true, 0, nil)
					require.NoError(t, err)
					pass := r.wholePass(all)
					for after := int64(0); after <= head+1; after++ {
						for _, limit := range []int{2, 1000} {
							a := after
							got, err := u.Ledger(ctx, c, LedgerViewQuery{After: &a, State: viewState(r.print, nil), Limit: limit})
							require.NoError(t, err)
							want, err := u.ledgerForwardFrom(ctx, pass, r, all, book, after, limit)
							require.NoError(t, err)
							gb, _ := json.Marshal(got)
							wb, _ := json.Marshal(want)
							if string(gb) != string(wb) { // the same bytes, or the diff
								require.JSONEq(t, string(wb), string(gb), "seed %d, after %d, limit %d, books %v", seed, after, limit, books != nil)
							}
							for _, row := range got.Rows {
								if row.Pos <= after && row.ForkAt <= after {
									resent.Add(1)
								}
							}
							if got.Newer.More {
								more.Add(1)
							}
						}
					}
				}
			})
		}
	})
	require.Greater(t, resent.Load(), int64(50), "the sessions resend earlier rows")
	require.Greater(t, more.Load(), int64(50), "and limits cut")
}

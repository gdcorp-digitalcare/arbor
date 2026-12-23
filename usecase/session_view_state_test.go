package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The state print (docs/2026-11-13-design-activity-assembler.md §8, decision 9) on
// the every-prefix harness: from any (state, prefix) pair to the next, a
// forward read from the previous pair's newer (after and state), applied
// to the previous whole read as the console's handoff entries tell the
// page, is the whole read at the new pair. The moves: the prefix alone
// (one state of the grid, the next write end), the state alone (one
// prefix, every other state of the grid) and both (every state at the
// previous prefix to every state at the next). The view's state moves
// with no row of its own there, so what the overlay touches must be sent.

// stateCase is a prefix case with its book and its reads, made once.
type stateCase struct {
	prefixCase
	book     *activityBook
	state    string
	activity []Activity
	activityJSON,
	ledgerJSON string
	ledger ledgerRead
}

// ledgerRead is what the property compares of view/ledger: its rows and
// its turns.
type ledgerRead struct {
	Rows  []LedgerRow  `json:"rows"`
	Turns []LedgerTurn `json:"turns"`
}

// gradesOf is a views' grades, the case's.
func gradesOf(grades []LedgerGrade) func(context.Context, string, string) ([]LedgerGrade, error) {
	return func(context.Context, string, string) ([]LedgerGrade, error) {
		return append([]LedgerGrade{}, grades...), nil
	}
}

// makeStateCase is the case with its book, whose Ledger rows are fold's
// folded on to the case's prefix (a state's cases are made in order, one
// fold for them, as a kept book's is folded on by the next): it returns
// how many rows the fold folded.
func makeStateCase(t testing.TB, c prefixCase, fold *ledgerFold) (*stateCase, int) {
	t.Helper()
	c.r.print = c.r.bookPrint()
	c.r.get.Head = c.cut // the session's snapshot at the prefix
	sc := &stateCase{prefixCase: c, state: viewState(c.r.print, c.grades), activity: []Activity{}}
	v, lrows, folded := fold.advance(c.r, c.rows)
	sc.book = c.r.assembledOverGraded(c.rows, c.grades, v, lrows).book
	for _, ab := range sc.book.activities().Each() {
		if sc.book.reaches(ab.a.Actor) {
			sc.activity = append(sc.activity, ab.public())
		}
	}
	// view/ledger's newest page, every step on it
	steps := numberSteps(c.rows, countSteps(c.rows))
	rows := c.r.ledgerRows(c.rows, steps)
	sc.book.linkRows(rows)
	fillSpeakers(rows, c.rows, c.r.get.Session.Participants)
	sc.ledger = ledgerRead{Rows: rows, Turns: sc.book.turnsOf(rows, c.r.byID, nil)}
	sc.activityJSON, sc.ledgerJSON = jsonOf(t, sc.activity), jsonOf(t, sc.ledger)
	return sc, folded
}

func jsonOf(t testing.TB, v any) string {
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// activityFrom is view/activity read forward at to from the cursor of
// from (its head and its state; state "" sends none).
func (to *stateCase) activityFrom(after int64, state string) SessionActivityView {
	var shown []*activityB
	for _, ab := range to.book.activities().Each() {
		if to.book.reaches(ab.a.Actor) {
			shown = append(shown, ab)
		}
	}
	return activityForward(SessionActivityView{}, to.rows, to.book, shown, after, MaxActivityViewLimit, to.r.seenTo(to.rows), to.state,
		to.book.overlaidActivities(to.r, movedSince(state, to.state), after))
}

// ledgerFrom is view/ledger read forward at to from a cursor.
func (to *stateCase) ledgerFrom(t testing.TB, after int64, state string) SessionLedgerView {
	t.Helper()
	u := SessionViews{Grades: gradesOf(to.grades)}
	v, err := u.ledgerForward(context.Background(), to.r, to.rows, to.book, after, state, 1000, 0)
	require.NoError(t, err)
	return v
}

// applyLedger is a page applying a forward read of view/ledger: rows
// replaced by position or appended, kept in position order; turns replaced
// by their turn (agent and epoch) or appended, in the whole read's order.
func applyLedger(page ledgerRead, fwd SessionLedgerView, order []LedgerTurn) ledgerRead {
	rows := map[int64]LedgerRow{}
	for _, r := range page.Rows {
		rows[r.Pos] = r
	}
	for _, r := range fwd.Rows {
		rows[r.Pos] = r
	}
	out := ledgerRead{Rows: []LedgerRow{}, Turns: []LedgerTurn{}}
	for _, r := range rows {
		out.Rows = append(out.Rows, r)
	}
	sort.Slice(out.Rows, func(i, j int) bool { return out.Rows[i].Pos < out.Rows[j].Pos })
	key := func(t LedgerTurn) string { return fmt.Sprintf("%s@%d", t.Agent, t.Epoch) }
	turns := map[string]LedgerTurn{}
	for _, t := range page.Turns {
		turns[key(t)] = t
	}
	for _, t := range fwd.Turns {
		turns[key(t)] = t
	}
	at := map[string]int{}
	for i, t := range order {
		at[key(t)] = i
	}
	for _, t := range turns {
		out.Turns = append(out.Turns, t)
	}
	sort.SliceStable(out.Turns, func(i, j int) bool {
		a, aok := at[key(out.Turns[i])]
		b, bok := at[key(out.Turns[j])]
		if aok != bok {
			return aok // a turn the whole read lacks sorts last, and fails the comparison
		}
		return a < b
	})
	return out
}

// moveDiff is the difference, if any, between the whole read at to and the
// previous whole read at from with both forward reads from from's cursor
// applied.
func moveDiff(t testing.TB, from, to *stateCase) []string {
	var out []string
	fwd := to.activityFrom(from.cut, from.state)
	if fwd.Newer == nil || fwd.Newer.State != to.state {
		out = append(out, "activity: newer.state is not the read's")
	}
	if got := jsonOf(t, applyForward(from.activity, fwd.Activities)); got != to.activityJSON {
		var want, have []Activity
		_ = json.Unmarshal([]byte(to.activityJSON), &want)
		_ = json.Unmarshal([]byte(got), &have)
		d := activityDiff(want, have)
		if len(d) == 0 {
			d = []string{"(the JSON differs)"}
		}
		out = append(out, "activity:\n    "+strings.Join(d, "\n    "))
	}
	lf := to.ledgerFrom(t, from.cut, from.state)
	if lf.Newer == nil || lf.Newer.State != to.state {
		out = append(out, "ledger: newer.state is not the read's")
	}
	if got := jsonOf(t, applyLedger(from.ledger, lf, to.ledger.Turns)); got != to.ledgerJSON {
		var w, g any
		_ = json.Unmarshal([]byte(to.ledgerJSON), &w)
		_ = json.Unmarshal([]byte(got), &g)
		var d []string
		jsonDiff("ledger", w, g, &d)
		out = append(out, "ledger:\n    "+strings.Join(d, "\n    "))
	}
	return out
}

// stateMoves is the moves of an input the property walks, each a pair of
// its cases: at every prefix i, for every state a of the grid and its
// neighbours b in the grid's order (a-1 and a+1, cyclic): the prefix alone
// ((a, i-1) to (a, i)), the state alone ((a, i) to (b, i)) and both ((a,
// i-1) to (b, i)). Every state is left and reached by both kinds of move at
// every prefix of every input. With all, every ordered pair of states
// instead (37,618 moves to 14,406): followMoves(t, true) was run so when
// this was built, with the same result, and is left out of the suite for
// its time under -race.
func stateMoves(t testing.TB, in *ledgerInput, all bool) (moves [][2]*stateCase) {
	grid := prefixCases(in)
	cases := make([][]*stateCase, len(grid))
	for s, cs := range grid {
		fold, folded := testFold(), 0
		for _, c := range cs {
			sc, n := makeStateCase(t, c, fold)
			cases[s] = append(cases[s], sc)
			folded += n
		}
		// every row folded once along the state's prefixes: no case's book
		// built its rows from the first row
		require.Equal(t, len(in.rows), folded, "%s: the rows the fold folded", in.name)
	}
	n := len(cases)
	for i := range cases[0] {
		for a := range cases {
			var to []int
			if all {
				for b := range cases {
					to = append(to, b)
				}
			} else {
				to = []int{a, (a + 1) % n, (a + n - 1) % n}
			}
			for _, b := range to {
				if i > 0 {
					moves = append(moves, [2]*stateCase{cases[a][i-1], cases[b][i]})
				}
				if a != b {
					moves = append(moves, [2]*stateCase{cases[a][i], cases[b][i]})
				}
			}
		}
	}
	return moves
}

// No move is an exception. One was, held resolved (an earlier state holding
// a call its rows resolve), which no session's snapshot makes (a hold is
// cleared in the commit that records its result) and the generator's
// captured state made until its held calls left with their results
// (genLedger). The harness's other exception, an epoch passing unseen
// (§9 step 1), is in none of its inputs:
// TestWalkForwardReadsOfActivityKeepAGhostWhenAnEpochPassesUnseen holds it.

func TestWalkAForwardReadFollowsTheStateAndThePrefix(t *testing.T) { followMoves(t, false) }

func followMoves(t *testing.T, all bool) {
	var mu sync.Mutex
	moves := 0
	for _, in := range harnessInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			var fails []string
			ms := stateMoves(t, in, all)
			for _, m := range ms {
				d := moveDiff(t, m[0], m[1])
				if len(d) == 0 {
					continue
				}
				if len(fails) < 3 {
					fails = append(fails, fmt.Sprintf("from %s\n  to %s:\n  %s", m[0].prefixCase, m[1].prefixCase, strings.Join(d, "\n  ")))
				}
			}
			mu.Lock()
			moves += len(ms)
			mu.Unlock()
			require.Empty(t, fails)
		})
	}
	t.Cleanup(func() { t.Logf("%d moves, no exception", moves) })
}

// a print that is absent moves both halves; one the node made, neither
// unless it differs
func TestTheStatePrintsHalves(t *testing.T) {
	s := viewState("0123456789abcdef0123", []LedgerGrade{{Eval: "e"}})
	require.Len(t, s, stateOverlayLen+stateGradesLen)
	require.Equal(t, stateMoved{}, movedSince(s, s))
	require.Equal(t, stateMoved{overlay: true, grades: true}, movedSince("", s))
	require.Equal(t, stateMoved{overlay: true, grades: true}, movedSince("junk", s))
	require.Equal(t, stateMoved{grades: true}, movedSince(s, viewState("0123456789abcdef0123", nil)))
	require.Equal(t, stateMoved{overlay: true}, movedSince(s, viewState("fedcba9876543210ffff", []LedgerGrade{{Eval: "e"}})))
}

// The grades' half says whether the grades since a page's print are only
// added ones: a grade added after it keeps the print on the chain; one
// removed, or replaced on its key, leaves it on none.
func TestTheGradesPrintTellsAnAdditionFromARemoval(t *testing.T) {
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	g1 := LedgerGrade{Eval: "e", Version: 1, ID: "g1", At: at}
	g2 := LedgerGrade{Eval: "e", Version: 1, ID: "g2", At: at.Add(time.Minute)}
	book := "0123456789abcdef"
	held := viewState(book, []LedgerGrade{g1})
	assert.Equal(t, viewState(book, nil)[stateOverlayLen:], gradesChain(nil)[0], "no grade: the chain's first link")
	assert.True(t, gradesOnlyAdded(held, []LedgerGrade{g2, g1}), "one added since")
	assert.True(t, gradesOnlyAdded(held, []LedgerGrade{g1}), "none moved")
	assert.True(t, gradesOnlyAdded(viewState(book, nil), []LedgerGrade{g1}), "the first added")
	assert.False(t, gradesOnlyAdded(held, nil), "removed")
	assert.False(t, gradesOnlyAdded(held, []LedgerGrade{g2}), "one removed, one added")
	re := g1
	re.At = at.Add(2 * time.Minute)
	assert.False(t, gradesOnlyAdded(held, []LedgerGrade{re}), "replaced on its key")
	assert.False(t, gradesOnlyAdded("junk", []LedgerGrade{g1}))
}

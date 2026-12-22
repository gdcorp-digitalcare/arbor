package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A ledger row's link names its act by the act's key (console ask S22's
// key, S23): at every prefix of every harness input, under every state of
// the grid, a row's activity.key is the key of an act of the activity it
// names, as view/activity serves it at the same head; and a claimed step
// (one an act of the walk told) keeps its key at every longer prefix that
// still holds that act.
func TestWalkALedgerRowsLinkIsItsActsKey(t *testing.T) {
	for _, in := range harnessInputs(t) {
		for _, cases := range prefixCases(in) {
			was := map[int64]string{} // a claimed step's key at the previous prefix
			for _, c := range cases {
				b := c.r.assemble(c.rows, c.grades)
				acts := map[string]map[string]bool{} // an activity's acts' keys
				for _, a := range c.full() {
					acts[a.ID] = map[string]bool{}
					for _, x := range a.Acts {
						acts[a.ID][x.Key] = true
					}
				}
				claimed := map[int64]bool{}
				for _, ab := range b.activities().Each() {
					for s, a := range ab.owner {
						claimed[s] = a != nil
					}
				}
				now := map[int64]string{}
				for s, l := range b.linkMap() {
					if l.Key == "" || !b.reaches(activityActor(b, l.ID)) {
						continue
					}
					require.True(t, acts[l.ID][l.Key], "%s: step %d links %s#%s, an act of view/activity", c, s, l.ID, l.Key)
					if !claimed[s] {
						continue
					}
					now[s] = l.Key
					if p, ok := was[s]; ok && acts[l.ID][p] {
						require.Equal(t, p, l.Key, "%s: claimed step %d keeps its act's key", c, s)
					}
				}
				was = now
			}
		}
	}
}

// The key holds where the index did not: a grade made after the ledger
// reached its head inserts its judged act after the acts of the steps it
// judged, so the reply's act moves from index 2 to 3 in its activity; the
// reply's row links the same key both times.
func TestWalkALedgerRowsKeyHoldsWhereTheIndexMoves(t *testing.T) {
	s, agents, rows := activityFixture()
	at := rows[0].At
	call, _ := json.Marshal([]domain.Item{domain.FunctionCall("c1", "lookup", `{"q":"x"}`)})
	text, _ := json.Marshal([]domain.Item{domain.AssistantText("open at nine")})
	rows = append(rows[:2],
		domain.LedgerEntry{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Entries: call}, ForkPoint: true},
		domain.LedgerEntry{Pos: 4, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 2, Final: true, Entries: text}},
		domain.LedgerEntry{Pos: 5, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"open at nine"}`), At: at, ForkPoint: true})
	in := &ledgerInput{name: "graded later", s: s, agents: agents, now: at.Add(time.Minute), rows: rows}
	cases := prefixCases(in)[1] // at rest
	r := cases[len(cases)-1].r
	indexOf := func(b *activityBook, key string) int {
		for _, ab := range b.activities().Each() {
			for i, x := range ab.public().Acts {
				if x.Key == key {
					return i
				}
			}
		}
		return -1
	}
	before := r.assemble(rows, nil)
	after := r.assemble(rows, []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"front-1"}, FromPos: 1, ToPos: 3, ID: "g1"}})
	was, now := before.link[2], after.link[2]
	require.Equal(t, RowActivity{ID: "front-1:1", Key: "4"}, was, "the reply's row links its act")
	require.Equal(t, was, now, "and links the same act once the grade is in")
	require.Equal(t, 2, indexOf(before, "4"))
	require.Equal(t, 3, indexOf(after, "4"), "where its index moved past the judged act")
}

// activityActor is the actor of the book's activity id.
func activityActor(b *activityBook, id string) string {
	for _, ab := range b.activities().Each() {
		if ab.a.ID == id {
			return ab.a.Actor
		}
	}
	return ""
}

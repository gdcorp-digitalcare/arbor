package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// applyForward is a page applying a forward read of view/activity: each
// activity it holds swapped by id, a new one appended, the page kept in the
// order the activities began (started_at, stable).
func applyForward(page, fwd []Activity) []Activity {
	out := append([]Activity{}, page...)
	at := map[string]int{}
	for i, a := range out {
		at[a.ID] = i
	}
	for _, a := range fwd {
		if i, ok := at[a.ID]; ok {
			out[i] = a
			continue
		}
		at[a.ID] = len(out)
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// followRowByRow walks a session's ledger a row at a time from its first,
// reading view/activity forward from where the last read left off (limit
// activities a read, read on while more) and applying each read, and calls
// check with what the page holds and the whole read at every head.
func followRowByRow(t *testing.T, s domain.Session, agents []domain.Agent, rows []domain.LedgerEntry, limit int, check func(head int64, page, whole []Activity)) {
	t.Helper()
	ctx := context.Background()
	node := &booksNode{sessions: map[string]*booksSession{s.ID: {s: s, agents: agents, rows: rows[:1]}}}
	u := node.views(NewActivityBooks(0))
	c := booksOps(s)
	first, err := u.Activity(ctx, c, ActivityViewQuery{Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	require.NotNil(t, first.Newer)
	page, cur := first.Activities, first.Newer.After
	for n := 2; n <= len(rows); n++ {
		node.mu.Lock()
		node.sessions[s.ID].rows = rows[:n]
		node.mu.Unlock()
		for i := 0; ; i++ {
			require.Less(t, i, 100)
			at := cur
			v, err := u.Activity(ctx, c, ActivityViewQuery{After: &at, Limit: limit})
			require.NoError(t, err)
			require.NotNil(t, v.Newer)
			require.GreaterOrEqual(t, v.Newer.After, cur, "newer never moves back")
			// at most limit new ones (activities sent again for an earlier
			// row a new one changes do not count), past it only by a tie at
			// the cut: every one ending where the read ends
			var fresh []int64
			for _, a := range v.Activities {
				if end := posWriteEnd(rows[:n], a.Pos); end > at {
					fresh = append(fresh, end)
				}
			}
			if v.Newer.More && len(fresh) > limit {
				for _, end := range fresh {
					require.LessOrEqual(t, end, v.Newer.After)
				}
				require.Contains(t, fresh[limit:], v.Newer.After, "past limit only by a tie")
			}
			page, cur = applyForward(page, v.Activities), v.Newer.After
			if !v.Newer.More {
				break
			}
		}
		require.Equal(t, rows[n-1].Pos, cur, "read to the head")
		whole, err := node.views(nil).Activity(ctx, c, ActivityViewQuery{Limit: MaxActivityViewLimit})
		require.NoError(t, err)
		check(rows[n-1].Pos, page, whole.Activities)
	}
}

// On generated sessions (held calls answered many writes later, crashes
// and parks, peer handoffs, turns of several steps, a head inside a
// write), forward reads applied row by row reproduce the whole read at
// every head. The actors stand as they stand at no head in particular
// (nobody receiving, nothing held or parked outside the rows): the rows
// alone move the activities. Run once at 400 seeds of 40 writes when it was
// built; kept small here, since every head assembles twice.
func TestWalkForwardReadsOfActivityFollowGeneratedSessions(t *testing.T) {
	for seed := int64(1); seed <= 8; seed++ {
		for _, limit := range []int{1, MaxActivityViewLimit} {
			t.Run(fmt.Sprintf("seed=%d/limit=%d", seed, limit), func(t *testing.T) {
				t.Parallel()
				s, _, rows := genLedger(seed, 25)
				_, agents, _ := activityFixture()
				followRowByRow(t, s, agents, rows, limit, func(head int64, page, whole []Activity) {
					sameActivities(t, whole, page, "seed %d, head %d", seed, head)
				})
			})
		}
	}
}

// idsGrown is the ids fixture past back's park: a person's message to
// front, front's turn at epoch (2: the epoch after its newest in the
// ledger; 3: one passed with no row of its own) taking the inline child's
// acts, then back unparked and resumed.
func idsGrown(epoch int64) (domain.Session, []domain.Agent, []domain.LedgerEntry) {
	s, agents, rows := idsFixture()
	t0 := rows[0].At
	said, _ := json.Marshal([]domain.Item{domain.AssistantText("again noted")})
	rows = append(rows,
		domain.LedgerEntry{Pos: 7, Entry: domain.EntryEvent, Kind: domain.LedgerEventUnpark, FromAgent: "back-1", Epoch: 1, At: t0.Add(3 * time.Second), Payload: json.RawMessage(`{}`), ForkPoint: true},
		domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(4 * time.Second), Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}, ForkPoint: true},
		domain.LedgerEntry{Pos: 9, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(4 * time.Second)},
		domain.LedgerEntry{Pos: 10, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(4 * time.Second), Epoch: epoch, Step: &domain.TurnStep{AgentID: "front-1", Epoch: epoch, Step: 1, Final: true, Entries: said}},
		domain.LedgerEntry{Pos: 11, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"again noted"}`), At: t0.Add(4 * time.Second), ForkPoint: true},
		domain.LedgerEntry{Pos: 12, Entry: domain.EntryStep, FromAgent: "back-1", At: t0.Add(5 * time.Second), Epoch: 2, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 2, Step: 1, Final: true, Notes: []domain.Note{domain.SummaryNote("resumed")}}, ForkPoint: true},
	)
	agents = withAgent(agents, "back-1", func(a *domain.Agent) { a.Status = domain.AgentRunning })
	return s, agents, rows
}

// An inline child's acts while its parent is idle (an activity of the
// parent's at read time) and a parked actor resumed: forward reads applied
// row by row reproduce the whole read at every head, the child's activity
// moving to where its parent's turn begins.
func TestWalkForwardReadsOfActivityFollowAnInlineChildAndAPark(t *testing.T) {
	s, agents, rows := idsGrown(2)
	followRowByRow(t, s, agents, rows, MaxActivityViewLimit, func(head int64, page, whole []Activity) {
		sameActivities(t, whole, page, "head %d", head)
	})
}

// The one exception to stable ids (docs/2026-11-13-design-activity-assembler.md §9,
// step 1): the inline child's acts while its parent is idle are an
// activity <parent>:<newest epoch + 1>; when an epoch passes with no row of
// the parent's (a claim lost before its first step, no turn_crashed) its
// next turn takes the acts under that turn's epoch. The page then still
// holds the activity under the old id beside the new one: a forward read
// never sends what is gone, so the page keeps a ghost (the child's act told
// twice) until it reads the newest page whole.
func TestWalkForwardReadsOfActivityKeepAGhostWhenAnEpochPassesUnseen(t *testing.T) {
	s, agents, rows := idsGrown(3)
	followRowByRow(t, s, agents, rows, MaxActivityViewLimit, func(head int64, page, whole []Activity) {
		if head < 10 {
			sameActivities(t, whole, page, "head %d: before the parent's turn", head)
			return
		}
		var ghost []Activity
		var rest []Activity
		for _, a := range page {
			if a.ID == "front-1:2" {
				ghost = append(ghost, a)
				continue
			}
			rest = append(rest, a)
		}
		require.Len(t, ghost, 1, "head %d: the old id stays on the page", head)
		sameActivities(t, whole, rest, "head %d: the rest is the whole read", head)
		require.Contains(t, activityIDsOfAll(whole), "front-1:3", "the acts now under the turn's epoch")
	})
}

// sameActivities compares activities as they are served (their JSON).
func sameActivities(t *testing.T, want, got []Activity, msg string, args ...any) {
	t.Helper()
	wb, _ := json.MarshalIndent(want, "", " ")
	gb, _ := json.MarshalIndent(got, "", " ")
	if string(wb) != string(gb) {
		require.Equal(t, string(wb), string(gb), append([]any{msg}, args...)...)
	}
}

func activityIDsOfAll(as []Activity) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

// Under the floor: a forward read inside the hold is served the held book,
// so it returns nothing and newer stays at the held head, though the
// session has grown; past the hold it returns what grew.
func TestAForwardReadOfActivityUnderTheFloor(t *testing.T) {
	node, s := slowNode(50 * time.Millisecond)
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	require.NotNil(t, first.Newer)
	require.EqualValues(t, 1, books.Assembled())
	held := first.Newer.After

	node.grow("eu.s1")
	at := held
	v, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Empty(t, v.Activities, "inside the hold: nothing new")
	assert.Equal(t, &LedgerNewer{After: held, State: first.Newer.State}, v.Newer, "newer at the held head, with the held book's state")
	assert.Equal(t, first.AsOf, v.AsOf, "as_of says how old it is")
	assert.EqualValues(t, 1, books.Assembled())

	node.clk.advance(time.Second)
	v, err = u.Activity(ctx, booksOps(s), ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	assert.Equal(t, []string{"front-1:1", "back-1:1", "back-1:2"}, activityIDsOfAll(v.Activities),
		"past the hold: back's new activity, and each actor's last at the cursor (a row of its own and the state, back's epoch, moved)")
	assert.Equal(t, held+3, v.Newer.After)
	assert.NotEqual(t, first.Newer.State, v.Newer.State, "the change made during the hold arrives")
}

// The cost: on a warm book at the same head a forward read reads no row
// and assembles nothing; at a moved head it reads the rows past the book's
// head and assembles once.
func TestAForwardReadOfActivityCostsTheBook(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 1, books.Assembled())
	head := first.Newer.After
	read := node.read
	node.afters = nil

	for i := 0; i < 3; i++ {
		at := head - 1
		v, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{After: &at, State: first.Newer.State})
		require.NoError(t, err)
		require.NotEmpty(t, v.Activities)
	}
	assert.EqualValues(t, 1, books.Assembled(), "a warm book at one head: no assembly")
	assert.Equal(t, read, node.read, "and no row read")
	assert.Empty(t, node.afters)

	node.grow("eu.s1")
	at := head
	v, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{After: &at, State: first.Newer.State})
	require.NoError(t, err)
	require.Equal(t, []string{"front-1:1", "back-1:1", "back-1:2"}, activityIDsOfAll(v.Activities), "back's new activity, and each actor's last at the cursor")
	assert.EqualValues(t, 2, books.Assembled(), "a moved head: one assembly")
	assert.Equal(t, []int64{head}, node.afters, "over the rows past the kept head alone")
	assert.Equal(t, read+3, node.read)
}

// A closed activity changes in one way: a late result (a call's result
// committed after its activity ended) fills its act. The forward read
// resends it, through the call's rows: in gen-1, back-1:1 is closed at the
// cut before the result (the every-prefix test's late-result case), and the
// read forward from that cut sends it again, as the whole read has it.
func TestWalkAForwardReadResendsAClosedActivityALateResultFilled(t *testing.T) {
	in := generatedInputs(1, 30)[0]
	var late *violation
	for _, cases := range prefixCases(&in)[:1] { // as captured
		for _, v := range propertyViolations(cases, nil) {
			if expectedViolation(v) == "late-result" {
				late = &v
				break
			}
		}
	}
	require.NotNil(t, late, "gen-1 has a late result")
	require.Equal(t, "back-1:1", late.was.ID)
	ctx := context.Background()
	var before int64
	for _, e := range in.rows {
		if e.Pos < late.at.cut && e.ForkPoint {
			before = e.Pos
		}
	}
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: {s: in.s, agents: in.agents, rows: late.at.rows}}}
	c := booksOps(in.s)
	whole, err := node.views(nil).Activity(ctx, c, ActivityViewQuery{Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	fwd, err := node.views(nil).Activity(ctx, c, ActivityViewQuery{After: &before, Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	var sent *Activity
	for i, a := range fwd.Activities {
		if a.ID == late.was.ID {
			sent = &fwd.Activities[i]
		}
	}
	require.NotNil(t, sent, "the closed activity the late result filled is sent again")
	for _, a := range whole.Activities {
		if a.ID == sent.ID {
			require.Equal(t, a, *sent)
		}
	}
	require.Equal(t, late.now.Acts, sent.Acts, "with the result in its act")
}

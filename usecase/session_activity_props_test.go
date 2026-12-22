package usecase

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The properties the reference holds at every prefix, beyond equality
// with itself (docs/2026-11-13-design-activity-assembler.md §5): the specification
// the fold must keep. Each is checked over consecutive prefixes of one
// state of the grid (so over every longer prefix, by induction).

// violation is one property broken between two consecutive prefixes.
type violation struct {
	prop string // ids, closed, pos, keys
	at   prefixCase
	what string
	// was and now are the activity at the shorter prefix and the longer
	was, now Activity
}

func (v violation) String() string { return fmt.Sprintf("%s: %s: %s", v.prop, v.at, v.what) }

// closedActivity says an activity is closed at a prefix: another activity
// of its actor's began after it (it is not its actor's last, which is what
// settle reads) and it has ended.
func closedActivity(as []Activity, i int) bool {
	if as[i].EndedAt == nil {
		return false
	}
	for _, b := range as[i+1:] {
		if b.Actor == as[i].Actor {
			return true
		}
	}
	return false
}

// keyedActs is every act of the read by its key, with its activity; the
// keys given twice in the session.
func keyedActs(as []Activity) (map[string]Act, map[string]string, []string) {
	acts, of := map[string]Act{}, map[string]string{}
	var twice []string
	for _, a := range as {
		for _, x := range a.Acts {
			if _, dup := acts[x.Key]; dup || x.Key == "" {
				twice = append(twice, fmt.Sprintf("%q in %s", x.Key, a.ID))
			}
			acts[x.Key], of[x.Key] = x, a.ID
		}
	}
	return acts, of, twice
}

// sameAct says the act at the longer prefix tells what the act with its
// key told at the shorter: the same kind; or a said act become the reply
// that took its text (S22's rule: a new act takes the key); or a call
// whose hold a later write recorded, the same act changing its kind
// (asked, asked a person: the walk's held facts); the same step, or a
// door's refusal named by the step that counted it.
func sameAct(was, now Act) bool {
	kind := was.Kind == now.Kind || was.Kind == ActSaid && now.Kind == ActReplied ||
		was.Kind == ActCalled && (now.Kind == ActAsked || now.Kind == ActAskedPerson)
	step := was.SessionStep == now.SessionStep || was.Kind == ActRefused && was.SessionStep == 0
	return kind && step
}

// propertyViolations is every property the reference breaks over one
// state's prefixes, reads[n] the reference's read at cases[n] (nil: read
// here).
func propertyViolations(cases []prefixCase, reads [][]Activity) []violation {
	var out []violation
	var prev []Activity
	for n, c := range cases {
		var cur []Activity
		if reads != nil {
			cur = reads[n]
		} else {
			cur = c.full()
		}
		acts, actOf, twice := keyedActs(cur)
		for _, k := range twice {
			out = append(out, violation{prop: "keys", at: c, what: "the key " + k + " is not the act's alone (or is empty)"})
		}
		if n > 0 {
			was, wasOf, _ := keyedActs(prev)
			for k, a := range was {
				b, ok := acts[k]
				switch {
				case !ok:
					out = append(out, violation{prop: "keys", at: c, what: fmt.Sprintf("act %s (%s in %s) is gone", k, a.Kind, wasOf[k])})
				case !sameAct(a, b):
					out = append(out, violation{prop: "keys", at: c, what: fmt.Sprintf("act %s was %s at step %d in %s, is %s at step %d in %s", k, a.Kind, a.SessionStep, wasOf[k], b.Kind, b.SessionStep, actOf[k])})
				case b.Pos < a.Pos:
					out = append(out, violation{prop: "pos", at: c, what: fmt.Sprintf("act %s of %s pos %d -> %d", k, wasOf[k], a.Pos, b.Pos)})
				}
			}
		}
		if n == 0 {
			prev = cur
			continue
		}
		byID := map[string]Activity{}
		for _, a := range cur {
			byID[a.ID] = a
		}
		for i, a := range prev {
			b, ok := byID[a.ID]
			if !ok {
				out = append(out, violation{"ids", c, fmt.Sprintf("activity %s (of %s, %d acts) is gone", a.ID, a.Actor, len(a.Acts)), a, Activity{}})
				continue
			}
			if closedActivity(prev, i) {
				if d := activityDiff([]Activity{a}, []Activity{b}); len(d) > 0 {
					out = append(out, violation{"closed", c, fmt.Sprintf("closed activity %s changed: %s", a.ID, strings.Join(d, "; ")), a, b})
				}
			}
			if b.Pos < a.Pos {
				out = append(out, violation{"pos", c, fmt.Sprintf("activity %s pos %d -> %d", a.ID, a.Pos, b.Pos), a, b})
			}
		}
		prev = cur
	}
	return out
}

// The reference at every prefix of every input under every state, each
// read once: the candidate (the walk over the Ledger's rows folded on from
// the previous prefix's fold, as a kept book's are) serves the same, and
// the reference keeps its properties: an
// activity keeps its id, a closed activity its content, an activity and an
// act their pos never decreasing, and an act its key (S22: unique in the
// session, the same act at every longer prefix). Each exception the reference shows is
// named (expectedViolation) with its case; any other fails.
func TestWalkEveryPrefix(t *testing.T) {
	for _, in := range harnessInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			for _, cases := range prefixCases(in) {
				reads := make([][]Activity, len(cases))
				fold := testFold()
				for n, c := range cases {
					reads[n] = c.full()
					v, lrows, _ := fold.advance(c.r, c.rows)
					if d := activityDiff(reads[n], shownActivities(c.r.assembledOverGraded(c.rows, c.grades, v, lrows).book)); len(d) > 0 {
						t.Fatalf("the candidate differs from the reference at %s:\n  %s", c, strings.Join(d, "\n  "))
					}
				}
				for _, v := range propertyViolations(cases, reads) {
					if name := expectedViolation(v); name != "" {
						t.Logf("expected (%s): %s", name, v)
						continue
					}
					t.Errorf("%s", v)
				}
			}
		})
	}
}

// The exceptions the reference shows (docs/2026-11-13-design-activity-assembler.md
// §9, step 2), each a named case. (An idle actor's acts, an inline
// child's or its own door's refusals, are an activity of their own that
// its next activity takes and grows; it is no exception: it is always its
// actor's last activity, so never closed, now that one begun by a refusal
// starts at the refusal's row and sorts there.)
//
//   - late-result: a call's result committed after its activity ended (in
//     a later turn's step: a call neither answered in its turn nor held)
//     fills the call's act in the ended activity: its duration, "Ran" for
//     "Running", the result step's lesser facts as its rest clauses. The
//     generated sessions make it; a node's turn runs a non-held call
//     before its turn ends, so the fixtures do not.
func expectedViolation(v violation) string {
	if v.prop != "closed" {
		return ""
	}
	// late-result: the activity as it was, with every call act that had no
	// result then and has one now taken from the longer prefix, is the
	// activity at the longer prefix
	if len(v.was.Acts) == len(v.now.Acts) {
		patched, any := v.was, false
		patched.Acts = append([]Act{}, v.was.Acts...)
		for k, a := range patched.Acts {
			b := v.now.Acts[k]
			if a.CallID != "" && a.CallID == b.CallID && a.DurationMS == nil && b.DurationMS != nil {
				patched.Acts[k], any = b, true
			}
		}
		if any && len(activityDiff([]Activity{patched}, []Activity{v.now})) == 0 {
			return "late-result"
		}
	}
	return ""
}

// An epoch that passes with no row of the actor's (a claim lost before its
// first step committed, no turn_crashed written) moves the id of the
// activity its idle acts were in (docs/2026-11-13-design-activity-assembler.md §9,
// step 1): front's workspace acts while front is idle are front-1:2 (its
// newest epoch in the ledger, 1, plus one); front's next turn takes epoch
// 3, and the activity that takes the acts is front-1:3. The one exception
// to "an activity keeps its id", with its own ledger.
func TestWalkAnEpochPassingUnseenMovesTheIdleActsActivity(t *testing.T) {
	s, agents, rows := idsFixture()
	rows = rows[:5] // front's turn, then ws's turn while front is idle
	at := rows[len(rows)-1].At.Add(time.Second)
	rows = append(rows,
		domain.LedgerEntry{Pos: 6, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 6, Payload: json.RawMessage(`{"text":"again"}`), At: at, Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}, ForkPoint: true},
		domain.LedgerEntry{Pos: 7, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 6, Payload: json.RawMessage(`{"text":"again"}`), At: at},
		domain.LedgerEntry{Pos: 8, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Epoch: 3, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 3, Step: 1, Final: true}, ForkPoint: true})
	in := &ledgerInput{name: "epoch-unseen", s: s, agents: agents[:2], now: at.Add(time.Minute), rows: rows}
	var ids []violation
	for _, cases := range prefixCases(in) {
		for _, v := range propertyViolations(cases, nil) {
			require.Equal(t, "ids", v.prop, "%s", v)
			ids = append(ids, v)
		}
	}
	require.Len(t, ids, len(stateGrid()), "once under every state")
	for _, v := range ids {
		require.Equal(t, "front-1:2", v.was.ID, "%s", v)
		require.Equal(t, int64(8), v.at.cut, "at the turn that took epoch 3")
		got := v.at.full()
		require.Equal(t, []string{"front-1:1", "front-1:3"}, activityIDsOf(got))
	}
}

// activityIDsOf is the activities' ids in order.
func activityIDsOf(as []Activity) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

// S22's rule for a pending text: the model's text with no call, at a
// ledger that ends there, is told as a said act; when a later step of the
// turn replies, the reply takes the text, and it takes the said act's key,
// so a page holding the key finds the act that tells the same words. A
// judged act's key is its grade's.
func TestWalkAPendingTextsKeyIsTheReplysThatTakesIt(t *testing.T) {
	s, agents, rows := activityFixture()
	at := rows[0].At
	text, _ := json.Marshal([]domain.Item{domain.AssistantText("let me see")})
	rows = append(rows[:2],
		domain.LedgerEntry{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Entries: text}, ForkPoint: true},
		domain.LedgerEntry{Pos: 4, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 2, Final: true}},
		domain.LedgerEntry{Pos: 5, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"open at nine"}`), At: at, ForkPoint: true})
	in := &ledgerInput{name: "pending", s: s, agents: agents, now: at.Add(time.Minute), rows: rows,
		grades: []LedgerGrade{{Eval: "tone", Version: 1, Actors: []string{"front-1"}, FromPos: 1, ToPos: 5, ID: "eu.s1/1/1/on_demand"}, {Eval: "tone", Version: 1, FromPos: 1, ToPos: 5}}}
	cases := prefixCases(in)[1] // at rest
	keyOf := func(c prefixCase, kind string) []string {
		var out []string
		for _, a := range c.full() {
			for _, x := range a.Acts {
				if x.Kind == kind {
					out = append(out, x.Key)
				}
			}
		}
		return out
	}
	require.Equal(t, int64(3), cases[1].cut)
	said := keyOf(cases[1], ActSaid)
	require.Equal(t, []string{"3.1"}, said, "the pending text, told as said at its step's row (the message it heard is 3)")
	whole := cases[len(cases)-1]
	require.Empty(t, keyOf(whole, ActSaid), "the reply took it")
	require.Equal(t, said, keyOf(whole, ActReplied), "and its key")
	require.Equal(t, []string{"grade:eu.s1/1/1/on_demand", "grade:tone@1:1-5"}, keyOf(whole, ActJudged))
	require.Empty(t, propertyViolations(cases, nil))
}

// An activity that begins with a refusal at the door, its actor idle,
// starts at the refusal's own row and sorts there: in the inbox fixture,
// at the ledger cut after the refused_at_door row (36), the activity
// holding it (inbox-2:6) is the session's last, not its first.
func TestWalkAnActivityBegunByADoorRefusalSortsWhereItHappened(t *testing.T) {
	var in *ledgerInput
	for _, c := range capturedInputs(t) {
		if c.name == "inbox" {
			in = &c
		}
	}
	require.NotNil(t, in)
	var seen bool
	for _, c := range prefixCases(in)[0] {
		if c.cut != 36 {
			continue
		}
		seen = true
		got := c.full()
		last := got[len(got)-1]
		require.Equal(t, "inbox.00000000-0000-4000-8000-000000000002:6", last.ID, "the refusal's activity sorts last: %v", activityIDsOf(got))
		require.Empty(t, last.Turns)
		require.Equal(t, ActRefused, last.Acts[0].Kind)
		require.Equal(t, int64(36), last.Pos)
		require.Equal(t, in.rows[35].At, last.StartedAt, "its start is the refusal's own row's time")
	}
	require.True(t, seen, "the cut after the refusal")
}

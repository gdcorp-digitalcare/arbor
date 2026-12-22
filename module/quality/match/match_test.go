package match_test

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/quality/match"
)

// support is a support session: a customer's message to the support root
// (r), which hands it to triage (c), which looks the order up (a call of
// lookup, k1) and asks a worker (g) to check it; the worker reports, triage
// records the lookup's result, labels the session for review and reports,
// and support replies.
//
//	 1 message user_msg → r                  (a write)
//	 2 processed 1 by r  3 step r#1  4 message task → c          (r's turn 1)
//	 5 processed 4 by c  6 step c#1 call lookup  7 message task → g
//	 8 processed 7 by g  9 step g#1 final  10 message report → c  (g's turn)
//	11 processed 10 by c  12 step c#2 result k1, final, label  13 message report → r
//	14 processed 13 by r  15 step r#2 final  16 outbox reply      (r's turn 2)
func support() *ledger {
	l := newLedger().actor("r", "support", "").actor("c", "triage", "r").actor("g", "worker", "c")
	m := l.arrive("r", "user_msg")
	toC := l.commit(step{agent: "r", consume: []int64{m}, final: true, sends: []sent{{to: "c", kind: "task"}}})
	toG := l.commit(step{agent: "c", consume: toC, calls: []call{{id: "k1", name: "lookup"}}, sends: []sent{{to: "g", kind: "task"}}})
	report := l.commit(step{agent: "g", consume: toG, reply: "checked", final: true, sends: []sent{{to: "c", kind: "report"}}})
	toR := l.commit(step{agent: "c", consume: report, calls: []call{{id: "k1", name: "lookup", result: true}}, reply: "found", final: true,
		labels: map[string]string{"review": "needed"}, sends: []sent{{to: "r", kind: "report"}}})
	l.commit(step{agent: "r", consume: toR, reply: "Your order ships Monday.", final: true, sends: []sent{{kind: "reply"}}})
	return l
}

func sorted(ss []match.Slice) []match.Slice {
	out := append([]match.Slice(nil), ss...)
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

// both says the whole match and the stream, fed an entry at a time, yield
// want.
func both(t *testing.T, name, raw string, l *ledger, closed bool, want ...match.Slice) map[string]int64 {
	t.Helper()
	m := match.MustParse(raw)
	if want == nil {
		want = []match.Slice{}
	}
	got := m.Match(l.actors(), l.entries, closed)
	if got == nil {
		got = []match.Slice{}
	}
	assert.Equal(t, sorted(want), sorted(got), "%s: the whole match", name)
	streamed, known := stream(m, l, closed)
	if streamed == nil {
		streamed = []match.Slice{}
	}
	assert.Equal(t, sorted(want), sorted(streamed), "%s: the stream", name)
	return known
}

// Each condition of the vocabulary yields its natural slice
// (docs/2026-11-08-design-eval-v2.md §4): a turn, a call and the step that took its
// result, the turn a message woke, the step that reached a cap, the step
// that set a label, the whole ledger at the close. A slice's fork is the
// end of the write just before the condition's turn.
func TestEachConditionYieldsItsNaturalSlice(t *testing.T) {
	l := support()
	both(t, "triage ran", `{"when":{"actor_ran":{"definition":"triage"}}}`, l, true, slice(5, 13, 4, "c"))
	both(t, "the worker ran", `{"when":{"actor_ran":{"definition":"worker"}}}`, l, true, slice(8, 10, 7, "g"))
	both(t, "support ran twice", `{"when":{"actor_ran":{"definition":"support"}}}`, l, true, slice(2, 4, 1, "r"), slice(14, 16, 13, "r"))
	both(t, "lookup called", `{"when":{"tool_called":{"name":"lookup"}}}`, l, true, slice(5, 13, 4, "c"))
	both(t, "no refund", `{"when":{"tool_called":{"name":"refund"}}}`, l, true)
	both(t, "the customer wrote", `{"when":{"message_arrived":{"kind":"user_msg","root":"support"}}}`, l, true, slice(2, 4, 1, "r"))
	both(t, "a report at the root", `{"when":{"message_arrived":{"kind":"report","root":"support"}}}`, l, true, slice(14, 16, 13, "r"))
	both(t, "a message to a child is no root's", `{"when":{"message_arrived":{"kind":"task","root":"triage"}}}`, l, true)
	both(t, "the label set", `{"when":{"label_set":{"key":"review","value":"needed"}}}`, l, true, slice(11, 13, 4, "c"))
	both(t, "another value", `{"when":{"label_set":{"key":"review","value":"done"}}}`, l, true)
	both(t, "no cap", `{"when":{"cap_fired":{}}}`, l, true)
	both(t, "closed", `{"when":{"session_closed":{}}}`, l, true, slice(1, 16, 0))
	both(t, "open", `{"when":{"session_closed":{}}}`, l, false)

	capped := support()
	capped.commit(step{agent: "r", reply: "one more", cap: true})
	both(t, "a cap fired", `{"when":{"cap_fired":{}}}`, capped, false, slice(17, 18, 16, "r"))
}

// A slice is known the moment it completes: the stream yields a turn at
// the end of its final step's write, not before and not at the end.
func TestTheStreamKnowsAMatchWhenItsSliceCompletes(t *testing.T) {
	l := support()
	known := both(t, "triage ran", `{"when":{"actor_ran":{"definition":"triage"}}}`, l, false, slice(5, 13, 4, "c"))
	assert.Equal(t, int64(13), known[key(slice(5, 13, 4, "c"))])
	known = both(t, "the customer wrote", `{"when":{"message_arrived":{"kind":"user_msg","root":"support"}}}`, l, false, slice(2, 4, 1, "r"))
	assert.Equal(t, int64(4), known[key(slice(2, 4, 1, "r"))])
	known = both(t, "closed", `{"when":{"session_closed":{}}}`, l, true, slice(1, 16, 0))
	assert.Equal(t, int64(-1), known[key(slice(1, 16, 0))], "the close is known at the end of the read")
}

// A turn still running, a call with no result yet: no slice, in either
// reader.
func TestAnUnfinishedSliceIsNoMatch(t *testing.T) {
	l := newLedger().actor("r", "support", "")
	m := l.arrive("r", "user_msg")
	l.commit(step{agent: "r", consume: []int64{m}, calls: []call{{id: "k1", name: "refund"}}})
	both(t, "the turn runs", `{"when":{"actor_ran":{"definition":"support"}}}`, l, false)
	both(t, "the call waits", `{"when":{"tool_called":{"name":"refund"}}}`, l, false)
	both(t, "the message's turn runs", `{"when":{"message_arrived":{"kind":"user_msg","root":"support"}}}`, l, false)
}

// and keeps its first operand's slices where every other operand overlaps
// it (the same actor, unless one is the whole session); a not operand,
// where it does not; or is the union.
func TestConditionsCompose(t *testing.T) {
	l := support()
	both(t, "triage called lookup", `{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"tool_called":{"name":"lookup"}}]}}`, l, true,
		slice(5, 13, 4, "c"))
	both(t, "triage never escalated", `{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"not":{"tool_called":{"name":"escalate"}}}]}}`, l, true,
		slice(5, 13, 4, "c"))
	both(t, "triage escalated", `{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"tool_called":{"name":"escalate"}}]}}`, l, true)
	both(t, "triage asked for no review", `{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"not":{"label_set":{"key":"review","value":"needed"}}}]}}`, l, true)
	both(t, "another actor's call is not triage's", `{"when":{"and":[{"actor_ran":{"definition":"worker"}},{"tool_called":{"name":"lookup"}}]}}`, l, true)
	both(t, "support's turns in a closed session", `{"when":{"and":[{"actor_ran":{"definition":"support"}},{"session_closed":{}}]}}`, l, true,
		slice(2, 4, 1, "r"), slice(14, 16, 13, "r"))
	both(t, "not while it is open", `{"when":{"and":[{"actor_ran":{"definition":"support"}},{"session_closed":{}}]}}`, l, false)
	both(t, "support's turns while it is open", `{"when":{"and":[{"actor_ran":{"definition":"support"}},{"not":{"session_closed":{}}}]}}`, l, false,
		slice(2, 4, 1, "r"), slice(14, 16, 13, "r"))
	both(t, "the worker or triage", `{"when":{"or":[{"actor_ran":{"definition":"worker"}},{"actor_ran":{"definition":"triage"}}]}}`, l, true,
		slice(8, 10, 7, "g"), slice(5, 13, 4, "c"))
	both(t, "one slice once", `{"when":{"or":[{"actor_ran":{"definition":"triage"}},{"actor_ran":{"definition":"triage"}}]}}`, l, true,
		slice(5, 13, 4, "c"))
	both(t, "a compound inside", `{"when":{"and":[{"actor_ran":{"definition":"support"}},{"or":[{"message_arrived":{"kind":"report","root":"support"}},{"tool_called":{"name":"refund"}}]}]}}`, l, true,
		slice(14, 16, 13, "r"))
}

// once is the first match in the ledger only.
func TestOnceIsTheFirstMatch(t *testing.T) {
	l := support()
	both(t, "support's first turn", `{"when":{"actor_ran":{"definition":"support"}},"once":true}`, l, true, slice(2, 4, 1, "r"))
}

// The window widens: over the subtree until the parent's next step, over
// the next N steps, to the close; one that reaches past the end of an open
// session's read is graded as it stands, partial.
func TestTheWindowWidens(t *testing.T) {
	// triage hands off and ends its turn; the worker runs; support steps
	// again only after the worker's report has reached triage's next turn
	l := newLedger().actor("r", "support", "").actor("c", "triage", "r").actor("g", "worker", "c")
	m := l.arrive("r", "user_msg")
	toC := l.commit(step{agent: "r", consume: []int64{m}, final: true, sends: []sent{{to: "c", kind: "task"}}})              // 2-4
	toG := l.commit(step{agent: "c", consume: toC, final: true, sends: []sent{{to: "g", kind: "task"}}})                     // 5-7
	rep := l.commit(step{agent: "g", consume: toG, reply: "checked", final: true, sends: []sent{{to: "c", kind: "report"}}}) // 8-10
	toR := l.commit(step{agent: "c", consume: rep, reply: "found", final: true, sends: []sent{{to: "r", kind: "report"}}})   // 11-13
	l.commit(step{agent: "r", consume: toR, reply: "done", final: true, sends: []sent{{kind: "reply"}}})                     // 14-16

	both(t, "natural", `{"when":{"actor_ran":{"definition":"triage"}}}`, l, true, slice(5, 7, 4, "c"), slice(11, 13, 10, "c"))
	both(t, "the subtree", `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"subtree"}}`, l, true,
		slice(5, 13, 4, "c", "g"), slice(11, 13, 10, "c"))
	both(t, "two steps past", `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"steps","steps":2}}`, l, true,
		slice(5, 13, 4, "c", "g"), slice(11, 16, 10, "c", "r"))
	both(t, "to the close", `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"close"}}`, l, true,
		slice(5, 16, 4, "c"), slice(11, 16, 10, "c"))
	partial := func(s match.Slice) match.Slice { s.Partial = true; return s }
	both(t, "to the close of an open session", `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"close"}}`, l, false,
		partial(slice(5, 16, 4, "c")), partial(slice(11, 16, 10, "c")))
	both(t, "more steps than the read holds", `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"steps","steps":3}}`, l, false,
		slice(5, 16, 4, "c", "g", "r"), partial(slice(11, 16, 10, "c", "r")))
	both(t, "a root's subtree reaches the close", `{"when":{"actor_ran":{"definition":"support"}},"window":{"extend":"subtree"}}`, l, true,
		slice(2, 16, 1, "r", "c", "g"), slice(14, 16, 13, "r"))
}

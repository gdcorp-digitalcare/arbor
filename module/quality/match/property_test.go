package match_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// genLedger is a random session: two roots (support, desk), a triage
// child under each, a worker under the first triage; writes of client
// messages, steps (consuming what waits for their actor, calling tools and
// taking results, setting labels, ending turns, sending to each other and
// to the outside, reaching a cap) and the odd kernel write; sometimes a
// last write the read caught before its end.
func genLedger(r *rand.Rand) *ledger {
	l := newLedger().actor("r", "support", "").actor("d", "desk", "").actor("c", "triage", "r").actor("g", "worker", "c").actor("h", "triage", "d")
	ids := []string{"r", "d", "c", "g", "h"}
	waiting := map[string][]int64{}
	open := map[string][]call{}
	calls := 0
	pick := func(xs []string) string { return xs[r.IntN(len(xs))] }
	for range 4 + r.IntN(36) {
		switch n := r.IntN(10); {
		case n < 2:
			to := pick([]string{"r", "d"})
			waiting[to] = append(waiting[to], l.arrive(to, pick([]string{"user_msg", "client_event"})))
		case n < 9:
			a := pick(ids)
			s := step{agent: a, final: r.IntN(5) < 2}
			for _, seq := range waiting[a] {
				if r.IntN(3) > 0 {
					s.consume = append(s.consume, seq)
				}
			}
			var rest []int64
			for _, seq := range waiting[a] {
				if !contains(s.consume, seq) {
					rest = append(rest, seq)
				}
			}
			waiting[a] = rest
			var still []call
			for _, c := range open[a] {
				if r.IntN(2) == 0 {
					s.calls = append(s.calls, call{id: c.id, name: c.name, result: true})
				} else {
					still = append(still, c)
				}
			}
			open[a] = still
			if r.IntN(3) == 0 {
				calls++
				c := call{id: fmt.Sprintf("k%d", calls), name: pick([]string{"lookup", "refund"})}
				s.calls = append(s.calls, c)
				if r.IntN(3) == 0 {
					s.calls = append(s.calls, call{id: c.id, name: c.name, result: true})
				} else {
					open[a] = append(open[a], c)
				}
			}
			if r.IntN(5) == 0 {
				s.labels = map[string]string{"review": pick([]string{"needed", "done"})}
			}
			if r.IntN(3) == 0 {
				s.reply = "hi"
			}
			for range r.IntN(3) {
				if r.IntN(3) == 0 {
					s.sends = append(s.sends, sent{kind: "reply"})
					continue
				}
				s.sends = append(s.sends, sent{to: pick(ids), kind: pick([]string{"task", "report", "user_msg"})})
			}
			s.cap = r.IntN(8) == 0
			for i, seq := range l.commit(s) {
				to := s.sends[0].to
				for _, x := range s.sends {
					if x.to != "" {
						if i == 0 {
							to = x.to
							break
						}
						i--
					}
				}
				waiting[to] = append(waiting[to], seq)
			}
		default:
			// a kernel write of no step: a fact, sometimes a cap's
			l.row(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: "status", FromAgent: pick(ids), Payload: json.RawMessage(`{}`)})
			if r.IntN(2) == 0 {
				l.row(domain.LedgerEntry{Entry: "outbox", Kind: domain.TypeCapReached, FromAgent: pick(ids), Payload: json.RawMessage(`{"counter":"steps"}`)})
			}
			l.end()
		}
	}
	if r.IntN(8) == 0 && len(l.entries) > 0 {
		l.entries[len(l.entries)-1].ForkPoint = false
	}
	return l
}

func contains(xs []int64, x int64) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}

// genCondition is a random condition of depth at most depth.
func genCondition(r *rand.Rand, depth int) map[string]any {
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	if depth > 0 && r.IntN(3) == 0 {
		n := 2 + r.IntN(2)
		var items []any
		and := r.IntN(2) == 0
		for i := range n {
			c := genCondition(r, depth-1)
			if and && i > 0 && r.IntN(2) == 0 {
				c = map[string]any{"not": c}
			}
			items = append(items, c)
		}
		if and {
			return map[string]any{"and": items}
		}
		return map[string]any{"or": items}
	}
	switch r.IntN(6) {
	case 0:
		return map[string]any{"actor_ran": map[string]any{"definition": pick("support", "desk", "triage", "worker")}}
	case 1:
		return map[string]any{"tool_called": map[string]any{"name": pick("lookup", "refund")}}
	case 2:
		return map[string]any{"message_arrived": map[string]any{"kind": pick("user_msg", "client_event", "task"), "root": pick("support", "desk")}}
	case 3:
		return map[string]any{"cap_fired": map[string]any{}}
	case 4:
		return map[string]any{"session_closed": map[string]any{}}
	}
	return map[string]any{"label_set": map[string]any{"key": "review", "value": pick("needed", "done")}}
}

func genMatcher(r *rand.Rand) match.Matcher {
	m := map[string]any{"when": genCondition(r, 2)}
	if r.IntN(4) == 0 {
		m["once"] = true
	}
	switch r.IntN(5) {
	case 1:
		m["window"] = map[string]any{"extend": "subtree"}
	case 2:
		m["window"] = map[string]any{"extend": "steps", "steps": 1 + r.IntN(3)}
	case 3:
		m["window"] = map[string]any{"extend": "close"}
	}
	raw, _ := json.Marshal(m)
	return match.MustParse(string(raw))
}

// The two readers agree (docs/2026-11-08-design-eval-v2.md §4: one interpreter for a
// monitor fed step by step, a replay read at its end and the search over
// history): over generated ledgers and matchers, open and closed, the
// stream fed one entry at a time and then ended yields exactly the slices
// the whole match finds.
func TestTheStreamAgreesWithTheWholeMatch(t *testing.T) {
	r := rand.New(rand.NewPCG(2026, 1108))
	matched := 0
	for i := range 3000 {
		l := genLedger(r)
		m := genMatcher(r)
		closed := r.IntN(2) == 0
		whole := m.Match(l.actors(), l.entries, closed)
		streamed, _ := stream(m, l, closed)
		if len(whole) == 0 {
			whole = nil
		}
		raw, _ := json.Marshal(m)
		require.Equal(t, sorted(whole), sorted(streamed), "case %d: %s closed=%v over %d entries", i, raw, closed, len(l.entries))
		if len(whole) > 0 {
			matched++
		}
	}
	require.Greater(t, matched, 600, "the generator makes matches often enough to mean something")
}

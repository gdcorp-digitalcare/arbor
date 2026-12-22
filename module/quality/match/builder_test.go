package match_test

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

var t0 = time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)

// ledger builds a session's ledger as the kernel writes one: each write a
// run of rows in position order, its last marked the end of a write
// (ForkPoint); a step's commit its consumptions, the step, then what it
// sent.
type ledger struct {
	pos     int64
	entries []domain.LedgerEntry
	agents  []domain.Agent
	steps   map[string]int
	kinds   map[int64]string
}

func newLedger() *ledger { return &ledger{steps: map[string]int{}, kinds: map[int64]string{}} }

// actor adds an actor of the definition, under parent ("" a root).
func (l *ledger) actor(id, def, parent string) *ledger {
	l.agents = append(l.agents, domain.Agent{ID: id, SessionID: "s1", ParentID: parent, DefinitionURN: "shop:" + def + ":1",
		Status: domain.AgentRunning, State: json.RawMessage(`{}`), CreatedAt: t0})
	return l
}

func (l *ledger) actors() match.Actors { return match.ActorsOf(l.agents) }

func (l *ledger) row(e domain.LedgerEntry) int64 {
	l.pos++
	e.Pos, e.At = l.pos, t0.Add(time.Duration(l.pos)*time.Second)
	l.entries = append(l.entries, e)
	return l.pos
}

func (l *ledger) end() { l.entries[len(l.entries)-1].ForkPoint = true }

// arrive is a client's message to an actor, a write of its own: its seq.
func (l *ledger) arrive(to, kind string) int64 {
	p := l.row(domain.LedgerEntry{Entry: "message", Kind: kind, ToAgent: to, Payload: json.RawMessage(`{"text":"hello"}`)})
	l.entries[len(l.entries)-1].Seq = p
	l.kinds[p] = kind
	l.end()
	return p
}

// call is a function call a step records, or its result (result true).
type call struct {
	id, name string
	result   bool
}

// sent is a row a step's write adds: a message to an actor (to), or an
// outbox entry of the kind.
type sent struct {
	to, kind string
}

// step is one step's commit.
type step struct {
	agent   string
	consume []int64
	calls   []call
	reply   string
	final   bool
	labels  map[string]string
	sends   []sent
	cap     bool
	state   string
	items   []map[string]any // more recorded items, as they are written
}

// commit writes the step's write; the seqs of the messages it sent.
func (l *ledger) commit(s step) []int64 {
	for _, seq := range s.consume {
		l.row(domain.LedgerEntry{Entry: "processed", Kind: l.kinds[seq], ToAgent: s.agent, Seq: seq})
	}
	l.steps[s.agent]++
	var items []map[string]any
	for _, c := range s.calls {
		if c.result {
			items = append(items, map[string]any{"type": "function_call_result", "callId": c.id, "name": c.name, "status": "completed", "output": "done"})
		} else {
			items = append(items, map[string]any{"type": "function_call", "callId": c.id, "name": c.name, "status": "completed", "arguments": `{"order":"A1"}`})
		}
	}
	if s.reply != "" {
		items = append(items, map[string]any{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": s.reply}}})
	}
	items = append(items, s.items...)
	if items == nil {
		items = []map[string]any{}
	}
	raw, _ := json.Marshal(items)
	ts := &domain.TurnStep{AgentID: s.agent, Epoch: 1, Step: l.steps[s.agent], Entries: raw, Processed: s.consume, Final: s.final, CommittedAt: t0}
	if s.labels != nil {
		ts.Notes = append(ts.Notes, domain.LabelsNote(s.labels))
	}
	if s.state != "" {
		ts.Notes = append(ts.Notes, domain.StateNote(json.RawMessage(s.state)))
	}
	p := l.row(domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: s.agent, Epoch: 1, Step: ts})
	ts.Pos = p
	var seqs []int64
	for _, x := range s.sends {
		if x.to != "" {
			q := l.row(domain.LedgerEntry{Entry: "message", Kind: x.kind, FromAgent: s.agent, ToAgent: x.to, Payload: json.RawMessage(`{"text":"over to you"}`)})
			l.entries[len(l.entries)-1].Seq = q
			l.kinds[q] = x.kind
			seqs = append(seqs, q)
			continue
		}
		l.row(domain.LedgerEntry{Entry: "outbox", Kind: x.kind, FromAgent: s.agent, Payload: json.RawMessage(`{"text":"` + s.reply + `"}`)})
	}
	if s.cap {
		body, _ := json.Marshal(domain.CapReached{Counter: domain.CounterCostMicros, Scope: domain.CapSession, At: 100, Spent: 120, Action: domain.CapStop})
		l.row(domain.LedgerEntry{Entry: "outbox", Kind: domain.TypeCapReached, FromAgent: s.agent, Payload: body})
	}
	l.end()
	return seqs
}

// at is the position of the n-th row (1 first).
func (l *ledger) last() int64 { return l.pos }

// slice is a slice for an expectation.
func slice(from, to, fork int64, actors ...string) match.Slice {
	return match.Slice{From: from, To: to, Fork: fork, Actors: actors}
}

// stream feeds the ledger to a stream one entry at a time, then ends it,
// and says at which entry each slice was known.
func stream(m match.Matcher, l *ledger, closed bool) (all []match.Slice, knownAt map[string]int64) {
	s := m.Stream(l.actors())
	knownAt = map[string]int64{}
	for _, e := range l.entries {
		for _, got := range s.Feed(e) {
			all = append(all, got)
			knownAt[key(got)] = e.Pos
		}
	}
	for _, got := range s.End(closed) {
		all = append(all, got)
		knownAt[key(got)] = -1
	}
	return all, knownAt
}

func key(s match.Slice) string { return fmt.Sprintf("%d-%d-%v-%v", s.From, s.To, s.Actors, s.Partial) }

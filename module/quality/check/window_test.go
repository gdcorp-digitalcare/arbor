package check_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// windowSession is support (r) handing to triage (c) and replying after:
//
//	1 message user_msg → r   2 processed  3 step r#1 (sends task to c)  4 message task → c
//	5 processed  6 step c#1 call refund {order: A1}, state {refunded: true}, cost 30  7 outbox say
//	8 step c#2 final, cost 20  9 outbox say "refunded"
//	10 step r#2 final  11 outbox reply
//	12 step c#3 final, state {refunded: false}
func windowSession() domain.SessionSnapshot {
	t0 := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	step := func(pos int64, agent string, n int, items string, final bool, state string, cost int64, processed ...int64) domain.LedgerEntry {
		st := &domain.TurnStep{AgentID: agent, Epoch: 1, Step: n, Pos: pos, Entries: raw(items), Processed: processed, Final: final,
			Meter: domain.Meter{domain.CounterCostMicros: cost}, CommittedAt: t0}
		if state != "" {
			st.Notes = []domain.Note{domain.StateNote(raw(state))}
		}
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, FromAgent: agent, Step: st}
	}
	fp := func(e domain.LedgerEntry) domain.LedgerEntry { e.ForkPoint = true; return e }
	entries := []domain.LedgerEntry{
		fp(domain.LedgerEntry{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "r", Seq: 1, Payload: raw(`{"text":"refund A1"}`)}),
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "r", Seq: 1},
		step(3, "r", 1, `[]`, false, "", 5, 1),
		fp(domain.LedgerEntry{Pos: 4, Entry: "message", Kind: "task", FromAgent: "r", ToAgent: "c", Seq: 4, Payload: raw(`{"order":"A1"}`)}),
		{Pos: 5, Entry: "processed", Kind: "task", ToAgent: "c", Seq: 4},
		step(6, "c", 1, `[{"type":"function_call","callId":"k1","name":"refund","arguments":"{\"order\":\"A1\"}"}]`, false, `{"refunded":true}`, 30, 4),
		fp(domain.LedgerEntry{Pos: 7, Entry: "outbox", Kind: "say", FromAgent: "c", Payload: raw(`{"text":"on it"}`)}),
		step(8, "c", 2, `[{"type":"function_call_result","callId":"k1","name":"refund","output":"ok"}]`, true, "", 20),
		fp(domain.LedgerEntry{Pos: 9, Entry: "outbox", Kind: "say", FromAgent: "c", Payload: raw(`{"text":"refunded"}`)}),
		step(10, "r", 2, `[]`, true, "", 5),
		fp(domain.LedgerEntry{Pos: 11, Entry: "outbox", Kind: "reply", FromAgent: "r", Payload: raw(`{"text":"done"}`)}),
		fp(step(12, "c", 3, `[]`, true, `{"refunded":false}`, 1)),
	}
	agents := []domain.Agent{
		{ID: "r", SessionID: "s1", DefinitionURN: "shop:support:1", State: raw(`{}`)},
		{ID: "c", SessionID: "s1", ParentID: "r", DefinitionURN: "shop:triage:1", State: raw(`{"refunded":false}`)},
	}
	return domain.SessionSnapshot{Session: domain.Session{ID: "s1", EntryAgent: "r"}, Agents: agents, Entries: entries, Head: 12}
}

// Checks read a window (docs/2026-11-08-design-eval-v2.md §4: "checks read the window
// only"), not a case: the steps from its first position to its last, a
// check with no actor reading the window's own actor; an actor that took
// no step in it is na; the meter sums the window's steps; a state check is
// na when the actor stepped past the window, the state it holds now no
// longer the window's.
func TestChecksReadAWindow(t *testing.T) {
	snap := windowSession()
	checks, err := check.ParseList(json.RawMessage(`[
		{"slot":"recorded","call":"refund","args":{"order":"A1"}},
		{"slot":"sent","kind":"say","match":"refunded"},
		{"slot":"meter","counter":"cost_micros","max":50},
		{"slot":"meter","counter":"cost_micros","max":49},
		{"slot":"consumed","kind":"user_msg","actor":"support"},
		{"slot":"state","path":"$.refunded","equals":true}
	]`))
	require.NoError(t, err)
	side := check.WindowSide(snap, 5, 9, "c")
	var got []check.Status
	for _, v := range check.Evaluate(checks, side, nil) {
		got = append(got, v.Status)
	}
	assert.Equal(t, []check.Status{check.Pass, check.Pass, check.Pass, check.Fail, check.NA, check.NA}, got)
	verdicts := check.Evaluate(checks, side, nil)
	assert.Contains(t, verdicts[5].Reason, "stepped past the window", "%+v", verdicts[5])

	// the window to the end: the state is the window's, and the root's
	// first step is outside it still (its second is in it)
	side = check.WindowSide(snap, 5, 12, "c")
	verdicts = check.Evaluate(checks, side, nil)
	assert.Equal(t, check.Fail, verdicts[5].Status, "the state the window ended with: refunded false, %+v", verdicts[5])
	assert.Equal(t, check.Fail, verdicts[4].Status, "support's step in the window consumed no user_msg: its consumption is before the window")

	// no subject: the entry root, as a whole session's window reads it
	side = check.WindowSide(snap, 1, 12, "")
	assert.Equal(t, check.Pass, check.Evaluate(checks[4:5], side, nil)[0].Status)
}

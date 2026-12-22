package usecase

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The shapes of session the books' estimate is held to (session_activity_estimate_test.go):
// the long ledger (longLedger) and these, built by the same hand: turns of the front
// with k tool steps and pad bytes in every payload.

// shapedLedger is a ledger of turns of the front: each a customer's message
// (pad bytes of text), its consumption, k steps (each a tool call and its
// result, pad bytes of arguments and output; the last a text of pad bytes
// too) and the reply: 3+k rows a turn, until n rows. k = 1, pad = 0 is a
// session of small turns; a large k of tiny steps; a large pad of few large
// payloads.
func shapedLedger(n, k, pad int) ledgerInput {
	s, agents, _ := activityFixture()
	at := s.CreatedAt
	text := strings.Repeat("x", pad)
	var rows []domain.LedgerEntry
	pos := int64(0)
	next := func(e domain.LedgerEntry) int64 {
		pos++
		e.Pos, e.At = pos, at
		rows = append(rows, e)
		return pos
	}
	var turn int64
	for len(rows) < n {
		turn++
		msg, _ := json.Marshal(map[string]string{"text": "again " + text})
		seq := next(domain.LedgerEntry{Entry: "message", Kind: "user_msg", ToAgent: "front-1", Payload: msg, ForkPoint: true})
		rows[len(rows)-1].Seq = seq
		next(domain.LedgerEntry{Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: seq, Payload: msg})
		for i := 1; i <= k; i++ {
			id := fmt.Sprintf("k%d-%d", turn, i)
			out, _ := json.Marshal("result " + text)
			items := []domain.Item{{Type: domain.ItemFunctionCall, CallID: id, Name: "lookup", Arguments: `{"q":"` + text + `"}`},
				{Type: domain.ItemFunctionCallResult, CallID: id, Name: "lookup", Output: out}}
			if i == k {
				items = append(items, domain.AssistantText("done "+text))
			}
			raw, _ := json.Marshal(items)
			next(domain.LedgerEntry{Entry: domain.EntryStep, FromAgent: "front-1", ForkPoint: i < k,
				Step: &domain.TurnStep{AgentID: "front-1", Epoch: turn, Step: i, Final: i == k, Entries: raw}})
		}
		reply, _ := json.Marshal(map[string]string{"text": "done " + text})
		next(domain.LedgerEntry{Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: reply, ForkPoint: true})
	}
	agents[0].Epoch, agents[0].FinalEpoch = turn, turn
	return ledgerInput{name: fmt.Sprintf("shaped-k%d-pad%d", k, pad), s: s, agents: agents, now: rows[len(rows)-1].At.Add(time.Minute), rows: rows}
}

package domain

import "encoding/json"

// A pass (docs/2026-10-04-design-agent.md decision 1): a batch that does not complete
// what the agent waits for, its held calls answered or its joined children
// reported, is consumed and recorded, and the turn ends with no model call.
// The loop decides it as it reads the batch; the SDK's agent asks first
// (TurnPasses), so a pass runs none of the hooks of a turn.

// JoinWakeID is the join a deadline wake belongs to ("" for any other
// message).
func JoinWakeID(m Message) string {
	var p struct {
		Join string `json:"join"`
	}
	_ = json.Unmarshal(m.Payload, &p)
	return p.Join
}

// StaleJoinWake reports whether m is a join's deadline wake that is not the
// pending join's in state (the join was met, or moved, before it came due).
func StaleJoinWake(state json.RawMessage, m Message) bool {
	if !IsJoinTimeout(m) {
		return false
	}
	join, pending := JoinOf(state)
	return !pending || JoinWakeID(m) != join.ID
}

// JoinPasses reports whether a batch passes under the pending join in
// state: the batch is nothing but child reports, and some joined child is
// still to report after it. Anything else (the join's deadline wake, a user
// message, a child's event, a note, a tap) runs the turn; so does a batch
// that completes the join.
func JoinPasses(state json.RawMessage, msgs []Message) bool {
	join, pending := JoinOf(state)
	if !pending || len(msgs) == 0 {
		return false
	}
	reported := map[string]bool{}
	for _, m := range msgs {
		if m.Kind != KindChildReport || m.FromAgent == "" {
			return false
		}
		reported[m.FromAgent] = true
	}
	for _, c := range join.Children {
		if !reported[c] {
			return true
		}
	}
	return false
}

// TurnPasses reports whether an agent's turn over batch, a turn that
// resumes nothing, is a pass, read before anything of it runs: with held
// calls in state, a batch that does not answer every one (HoldState.
// Completes); else, under a pending join, a batch of child reports that
// leaves a joined child unreported, stale deadline wakes aside. It never
// says pass where the loop does not; a resumed turn is the loop's to read.
func TurnPasses(state json.RawMessage, batch []Message) bool {
	if len(batch) == 0 {
		return false
	}
	if h, ok := HeldOf(state); ok {
		return !h.Completes(batch)
	}
	kept := make([]Message, 0, len(batch))
	for _, m := range batch {
		if !StaleJoinWake(state, m) {
			kept = append(kept, m)
		}
	}
	return JoinPasses(state, kept)
}

// TurnSettles reports whether an agent's turn over batch completes the held
// calls in state (HoldState.Completes): a hook that answers such a turn in
// the loop's place (the SDK's beforeTurn) has the loop settle the record
// first (LoopRequest.Settle, defect pass P2), so the answer is applied and
// not only journaled. False with no calls held.
func TurnSettles(state json.RawMessage, batch []Message) bool {
	h, ok := HeldOf(state)
	return ok && len(batch) > 0 && h.Completes(batch)
}

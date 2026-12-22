package domain

import (
	"encoding/json"
	"strings"
)

// A fork's mark (model.md §2.12): the fork use case writes params.fork,
//
//	params.fork = {"from": origin, "at": pos, "revision"?, "label"?, "replay"?, "overlay"?, "until"?}
//
// and the replay's table of intercepts beside it (params.intercepts,
// intercept.go): who answers its model calls and its tools is the table's,
// never the node's, and is invisible to the model: only the audit and the
// ledger say a call was answered from the record, stubbed or refused.

// LedgerEventForkReplayed records a tool call a fork answered from the
// origin's journal instead of running it (ForkReplayedPayload).
const LedgerEventForkReplayed = "fork_replayed"

// ForkReplayedPayload is a fork_replayed event's payload: the fork's call
// and the origin's call whose result answered it.
type ForkReplayedPayload struct {
	AgentID      string `json:"agent_id"`
	Tool         string `json:"tool"`
	CallID       string `json:"call_id"`
	OriginCallID string `json:"origin_call_id"`
}

// ForkParams is params.fork of a forked session.
type ForkParams struct {
	From string `json:"from"`
	At   int64  `json:"at"`
	// Revision is the revision the fork runs when it was taken onto one
	// (ForkSession's Revision or Label, resolved): 0 when it runs its
	// origin's. Label is the label it was named by, if any.
	Revision int    `json:"revision,omitempty"`
	Label    string `json:"label,omitempty"`
	// Replay says the fork is a replay (model.md §2.12 "Replays").
	Replay bool `json:"replay,omitempty"`
	// Overlay is what the fork put over the definition it runs (model.md
	// §2.12 "An overlay"), Until how far past its point it may go ("An
	// until"; its stop is one of the fork's session caps).
	Overlay Overlay `json:"overlay,omitempty"`
	Until   *Until  `json:"until,omitempty"`
	// Branch is where a replay fork left the record: never written with
	// the fork (the branch is found later, in a turn); a read fills it from
	// the fork's replay_branched fact (ReplayBranchOf).
	Branch *ReplayBranch `json:"branch,omitempty"`
}

// LedgerEventReplayBranched is the fact a replay fork writes at its branch
// point (ReplayBranch), with the step that made the first model request
// its record did not hold. A root's outbox shows it as well.
const LedgerEventReplayBranched = "replay_branched"

// ReplayBranch is a replay fork's branch point: the actor whose model
// request the record did not hold (its id in the fork, its definition and
// the epoch and model call of the turn), the recorded request nearest to
// it (Exchange, an exchange ref of the origin; "" when the origin recorded
// none of that definition left to match) and which parts of the request
// differed from it (ReplayParts). A reader adds where the fact is: its
// position (Pos) and the step it committed with (Step).
type ReplayBranch struct {
	Agent      string   `json:"agent"`
	Definition string   `json:"definition"`
	Epoch      int64    `json:"epoch"`
	Call       int      `json:"call"`
	Exchange   string   `json:"exchange,omitempty"`
	Diff       []string `json:"diff"`
	// Item is the index of the first item that differed when items did
	// (-1 otherwise).
	Item   int   `json:"item"`
	Strict bool  `json:"strict,omitempty"`
	Pos    int64 `json:"pos,omitempty"`
	Step   int   `json:"step,omitempty"`
}

// The parts of a model request a replay compares (ReplayBranch.Diff).
const (
	ReplayPartModel        = "model"
	ReplayPartInstructions = "instructions"
	ReplayPartItems        = "items"
	ReplayPartTools        = "tools"
	ReplayPartOptions      = "options"
	ReplayPartPurpose      = "purpose"
	// ReplayPartUnrecorded is a branch with nothing to compare against:
	// the origin recorded no request of the definition left to answer from.
	ReplayPartUnrecorded = "unrecorded"
)

// ReplayBranchOf is the first replay_branched fact among a session's
// ledger rows, with its position and the step its write committed (the
// newest step of its agent at or before it), or nil when there is none.
func ReplayBranchOf(entries []LedgerEntry) *ReplayBranch {
	for i, e := range entries {
		if e.Entry != EntryEvent || e.Kind != LedgerEventReplayBranched {
			continue
		}
		var b ReplayBranch
		if json.Unmarshal(e.Payload, &b) != nil {
			continue
		}
		b.Pos = e.Pos
		for j := i - 1; j >= 0; j-- {
			if st := entries[j].Step; entries[j].Entry == EntryStep && st != nil && st.AgentID == b.Agent {
				b.Step = st.Step
				break
			}
		}
		return &b
	}
	return nil
}

// ForkOf reads a session's params: ok when the session is a fork. A fork
// key that does not parse is still a fork (its tools recorded).
func ForkOf(params json.RawMessage) (ForkParams, bool) {
	var p struct {
		Fork json.RawMessage `json:"fork"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil {
		return ForkParams{}, false
	}
	if raw := strings.TrimSpace(string(p.Fork)); raw == "" || raw == "null" {
		return ForkParams{}, false
	}
	var f ForkParams
	if json.Unmarshal(p.Fork, &f) != nil {
		return ForkParams{}, true
	}
	return f, true
}

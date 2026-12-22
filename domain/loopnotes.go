package domain

import (
	"encoding/json"
	"strings"
)

// The loop's notes (docs/2026-10-04-design-agent.md decision 3, docs/core-model.md
// "Replay"): what the loop says about its own turn (the window was
// compacted, a skill was loaded, a model call failed, a guardrail acted, a
// held call was asked or answered) is a recorded entry of the agent's own
// ledger, a Note beside the step's items, of a type the loop chooses:
// "loop.<kind>". The kernel defines none of them and ignores them all. What
// something outside the agent must hear (a parent, an operator's alarm, the
// supervisor, a memory service) the loop also emits, as an entry for no
// participant of the kind's own name, so a binding hears it as before.
//
// The kinds keep their names (LedgerEventCompacted, ...); the types live
// here, not in the loop's package, because the script host (the SDK's
// agent()) records the notes the loop hands it and those its own hooks
// make (a model failure, an extraction), and may import only domain.

// LoopNotePrefix is the namespace of the loop's note types.
const LoopNotePrefix = "loop."

// LoopNoteType is the note type of one of the loop's kinds.
func LoopNoteType(kind string) string { return LoopNotePrefix + kind }

// LoopNoteKind is the loop's kind a note type names; ok is false for a type
// outside the loop's namespace.
func LoopNoteKind(typ string) (string, bool) { return strings.CutPrefix(typ, LoopNotePrefix) }

// loopKinds are the loop's own kinds, each with whether it is also emitted
// (something outside the agent must hear it).
var loopKinds = map[string]bool{
	// recorded only: the loop's own account of its turn
	LedgerEventCompacted:         false,
	LedgerEventFoldFailed:        false,
	LedgerEventSkillLoaded:       false,
	LedgerEventSkillUnloaded:     false,
	LedgerEventToolsChanged:      false,
	LedgerEventRedirect:          false,
	LedgerEventInterrupt:         false,
	LedgerEventForkReplayed:      false,
	LedgerEventIntercepted:       false,
	LedgerEventMaxSteps:          false,
	LedgerEventApprovalRequested: false,
	LedgerEventApprovalGranted:   false,
	LedgerEventApprovalDenied:    false,
	LedgerEventApprovalTimedOut:  false,
	LedgerEventCallRequested:     false,
	LedgerEventCallAnswered:      false,
	LedgerEventCallTimedOut:      false,
	LedgerEventReplyInvalid:      false,
	LedgerEventCostCall:          false,
	// recorded and emitted: a parent or listener binds to a model failure;
	// an operator's alarm or the supervisor to the guardrail and budget
	// notices; whoever watches the supervisor to its diagnoses and actions; a
	// memory service to an extraction
	LedgerEventModelFailure:        true,
	LedgerEventBudgetDenied:        true,
	LedgerEventBudgetLever:         true,
	LedgerEventGuardrailBlock:      true,
	LedgerEventGuardrailWarn:       true,
	LedgerEventGuardrailCycle:      true,
	LedgerEventGuardrailLeakedCall: true,
	LedgerEventSupervisorDiagnosis: true,
	LedgerEventSupervisorAction:    true,
	LedgerEventMemoryExtracted:     true,
}

// FoldFailedPayload is a context_fold_failed note (LedgerEventFoldFailed): the
// agent, why the response held no summary (Cause: content_filter, length,
// tool_call, reasoning_only or empty), the provider's stop reason (Finish, as
// the model package maps it, and FinishDetail, its own word for it), the
// model, the items the history held (a summary at its head not counted) and
// how many the fold meant to cover. Failures is how many folds have failed
// in a row, this one included: the next fold waits until the history has
// grown past Items by a slack doubled for each failure past the first
// (FoldFailure.FoldWait).
type FoldFailedPayload struct {
	AgentID      string `json:"agent_id"`
	Cause        string `json:"cause"`
	Finish       string `json:"finish,omitempty"`
	FinishDetail string `json:"finish_detail,omitempty"`
	Model        string `json:"model"`
	Items        int    `json:"items"`
	Covered      int    `json:"covered"`
	Failures     int    `json:"failures"`
}

// IsLoopKind says kind is one of the loop's own (a note), and whether it is
// also emitted.
func IsLoopKind(kind string) (loop, emitted bool) {
	emitted, loop = loopKinds[kind]
	return loop, emitted
}

// LoopKinds is the loop's kinds, each with whether it is also emitted.
func LoopKinds() map[string]bool {
	out := make(map[string]bool, len(loopKinds))
	for k, v := range loopKinds {
		out[k] = v
	}
	return out
}

// LoopEntries is what a step writes for the facts the loop (or the agent's
// host) staged, in order: each of the loop's own kinds as a note (and, for
// one something outside must hear, an entry for no participant as well);
// any other kind (a module's emit, a status) as an entry for no participant,
// as before.
func LoopEntries(evs []LedgerEventInput) ([]Note, []Send) {
	var notes []Note
	var sends []Send
	for _, ev := range evs {
		if ev.Kind == NoteSummary {
			// a step's summary (a tool's, through its call's handle): the
			// step's note, never emitted
			if text := summaryText(ev.Payload); strings.TrimSpace(text) != "" {
				notes = append(notes, SummaryNote(text))
			}
			continue
		}
		loop, emitted := IsLoopKind(ev.Kind)
		if loop {
			notes = append(notes, Note{Type: LoopNoteType(ev.Kind), Body: append(json.RawMessage(nil), ev.Payload...)})
		}
		if !loop || emitted {
			sends = append(sends, EventSend(ev))
		}
	}
	return notes, sends
}

// NotesOf is the notes of type typ in a step row (TurnStep.Notes).
func NotesOf(st TurnStep, typ string) []Note {
	var out []Note
	for _, n := range st.Notes {
		if n.Type == typ {
			out = append(out, n)
		}
	}
	return out
}

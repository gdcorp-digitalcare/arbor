package domain

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// A parked agent is one whose status is AgentParked: the runtime ended its
// last turn with a park (a crash under onCrash: park, lifetime.max_retries
// spent, a call in flight whose tool says park on a resume, a watchdog
// abort under park, a provider failure past lifetime.retry_wakes) and nothing has closed it since
// (model.md §2, §3, §7.2). The park is a final step and sets the status in
// the same commit as the park ledger event, which carries the facts (reason,
// error, step; Park reads them back). Nothing about it lives in the state.
// A cap's stop parks too (docs/model.md §2.7), in the commit that crosses
// it, which need not be final: that commit is the cut, and the turn stays
// unfinished.
//
// A parked agent is not claimable (ParkHolds): nothing addressed to it (a
// user message, a child event, a wake) claims it, nor its unfinished turn,
// and the client door refuses posts to it, until a terminate closes it or
// an unpark message returns it to service (KindUnpark: an operator's
// UnparkAgent, the raise of a cap, or the next client message to an agent
// a provider failure parked; tasks 28c). The unpark turn commits parked ->
// running and an unpark ledger event, and nothing else: what the park
// consumed stays consumed. When a stop left the turn unfinished, the unpark
// claim resumes it, and the resumed turn's first commit carries the unpark
// (its status and event) with what it records. A provider park that
// stages a retry wake does not park: the agent stays running, between
// attempts (retry.go).

// CodeRequestInvalid is a model call the provider (or the adapter building
// it) rejected as malformed: the same request fails the same way on every
// attempt, a bug and not an outage. The loop returns it not retryable
// (loop.CodeRequestInvalid is this value); the runtime parks on it at once
// rather than retrying it until lifetime.max_retries.
const CodeRequestInvalid = "internal.request_invalid"

// ValidAgentTransition says whether a commit may move an agent from one
// status to another: initializing → running, either of them → parked, running
// or parked → closing (a terminate), parked → running (an unpark), closing →
// closed. Kill closes from anywhere without asking.
// TerminateOvertakes says a commit's status to is one a terminate that
// moved the agent to closing (from) since the turn began has overtaken: a
// start (initializing -> running), an unpark (parked -> running) or a
// park. The store drops it and the agent stays closing: the terminate is
// still due, and the close turn it claims still runs.
func TerminateOvertakes(from, to AgentStatus) bool {
	return from == AgentClosing && (to == AgentRunning || to == AgentParked)
}

func ValidAgentTransition(from, to AgentStatus) bool {
	switch from {
	case AgentInitializing:
		return to == AgentRunning || to == AgentParked
	case AgentRunning:
		return to == AgentClosing || to == AgentParked
	case AgentParked:
		return to == AgentClosing || to == AgentRunning
	case AgentClosing:
		return to == AgentClosed
	}
	return false
}

// Live says whether an agent of this status has not begun to close: a
// terminate, the lifetime sweep and the idle sweep reach it.
func (s AgentStatus) Live() bool {
	return s == AgentInitializing || s == AgentRunning || s == AgentParked
}

// ParkHolds reports whether a's park keeps it from being claimed for the due
// batch (model.md §7.2): a parked agent is held unless a terminate is due,
// which claims it to close. An agent of any other status is never held here.
// The kernel's terminates make a parked agent closing in their own write (a
// session's, an operator's TerminateSubtree, a commit's terminate send to
// another actor: contract cases on every store), so the terminate clause is
// reached by a terminate that is only a message: one inserted into the
// inbox, or one the commit that parks the agent sends it itself (both held
// by contract cases); it stays, as the stores' rule does.
// ClaimDue and ClaimAgent apply it in every store, an unfinished turn
// included (a cap's stop leaves one, and the unpark resumes it), and the
// runtime's wake policy applies it before it asks for a claim.
func ParkHolds(a Agent, due []Message) bool {
	if a.Status != AgentParked {
		return false
	}
	for _, m := range due {
		if m.Kind == KindTerminate || m.Kind == KindUnpark {
			return false
		}
	}
	return true
}

// UnparkPayload is an unpark message's payload and its ledger event's.
type UnparkPayload struct {
	By     string `json:"by,omitempty"`     // operator | message: an operator's action, or the client message that brought it back
	Reason string `json:"reason,omitempty"` // the park's reason it ends
}

// Who unparked an agent.
const (
	UnparkByOperator = "operator"
	UnparkByMessage  = "message"
)

// Park is what a park ledger event says (runtime park: {error, reason, step}
// plus the retry decision): the read model the forest reads, the sessions
// listing and the supervisor show for a parked agent.
type Park struct {
	Reason string    // crash, max_retries, parked_resume, request_invalid, invalid_reply, invalid, stalled, max_turn_duration
	Error  string    // the cause, in plain language
	Step   int       // the step the park committed at
	At     time.Time // when (the event's ledger time)
	// RetryAttempt and RetryAt are set when the park staged a retry wake:
	// the agent was not parked but left running, between attempts.
	// RetryAttempt is also set on a park that spent the wakes
	// (RetryExhausted): the attempt that found none left.
	RetryAttempt int
	RetryAt      time.Time
	// RetryExhausted says a provider park spent lifetime.retry_wakes: the
	// model, not the bundle, kept the agent from answering, so the next
	// client message may unpark it (tasks 28c).
	RetryExhausted bool
	// Code is a limit at the edge the park was for (CodeLimitBudget: the
	// model's budget is spent; CodeLimitRate: the endpoint kept rate
	// limiting), empty for any other park.
	Code string
	// Message is the park's plain words for the person (the "message" of
	// its park and error events: domain.BudgetSpentMessage for a spent
	// budget, ModelUnavailablePausedMessage for spent retry wakes), and
	// Details the provider's details of a limit ({field: limit, value:
	// app_budget}, {field: resets_at, ...}).
	Message string
	Details []Detail
	// Crash is the last crash a park for a crash ended on (an invalid
	// error's park at once, a max_retries park): its code and its reason,
	// bounded (CrashCauseOf); nil for any other park.
	Crash *CrashCause `json:"Crash,omitempty"`
}

// CrashCause is what a crash was, as a park and its error outbox entry say
// it ({"crash": {code, reason}}): the error's code (empty for an error with
// none, a bundle's plain throw) and its reason, one line of at most
// CrashReasonMax bytes, never a stack or a payload.
type CrashCause struct {
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason"`
}

// CrashReasonMax bounds CrashCause.Reason, in bytes.
const CrashReasonMax = 300

// CrashCauseOf is err as a CrashCause: a domain error's code and reason
// (read through As), else no code and the error's text.
func CrashCauseOf(err error) CrashCause {
	if err == nil {
		return CrashCause{}
	}
	if de := As(err); de != nil {
		return CrashCause{Code: de.Code, Reason: BoundCrashReason(de.Reason)}
	}
	return CrashCause{Reason: BoundCrashReason(err.Error())}
}

// BoundCrashReason is s's first line, cut to at most CrashReasonMax bytes
// on a rune boundary (an ellipsis marks the cut).
func BoundCrashReason(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if len(s) <= CrashReasonMax {
		return s
	}
	cut := CrashReasonMax - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// Final says whether the park parked the agent (no retry wake staged).
func (p Park) Final() bool { return p.RetryAt.IsZero() }

// Resumable says the next client message may unpark the agent: the model,
// not the bundle, kept it from answering (its retry wakes spent, or a limit
// at the edge: a spent budget, a rate limit that would not lift).
func (p Park) Resumable() bool {
	return p.RetryExhausted || p.Code == CodeLimitBudget || p.Code == CodeLimitRate
}

// ParkFromEvent reads a park ledger event; ok is false for any other row or
// a payload that is not an object.
func ParkFromEvent(e LedgerEntry) (Park, bool) {
	if e.Entry != EntryEvent || e.Kind != LedgerEventPark {
		return Park{}, false
	}
	var body struct {
		Reason         string      `json:"reason"`
		Error          string      `json:"error"`
		Step           int         `json:"step"`
		RetryAttempt   int         `json:"retry_attempt"`
		RetryAt        time.Time   `json:"retry_at"`
		RetryExhausted bool        `json:"retry_exhausted"`
		Code           string      `json:"code"`
		Message        string      `json:"message"`
		Details        []Detail    `json:"details"`
		Crash          *CrashCause `json:"crash"`
	}
	if err := json.Unmarshal(e.Payload, &body); err != nil {
		return Park{}, false
	}
	p := Park{Reason: body.Reason, Error: body.Error, Step: body.Step, At: e.At, RetryAt: body.RetryAt, RetryExhausted: body.RetryExhausted, Code: body.Code, Message: body.Message, Details: body.Details, Crash: body.Crash}
	if !p.RetryAt.IsZero() || p.RetryExhausted {
		// the attempt a retry wake was staged for, or the one that found
		// the wakes spent
		p.RetryAttempt = body.RetryAttempt
	}
	return p, true
}

// LastParks is each agent's latest park event among entries (any order),
// keyed by agent id; an unpark event later than an agent's last park
// clears it, and other rows are skipped.
func LastParks(entries []LedgerEntry) map[string]Park {
	out := map[string]Park{}
	pos := map[string]int64{}
	unparked := map[string]int64{}
	for _, e := range entries {
		if e.FromAgent == "" {
			continue
		}
		if e.Entry == EntryEvent && e.Kind == LedgerEventUnpark {
			unparked[e.FromAgent] = max(unparked[e.FromAgent], e.Pos)
			continue
		}
		p, ok := ParkFromEvent(e)
		if !ok {
			continue
		}
		if prev, seen := pos[e.FromAgent]; seen && prev > e.Pos {
			continue
		}
		out[e.FromAgent], pos[e.FromAgent] = p, e.Pos
	}
	for id, at := range unparked {
		if at > pos[id] {
			delete(out, id)
		}
	}
	return out
}

// ParkReasonResume is the park of a turn that will not resume a call in
// flight: its tool's interrupted setting is park (InterruptPark).
const ParkReasonResume = "parked_resume"

// ParkedOnResume reports whether the actor whose ledger r reads was parked
// for a call in flight (a park fact of reason ParkReasonResume) since the
// step that journaled callID: a function call's item, or a run program's
// entry, by that id. The actor is running again, so an operator unparked
// it: the operator's word that they have looked, and the turn reads the
// call's outcome as unknown instead of parking again. The read goes back
// from the head to that step and no further (nothing but parks, unparks
// and crash markers lie between, since every turn meets the call first);
// with no reader it reads nothing.
func ParkedOnResume(ctx context.Context, r LedgerReader, callID string) (bool, error) {
	if r == nil || callID == "" {
		return false, nil
	}
	it := r.Back(ctx, 0)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil || !ok {
			return false, err
		}
		switch e.Kind {
		case ActorSent:
			if e.Type != LedgerEventPark {
				continue
			}
			var p struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal(e.Body, &p) == nil && p.Reason == ParkReasonResume {
				return true, nil
			}
		case ActorRecorded:
			if journalsCall(recordedStep("", e).Entries, callID) {
				return false, nil
			}
		}
	}
}

// journalsCall reports whether a step's entries hold callID: a function
// call's item (callId) or a run program's entry (id).
func journalsCall(entries json.RawMessage, callID string) bool {
	var items []struct {
		CallID string `json:"callId"`
		ID     string `json:"id"`
	}
	if json.Unmarshal(entries, &items) != nil {
		return false
	}
	for _, it := range items {
		if it.CallID == callID || it.ID == callID {
			return true
		}
	}
	return false
}

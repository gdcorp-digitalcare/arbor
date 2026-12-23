package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// KindOutcome is the one outcome event a session records (model.md §7.5a):
// an outbox event of its entry root, staged by a hook or derived by the
// store when the session closes without one. arbor run maps it to an exit
// code; an eval judge reads it.
const KindOutcome = "outcome"

// Outcome is the event's payload.
type Outcome struct {
	Status    string   `json:"status"`     // succeeded | failed | cancelled | closed
	EndReason string   `json:"end_reason"` // resolved | transferred | closed_by_client | idle | max_lifetime | terminated | crashed
	Summary   string   `json:"summary,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
	// Successor is the session that continues this one, named by the root
	// that ends it (ctx.endSession({ successor }), docs/model.md §2.1 "The
	// successor"): opened by the kernel once this one has closed, in the
	// same partition. nil for none.
	Successor *SuccessorSpec `json:"successor,omitempty"`
}

// Clone is a copy that shares nothing with o: its artifacts and its
// successor's params and labels are its own. nil for nil.
func (o *Outcome) Clone() *Outcome {
	if o == nil {
		return nil
	}
	c := *o
	c.Artifacts = append([]string(nil), o.Artifacts...)
	if o.Successor != nil {
		sc := *o.Successor
		sc.Params = append(json.RawMessage(nil), o.Successor.Params...)
		if o.Successor.Labels != nil {
			sc.Labels = make(map[string]string, len(o.Successor.Labels))
			for k, v := range o.Successor.Labels {
				sc.Labels[k] = v
			}
		}
		c.Successor = &sc
	}
	return &c
}

const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
	// OutcomeClosed is a session the sweeper ended because it went quiet
	// (lifetime.idle) or ran out its lifetime (lifetime.max): nobody said it
	// failed, nobody said it was done.
	OutcomeClosed = "closed"

	EndReasonResolved    = "resolved"    // the entry root ended the task itself
	EndReasonTransferred = "transferred" // handed to a human or another system
	EndReasonCrashed     = "crashed"     // closed without a final turn (killed, or never terminated)
	// EndReasonReplayBranched is a strict replay fork that ended at its
	// branch point: a model request the record did not hold (model.md
	// §2.12 "Intercepts" (recorded)).
	EndReasonReplayBranched = "replay_branched"
)

// OutcomeOf is a closed session's outcome, read from its ledger's rows:
// the last outbox entry of kind outcome among entries (the close writes it
// last); ok is false when none is there or its payload is not one.
func OutcomeOf(entries []LedgerEntry) (Outcome, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Entry != "outbox" || e.Kind != KindOutcome {
			continue
		}
		return OutcomeFromPayload(e.Payload)
	}
	return Outcome{}, false
}

// OutcomeFromPayload reads an outcome event's payload; ok is false when
// it is not one (not JSON, or no status).
func OutcomeFromPayload(payload []byte) (Outcome, bool) {
	var o Outcome
	if json.Unmarshal(payload, &o) != nil || o.Status == "" {
		return Outcome{}, false
	}
	return o, true
}

// OutcomeOfEvents is the outcome of the last outcome event among events
// (a fork's copied outbox rows); nil when there is none.
func OutcomeOfEvents(events []OutboxEvent) *Outcome {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != KindOutcome {
			continue
		}
		if o, ok := OutcomeFromPayload(events[i].Payload); ok {
			return &o
		}
		return nil
	}
	return nil
}

// OutcomeStatusFor is the status an end reason implies when no hook said.
func OutcomeStatusFor(endReason string) string {
	switch endReason {
	case EndReasonResolved, EndReasonTransferred, EndReasonTerminated:
		return OutcomeSucceeded
	case EndReasonClosedByClient:
		return OutcomeCancelled
	case EndReasonIdle, EndReasonMaxLifetime:
		return OutcomeClosed
	}
	return OutcomeFailed // crashed, anything unknown
}

// EndSessionOutcome is the outcome a root that ends its own session
// records (model.md §7.5): what it states, with an end reason of resolved
// when it names none and a status that follows the reason
// (OutcomeStatusFor) when it names none. raw empty or null states
// nothing. An outcome that is not one (an unknown status or reason, a
// field of the wrong type) is req.invalid.
func EndSessionOutcome(raw []byte) (Outcome, error) {
	var o Outcome
	if s := string(raw); s != "" && s != "null" {
		if err := json.Unmarshal(raw, &o); err != nil {
			return Outcome{}, Invalid("the outcome is { status?, end_reason?, summary?, artifacts?, successor? }", FieldDetail("outcome", "format.json", err.Error()))
		}
	}
	if err := o.Successor.validate(); err != nil {
		return Outcome{}, err
	}
	if o.EndReason == "" {
		o.EndReason = EndReasonResolved
	}
	if o.Status == "" {
		o.Status = OutcomeStatusFor(o.EndReason)
	}
	if !slices.Contains([]string{OutcomeSucceeded, OutcomeFailed, OutcomeCancelled, OutcomeClosed}, o.Status) {
		return Outcome{}, Invalid(fmt.Sprintf("outcome status %q is not succeeded, failed, cancelled or closed", o.Status), FieldDetail("outcome.status", "enum", "succeeded | failed | cancelled | closed"))
	}
	reasons := []string{EndReasonResolved, EndReasonTransferred, EndReasonClosedByClient, EndReasonIdle, EndReasonMaxLifetime, EndReasonTerminated, EndReasonCrashed, EndReasonReplayBranched}
	if !slices.Contains(reasons, o.EndReason) {
		return Outcome{}, Invalid(fmt.Sprintf("outcome end_reason %q is not one of %s", o.EndReason, strings.Join(reasons, ", ")), FieldDetail("outcome.end_reason", "enum", strings.Join(reasons, " | ")))
	}
	return o, nil
}

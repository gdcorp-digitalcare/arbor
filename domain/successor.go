package domain

import (
	"encoding/json"
	"fmt"
)

// The successor (continue-as-new, docs/model.md §2.1 "The successor"): a
// root ends its session naming the session that continues it
// (ctx.endSession({ successor })). The outcome carries the request
// (Outcome.Successor); the write that closes the session owes its open (a
// LifecycleCall of call KernelSessionSuccessor, beside the modules' own,
// SuccessorCallOf), which holds the partition for it (PartitionRefusal's
// continuing); the node opens it from that row (the root's successor
// opener: same app, same partition, the routing's latest revision), and the
// store links the two rows in the transaction that creates it
// (SuccessorLinkRefusal), acknowledging the owed row in the same write.
// Nothing is copied: what the next session needs it reads from the
// partition's memory, as any new session would.

// SuccessorSpec is what a root names its successor with: the next
// session's inputs (the partition input is the predecessor's partition,
// whatever they say) and its labels.
type SuccessorSpec struct {
	Params json.RawMessage   `json:"params,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// validate checks the request's shape: params, when given, an object.
func (s *SuccessorSpec) validate() error {
	if s == nil {
		return nil
	}
	if p := string(s.Params); p != "" && p != "null" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(s.Params, &fields) != nil {
			return New(CodeInvalidSuccessor, "a successor's params are an object of the next session's inputs").
				WithDetails(FieldDetail("successor.params", "format.object", "the next session's inputs, an object"))
		}
	}
	return nil
}

// KernelSessionSuccessor is the lifecycle call the close of a session that
// named a successor owes: the successor's open. Its row names no module
// (LifecycleCall.Module ""): the node's successor opener makes it.
const KernelSessionSuccessor = "session_successor"

// Successor codes.
const (
	// CodeInvalidSuccessor refuses a successor the session may not have:
	// one named under once, or a link to a predecessor that is not this
	// one's to continue.
	CodeInvalidSuccessor = "req.invalid.successor"
	// CodeSuccessorExists refuses a second successor of one session,
	// naming the first ({field: "successor", value: id}).
	CodeSuccessorExists = "conflict.successor_exists"
	// CodePartitionContinuing refuses an open in a one or once partition
	// whose session ended naming a successor not yet opened, naming the
	// ended session ({field: "session_id"}); retryable: the successor is
	// about to open, and a post to the partition reaches it.
	CodePartitionContinuing = "conflict.partition_continuing"
)

// SuccessorAllowed refuses a successor the session's partition mode
// forbids: once is one session ever (CodeInvalidSuccessor). Under many and
// one, and with no partition, a root may name one.
func SuccessorAllowed(s Session) error {
	if s.Partition != "" && s.PartitionMode == PartitionOnce {
		return New(CodeInvalidSuccessor, fmt.Sprintf("partition %q of app %q runs once: its session has no successor", s.Partition, s.App)).
			WithDetails(FieldDetail("successor", "partition_once", "a once partition has one session ever"))
	}
	return nil
}

// SuccessorCallOf is the successor's open that closing s owes when its
// outcome (the outcome entry's payload) names one: ok is false for a fork
// (an operator's copy continues nothing), a session continued already, or
// an outcome that names none. Every store writes this row in the write
// that closes the session: memory and SQLite from this function, Postgres
// in _maybe_close_session by the same rule.
func SuccessorCallOf(s Session, outcome json.RawMessage) (LifecycleCall, bool) {
	if s.ForkedFrom != nil || s.Successor != "" || len(outcome) == 0 {
		return LifecycleCall{}, false
	}
	var o struct {
		Successor json.RawMessage `json:"successor"`
	}
	if json.Unmarshal(outcome, &o) != nil || len(o.Successor) == 0 || string(o.Successor) == "null" {
		return LifecycleCall{}, false
	}
	var spec SuccessorSpec
	if json.Unmarshal(o.Successor, &spec) != nil {
		return LifecycleCall{}, false
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return LifecycleCall{}, false
	}
	return LifecycleCall{Session: s.ID, App: s.App, Partition: s.Partition, Revision: s.Revision, Call: KernelSessionSuccessor, Successor: raw}, true
}

// SuccessorSpecOf reads an owed successor row's request.
func SuccessorSpecOf(c LifecycleCall) (SuccessorSpec, error) {
	var spec SuccessorSpec
	if len(c.Successor) == 0 {
		return spec, nil
	}
	if err := json.Unmarshal(c.Successor, &spec); err != nil {
		return SuccessorSpec{}, Internal("read the successor's request", err)
	}
	return spec, nil
}

// SuccessorLinkRefusal is the rule every store applies in the transaction
// that creates s with s.Predecessor set: pred (nil when no such session)
// must be the same app's, in the same partition, ended (closed or
// archived), not a fork, and continued by no one yet. A second successor is
// CodeSuccessorExists naming the first; the rest CodeInvalidSuccessor.
func SuccessorLinkRefusal(s Session, pred *Session) error {
	if pred == nil {
		return NotFound("session", s.Predecessor)
	}
	if pred.Successor != "" {
		return New(CodeSuccessorExists, fmt.Sprintf("session %s already continues as %s", pred.ID, pred.Successor)).
			WithDetails(Detail{Field: "successor", Code: "exists", Message: "the session that continues it", Value: pred.Successor})
	}
	refuse := func(why string) error {
		return New(CodeInvalidSuccessor, fmt.Sprintf("session %s cannot continue %s: %s", s.ID, pred.ID, why)).
			WithDetails(Detail{Field: "predecessor", Code: "refused", Message: why, Value: pred.ID})
	}
	switch {
	case pred.App != s.App:
		return refuse("it is another app's")
	case pred.Partition != s.Partition:
		return refuse("it is in another partition")
	case pred.ForkedFrom != nil:
		return refuse("it is a fork")
	case pred.Status != SessionClosed && pred.Status != SessionArchived:
		return refuse("it has not ended")
	}
	return nil
}

// PartitionContinuing refuses an open in a partition held for the
// successor of sessionID.
func PartitionContinuing(app, partition, sessionID string) *Error {
	return Conflict(CodePartitionContinuing, fmt.Sprintf("partition %q of app %q is continuing: session %s ended naming a successor, which is opening: post to the partition", partition, app, sessionID)).
		WithDetails(Detail{Field: "session_id", Code: "continuing", Message: "the session the successor continues", Value: sessionID})
}

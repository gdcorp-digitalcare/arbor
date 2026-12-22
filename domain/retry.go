package domain

import (
	"bytes"
	"encoding/json"
	"time"
)

// A retry is a wake (model.md §7.2 retry_wake): a provider park within
// lifetime.retry_wakes stages a self-addressed, future-dated wake whose
// payload is a RetryPayload, leaves the batch unprocessed for it to
// re-deliver, and leaves the agent running. Nothing about it lives in the
// state: the attempt rides on the wake, the next attempt is one more than
// the wake the retry turn consumes (NextRetryAttempt), and the hold until
// it is due reads the inbox (RetryHolds).

// WakeRetry is the "kind" a retry wake carries in its payload.
const WakeRetry = "retry"

// RetryPayload is a retry wake's payload.
type RetryPayload struct {
	Kind    string   `json:"kind"` // WakeRetry
	Attempt int      `json:"attempt"`
	Reason  string   `json:"reason,omitempty"`  // the park's reason
	Backoff Duration `json:"backoff,omitempty"` // how long after the park the wake is due (RetryBackoff(Attempt))
	Error   string   `json:"error,omitempty"`   // the cause, in plain language
	// Rate is a rate-limit wake's count of consecutive rate-limit wakes
	// (1 for the first): a rate limit that named its wait is a wait, not a
	// failure, so its wake spends none of lifetime.retry_wakes (Attempt
	// stays the attempt so far) and is bounded by RateLimitWakes instead.
	// 0 on any other retry wake.
	Rate int `json:"rate,omitempty"`
}

// Retry backoff: the first wake is due after RetryBackoffBase, each later
// one twice as long as the one before, never beyond RetryBackoffMax.
const (
	RetryBackoffBase = time.Minute
	RetryBackoffMax  = 30 * time.Minute
)

// RetryBackoff is how long after a park the attempt-th retry wake is due.
func RetryBackoff(attempt int) time.Duration { return RetryBackoffFrom(0, attempt) }

// RetryBackoffFrom is RetryBackoff starting from first when it is longer
// than RetryBackoffBase (a provider's Retry-After, BudgetRetryBackoff),
// doubling the same way, never beyond RetryBackoffMax unless first itself
// is beyond it.
func RetryBackoffFrom(first time.Duration, attempt int) time.Duration {
	d := max(first, RetryBackoffBase)
	ceiling := max(first, RetryBackoffMax)
	for i := 1; i < attempt && d < ceiling; i++ {
		d *= 2
	}
	return min(d, ceiling)
}

// BudgetRetryBackoff is the first retry wake after a turn no model could
// serve when a spent budget was part of the story but not all of it (one
// candidate's budget spent, another down; docs/model.md §2.9): an allowance
// does not come back in a minute. A spent budget that is the whole story
// stages no wake at all.
const BudgetRetryBackoff = 5 * time.Minute

// RateLimitWakes bounds the consecutive rate-limit wakes of one actor
// (RetryPayload.Rate): past it the actor parks as paused (code
// CodeLimitRate) and the next message brings it back. A ceiling per minute
// that still refuses after ten of its windows is not a passing spike, and
// ten refused calls cost the tenant nothing; with the usual retry-after of
// 60 seconds the actor is paused after about ten minutes, the order of the
// first retry wakes' (docs/model.md §2.9). lifetime.retry_wakes is not
// reused: it counts failures, and a wait the endpoint named is not one.
const RateLimitWakes = 10

// RateLimitedMessage is the "message" of a park that waits out a rate
// limit with a wake; RateLimitedPausedMessage that of the park past
// RateLimitWakes.
const (
	RateLimitedMessage       = "The model's endpoint is rate limiting this app right now. Your message is kept and will be answered when it lets calls through again."
	RateLimitedPausedMessage = "The model's endpoint is still rate limiting this app, so this conversation is paused. Send a message to try again."
)

// NextRateWake is the count a rate-limit wake of a turn over batch
// carries: one more than the rate-limit wake the batch consumes, 1 when it
// consumes none (any other retry wake breaks the run).
func NextRateWake(batch []Message) int {
	n := 0
	for _, m := range batch {
		if p, ok := IsRetryWake(m); ok && p.Rate > n {
			n = p.Rate
		}
	}
	return n + 1
}

// ModelUnavailableMessage is the plain text of the "error" outbox event a
// provider park emits (its "message"): what an application may show participants
// when the model cannot answer for now (tasks 25c).
const ModelUnavailableMessage = "The model is unavailable right now. Your message is kept and will be answered when it is back."

// ModelUnavailablePausedMessage is the same signal once the retry wakes are
// spent and the agent is parked: the next message brings it back (tasks
// 28c), so that is what participants are told.
const ModelUnavailablePausedMessage = "The model is still unavailable, so this conversation is paused. Send a message to try again."

// IsRetryWake says whether m is a retry wake, and which attempt.
func IsRetryWake(m Message) (RetryPayload, bool) {
	if m.Kind != KindWake {
		return RetryPayload{}, false
	}
	var p RetryPayload
	if json.Unmarshal(m.Payload, &p) != nil || p.Kind != WakeRetry {
		return RetryPayload{}, false
	}
	return p, true
}

// NextRetryAttempt is the attempt a provider park of a turn over batch
// stages: one more than the highest retry wake the batch consumes, or 1
// when it consumes none (the first park of a run).
func NextRetryAttempt(batch []Message) int {
	n := 0
	for _, m := range batch {
		if p, ok := IsRetryWake(m); ok && p.Attempt > n {
			n = p.Attempt
		}
	}
	return n + 1
}

// PendingRetry is a retry wake not yet consumed: the agent is waiting out a
// provider outage until DueAt.
type PendingRetry struct {
	Attempt int
	Reason  string
	Error   string
	DueAt   time.Time
	Rate    int // a rate-limit wake's count (RetryPayload.Rate); 0 for any other
}

// PendingRetryOf is the latest unprocessed retry wake among inbox (an
// agent's unprocessed messages, due or not); ok is false when there is none.
func PendingRetryOf(inbox []Message) (PendingRetry, bool) {
	var out PendingRetry
	found := false
	for _, m := range inbox {
		p, ok := IsRetryWake(m)
		if !ok || m.ProcessedAt != nil {
			continue
		}
		if !found || m.DeliverAt.After(out.DueAt) {
			out, found = PendingRetry{Attempt: p.Attempt, Reason: p.Reason, Error: p.Error, DueAt: m.DeliverAt, Rate: p.Rate}, true
		}
	}
	return out, found
}

// RetryHolds says whether a pending retry keeps the agent from being claimed
// at now: a retry wake in inbox is not yet due, so the batch the park left
// unprocessed (due at once) is not re-run before the backoff has passed. A
// boot or a terminate due still claims, as does a retry wake that is due.
func RetryHolds(inbox []Message, now time.Time) bool {
	pending := false
	for _, m := range inbox {
		if m.ProcessedAt != nil {
			continue
		}
		_, retry := IsRetryWake(m)
		if m.Due(now) {
			if retry || m.Kind == KindBoot || m.Kind == KindTerminate {
				return false
			}
			continue
		}
		pending = pending || retry
	}
	return pending
}

// stateField reads one key of an object-shaped state.
func stateField(state json.RawMessage, key string) (json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if len(state) == 0 || json.Unmarshal(state, &obj) != nil {
		return nil, false
	}
	raw, present := obj[key]
	return raw, present
}

// withStateField sets (or, with a nil value, removes) one key of an
// object-shaped state. Empty or null state is treated as {}; a non-object
// state is returned as is.
func withStateField(state json.RawMessage, key string, value json.RawMessage) json.RawMessage {
	obj := map[string]json.RawMessage{}
	if s := bytes.TrimSpace(state); len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		if err := json.Unmarshal(s, &obj); err != nil {
			return state
		}
	}
	if value == nil {
		delete(obj, key)
	} else {
		obj[key] = value
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return state
	}
	return out
}

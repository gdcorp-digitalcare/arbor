package domain

import "time"

// The backoff of an open turn (docs/2026-11-17-plan-k40-crash-backoff.md):
// an actor whose newest step is not final is not claimed before its
// not-before, its newest step's commit time plus OpenTurnBackoff of the
// turns that failed. The rule is derived, with no stored field; every
// store's ClaimDue and ClaimAgent apply it on the claim's own now.
const (
	openTurnBackoffBase = 5 * time.Second
	openTurnBackoffCap  = 60 * time.Second
)

// OpenTurnBackoff is how long an open turn waits after its newest step when
// failedTurns resumed claims have already failed it: 0 for none (the first
// retry is at once), then 5 s, doubling, capped at 60 s.
func OpenTurnBackoff(failedTurns int) time.Duration {
	if failedTurns <= 0 {
		return 0
	}
	d := openTurnBackoffBase
	for i := 1; i < failedTurns && d < openTurnBackoffCap; i++ {
		d *= 2
	}
	if d > openTurnBackoffCap {
		d = openTurnBackoffCap
	}
	return d
}

// OpenTurnNotBefore is the instant an open turn may be claimed from: its
// newest step's commit time plus its backoff.
func OpenTurnNotBefore(committedAt time.Time, failedTurns int) time.Time {
	return committedAt.Add(OpenTurnBackoff(failedTurns))
}

// OpenTurnWaits reports whether a's open turn keeps it from being claimed at
// now: its newest step (committed at newestAt) is not final, it has failed
// before (failedTurns above 0; the first retry is at once) and its
// not-before has not come (a claim at the not-before itself takes it, as a
// lease expiring at now counts as expired). A due terminate or unpark claims
// during the wait, as it does a park (ParkHolds). Callers ask it only for an
// agent whose turn is open.
func OpenTurnWaits(a Agent, due []Message, newestAt, now time.Time) bool {
	if a.FailedTurns <= 0 || !now.Before(OpenTurnNotBefore(newestAt, a.FailedTurns)) {
		return false
	}
	for _, m := range due {
		if m.Kind == KindTerminate || m.Kind == KindUnpark {
			return false
		}
	}
	return true
}

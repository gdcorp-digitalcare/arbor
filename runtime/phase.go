package runtime

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// phase is where on the wake path a resident is (docs/wake-path.md §3.1):
// what the reflection serves and a notice's event says, in its words
// (String). Written only under n.mu; it observes, and nothing reads it to
// decide anything.
type phase uint8

const (
	phaseInTurn       phase = iota // T: a turn runs, or a claim is about to run one
	phaseWaiting                   // W: re-hosted, waiting for the previous host here (hostAlone)
	phaseAsking                    // A: between turns: nextTurn, then idleFor
	phaseIdleHold                  // I: the hold's select loop, not held by the policy
	phaseHeldByPolicy              // Hd: the same loop, held because the policy declined
	phaseLeaving                   // O: decided to give the lease up (or forgotten), still in the table
)

func (p phase) String() string {
	switch p {
	case phaseWaiting:
		return domain.ResidentPhaseWaiting
	case phaseAsking:
		return domain.ResidentPhaseAsking
	case phaseIdleHold:
		return domain.ResidentPhaseIdleHold
	case phaseHeldByPolicy:
		return domain.ResidentPhaseHeldByPolicy
	case phaseLeaving:
		return domain.ResidentPhaseLeaving
	}
	return domain.ResidentPhaseInTurn
}

// shown is r's phase as served: lost (Lo) over any other. The caller holds
// n.mu.
func (r *resident) shown() string {
	if r.lost {
		return domain.ResidentPhaseLost
	}
	return r.phase.String()
}

// setPhase records r's phase, with no hold. Its own short section of n.mu:
// the assignment and nothing else.
func (n *Node) setPhase(r *resident, p phase) {
	n.mu.Lock()
	r.phase, r.until = p, time.Time{}
	n.mu.Unlock()
}

// setHolding records r as holding until the hold's deadline: held by the
// policy while r.held, idle otherwise. Its own short section of n.mu.
func (n *Node) setHolding(r *resident, until time.Time) {
	n.mu.Lock()
	r.phase, r.until = phaseIdleHold, until
	if r.held {
		r.phase = phaseHeldByPolicy
	}
	n.mu.Unlock()
}

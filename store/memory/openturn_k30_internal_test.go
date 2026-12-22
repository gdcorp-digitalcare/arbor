package memory

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// oldDueCandidates is the poll's choice before K-30 (docs/tasks.md K-30):
// every agent walked, its open turn read off its steps (unfinished).
func (s *CoordinationStore) oldDueCandidates(now time.Time) []string {
	var cands []domain.DueCandidate
	for _, a := range s.agents {
		if !a.Claimable() || a.LeaseLive(now) {
			continue
		}
		due := s.due(a.ID, now)
		if domain.ParkHolds(*a, due) {
			continue
		}
		c := domain.DueCandidate{AgentID: a.ID, Unfinished: s.unfinished(a)}
		if len(due) > 0 {
			c.Oldest = due[0].Seq
		} else if !c.Unfinished {
			continue
		}
		cands = append(cands, c)
	}
	domain.ClaimDueOrder(cands)
	var out []string
	for _, c := range cands {
		out = append(out, c.AgentID)
	}
	return out
}

// After every move of the walk through every writer of steps, openTurns is
// the agents whose newest step is not final, and the poll chooses what the
// old walk of every agent chose, in the same order.
func TestTheOpenTurnSetIsTheNewestStepsFact(t *testing.T) {
	for _, seed := range []int64{1, 2, 3, 7, 11, 42, 101, 2026} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := NewCoordinationStore()
			coordtest.OpenTurnWalk(t, s, seed, func(step int, now time.Time) {
				s.mu.Lock()
				defer s.mu.Unlock()
				var want, got []string
				for _, a := range s.agents {
					if s.unfinished(a) {
						want = append(want, a.ID)
					}
				}
				for id := range s.openTurns {
					got = append(got, id)
				}
				slices.Sort(want)
				slices.Sort(got)
				require.Equal(t, want, got, "step %d: openTurns is the agents whose newest step is not final", step)
				cands, _ := s.dueCandidates(now)
				var cur []string
				for _, c := range cands {
					cur = append(cur, c.AgentID)
				}
				require.Equal(t, s.oldDueCandidates(now), cur, "step %d: the poll chooses what it chose before, in order", step)
			})
		})
	}
}

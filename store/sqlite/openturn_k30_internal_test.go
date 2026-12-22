package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// oldDueCandidates is the poll's choice before K-30 (docs/tasks.md K-30):
// every agent not closed walked, its open turn read off turn_step.
func (t *tx) oldDueCandidates(now time.Time) ([]string, error) {
	agents, err := t.agents(`status <> 'closed'`)
	if err != nil {
		return nil, err
	}
	var cands []domain.DueCandidate
	for _, a := range agents {
		if a.LeaseLive(now) {
			continue
		}
		due, err := t.due(a.ID, now)
		if err != nil {
			return nil, err
		}
		if domain.ParkHolds(*a, due) {
			continue
		}
		unfinished, newestAt, err := t.newestStep(a)
		if err != nil {
			return nil, err
		}
		// K-40: an open turn waits its backoff
		if unfinished && domain.OpenTurnWaits(*a, nil, newestAt, now) && domain.OpenTurnWaits(*a, due, newestAt, now) {
			continue
		}
		c := domain.DueCandidate{AgentID: a.ID, Unfinished: unfinished}
		if len(due) > 0 {
			c.Oldest = due[0].Seq
		} else if !unfinished {
			continue
		}
		cands = append(cands, c)
	}
	domain.ClaimDueOrder(cands)
	var out []string
	for _, c := range cands {
		out = append(out, c.AgentID)
	}
	return out, nil
}

// After every move of the walk through every writer of steps,
// agent_open_turn is the agents whose newest step is not final, and the
// poll chooses what the old walk of every agent chose, in the same order.
func TestTheOpenTurnTableIsTheNewestStepsFact(t *testing.T) {
	for _, seed := range []int64{1, 2, 3, 7, 11, 42, 101, 2026} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s, err := Open(filepath.Join(t.TempDir(), "arbor.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			coordtest.OpenTurnWalk(t, s, seed, func(step int, now time.Time) {
				require.NoError(t, s.run(context.Background(), "check", func(x *tx) error {
					ids := func(q string) []string {
						rows, err := x.Query(q)
						require.NoError(t, err)
						defer rows.Close()
						var out []string
						for rows.Next() {
							var id string
							require.NoError(t, rows.Scan(&id))
							out = append(out, id)
						}
						require.NoError(t, rows.Err())
						slices.Sort(out)
						return out
					}
					want := ids(`SELECT a.id FROM agent a WHERE (SELECT t.final FROM turn_step t WHERE t.agent_id = a.id ORDER BY t.epoch DESC, t.step DESC LIMIT 1) = 0`)
					got := ids(`SELECT agent_id FROM agent_open_turn`)
					require.Equal(t, want, got, "step %d: agent_open_turn is the agents whose newest step is not final", step)
					old, err := x.oldDueCandidates(now)
					require.NoError(t, err)
					cands, _, err := x.dueCandidates(now)
					require.NoError(t, err)
					var cur []string
					for _, c := range cands {
						cur = append(cur, c.AgentID)
					}
					require.Equal(t, old, cur, "step %d: the poll chooses what it chose before, in order", step)
					return nil
				}))
			})
		})
	}
}

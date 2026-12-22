//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The sweeper's probe grid (TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize)
// re-pointed at candidate A with both partial indexes dropped: the
// sweeper's chunk reads outbox_backlog by its index on pos and fetches
// each row by outbox_event's key. The same seeds (backlogSeed's 120
// sessions of 8 delivered replies and mine's 5 undelivered rows, written
// through the candidate's commits and marks), the same VACUUM variants
// (each table the read reads after session 91, outbox_backlog among
// them, one at a time and all together, and none), with no statistics
// and after ANALYZE, a page of 500 and of 2, the first call, the kept
// plan and the generic plan; and what must hold of any acceptable plan,
// as assertPositionOrder holds it of the as-built read, with the index
// the backlog's: the page's rows come off outbox_backlog_pos_idx in
// position order (an index scan or an index-only scan); the outbox is
// read in the page step only by outbox_event_pkey for one position; no
// Sort above a read of the outbox or of the backlog; no Seq Scan of
// either; the backlog's rows the page step reads no more than the bound
// (sweepReadBound, the same rows by the invariant); and the three plans
// one plan, as the function's plan_cache_mode makes them.
func TestTheCandidatesSweeperKeepsPositionOrderWhateverTheTablesSize(t *testing.T) {
	candidateSurvey(t)
	c := plantest.Candidate{Backlog: true, DropPartials: true}
	tables := append(append([]string{}, sweepProbeTables...), "outbox_backlog")
	variants := []probeVariant{{Name: "no vacuum"}}
	for _, tb := range tables {
		variants = append(variants, probeVariant{Name: "VACUUM " + tb + " after session 91", Vacuum: seedVacuum{After: 91, Tables: []string{tb}}})
	}
	variants = append(variants, probeVariant{Name: "VACUUM of every table it reads after session 91", Vacuum: seedVacuum{After: 91, Tables: tables}})
	cells := 0
	for _, v := range variants {
		t.Run(v.Name, func(t *testing.T) {
			ctx := plantest.ReadGuard(t)
			pool, s, rows := candBacklogSeed(t, c, v.Vacuum)
			withoutGenericPlans(t, pool)
			older := coordtest.T0().Add(time.Hour)
			plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
				for _, limit := range []int{500, 2} {
					got, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: older, Limit: limit})
					require.NoError(t, err)
					require.Len(t, got, min(rows, limit))
					bound := sweepReadBound(t, pool, 0, limit, got)
					plans := plantest.ProcedurePlans(t, pool, `SELECT * FROM stream_backlog('', '', 0, false, $1, $2)`, older, limit)
					for _, p := range []struct {
						which string
						plans []string
					}{{"the first call", plans.First}, {"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
						name := fmt.Sprintf("%s, %s, a page of %d, %s", v.Name, way, limit, p.which)
						assertBacklogPositionOrder(t, name, p.plans, bound)
						cells++
						if v.Vacuum.After == 0 {
							for _, tb := range planTablesRead(p.plans) {
								assert.Contains(t, tables, tb, "%s: a table the read reads is probed with a VACUUM mid-seed", name)
							}
						}
					}
					first, kept, generic := sweepPlanShapes(plans.First), sweepPlanShapes(plans.Kept), sweepPlanShapes(plans.Generic)
					name := fmt.Sprintf("%s, %s, a page of %d", v.Name, way, limit)
					assert.Equal(t, first, kept, "%s: the first call's plans are the kept ones", name)
					assert.Equal(t, first, generic, "%s: the first call's plans are the generic ones", name)
					without := plantest.ProcedurePlans(t, pool, `SELECT * FROM nogeneric.stream_backlog('', '', 0, false, $1, $2)`, older, limit)
					for _, p := range []struct {
						which string
						plans []string
					}{{"the first call", without.First}, {"the kept plan", without.Kept}, {"the generic plan", without.Generic}} {
						assertBacklogPositionOrder(t, name+", without plan_cache_mode, "+p.which, p.plans, bound)
						cells++
					}
				}
			})
		})
	}
	t.Logf("the candidate's sweeper read kept position order in %d plans", cells)
}

// candBacklogSeed is backlogSeed on c, made before the first row.
func candBacklogSeed(t *testing.T, c plantest.Candidate, vacuum seedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	plantest.InstallCandidate(t, pool, c)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range 120 {
		chattySession(t, s, fmt.Sprintf("other-%d", i), 8, 0)
		if i+1 == vacuum.After {
			vacuumAt(t, pool, fmt.Sprintf("session %d of 121", vacuum.After), vacuum.Tables...)
		}
	}
	rows := chattySession(t, s, "mine", 8, 5)
	plantest.CheckCandidateInvariants(t, pool, c)
	return pool, s, rows
}

// nodesOn is every node of plan that reads table, with the lines under it
// up to its first child.
func nodesOn(plan, table string) []string {
	lines := strings.Split(plan, "\n")
	var out []string
	for i, l := range lines {
		if !strings.Contains(l, " on "+table+" ") && !strings.HasSuffix(l, " on "+table) {
			continue
		}
		node := []string{strings.TrimSpace(l)}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			node = append(node, strings.TrimSpace(n))
		}
		out = append(out, strings.Join(node, "\n"))
	}
	return out
}

// assertBacklogPositionOrder is assertPositionOrder with the backlog's
// index in place of outbox_unpumped_pos_idx (the doc above).
func assertBacklogPositionOrder(t *testing.T, name string, plans []string, bound int) {
	t.Helper()
	page := sweepPageStep(plans)
	for _, p := range plans {
		assert.NotContains(t, p, "Seq Scan on outbox_event", "%s: no scan of the outbox", name)
		assert.NotContains(t, p, "Seq Scan on outbox_backlog", "%s: no scan of the backlog", name)
	}
	read, byIndex := 0, 0
	for _, p := range page {
		for _, node := range nodesOn(p, "outbox_backlog") {
			first, _, _ := strings.Cut(node, "\n")
			if !assert.Regexp(t, `Index (Only )?Scan using outbox_backlog_pos_idx on outbox_backlog`, first, "%s: the page's rows come off the backlog's index on pos: %s", name, node) {
				continue
			}
			byIndex++
			if strings.Contains(first, "never executed") {
				continue
			}
			m := planRowsRe.FindStringSubmatch(first)
			if !assert.NotNil(t, m, "%s: the index scan's figures: %s", name, node) {
				continue
			}
			var rows, loops, removed int
			fmt.Sscan(m[1], &rows)
			fmt.Sscan(m[2], &loops)
			if r := removedByFilter.FindStringSubmatch(node); r != nil {
				fmt.Sscan(r[1], &removed)
			}
			read += (rows + removed) * loops
		}
		for _, node := range nodesOn(p, "outbox_event") {
			first, _, _ := strings.Cut(node, "\n")
			if assert.Contains(t, first, "Index Scan using outbox_event_pkey on outbox_event", "%s: the page step reads the outbox only by its key: %s", name, node) {
				assert.Regexp(t, `Index Cond: \(pos = [^)]*\)`, node, "%s: the outbox's key only probed by one position: %s", name, node)
			}
		}
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			m := sortNode.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			for _, n := range lines[i+1:] {
				if strings.TrimSpace(n) != "" && len(n)-len(strings.TrimLeft(n, " ")) <= len(m[1]) {
					break
				}
				assert.NotContains(t, n, " on outbox_event", "%s: a Sort above a read of the outbox: %s", name, strings.TrimSpace(l))
				assert.NotContains(t, n, " on outbox_backlog", "%s: a Sort above a read of the backlog: %s", name, strings.TrimSpace(l))
			}
		}
	}
	assert.Positive(t, byIndex, "%s: the page's rows come off outbox_backlog_pos_idx", name)
	assert.LessOrEqual(t, read, bound, "%s: the backlog rows the page step reads", name)
}

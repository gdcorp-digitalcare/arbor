//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A fork copies one session's rows by seeks of that session's, not by
// whole-table reads (docs/bugs.md, the row "A fork copies by whole-table
// reads, a delete checks message.to_agent by a scan"): the copies of its
// actors' own ledgers (actor_ledger), its steps (turn_step) and its outbox
// rows (outbox_event) each read about as many rows as the origin has of
// them, whatever the database holds of other sessions, in the first call's
// plan, the kept plan and the generic one.
func TestAForkCopiesBySeeksOfItsOwnSessionsRows(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "other", 60, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)

	const origin = "mine-s0"
	count := func(table, where string) int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where, origin).Scan(&n))
		return n
	}
	own := map[string]int{
		"actor_ledger": count("actor_ledger", `agent_id IN (SELECT id FROM agent WHERE session_id = $1)`),
		"turn_step":    count("turn_step", `session_id = $1`),
		"outbox_event": count("outbox_event", `session_id = $1`),
	}
	all := map[string]int{}
	for table := range own {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		all[table] = n
	}
	var end int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(pos) FROM write_end WHERE session_id = $1`, origin).Scan(&end))
	call := func(k int) (string, []any) {
		return postgres.ForkCall(domain.ForkCmd{From: origin, At: end, NewID: fmt.Sprintf("fk-session-%02d", k),
			AgentIDs:   map[string]string{origin + "-root": fmt.Sprintf("fk-root-%02d", k), origin + "-peer": fmt.Sprintf("fk-peer-%02d", k)},
			BindingIDs: map[string]string{}, By: "op"}, coordtest.T0())
	}
	first := plantest.ExplainedCallsEach(t, pool, "auto", plantest.KeptCalls, call)
	generic := plantest.ExplainedCallsEach(t, pool, "force_generic_plan", 1, func(int) (string, []any) { return call(plantest.KeptCalls) })
	statements := map[string]string{ // the copy of each table, by the text its statement begins with
		"actor_ledger": "INSERT INTO actor_ledger",
		"turn_step":    "INSERT INTO turn_step",
		"outbox_event": "INSERT INTO outbox_event",
	}
	for _, p := range []struct {
		which string
		plans []string
	}{{"first call", first[0]}, {"kept plan", first[plantest.KeptCalls-1]}, {"generic plan", generic[0]}} {
		for table, prefix := range statements {
			plan := outPosStatement(t, p.plans, prefix)
			assert.NotContains(t, plan, "Seq Scan on "+table, "%s, %s", p.which, table)
		}
		// every statement of the fork reads no more of these tables than the
		// origin has of them: the copies, the sums, the positions, the heads
		for _, plan := range p.plans {
			for table := range own {
				read := 0
				for _, n := range tableNodes(plan, table) {
					read += max(planNodeRead(n), 0)
				}
				if read > 3*own[table]+10 {
					t.Errorf("%s: %d rows of %s read (the origin has %d of the table's %d) by\n%s", p.which, read, table, own[table], all[table], plan)
				}
			}
		}
	}
}

// tableNodes are the plan's nodes on table (any alias), each with the lines
// of its own that follow.
func tableNodes(plan, table string) []string {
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

// planNodeRead is the rows a node read: its rows and those its filter
// removed, each times its loops (-1: the node has no actual rows).
func planNodeRead(node string) int {
	m := plantest.PlanRowsRe.FindStringSubmatch(node)
	if m == nil {
		return -1
	}
	var rows, loops, removed int
	fmt.Sscan(m[1], &rows)
	fmt.Sscan(m[2], &loops)
	if r := plantest.RemovedByFilter.FindStringSubmatch(node); r != nil {
		fmt.Sscan(r[1], &removed)
	}
	return (rows + removed) * loops
}

// A fork reads each actor's projection as of its point by one seek of the
// actor's own steps that returned one: the newest step at or before the
// point with a projection (fork_session's agent copy), the partial index
// turn_step_projection_idx (agent_id, pos) WHERE projection IS NOT NULL,
// never a scan of the table or of the actor's every step. It is read in the
// first call's plan, the kept plan and the generic one.
func TestAForkReadsAnActorsProjectionByItsPartialIndex(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "other", 60, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)

	const origin = "mine-s0"
	var end int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(pos) FROM write_end WHERE session_id = $1`, origin).Scan(&end))
	call := func(k int) (string, []any) {
		return postgres.ForkCall(domain.ForkCmd{From: origin, At: end, NewID: fmt.Sprintf("fp-session-%02d", k),
			AgentIDs:   map[string]string{origin + "-root": fmt.Sprintf("fp-root-%02d", k), origin + "-peer": fmt.Sprintf("fp-peer-%02d", k)},
			BindingIDs: map[string]string{}, By: "op"}, coordtest.T0())
	}
	first := plantest.ExplainedCallsEach(t, pool, "auto", plantest.KeptCalls, call)
	generic := plantest.ExplainedCallsEach(t, pool, "force_generic_plan", 1, func(int) (string, []any) { return call(plantest.KeptCalls) })
	for _, p := range []struct {
		which string
		plans []string
	}{{"first call", first[0]}, {"kept plan", first[plantest.KeptCalls-1]}, {"generic plan", generic[0]}} {
		seen := false
		for _, plan := range p.plans {
			for _, n := range tableNodes(plan, "turn_step") {
				// the partial index's predicate is implied, so an index plan does not print it
				if !strings.Contains(n, "projection IS NOT NULL") && !strings.Contains(n, "turn_step_projection_idx") {
					continue
				}
				seen = true
				assert.Contains(t, n, "turn_step_projection_idx", "%s: the projection is read through its partial index", p.which)
				assert.NotContains(t, n, "Seq Scan", "%s", p.which)
			}
		}
		assert.True(t, seen, "%s: the plans hold the projection's read", p.which)
	}
}

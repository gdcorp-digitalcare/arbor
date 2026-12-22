//go:build integration

package plans_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/plantest"
)

// An actor's own close ends its subtree in the commit that moves it to
// closing (commit_step calls _terminate_subtree after the transition). For
// an actor with no child the walk reads the actor's own row and probes
// agent_parent_idx for its children: it reads nothing of any other actor,
// in the first call's plan, the kept one and the generic one, with no
// statistics and after ANALYZE, on a database of many sessions.
func TestTheWalkOfAnOwnCloseProbesChildrenByParentAndReadsNothingElse(t *testing.T) {
	pool, _ := commitReadsSeed(t)
	ctx := t.Context()
	// the walk as the commit calls it: the actor already closing; undone,
	// so that it can run again on the same connection
	_, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION _plan_test_end(p_agent text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    BEGIN
        UPDATE agent SET status = 'closing' WHERE id = p_agent;
        PERFORM _terminate_subtree(p_agent, now(), 'terminated');
        RAISE EXCEPTION 'undo the close' USING ERRCODE = 'ZZ001';
    EXCEPTION WHEN SQLSTATE 'ZZ001' THEN NULL;
    END;
END;
$$`)
	require.NoError(t, err)
	// other sessions' child actors: the rows a walk that reads every child
	// of the table would read (bulk-1-one's, none of them the actor's)
	const others = 2000
	_, err = pool.Exec(ctx, `INSERT INTO agent (id, session_id, parent_id, path, definition_urn, status, state, max_lifetime_at, created_at)
		SELECT 'kid-' || g, 'bulk-1', 'bulk-1-one', '/bulk-1-one/kid-' || g, 'seed:child:1', 'running', '{}', now(), now() FROM generate_series(1, $1) g`, others)
	require.NoError(t, err)
	live := "bulk-0-one" // a root of another session, with no child
	var kids int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE parent_id = $1`, live).Scan(&kids))
	require.Zero(t, kids)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		plans := plantest.ProcedurePlans(t, pool, `SELECT _plan_test_end($1)`, live)
		first, kept, generic := plans.Of(t, "FROM _subtree(p_root)")
		for _, p := range []struct{ which, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			name := way + ", " + p.which
			t.Logf("%s:\n%s", name, p.plan)
			nodes := nodesOn(p.plan, "agent")
			require.NotEmpty(t, nodes, "%s: a read of agent", name)
			total := 0
			for _, n := range nodes {
				assert.NotContains(t, n, "Seq Scan", "%s: agent scanned: %s", name, n)
				got := rowsRead(n)
				require.GreaterOrEqual(t, got, 0, "%s: the node's rows: %s", name, n)
				total += got
			}
			assert.LessOrEqual(t, total, 1, "%s: the actor's own row, and no row of any other actor (%d)", name, others)
			assert.Contains(t, p.plan, "agent_parent_idx", "%s: its children sought by their parent", name)
			assert.Regexp(t, `Index Cond: \(parent_id = `, p.plan, "%s: one probe for each actor of the walk, by that actor", name)
			assert.NotContains(t, p.plan, "Hash Join", "%s: the children of every actor hashed", name)
		}
	})
}

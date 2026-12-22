//go:build integration

package plans_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The owed lifecycle calls of one session (owed_lifecycle_calls(session,
// 256): a session's close waits on it, docs/tasks.md K-31) seek the
// session's rows by lifecycle_call_session_idx in the plan a connection
// keeps, which is generic, planned while the table held ten rows and used
// after it grew to 20,000 (no statistics). It was one statement whose
// (p_session = ” OR c.session_id = p_session) was a Seq Scan of the
// table in that plan (2.9 ms at 100,000 rows).
func TestTheOwedCallsReadOfASessionSeeksItsRowsInAKeptPlan(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO lifecycle_call (session_id, app, module_name, call_name)
		SELECT 'ls-' || g, 'seed', 'memory', 'session_closed' FROM generate_series(1, 8) g`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO lifecycle_call (session_id, app, module_name, call_name)
		VALUES ('ls-target', 'seed', 'memory', 'session_closed'), ('ls-target', 'seed', 'memory', 'session_deleted')`)
	require.NoError(t, err)

	const reads, grownAt = 12, 8
	calls := plantest.ExplainedCallsEach(t, pool, "auto", reads, func(i int) (string, []any) {
		if i == grownAt { // the kept plan was made on ten rows
			_, err := pool.Exec(ctx, `INSERT INTO lifecycle_call (session_id, app, module_name, call_name)
				SELECT 'gr-' || g, 'seed', 'memory', 'session_closed' FROM generate_series(1, 20000) g`)
			require.NoError(t, err)
		}
		return `SELECT * FROM owed_lifecycle_calls($1, $2)`, []any{"ls-target", 256}
	})
	generic := plantest.ExplainedCalls(t, pool, "force_generic_plan", 1, `SELECT * FROM owed_lifecycle_calls($1, $2)`, "ls-target", 256)[0]
	for _, p := range []struct {
		name  string
		plans []string
	}{{"the kept plan, after the table grew", calls[reads-1]}, {"the generic plan", generic}} {
		var found bool
		for _, s := range p.plans {
			if !strings.Contains(s, " on lifecycle_call") {
				continue
			}
			found = true
			t.Logf("%s:\n%s", p.name, s)
			assert.NotContains(t, s, "Seq Scan on lifecycle_call", "%s: the table scanned", p.name)
			assert.Contains(t, s, "lifecycle_call_session_idx", "%s: the session's index sought", p.name)
		}
		assert.True(t, found, "%s: a read of lifecycle_call", p.name)
	}
}

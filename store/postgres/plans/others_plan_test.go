//go:build integration

package plans_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/plantest"
)

// The backlog read's others step (the stream's rows in a page's range
// that the page does not hold: _stream_backlog_general's,
// _stream_backlog_session's and _stream_backlog_undelivered's) reads the
// outbox by the actor AND the range, in the plan a connection keeps and
// the generic one, with no statistics and after ANALYZE, on pumpSeed's
// database: the pump's read, a tail's heal from 0 and one row behind, the
// sweeper's read. Its
// outbox node's index condition holds the range, and the range is never a
// filter tested on the actor's rows. Since the id columns have their keys'
// collation (2026-11-13) the plain range (p.agent_id = pa.id AND p.pos
// BETWEEN x.lo AND x.hi) was planned as a seek of the actor's whole outbox
// by outbox_pos_idx with the range a join filter (every row the actor
// ever wrote, on every commit: 10,001 rows at 90,000 positions of the
// session; docs/read-write.md §4.6); before it, as a read of the range by
// position. It replaces TestBacklogReadComputesPrevOncePerPage's
// look-alike "the page's range of a stream", which EXPLAINed a statement
// written out with literals and never the procedure's own plan.
func TestTheOthersStepReadsTheActorsRowsInThePagesRange(t *testing.T) {
	ctx := context.Background()
	pool, _, _ := pumpSeed(t)
	var hi int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(o.pos) FROM outbox_event o WHERE o.agent_id = 'other-0-root'`).Scan(&hi))
	calls := []struct {
		name, call string
		args       []any
	}{
		{"the pump's read", `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`, nil},
		{"a heal from 0", `SELECT * FROM stream_backlog('other-0', 'other-0-root', 0, true, NULL, 100)`, nil},
		{"a heal one row behind", `SELECT * FROM stream_backlog('other-0', 'other-0-root', $1, true, NULL, 100)`, []any{hi - 1}},
		{"the sweeper's read", `SELECT * FROM stream_backlog('', '', 0, false, NULL, 500)`, nil},
	}
	rangeAsFilter := regexp.MustCompile(`Filter: .*pos >= x\.lo`)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range calls {
			_, kept, generic := plantest.ProcedurePlans(t, pool, c.call, c.args...).Of(t, "WITH page AS MATERIALIZED")
			for _, p := range []struct{ which, plan string }{{"the kept plan", kept}, {"the generic plan", generic}} {
				name := way + ", " + c.name + ", " + p.which
				i := strings.Index(p.plan, "CTE others")
				require.GreaterOrEqual(t, i, 0, "%s: the others step", name)
				others := p.plan[i:]
				if j := strings.Index(others, "CTE chain"); j >= 0 {
					others = others[:j]
				}
				t.Logf("%s, the others step:\n%s", name, others)
				nodes := plantest.OutboxNodes(others)
				require.NotEmpty(t, nodes, "%s: the others step reads the outbox", name)
				for _, n := range nodes {
					assert.NotContains(t, n, "Seq Scan", "%s: the outbox scanned: %s", name, n)
					assert.Regexp(t, `(Index|Recheck) Cond: .*pos.*x\.lo.*x\.hi|(Index|Recheck) Cond: .*pos >= .*pos <= `, n, "%s: the range is the read's index condition: %s", name, n)
				}
				assert.NotRegexp(t, rangeAsFilter, others, "%s: the range tested as a filter on the actor's rows", name)
			}
		}
	})
}

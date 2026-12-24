//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/plantest"
)

// The reads that join a session's actors to their outbox rows seek each
// actor's rows by outbox_pos_idx (agent_id, pos) in the plan a connection
// keeps, with no statistics and after ANALYZE, on pumpSeed's database (120
// other sessions' 2,400 delivered rows): _deliver's read of the session's
// entries past p_after, run by every commit of a session with an
// actor-target binding, and outside_since, the outbox follow's read. Until
// 2026-11-13 outbox_event.agent_id had the database's default collation
// and agent.id "C", so no index of the outbox by actor could serve the
// join: the kept plans scanned the outbox (a Seq Scan with no statistics,
// 2,466 rows; a walk of outbox_event_pkey after ANALYZE), the session's
// actors a hash join (docs/read-write.md §4.6; the collation is held by
// TestEveryIDColumnHasItsKeysCollation). A tail's heal
// (_stream_backlog_stream) is asserted by
// TestTheHealsReadSeeksOnlyTheStreamsActorsRows.
func TestTheOutboxReadsOfASessionsActorsSeekByActor(t *testing.T) {
	ctx := context.Background()
	pool, s, _ := pumpSeed(t)
	watchedSession(t, s)
	var watchedHead int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(o.pos) FROM outbox_event o WHERE o.agent_id = 'watched-root'`).Scan(&watchedHead))
	var own int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = 'other-0'`).Scan(&own))
	calls := []struct {
		name, call, marker string
		args               []any
		first              bool // the first call too, not only the kept and generic plans
	}{
		{"_deliver, every binding, a session with one to an actor, after its head", `SELECT _deliver('watched', $1, 'n', NULL)`, "WITH e AS", []any{watchedHead}, false},
		{"outside_since, no limit", `SELECT * FROM outside_since('other-0', 0, 0)`, "'emitted'", nil, true},
		{"outside_since, a limit", `SELECT * FROM outside_since('other-0', 0, 50)`, "'emitted'", nil, true},
	}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range calls {
			first, kept, generic := plantest.ProcedurePlans(t, pool, c.call, c.args...).Of(t, c.marker)
			plans := []struct{ which, plan string }{{"the kept plan", kept}, {"the generic plan", generic}}
			if c.first {
				plans = append(plans, struct{ which, plan string }{"the first call", first})
			}
			for _, p := range plans {
				name := fmt.Sprintf("%s, %s, %s", way, c.name, p.which)
				t.Logf("%s:\n%s", name, p.plan)
				nodes := plantest.OutboxNodes(p.plan)
				require.NotEmpty(t, nodes, "%s: a read of the outbox", name)
				// outside_since reads the session's rows in position order by outbox_session_pos_idx
				// (a page stops at its limit: TestOutsideSincePageReadsAPageOfRows); the rest by actor
				assert.True(t, strings.Contains(p.plan, "on outbox_pos_idx") || strings.Contains(p.plan, "using outbox_pos_idx") ||
					(strings.HasPrefix(c.name, "outside_since") && strings.Contains(p.plan, "using outbox_session_pos_idx")),
					"%s: the session's rows sought by outbox_pos_idx (by outbox_session_pos_idx for outside_since)", name)
				for _, n := range nodes {
					assert.NotContains(t, n, "Seq Scan", "%s: the outbox scanned: %s", name, n)
					assert.NotContains(t, n, "outbox_event_pkey", "%s: the outbox's key walked: %s", name, n)
					assert.NotRegexp(t, `Rows Removed by Filter: [1-9]`, n, "%s: another session's rows read and dropped: %s", name, n)
					if m := planRowsRe.FindStringSubmatch(n); m != nil {
						var rows, loops int
						fmt.Sscan(m[1], &rows)
						fmt.Sscan(m[2], &loops)
						assert.LessOrEqual(t, rows*loops, own, "%s: no more rows than one session's own: %s", name, n)
					}
				}
			}
		}
	})
}

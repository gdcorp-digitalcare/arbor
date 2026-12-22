//go:build integration

package plans_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
)

// renew_leases is a procedure that COMMITs after each row (K-88), so it has
// no SET enable_seqscan clause: it asks for the index scan with set_config
// before each update. Its update of a row reads that row by agent_pkey and
// no other, in the first call's plan, the kept one and the generic one, with
// no statistics and after ANALYZE, on a database of many sessions.
func TestTheRenewalOfALeaseSeeksItsRowByKeyWithoutTheProceduresSetting(t *testing.T) {
	pool, _ := commitReadsSeed(t)
	// three rows: the second and third are planned after the first row's
	// COMMIT reset the transaction-local setting, which each update asks for
	// again (set_config(..., true) is local to the row's transaction)
	ids := []string{"bulk-0-one", "bulk-1-one", "bulk-2-one"}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		now := coordtest.T0()
		plans := plantest.ProcedurePlans(t, pool, `CALL renew_leases($1, $2, $3, $4, $5)`,
			"nobody", ids, pgtype.Interval{Microseconds: int64(30 * time.Second / time.Microsecond), Valid: true}, now, []string{})
		for _, p := range []struct {
			which string
			all   []string
		}{{"the first call", plans.First}, {"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
			var updates []string
			for _, pl := range p.all {
				if strings.Contains(pl, "UPDATE agent x SET lease_expires_at") {
					updates = append(updates, pl)
				}
			}
			require.Len(t, updates, len(ids), "%s, %s: one update a row, every row's own", way, p.which)
			for i, plan := range updates {
				name := fmt.Sprintf("%s, %s, row %d", way, p.which, i+1)
				t.Logf("%s:\n%s", name, plan)
				nodes := nodesOn(plan, "agent")
				require.NotEmpty(t, nodes, "%s: a read of agent", name)
				total := 0
				for _, n := range nodes {
					if !strings.Contains(n, "Scan") {
						continue // the Update node above the scan
					}
					assert.NotContains(t, n, "Seq Scan", "%s: agent scanned: %s", name, n)
					assert.Contains(t, n, "agent_pkey", "%s: its row by key: %s", name, n)
					got := rowsRead(n)
					require.GreaterOrEqual(t, got, 0, "%s: the node's rows: %s", name, n)
					total += got
				}
				assert.LessOrEqual(t, total, 1, "%s: the one row, none of any other actor", name)
			}
		}
	})
}

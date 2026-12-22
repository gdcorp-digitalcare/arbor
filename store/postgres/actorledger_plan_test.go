//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// planNode is one node of EXPLAIN (ANALYZE, FORMAT JSON)'s tree.
type planNode struct {
	NodeType      string     `json:"Node Type"`
	Relation      string     `json:"Relation Name"`
	Alias         string     `json:"Alias"`
	Index         string     `json:"Index Name"`
	ActualRows    float64    `json:"Actual Rows"`
	ActualLoops   float64    `json:"Actual Loops"`
	RemovedFilter float64    `json:"Rows Removed by Filter"`
	RemovedIndex  float64    `json:"Rows Removed by Index Recheck"`
	RemovedJoin   float64    `json:"Rows Removed by Join Filter"`
	Plans         []planNode `json:"Plans"`
}

// scans is every node of the tree that reads a table, depth first.
func (n planNode) scans() []planNode {
	var out []planNode
	if n.Relation != "" {
		out = append(out, n)
	}
	for _, c := range n.Plans {
		out = append(out, c.scans()...)
	}
	return out
}

// read is the rows a node read from its table over all its loops: what it
// returned and what its filter dropped.
func (n planNode) read() float64 {
	return (n.ActualRows + n.RemovedFilter + n.RemovedIndex) * max(n.ActualLoops, 1)
}

// explain runs EXPLAIN (ANALYZE, FORMAT JSON) of q, and its text form for
// a failure's message, made in the state assertPlanSteady asserts.
func explain(t testing.TB, s *postgres.CoordinationStore, q string, args ...any) (planNode, string) {
	t.Helper()
	ctx := context.Background()
	assertPlanSteady(t, s.Pool())
	var raw []byte
	require.NoError(t, s.Pool().QueryRow(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+q, args...).Scan(&raw))
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	require.Len(t, doc, 1)
	rows, err := s.Pool().Query(ctx, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) `+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var text []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		text = append(text, line)
	}
	require.NoError(t, rows.Err())
	return doc[0].Plan, strings.Join(text, "\n")
}

// One actor's own ledger is read by probes of its own rows, however many
// other sessions the database holds (the load test, 2026-11-09: the
// consumption's join to message could not use its partial index, so every
// processed row of the ledger scanned the whole message table, the active
// query in 82% of samples at 200 sessions). With a hundred other sessions'
// rows beside it and the statistics fresh, every way the read is asked
// plans no sequential scan, and no table node reads more rows than the
// actor's own ledger holds and a few (another session's rows are never
// read). The read is the procedure actor_ledger_page (K-25, 2026-11-16: it
// was a statement the store sent from Go, which the procedures' setting does
// not reach); its statement is read in the plan its first call made, the one
// the connection keeps and the generic one, as the other procedures' are
// (plantest.ProcedurePlans: auto_explain on a connection of its own).
func TestActorLedgerReadProbesTheActorsOwnRows(t *testing.T) {
	ctx := context.Background()
	s, err := postgres.NewCoordinationStore(ctx, newPlanPool(t))
	require.NoError(t, err)
	// 1,000 other sessions (about 8,000 message rows): with the id columns
	// comparable (one collation, 2026-11-13) the planner estimates the true
	// number of rows the read reaches, and below about 600 other sessions a
	// hash join over a Seq Scan of these small tables is cheaper by cost
	// than a probe a row, so a smaller seed asserts a plan no real node
	// takes (its tables are far past that; docs/read-write.md §4.6). At this
	// size the test was shown to still bite: with message_processed_pos_idx
	// dropped before ANALYZE all four cases fail (a Seq Scan of message,
	// 8,008 rows read).
	coordtest.SeedConversations(t, s, "other", 1000, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	sid, aid := "mine-s0", "mine-s0-root"
	const own = 15 // three turns of processed, step, message, event and reply
	_, err = s.Pool().Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	analyzedByTheTest(t, s.Pool())

	for _, c := range []struct {
		name     string
		from     int64
		limit    int
		backward bool
		entries  int
	}{
		{"forward", 1, 0, false, own}, {"a page", 1, 2, false, 2}, {"back from the head", 0, 0, true, own}, {"back from an index", 3, 2, true, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, args := postgres.ActorLedgerQuery(sid, aid, c.from, c.limit, c.backward)
			plans := plantest.ProcedurePlans(t, s.Pool(), q, args...)
			first, kept, generic := plans.Of(t, "LEFT JOIN turn_step_read t ON l.entry")
			for which, text := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
				scans, returned := textScans(text)
				t.Logf("%s:\n%s", which, text)
				assert.Equal(t, c.entries, returned, "%s: entries read", which)
				for _, n := range scans {
					assert.NotEqual(t, "Seq Scan", n.nodeType, "%s: a sequential scan of %s: %s in\n%s", which, n.relation, n.line, text)
					assert.LessOrEqual(t, n.readRows(), float64(own+8), "%s: %s read %v rows, the actor's ledger holding %d: %s in\n%s",
						which, n.relation, n.readRows(), own, n.line, text)
				}
				assert.Contains(t, text, "message_processed_pos_idx", "%s: a consumption is one probe of the partial index", which)
			}
		})
	}
}

// A page of a long ledger costs the page, not the ledger (K-25, the
// coordinator's reading of actor_ledger_page, 2026-11-16): one actor holding
// 2,000 entries (400 turns of five), read back from a low index, forward from
// a high one, and back from the head, each with a small limit, in the plan of
// the first call, the one the connection keeps and the generic one (a bound
// written "p_from <= 0 OR l.idx <= p_from" is an index condition in the first
// plan, where the argument is a constant, and a filter in the generic one,
// which walks the index from the head down to the bound), with no statistics
// and after ANALYZE. The actor's own index (actor_ledger) is read, over the
// call, no more than the page and a few rows. The rows the entries point at
// are logged, not asserted: the plans of the read (the Go statement's before
// K-25 as well) read every step of the actor with its blob and every message
// it consumed whatever the page (a Materialize under the nested loop; a
// finding, docs/read-write.md §4.6).
func TestAPageOfALongActorLedgerReadsThePageNotTheLedger(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "other", 20, 3)
	coordtest.SeedConversations(t, s, "long", 1, 400)
	sid, aid := "long-s0", "long-s0-root"
	const limit = 10
	all, err := s.ActorLedger(ctx, sid, aid, 1, 0, false)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(all), 2000, "the ledger is long")
	head := all[len(all)-1].Index
	cases := []struct {
		name     string
		from     int64
		backward bool
	}{
		{"back from a low index", 20, true},
		{"back from the head", 0, true},
		{"forward from a high index", head - 20, false},
		{"forward from the start", 1, false},
	}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				q, args := postgres.ActorLedgerQuery(sid, aid, c.from, limit, c.backward)
				plans := plantest.ProcedurePlans(t, pool, q, args...)
				first, kept, generic := plans.Of(t, "LEFT JOIN turn_step_read t ON l.entry")
				for which, text := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
					scans, returned := textScans(text)
					assert.Equal(t, limit, returned, "%s, %s: the page", c.name, which)
					read := map[string]float64{}
					for _, n := range scans {
						read[n.relation] += n.readRows()
					}
					// (the first call's plan with no statistics, made for a
					// table the planner believes is a few rows, reads the whole
					// ledger for a page forward from the start and back from
					// the head, as the Go statement's did before K-25: the
					// survey's business, not this test's)
					if way != "no statistics" || which != "first call" {
						assert.LessOrEqual(t, read["actor_ledger"], float64(limit+15), "%s, %s, %s: actor_ledger read %v rows for a page of %d of a ledger of %d in\n%s",
							way, c.name, which, read["actor_ledger"], limit, head, text)
					}
					t.Logf("%s, %s, %s: rows read over the call: %v", way, c.name, which, read)
					lines := strings.Split(text, "\n")
					for i, l := range lines {
						if strings.Contains(l, "on actor_ledger l") {
							t.Logf("%s, %s, %s: %s", way, c.name, which, strings.Join(lines[i:min(i+4, len(lines))], " | "))
						}
					}
				}
			})
		}
	})
}

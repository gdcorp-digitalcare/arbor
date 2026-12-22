//go:build measure

package load_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The poll's selection with the side table (agent_open_turn, written by
// commit_step at the flips: installPGSide) beside the store's own: the same
// four states as TestMeasureProbesBPollCure (nothing due, 5 due, 3
// unfinished with a lapsed lease, one unfinished whose lease was handed
// back), the unfinished turns written by the store's own CommitStep with
// the edited function, ids compared in order; the median of 50 calls on a
// held connection and the agent and side-table rows read, with no statistics
// and analyzed.
//
//	go test -tags measure -run '^TestMeasureProbesCSideSelection$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureProbesCSideSelection(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{100, 1000, 10000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var table strings.Builder
	table.WriteString("| Actors | Statistics | Selection as built | With the side table | Rows read, as built | Rows read, side table |\n|---|---|---|---|---|---|\n")
	for _, n := range sizes {
		t.Run(fmt.Sprintf("actors=%d", n), func(t *testing.T) {
			ctx := context.Background()
			p := &probeB{t: t, calls: 50, name: "postgres", n: n}
			p.pool = integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, p.pool)
			installPGSide(t, p.pool)
			s, err := postgres.NewCoordinationStore(ctx, p.pool)
			require.NoError(t, err)
			p.s = s
			p.seed(ctx)
			p.now = probeT0.Add(2 * time.Hour)
			var def string
			require.NoError(t, p.pool.QueryRow(ctx, `SELECT pg_get_functiondef('claim_due_agents'::regproc)`).Scan(&def))
			m := regexp.MustCompile(`(?s)FOR v_id IN\s*(WITH due AS.*?)\s*FOR NO KEY UPDATE OF a SKIP LOCKED\s*LOOP`).FindStringSubmatch(def)
			require.NotNil(t, m)
			_, err = p.pool.Exec(ctx, `CREATE FUNCTION probe_sel_orig(p_limit integer, p_now timestamptz) RETURNS SETOF text LANGUAGE plpgsql SET enable_seqscan = off AS $f$
BEGIN RETURN QUERY `+m[1]+`; END $f$`)
			require.NoError(t, err)
			_, err = p.pool.Exec(ctx, `CREATE FUNCTION probe_sel_side(p_limit integer, p_now timestamptz) RETURNS SETOF text LANGUAGE plpgsql SET enable_seqscan = off AS $f$
BEGIN RETURN QUERY
        WITH due AS (
            SELECT m.to_agent, min(m.seq) AS oldest
              FROM message m
             WHERE m.processed_at IS NULL AND m.deliver_at <= p_now
             GROUP BY m.to_agent
        ), cand AS (
            SELECT d.to_agent AS id FROM due d
            UNION
            SELECT o.agent_id FROM agent_open_turn o
        )
        SELECT a.id
          FROM cand c
          JOIN agent a ON a.id = c.id
          LEFT JOIN due ON due.to_agent = a.id
          LEFT JOIN agent_open_turn u ON u.agent_id = a.id
         WHERE a.status <> 'closed'
           AND (a.lease_holder IS NULL OR a.lease_expires_at <= p_now)
           AND (due.oldest IS NOT NULL OR u.agent_id IS NOT NULL)
           AND (a.status <> 'parked'
                OR EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = a.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
         ORDER BY (u.agent_id IS NOT NULL) DESC, coalesce(due.oldest, 0), a.id COLLATE "C"
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
END $f$`)
			require.NoError(t, err)
			ids := func(fn string) []string {
				rows, err := p.pool.Query(ctx, `SELECT * FROM `+fn+`(256, $1)`, p.now)
				require.NoError(t, err)
				defer rows.Close()
				var out []string
				for rows.Next() {
					var id string
					require.NoError(t, rows.Scan(&id))
					out = append(out, id)
				}
				require.NoError(t, rows.Err())
				return out
			}
			same := func(what string, want int) {
				a, b := ids("probe_sel_orig"), ids("probe_sel_side")
				require.Len(t, a, want, what)
				require.Equal(t, a, b, what)
				t.Logf("MEASURE probes-c side %d actors: %s: both select %d agents, the same, in order", n, what, want)
			}
			same("nothing due", 0)
			p.due(ctx)
			same("5 due", 5)
			sessions := n / 5
			stepOf := func(id, node string, release bool) {
				c, ok, err := s.ClaimAgent(ctx, id, node, 10*time.Minute, probeT0)
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: node,
					Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":2}`)}}, probeT0))
				if release {
					require.NoError(t, s.ReleaseLease(ctx, id, c.Agent.Epoch))
				}
			}
			for k := range 3 {
				stepOf(fmt.Sprintf("s%05d-c3", (k*sessions/3+1)%sessions), "crashed", false)
			}
			same("5 due and 3 unfinished with a lapsed lease", 8)
			stepOf(fmt.Sprintf("s%05d-c4", sessions/2), "stopped", true)
			same("5 due, 3 unfinished with a lapsed lease and 1 with its lease handed back", 9)
			for _, st := range []string{"none", "analyzed"} {
				if st == "analyzed" {
					_, err := p.pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				var res, read [2]string
				for i, fn := range []string{"probe_sel_orig", "probe_sel_side"} {
					h := newHeldStore(t, p.pool)
					call := func() error {
						rows, err := h.pool.Query(ctx, `SELECT * FROM `+fn+`(256, $1)`, p.now)
						if err != nil {
							return err
						}
						rows.Close()
						return rows.Err()
					}
					res[i] = msOf(p.medianOf(call))
					plans := h.explain(t, func() { require.NoError(t, call()) })
					var hit []string
					for _, pl := range plans {
						if strings.Contains(pl, "WITH due AS") {
							hit = append(hit, pl)
						}
					}
					read[i] = relFacts(strings.Join(hit, "\n"))
				}
				fmt.Fprintf(&table, "| %d | %s | %s | %s | %s | %s |\n", n, st, res[0], res[1], read[0], read[1])
			}
		})
	}
	t.Logf("MEASURE probes-c side selection (load average %s):\n%s", loadAvg(), table.String())
}

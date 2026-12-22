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

// The shape of a cure for the poll (docs/tasks.md K-30 and K-20), measured
// on a copy and built nowhere: the poll's selection (the statement of
// claim_due_agents that names the agents to claim, copied from the store's
// own function by its text, without its claim loop) beside a candidate that
// reads the agents by key from the two sets that can owe the poll work (the
// agents a due message names, the agents whose lease lapsed with one held),
// created in the test's own database under other names. Same database, as
// the poll's test writes it (probeB.seed through the store), with 5 actors
// due and 3 with an unfinished turn whose lease lapsed (claimed, a step
// committed not final, never released); the two selections' ids are
// compared (in order) with nothing due, with 5 due, and with the 3
// unfinished beside; then each is timed (median of MEASURE_CALLS single
// calls after 12) on a held connection, and the agents they read, from
// auto_explain, with no statistics and after ANALYZE. The lifetime sweep's
// two halves are read the same way: the lifetime half alone (its partial
// index's key), and the idle half alone.
//
//	go test -tags measure -run '^TestMeasureProbesBPollCure$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureProbesBPollCure(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{100, 1000, 10000})
	calls := measureEnv(t, "MEASURE_CALLS", 50)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var table strings.Builder
	table.WriteString("| Actors | Statistics | Selection as built | A: lapsed lease | B: flag | Agents read, as built | Agents read, A | Agents read, B | Lifetime half alone: agents read | Idle half alone: agents read |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, n := range sizes {
		t.Run(fmt.Sprintf("actors=%d", n), func(t *testing.T) {
			ctx := context.Background()
			p := &probeB{t: t, calls: calls, name: "postgres", n: n}
			p.pool = integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, p.pool)
			s, err := postgres.NewCoordinationStore(ctx, p.pool)
			require.NoError(t, err)
			p.s = s
			p.seed(ctx)
			p.now = probeT0.Add(2 * time.Hour)

			var def string
			require.NoError(t, p.pool.QueryRow(ctx, `SELECT pg_get_functiondef('claim_due_agents'::regproc)`).Scan(&def))
			m := regexp.MustCompile(`(?s)FOR v_id IN\s*(WITH due AS.*?)\s*FOR NO KEY UPDATE OF a SKIP LOCKED\s*LOOP`).FindStringSubmatch(def)
			require.NotNil(t, m, "the store's selection")
			orig := m[1]
			_, err = p.pool.Exec(ctx, `CREATE FUNCTION probe_sel_orig(p_limit integer, p_now timestamptz) RETURNS SETOF text LANGUAGE plpgsql SET enable_seqscan = off AS $f$
BEGIN RETURN QUERY `+orig+`; END $f$`)
			require.NoError(t, err)
			_, err = p.pool.Exec(ctx, `CREATE FUNCTION probe_sel_cand(p_limit integer, p_now timestamptz) RETURNS SETOF text LANGUAGE plpgsql SET enable_seqscan = off AS $f$
BEGIN RETURN QUERY
        WITH due AS (
            SELECT m.to_agent, min(m.seq) AS oldest
              FROM message m
             WHERE m.processed_at IS NULL AND m.deliver_at <= p_now
             GROUP BY m.to_agent
        ), cand AS (
            SELECT d.to_agent AS id FROM due d
            UNION
            SELECT x.id FROM agent x WHERE x.lease_holder IS NOT NULL AND x.lease_expires_at <= p_now AND x.status <> 'closed'
        )
        SELECT a.id
          FROM cand c
          JOIN agent a ON a.id = c.id
          LEFT JOIN due ON due.to_agent = a.id
         WHERE a.status <> 'closed'
           AND (a.lease_holder IS NULL OR a.lease_expires_at <= p_now)
           AND (due.oldest IS NOT NULL OR _unfinished(a.id))
           AND (a.status <> 'parked'
                OR EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = a.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
         ORDER BY _unfinished(a.id) DESC, coalesce(due.oldest, 0), a.id COLLATE "C"
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
END $f$`)
			require.NoError(t, err)

			// candidate B: the agents mid-turn found by a flag of their own (a
			// column of the test's copy, set by the test's UPDATE where the
			// store's commit would write it, and its partial index)
			_, err = p.pool.Exec(ctx, `ALTER TABLE agent ADD COLUMN unfinished boolean NOT NULL DEFAULT false;
CREATE INDEX agent_unfinished_idx ON agent (id) WHERE unfinished`)
			require.NoError(t, err)
			_, err = p.pool.Exec(ctx, `CREATE FUNCTION probe_sel_flag(p_limit integer, p_now timestamptz) RETURNS SETOF text LANGUAGE plpgsql SET enable_seqscan = off AS $f$
BEGIN RETURN QUERY
        WITH due AS (
            SELECT m.to_agent, min(m.seq) AS oldest
              FROM message m
             WHERE m.processed_at IS NULL AND m.deliver_at <= p_now
             GROUP BY m.to_agent
        ), cand AS (
            SELECT d.to_agent AS id FROM due d
            UNION
            SELECT x.id FROM agent x WHERE x.unfinished AND x.status <> 'closed'
        )
        SELECT a.id
          FROM cand c
          JOIN agent a ON a.id = c.id
          LEFT JOIN due ON due.to_agent = a.id
         WHERE a.status <> 'closed'
           AND (a.lease_holder IS NULL OR a.lease_expires_at <= p_now)
           AND (due.oldest IS NOT NULL OR a.unfinished)
           AND (a.status <> 'parked'
                OR EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = a.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
         ORDER BY a.unfinished DESC, coalesce(due.oldest, 0), a.id COLLATE "C"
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
			same := func(what string, want int, a1MustMatch bool) {
				_, err := p.pool.Exec(ctx, `UPDATE agent SET unfinished = _unfinished(id) WHERE status <> 'closed'`)
				require.NoError(t, err)
				a, b, c := ids("probe_sel_orig"), ids("probe_sel_cand"), ids("probe_sel_flag")
				require.Len(t, a, want, what)
				require.Equal(t, a, c, "%s: candidate B (the flag) selects what the store's statement does, in its order", what)
				if a1MustMatch {
					require.Equal(t, a, b, "%s: candidate A selects what the store's statement does, in its order", what)
				}
				t.Logf("MEASURE probes-b cure actors=%d: %s: the store's statement selects %d agents; candidate B (the flag) the same, in order; candidate A (the lapsed lease) %d (the same: %v)", n, what, want, len(b), fmt.Sprint(a) == fmt.Sprint(b))
			}
			same("nothing due", 0, true)
			p.due(ctx)
			same("5 due", 5, true)
			sessions := n / 5
			for k := range 3 { // an unfinished turn, its lease lapsed: claimed by another node, a step not final, never released
				id := fmt.Sprintf("s%05d-c3", (k*sessions/3+1)%sessions)
				c, ok, err := s.ClaimAgent(ctx, id, "crashed", 10*time.Minute, probeT0)
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "crashed",
					Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":2}`)}}, probeT0))
			}
			same("5 due and 3 unfinished with a lapsed lease", 8, true)
			{ // an unfinished turn whose lease was handed back (runtime/turn.go forget: shutdown, a crash, a cap's stop)
				id := fmt.Sprintf("s%05d-c4", sessions/2)
				c, ok, err := s.ClaimAgent(ctx, id, "stopped", 10*time.Minute, probeT0)
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "stopped",
					Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{"n":2}`)}}, probeT0))
				require.NoError(t, s.ReleaseLease(ctx, id, c.Agent.Epoch))
			}
			same("5 due, 3 unfinished with a lapsed lease and 1 unfinished with its lease handed back", 9, false)

			var lifetime, idle string
			for _, st := range []string{"none", "analyzed"} {
				if st == "analyzed" {
					_, err := p.pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				var res [3]string
				var read [3]string
				for i, fn := range []string{"probe_sel_orig", "probe_sel_cand", "probe_sel_flag"} {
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
					read[i] = agentReads(strings.Join(hit, "\n"))
					t.Logf("MEASURE probes-b cure PLAN actors=%d stats=%s %s: %s\n%s", n, st, fn, relFacts(strings.Join(hit, "\n")), strings.Join(hit, "\n----\n"))
				}
				// the lifetime sweep's halves, each by itself
				halves := [2]string{}
				for i, q := range []string{
					`SELECT x.id FROM agent x WHERE x.status IN ('initializing', 'running', 'parked') AND x.max_lifetime_at <= $1`,
					`SELECT x.id FROM agent x WHERE x.status IN ('initializing', 'running', 'parked') AND x.idle_secs > 0 AND coalesce(x.last_turn_at, x.created_at) + make_interval(secs => x.idle_secs) <= $1`,
				} {
					h := newHeldStore(t, p.pool)
					_, err := h.pool.Exec(ctx, `SET enable_seqscan = off`)
					require.NoError(t, err)
					plans := h.explain(t, func() {
						rows, err := h.pool.Query(ctx, q, p.now)
						require.NoError(t, err)
						rows.Close()
					})
					halves[i] = agentReads(strings.Join(plans, "\n"))
					t.Logf("MEASURE probes-b cure PLAN actors=%d stats=%s sweep half %d: %s", n, st, i, relFacts(strings.Join(plans, "\n")))
				}
				lifetime, idle = halves[0], halves[1]
				fmt.Fprintf(&table, "| %d | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", n, st, res[0], res[1], res[2], read[0], read[1], read[2], lifetime, idle)
			}
		})
	}
	t.Logf("MEASURE probes-b poll cure (load average %s, median of %d calls after 12):\n%s", loadAvg(), calls, table.String())
}

// agentReads is the rows a plan's scans of agent read (by any access path,
// the index nodes of agent's indexes counted apart by relFacts).
func agentReads(plan string) string {
	var parts []string
	for _, f := range strings.Split(relFacts(plan), "; ") {
		if strings.HasPrefix(f, "agent ") {
			parts = append(parts, f)
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}

// The shape of a cure for the sweeper's chunk match (docs/tasks.md K-21),
// measured on a copy and built nowhere: the store's _stream_backlog_undelivered
// copied under another schema with two more settings in its header
// (enable_hashjoin and enable_mergejoin off, as enable_seqscan is for every
// procedure), so its chunk's statement can join agent, session and
// ledger_blob only by nested loops, each by the key (the planner's choice by
// cost, with the chunk function's row estimate of 500, is a merge join over
// a walk of ledger_blob's key or a hash join, whichever is cheaper for 500
// rows). The database is probeB's (sessions written through the store, "mine"
// with 5 undelivered rows), no statistics and analyzed; the rows both return
// are compared; the time is the median of MEASURE_CALLS calls on a held
// connection, and the rows the chunk statement reads of each table from
// auto_explain.
//
//	go test -tags measure -run '^TestMeasureProbesBSweeperCure$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureProbesBSweeperCure(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ACTORS", []int{100, 1000, 10000})
	calls := measureEnv(t, "MEASURE_CALLS", 50)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var table strings.Builder
	table.WriteString("| Actors | Statistics | As built: call | As built: chunk statement reads | Joins by nested loop only: call | Joins by nested loop only: chunk statement reads |\n|---|---|---|---|---|---|\n")
	for _, n := range sizes {
		t.Run(fmt.Sprintf("actors=%d", n), func(t *testing.T) {
			ctx := context.Background()
			p := &probeB{t: t, calls: calls, name: "postgres", n: n}
			p.pool = integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, p.pool)
			s, err := postgres.NewCoordinationStore(ctx, p.pool)
			require.NoError(t, err)
			p.s = s
			p.seed(ctx)
			p.mine(ctx)
			def := func(fn string) string {
				var d string
				require.NoError(t, p.pool.QueryRow(ctx, `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&d))
				return d
			}
			dispatcher, sweeper := def("public.stream_backlog"), def("public._stream_backlog_undelivered")
			require.Contains(t, sweeper, "SET enable_seqscan TO 'off'")
			sweeper = strings.Replace(sweeper, "FUNCTION public._stream_backlog_undelivered(", "FUNCTION nlonly._stream_backlog_undelivered(", 1)
			sweeper = strings.Replace(sweeper, " SET enable_seqscan TO 'off'\n", " SET enable_seqscan TO 'off'\n SET enable_hashjoin TO 'off'\n SET enable_mergejoin TO 'off'\n", 1)
			require.Contains(t, sweeper, "enable_mergejoin")
			dispatcher = strings.Replace(dispatcher, "FUNCTION public.stream_backlog(", "FUNCTION nlonly.stream_backlog(", 1)
			require.Contains(t, dispatcher, "FROM _stream_backlog_undelivered(")
			dispatcher = strings.Replace(dispatcher, "FROM _stream_backlog_undelivered(", "FROM nlonly._stream_backlog_undelivered(", 1)
			for _, stmt := range []string{`CREATE SCHEMA nlonly`, sweeper, dispatcher} {
				_, err := p.pool.Exec(ctx, stmt)
				require.NoError(t, err)
			}
			older := probeT0.Add(time.Hour)
			rowsOf := func(fn string) string {
				rows, err := p.pool.Query(ctx, `SELECT binding_id, session_id, pos, prev FROM `+fn+`('', '', 0, false, $1, 500)`, older)
				require.NoError(t, err)
				defer rows.Close()
				var out []string
				for rows.Next() {
					var b, sid string
					var pos, prev int64
					require.NoError(t, rows.Scan(&b, &sid, &pos, &prev))
					out = append(out, fmt.Sprint(b, sid, pos, prev))
				}
				require.NoError(t, rows.Err())
				return strings.Join(out, ";")
			}
			a, b := rowsOf("public.stream_backlog"), rowsOf("nlonly.stream_backlog")
			require.NotEmpty(t, a)
			require.Equal(t, a, b, "both return the same rows")
			for _, st := range []string{"none", "analyzed"} {
				if st == "analyzed" {
					_, err := p.pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				var res, read [2]string
				for i, fn := range []string{"public.stream_backlog", "nlonly.stream_backlog"} {
					h := newHeldStore(t, p.pool)
					call := func() error {
						rows, err := h.pool.Query(ctx, `SELECT * FROM `+fn+`('', '', 0, false, $1, 500)`, older)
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
						if strings.Contains(pl, "SELECT c.pos, c.kind, c.for_whom") {
							hit = append(hit, pl)
						}
					}
					read[i] = relFacts(strings.Join(hit, "\n"))
					t.Logf("MEASURE probes-b sweeper cure PLAN actors=%d stats=%s %s: %s\n%s", n, st, fn, read[i], strings.Join(hit, "\n----\n"))
				}
				fmt.Fprintf(&table, "| %d | %s | %s | %s | %s | %s |\n", n, st, res[0], read[0], res[1], read[1])
			}
		})
	}
	t.Logf("MEASURE probes-b sweeper cure (load average %s, median of %d calls after 12):\n%s", loadAvg(), calls, table.String())
}

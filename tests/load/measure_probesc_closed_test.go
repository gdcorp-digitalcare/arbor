//go:build measure

package load_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The poll with nothing due on a database of 10,000 actors of which 9,000
// are closed (1,800 of the 2,000 sessions killed through the store's own
// KillSubtree, which closes every actor and then the session; none
// archived), against the same 10,000 all live (probeB.seed: sessions of an
// exposed root and four children, written through the store). Time: the
// median of 50 calls (12 before), ClaimDue as the node calls it; on
// Postgres the kept plan's rows read by agent (and removed by the filter),
// on SQLite the plan of the statement and the agent rows it loads (a count
// of status <> 'closed'). Asserts nothing about the values.
//
//	go test -tags measure -run '^TestMeasureProbesCClosed$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureProbesCClosed(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var table strings.Builder
	table.WriteString("| Store | Actors | Closed (sessions closed, not archived) | Poll, nothing due | Agent rows read | Agents the poll loads or returns |\n|---|---|---|---|---|---|\n")
	for _, store := range []string{"postgres", "sqlite"} {
		for _, closed := range []int{0, 1800} {
			t.Run(fmt.Sprintf("%s/closed sessions=%d", store, closed), func(t *testing.T) {
				ctx := context.Background()
				p := &probeB{t: t, calls: 50, name: store, n: 10000}
				var timed domain.CoordinationStore
				var h *heldStore
				switch store {
				case "postgres":
					p.pool = integtest.NewPool(t, url)
					autovacuumOffEverywhere(t, p.pool)
					s, err := postgres.NewCoordinationStore(ctx, p.pool)
					require.NoError(t, err)
					p.s = s
				case "sqlite":
					sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
					t.Cleanup(func() { _ = sq.Close() })
					p.s, p.sq = sq, sq
				}
				p.seed(ctx)
				for i := range closed {
					_, err := p.s.KillSubtree(ctx, fmt.Sprintf("s%05d-root", i), probeT0)
					require.NoError(t, err)
				}
				p.now = probeT0.Add(2 * time.Hour)
				var liveN, allN, closedSessions int
				switch store {
				case "postgres":
					require.NoError(t, p.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status <> 'closed'), count(*) FROM agent`).Scan(&liveN, &allN))
					require.NoError(t, p.pool.QueryRow(ctx, `SELECT count(*) FROM session WHERE status = 'closed'`).Scan(&closedSessions))
					h = newHeldStore(t, p.pool)
					timed = h.s
				case "sqlite":
					require.NoError(t, p.sq.DB().QueryRow(`SELECT count(*) FILTER (WHERE status <> 'closed'), count(*) FROM agent`).Scan(&liveN, &allN))
					require.NoError(t, p.sq.DB().QueryRow(`SELECT count(*) FROM session WHERE status = 'closed'`).Scan(&closedSessions))
					timed = p.s
				}
				d := p.medianOf(func() error { return p.poll(timed, 0) })
				read := "see the plan"
				if h != nil {
					plans := h.explain(t, func() { require.NoError(t, p.poll(timed, 0)) })
					var hit []string
					for _, pl := range plans {
						if strings.Contains(pl, "WITH due AS") {
							hit = append(hit, pl)
						}
					}
					read = relFacts(strings.Join(hit, "\n"))
					removed := ""
					for _, l := range strings.Split(strings.Join(hit, "\n"), "\n") {
						if strings.Contains(l, "Rows Removed by Filter") {
							removed += strings.TrimSpace(l) + "; "
						}
					}
					t.Logf("MEASURE probes-c closed %s closed=%d: %s; filters: %s\n%s", store, closed, read, removed, strings.Join(hit, "\n----\n"))
				} else {
					rows, err := p.sq.DB().Query(`EXPLAIN QUERY PLAN SELECT id FROM agent WHERE status <> 'closed' ORDER BY created_at, id`)
					require.NoError(t, err)
					var parts []string
					for rows.Next() {
						var id, parent, unused int
						var detail string
						require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
						parts = append(parts, detail)
					}
					rows.Close()
					read = fmt.Sprintf("%s: scans %d agent rows", strings.Join(parts, " | "), allN)
				}
				t.Logf("MEASURE probes-c closed %s: %d agents, %d not closed, %d sessions closed: poll %s (load %s)", store, allN, liveN, closedSessions, msOf(d), loadAvg())
				fmt.Fprintf(&table, "| %s | %d | %d actors in %d sessions | %s | %s | %d |\n", store, allN, allN-liveN, closedSessions, msOf(d), read, liveN)
			})
		}
	}
	t.Logf("MEASURE probes-c closed:\n%s", table.String())
}

// The lifetime sweep on SQLite split (docs/tasks.md K-20): Sweep as built
// (the store's call: every live agent loaded, each read again) against the
// two halves as statements of their own, ids only, on the store's own
// file at 1,000 and 10,000 actors with nothing past its lifetime or idle:
// the lifetime half (status in the live three and max_lifetime_at <= now),
// the idle half (idle_nanos > 0 and the last turn, or creation, plus idle
// <= now), each with EXPLAIN QUERY PLAN and the median of 50 calls, with
// no index beyond the store's own, then with a partial index on
// max_lifetime_at for the first and an index on the expression for the
// second (created on the copy through the store's handle).
//
//	go test -tags measure -run '^TestMeasureProbesCSQLiteSweep$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureProbesCSQLiteSweep(t *testing.T) {
	var table strings.Builder
	table.WriteString("| Actors | Sweep as built | Lifetime half, no new index | Idle half, no new index | Lifetime half, partial index | Idle half, expression index |\n|---|---|---|---|---|---|\n")
	for _, n := range []int{1000, 10000} {
		t.Run(fmt.Sprintf("actors=%d", n), func(t *testing.T) {
			ctx := context.Background()
			sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = sq.Close() })
			p := &probeB{t: t, calls: 50, name: "sqlite", n: n, s: sq, sq: sq}
			p.seed(ctx)
			p.now = probeT0.Add(2 * time.Hour)
			built := p.medianOf(func() error { return p.sweepCall(sq) })
			// idle_nanos > 0 on every actor of the copy for the halves, as a child's is by default
			_, err := sq.DB().Exec(`UPDATE agent SET idle_nanos = ?`, int64(15*time.Minute))
			require.NoError(t, err)
			live := `status IN ('initializing', 'running', 'parked')`
			lifeQ := `SELECT id FROM agent WHERE ` + live + ` AND max_lifetime_at <= ?`
			idleQ := `SELECT id FROM agent WHERE ` + live + ` AND idle_nanos > 0 AND coalesce(last_turn_at, created_at) + idle_nanos <= ?`
			run := func(q string) (time.Duration, string) {
				now := probeT0.Add(-time.Hour).UnixNano() // nothing past its lifetime, nothing idle
				d := p.medianOf(func() error {
					rows, err := sq.DB().Query(q, now)
					if err != nil {
						return err
					}
					return drain(rows)
				})
				rows, err := sq.DB().Query(`EXPLAIN QUERY PLAN `+q, now)
				require.NoError(t, err)
				var parts []string
				for rows.Next() {
					var id, parent, unused int
					var detail string
					require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
					parts = append(parts, detail)
				}
				rows.Close()
				return d, strings.Join(parts, " | ")
			}
			l0, lp0 := run(lifeQ)
			i0, ip0 := run(idleQ)
			for _, q := range []string{
				`CREATE INDEX probe_life_idx ON agent (max_lifetime_at) WHERE ` + live,
				`CREATE INDEX probe_idle_idx ON agent ((coalesce(last_turn_at, created_at) + idle_nanos)) WHERE ` + live + ` AND idle_nanos > 0`,
			} {
				_, err := sq.DB().Exec(q)
				require.NoError(t, err, q)
			}
			l1, lp1 := run(lifeQ)
			i1, ip1 := run(idleQ)
			t.Logf("MEASURE probes-c sqlite sweep %d actors: as built %s; lifetime half %s [%s]; idle half %s [%s]; with indexes: lifetime %s [%s], idle %s [%s]",
				n, msOf(built), msOf(l0), lp0, msOf(i0), ip0, msOf(l1), lp1, msOf(i1), ip1)
			fmt.Fprintf(&table, "| %d | %s | %s [%s] | %s [%s] | %s [%s] | %s [%s] |\n", n, msOf(built), msOf(l0), lp0, msOf(i0), ip0, msOf(l1), lp1, msOf(i1), ip1)
		})
	}
	t.Logf("MEASURE probes-c sqlite sweep (load average %s):\n%s", loadAvg(), table.String())
}

func drain(rows *sql.Rows) error {
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

var _ = sqlite.Open

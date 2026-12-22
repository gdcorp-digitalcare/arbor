//go:build measure

package sqlite_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// What PRAGMA optimize costs the SQLite store, which has one connection, so
// a run holds every store call behind it (the coordinator's stop lines,
// 2026-11-20: the at-open run on a never-analyzed database of 100,000
// sessions and actors under about a second, a periodic run under about
// 100 ms). Each cell: sessions and their agents seeded through SQL, never
// analyzed; the at-open run (analysis_limit, optimize=0x10002) timed; then
// the tables grown tenfold, the most a run waits for, and the periodic run
// (optimize, no flag) timed; then the periodic run again with nothing
// changed. It asserts nothing about the values.
//
//	go test -tags measure -run '^TestMeasureSQLiteOptimize$' -count=1 -v -timeout 30m ./store/sqlite/
func TestMeasureSQLiteOptimize(t *testing.T) {
	for _, limit := range []int{400, 1000} {
		for _, n := range []int{10000, 100000} {
			t.Run(fmt.Sprintf("limit=%d/sessions=%d", limit, n), func(t *testing.T) {
				s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })
				seed := func(from, count int) {
					_, err := s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM g WHERE i < %d)
						INSERT INTO session (id, app, status, created_at, partition, revision, labels, outcome)
						SELECT 'p' || (i %% 2) || '.s' || i, CASE WHEN i %% 8 = 0 THEN 'care' ELSE 'other' || (i %% 7) END,
						       CASE WHEN i %% 10 = 0 THEN 'closed' ELSE 'running' END, i * 60000000000,
						       'part-' || (i %% 200), i %% 3, '{"name":"s"}',
						       CASE WHEN i %% 10 = 0 THEN '{"status":"succeeded"}' END FROM g`, from, from+count-1))
					require.NoError(t, err)
					_, err = s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM g WHERE i < %d)
						INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at, epoch, final_epoch, projection, lease_holder, lease_expires_at)
						SELECT 'p' || (i %% 2) || '.a' || i, 'p' || (i %% 2) || '.s' || i, '/a' || i, 'care:one:1', 'running', 1, 1,
						       1, 1, NULL, '', NULL FROM g`, from, from+count-1))
					require.NoError(t, err)
				}
				run := func(sql string) time.Duration {
					t0 := time.Now()
					_, err := s.DB().Exec(sql)
					require.NoError(t, err)
					return time.Since(t0)
				}
				seed(1, n)
				stats := func() int {
					var rows int
					require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_stat1`).Scan(&rows))
					return rows
				}
				_ = run(fmt.Sprintf(`PRAGMA analysis_limit=%d`, limit))
				open := run(`PRAGMA optimize=0x10002`)
				afterOpen := stats()
				seed(n+1, 9*n)
				grown := run(`PRAGMA optimize`)
				idle := run(`PRAGMA optimize`)
				// the most a periodic run can do: every table analyzed, under the limit
				full := run(`ANALYZE`)
				t.Logf("MEASURE optimize limit=%d sessions+agents=%d: at open (never analyzed) %v, sqlite_stat1 rows %d; periodic after 10x growth %v; periodic with nothing changed %v; a whole ANALYZE under the limit at %d %v",
					limit, n, open, afterOpen, grown, idle, 10*n, full)
			})
		}
	}
}

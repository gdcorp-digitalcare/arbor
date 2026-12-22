//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-16: what the ended index (session_app_ended_idx, the partial index of the
// ended counts) costs the write that closes a session. N sessions of app
// "care" (and N of "other") are seeded as the sessions view's probe seeds
// them (k16SeedBoth), then M of the live ones are closed one at a time through
// the store's own close path, TerminateSession (every agent of the session
// terminated, the session closed and its outcome written in that one write),
// and each call is timed.
//
//   - MEASURE_K16_CLOSE_N: sessions an app (default 100000)
//   - MEASURE_K16_CLOSE_M: closes timed (default 500; at most the live sessions, a fifth of N)
//   - MEASURE_K16_CLOSE_ARMS: with, without (default both): "without" drops the
//     index after the seed, on a database seeded the same way
//
// Each arm prints a line: MEASURE k16-close store=<pg|sqlite> arm=<with|without> n=<N> m=<M> p50_ms=<> p95_ms=<> max_ms=<>
func TestMeasureK16CloseCost(t *testing.T) {
	n := measureEnv(t, "MEASURE_K16_CLOSE_N", 100000)
	m := measureEnv(t, "MEASURE_K16_CLOSE_M", 500)
	require.LessOrEqual(t, m, n/5, "M closes need M live sessions, a fifth of N")
	arms := strings.Split(envOr("MEASURE_K16_CLOSE_ARMS", "with,without"), ",")
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, arm := range arms {
		arm = strings.TrimSpace(arm)
		require.Contains(t, []string{"with", "without"}, arm)
		t.Run("pg/"+arm, func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, pool)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			k16SeedBoth(t, s, k16PGFinish{pool}, 0, n, 4)
			if arm == "without" {
				_, err = pool.Exec(ctx, `DROP INDEX session_app_ended_idx`)
				require.NoError(t, err)
			}
			_, err = pool.Exec(ctx, `VACUUM ANALYZE`)
			require.NoError(t, err)
			k16CloseTimes(t, s, "pg", arm, n, m)
		})
		t.Run("sqlite/"+arm, func(t *testing.T) {
			ctx := context.Background()
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			k16SeedBoth(t, s, k16SQLiteFinish{s.DB()}, 0, n, 1)
			if arm == "without" {
				_, err := s.DB().ExecContext(ctx, `DROP INDEX session_app_ended_idx`)
				require.NoError(t, err)
			}
			_, err := s.DB().ExecContext(ctx, `ANALYZE`)
			require.NoError(t, err)
			k16CloseTimes(t, s, "sqlite", arm, n, m)
		})
	}
}

// k16CloseTimes closes the first m live sessions of app "care" (the seed's
// kinds 16 to 19 of i mod 20), one TerminateSession each, and prints the
// timings.
func k16CloseTimes(t *testing.T, s domain.CoordinationStore, store, arm string, n, m int) {
	t.Helper()
	ctx := context.Background()
	var ids []string
	for i := 0; i < n && len(ids) < m; i++ {
		if i%20 >= 16 {
			ids = append(ids, fmt.Sprintf("c%07d", i))
		}
	}
	require.Len(t, ids, m)
	var took []time.Duration
	for _, id := range ids {
		start := time.Now()
		_, err := s.TerminateSession(ctx, id, k16Now)
		took = append(took, time.Since(start))
		require.NoError(t, err, id)
	}
	sort.Slice(took, func(a, b int) bool { return took[a] < took[b] })
	at := func(q float64) float64 { return k16ms(took[int(q*float64(len(took)-1))]) }
	fmt.Printf("MEASURE k16-close store=%s arm=%s n=%d m=%d p50_ms=%.3f p95_ms=%.3f max_ms=%.3f\n", store, arm, n, m, at(0.5), at(0.95), at(1))
}

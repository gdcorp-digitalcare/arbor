//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
)

// K-31 (docs/tasks.md; docs/read-write.md §4.6): owed_lifecycle_calls, a SQL
// function inlined in the store's prepared statement, with
// (p_session = '' OR c.session_id = p_session). The one-session read is the
// module host's deliver(ctx, sessionID, ...) at each session's end
// (usecase.TerminateSession through Lifecycle.Closed, the archive and the
// purge through Deleted, runtime's sessionMayHaveClosed) and
// usecase.OpenSuccessor.Of; the every-session read is Retry on the sweep.
// lifecycle_call holds only the calls still owed, so it grows while a
// module's call keeps failing.
//
//	go test -tags measure -run '^TestMeasureK31OwedPostgres$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasureK31OwedSQLite$' -count=1 -v -timeout 30m ./tests/load/
//
// MEASURE_K31_SIZES (default 10,1000,10000,100000) is the owed rows in the
// table, all in all, across that many sessions of their own plus the
// target's two. Rows are written by a direct INSERT (the procedures that owe
// them are not the read measured), half never attempted and half attempted.
//
// Postgres, three states, every table with autovacuum off from before the
// first row:
//   - "none": no statistics ever (the database never analyzed), a
//     connection planning each call afresh (plan_cache_mode =
//     force_custom_plan), so the plan is made for the grown table;
//   - "analyzed": the same after an ANALYZE at that size;
//   - "kept": no statistics, a connection of a pool of one held for 24 h that
//     made 8 reads while the table held 10 rows, so its prepared statement's
//     generic plan was kept, then used as the table grew (its backend pid
//     checked unchanged at the end).
//
// The plan is auto_explain's (ANALYZE, BUFFERS) of the call, the time the
// median of runs of 30 calls (3 on a slow call).

type k31Row struct{ size, state, one, all, node string }

func k31Seed(t *testing.T, pool *pgxpool.Pool, have, size int) int {
	t.Helper()
	if have == 0 {
		_, err := pool.Exec(context.Background(), `INSERT INTO lifecycle_call (session_id, app, module_name, call_name)
			VALUES ('ls-target', 'seed', 'memory', 'session_closed'), ('ls-target', 'seed', 'memory', 'session_deleted')`)
		require.NoError(t, err)
		have = 2
	}
	if size > have {
		_, err := pool.Exec(context.Background(), `INSERT INTO lifecycle_call (session_id, app, module_name, call_name, attempted_at)
			SELECT 'ls-' || g, 'seed', 'memory', 'session_closed', CASE WHEN g % 2 = 0 THEN now() END FROM generate_series($1::int, $2::int) g`, have+1, size)
		require.NoError(t, err)
	}
	return max(size, have)
}

// k31Facts is the lifecycle_call node of a call's plans: its node, rows read
// (rows times loops) and rows its filter removed; the sort above it, if any.
func k31Facts(plans []string) string {
	for _, p := range plans {
		if !strings.Contains(p, " on lifecycle_call") {
			continue
		}
		var out []string
		var last = -1
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			switch {
			case strings.Contains(l, " on lifecycle_call"):
				m := planNodeRe.FindStringSubmatch(l)
				rows := 0
				if r := pgRowsRe.FindStringSubmatch(l); r != nil {
					var a, b int
					fmt.Sscan(r[1], &a)
					fmt.Sscan(r[2], &b)
					rows = a * b
				}
				name := l
				if m != nil {
					name = m[2]
				}
				out = append(out, fmt.Sprintf("%s: read %d", strings.TrimSpace(name), rows))
				last = len(out) - 1
			case strings.Contains(l, "Rows Removed by Filter") && last >= 0:
				if m := pgRemovedRe.FindStringSubmatch(l); m != nil {
					out[last] += ", filter removed " + m[1]
					last = -1
				}
			case strings.Contains(l, "Sort Method"):
				out = append(out, strings.TrimSpace(l))
			case strings.Contains(l, "Buffers: shared") && i > 0 && last == len(out)-1 && last >= 0 && !strings.Contains(out[last], "buffers"):
				out[last] += " (" + strings.TrimSpace(l) + ")"
			}
		}
		return strings.Join(out, "; ")
	}
	return "no lifecycle_call node: " + strings.Join(plans, " | ")
}

func k31Read(t *testing.T, h *heldStore, session string, want int) func() error {
	return func() error {
		got, err := h.s.OwedLifecycleCalls(context.Background(), session, 256)
		if err == nil && len(got) != want {
			err = fmt.Errorf("read %q returned %d rows, want %d", session, len(got), want)
		}
		return err
	}
}

func k31Measure(t *testing.T, h *heldStore, size int) (one, all time.Duration, plan string) {
	t.Helper()
	wantAll := min(size, 256)
	require.NoError(t, k31Read(t, h, "ls-target", 2)())
	require.NoError(t, k31Read(t, h, "", wantAll)())
	// the plans are taken before the timing, as the kept plan is made
	plans := h.explain(t, func() { require.NoError(t, k31Read(t, h, "ls-target", 2)()) })
	plan = k31Facts(plans)
	one = blobRead(t, k31Read(t, h, "ls-target", 2))
	all = blobRead(t, k31Read(t, h, "", wantAll))
	return
}

func TestMeasureK31OwedPostgres(t *testing.T) {
	sizes := measureInts(t, "MEASURE_K31_SIZES", []int{10, 1000, 10000, 100000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var rows []k31Row
	add := func(size int, state string, one, all time.Duration, plan string) {
		rows = append(rows, k31Row{fmt.Sprint(size), state, one.String(), all.String(), plan})
		t.Logf("MEASURE k31 pg size=%d state=%s one-session=%s all-sessions=%s plan: %s", size, state, one, all, plan)
	}

	t.Run("none and kept", func(t *testing.T) {
		pool := integtest.NewPool(t, url)
		autovacuumOffEverywhere(t, pool)
		have := k31Seed(t, pool, 0, 10)
		kept := newHeldStore(t, pool)
		pid := kept.pid(t)
		for range 8 {
			require.NoError(t, k31Read(t, kept, "ls-target", 2)())
		}
		custom := newHeldStore(t, pool)
		_, err := custom.pool.Exec(ctx, `SET plan_cache_mode = force_custom_plan`)
		require.NoError(t, err)
		for _, size := range sizes {
			have = k31Seed(t, pool, have, size)
			t.Logf("stats: %s", func() string {
				var n int64
				require.NoError(t, pool.QueryRow(ctx, `SELECT reltuples::bigint FROM pg_class WHERE relname = 'lifecycle_call'`).Scan(&n))
				return fmt.Sprintf("lifecycle_call reltuples=%d (-1: never analyzed or vacuumed)", n)
			}())
			one, all, plan := k31Measure(t, kept, size)
			add(size, "kept (held connection, 8 reads at 10 rows)", one, all, plan)
			one, all, plan = k31Measure(t, custom, size)
			add(size, "none (no statistics, planned afresh)", one, all, plan)
		}
		require.Equal(t, pid, kept.pid(t), "the held connection was never replaced")
	})

	t.Run("analyzed", func(t *testing.T) {
		pool := integtest.NewPool(t, url)
		autovacuumOffEverywhere(t, pool)
		have := 0
		custom := newHeldStore(t, pool)
		_, err := custom.pool.Exec(ctx, `SET plan_cache_mode = force_custom_plan`)
		require.NoError(t, err)
		for _, size := range sizes {
			have = k31Seed(t, pool, have, size)
			_, err := pool.Exec(ctx, `ANALYZE lifecycle_call`)
			require.NoError(t, err)
			one, all, plan := k31Measure(t, custom, size)
			add(size, "analyzed (ANALYZE at this size, planned afresh)", one, all, plan)
		}
	})

	var b strings.Builder
	b.WriteString("| Owed rows | State | One session (deliver) | Every session (Retry, limit 256) | lifecycle_call node, one session |\n|---|---|---|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", r.size, r.state, r.one, r.all, r.node)
	}
	t.Logf("MEASURE k31 pg:\n%s", b.String())
}

func TestMeasureK31OwedSQLite(t *testing.T) {
	sizes := measureInts(t, "MEASURE_K31_SIZES", []int{10, 1000, 10000, 100000})
	const read = `SELECT id, session_id, app, partition, revision, module_name, call_name, from_session, at_pos, actors, as_of, successor, export, attempted_at
			FROM lifecycle_call WHERE (?1 = '' OR session_id = ?1) ORDER BY attempted_at IS NOT NULL, attempted_at, id LIMIT ?2`
	var b strings.Builder
	b.WriteString("| Owed rows | Statistics | One session (deliver) | Every session (Retry, limit 256) | Plan, one session |\n|---|---|---|---|---|\n")
	for _, analyze := range []bool{false, true} {
		t.Run(fmt.Sprintf("analyzed=%v", analyze), func(t *testing.T) {
			ctx := context.Background()
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			db := s.DB()
			have := 0
			for _, size := range sizes {
				if have == 0 {
					_, err := db.Exec(`INSERT INTO lifecycle_call (session_id, app, module_name, call_name) VALUES ('ls-target', 'seed', 'memory', 'session_closed'), ('ls-target', 'seed', 'memory', 'session_deleted')`)
					require.NoError(t, err)
					have = 2
				}
				if size > have {
					_, err := db.Exec(`WITH RECURSIVE g(n) AS (SELECT ?1 UNION ALL SELECT n + 1 FROM g WHERE n < ?2)
						INSERT INTO lifecycle_call (session_id, app, module_name, call_name, attempted_at)
						SELECT 'ls-' || n, 'seed', 'memory', 'session_closed', CASE WHEN n % 2 = 0 THEN 1700000000000000000 END FROM g`, have+1, size)
					require.NoError(t, err)
					have = size
				}
				if analyze {
					_, err := db.Exec(`ANALYZE`)
					require.NoError(t, err)
				}
				one := func() error {
					got, err := s.OwedLifecycleCalls(ctx, "ls-target", 256)
					if err == nil && len(got) != 2 {
						err = fmt.Errorf("one session returned %d rows", len(got))
					}
					return err
				}
				wantAll := min(size, 256)
				all := func() error {
					got, err := s.OwedLifecycleCalls(ctx, "", 256)
					if err == nil && len(got) != wantAll {
						err = fmt.Errorf("every session returned %d rows, want %d", len(got), wantAll)
					}
					return err
				}
				plan := strings.Join(sqlitePlan(t, s, read, "ls-target", 256), "; ")
				t1, t2 := blobRead(t, one), blobRead(t, all)
				stats := map[bool]string{false: "none", true: "after ANALYZE"}[analyze]
				t.Logf("MEASURE k31 sqlite size=%d stats=%s one-session=%s all-sessions=%s plan: %s", size, stats, t1, t2, plan)
				fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", size, stats, t1, t2, plan)
			}
		})
	}
	t.Logf("MEASURE k31 sqlite:\n%s", b.String())
}

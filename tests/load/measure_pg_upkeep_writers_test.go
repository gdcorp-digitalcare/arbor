//go:build measure

package load_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
)

// TestMeasurePostgresUpkeepWriters is the upkeep plan's step 1, item 4:
// the commits' latency while both partial indexes are rebuilt
// (REINDEX INDEX CONCURRENTLY, one after the other, as the upkeep would)
// with 1,200, 12,000 and 120,000 undelivered rows in the table (written by
// 300 other sessions, 50 replies a commit, left as an outage leaves them).
// Three writer shapes commit through the store's own calls, each reply read
// and marked the pump's way after its commit, only the commit timed
// (CommitStep): "one session": one session, a reply a commit, as fast as one
// goes; "six sessions": six at once, a reply a commit; "burst": one session,
// 100 replies a commit. Each shape runs once alone (before) and once while
// the rebuild runs back to back for as long as the writers do (during: the
// worst case, a rebuild every moment, where the upkeep would run one in thirty
// minutes). The plan's stop line: a commit median over 100 ms or a worst over
// 1 s during a rebuild.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresUpkeepWriters$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresUpkeepWriters(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	sizes := measureInts(t, "MEASURE_UP_SIZES", []int{1200, 12000, 120000})
	type shape struct {
		name            string
		writers, per, n int // sessions, replies a commit, commits each
	}
	shapes := []shape{{"one session", 1, 1, 1500}, {"six sessions", 6, 1, 300}, {"burst of 100", 1, 100, 120}}
	var b strings.Builder
	b.WriteString("| Undelivered rows | Writers | Before: commits, median, p99, worst (ms) | During a rebuild: commits, median, p99, worst (ms) | Rebuilds of both indexes: passes, median, worst (ms) | Stop line (median over 100 ms, worst over 1 s) |\n|---|---|---|---|---|---|\n")
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%d", size), func(t *testing.T) {
			pool := plantest.NewPlanPool(t, url)
			others := upIDs(300, true)
			var writers []string
			for i := range 6 {
				writers = append(writers, fmt.Sprintf("w%030d", i))
			}
			d := openBTDB(t, ctx, pool, plantest.Candidate{}, append(append([]string{}, others...), writers...), func(*btDB) {})
			per := map[string]int{}
			for i := 0; i < size; i += 50 {
				per[others[(i/50)%len(others)]]++
			}
			began := time.Now()
			require.NoError(t, btParallel(others, 6, func(sid string) error {
				for range per[sid] {
					if _, err := d.turn(ctx, sid, d.replies(sid, 50), false); err != nil {
						return err
					}
				}
				return nil
			}))
			_, err := pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			require.GreaterOrEqual(t, upCappedCount(t, pool), min(size, 10001))
			t.Logf("MEASURE upw %d undelivered: written in %s; agent index %d pages, position %d (load %s)", size, time.Since(began).Round(time.Second),
				upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx), loadAverage())
			for _, sh := range shapes {
				run := func(rebuild bool) (commits []time.Duration, rebuilds []time.Duration) {
					var mu sync.Mutex
					var done atomic.Bool
					var wg sync.WaitGroup
					for w := range sh.writers {
						wg.Add(1)
						go func() {
							defer wg.Done()
							for range sh.n {
								tt, err := d.turn(ctx, writers[w], d.replies(writers[w], sh.per), true)
								if err != nil {
									t.Error(err)
									return
								}
								mu.Lock()
								commits = append(commits, tt.commit)
								mu.Unlock()
							}
						}()
					}
					var rw sync.WaitGroup
					if rebuild {
						rw.Add(1)
						go func() {
							defer rw.Done()
							for !done.Load() {
								t0 := time.Now()
								for _, idx := range []string{upAgentIdx, upPosIdx} {
									if _, err := pool.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+idx); err != nil {
										t.Error(err)
										return
									}
								}
								rebuilds = append(rebuilds, time.Since(t0))
							}
						}()
					}
					wg.Wait()
					done.Store(true)
					rw.Wait()
					return
				}
				before, _ := run(false)
				during, rebuilds := run(true)
				line := "ok"
				if median(during) > 100*time.Millisecond || upQuantile(during, 1) > time.Second {
					line = "STOP"
				}
				fmt.Fprintf(&b, "| %d | %s | %d, %s, %s, %s | %d, %s, %s, %s | %d, %s, %s | %s |\n", size, sh.name,
					len(before), ms(median(before)), ms(upQuantile(before, 0.99)), ms(upQuantile(before, 1)),
					len(during), ms(median(during)), ms(upQuantile(during, 0.99)), ms(upQuantile(during, 1)),
					len(rebuilds), ms(median(rebuilds)), ms(upQuantile(rebuilds, 1)), line)
				t.Logf("MEASURE upw %d %s: before %d commits median %s p99 %s worst %s; during %d median %s p99 %s worst %s; %d rebuilds median %s worst %s (load %s)", size, sh.name,
					len(before), ms(median(before)), ms(upQuantile(before, 0.99)), ms(upQuantile(before, 1)),
					len(during), ms(median(during)), ms(upQuantile(during, 0.99)), ms(upQuantile(during, 1)), len(rebuilds), ms(median(rebuilds)), ms(upQuantile(rebuilds, 1)), loadAverage())
			}
		})
	}
	t.Logf("MEASURE upw table:\n%s", b.String())
}

// TestMeasurePostgresUpkeepLockTimeout is item 5: whether lock_timeout
// bounds a rebuild's wait behind a transaction holding an old snapshot.
// Every connection here is its own (pgx.ConnectConfig, never the pool's, so
// no SET is another's): one opens a REPEATABLE READ transaction, reads and
// stays open; another sets lock_timeout and statement_timeout, confirms
// them with SHOW, and runs REINDEX INDEX CONCURRENTLY of the agent index.
// The test says which fired, after how long, with which SQLSTATE, what the
// rebuilding backend waited on (pg_stat_activity, while it waited), what the
// failed rebuild left (pg_index), and that the original index is untouched.
// The scenarios: lock_timeout 10 s with statement_timeout 2 min (the
// plan's), and a control with lock_timeout off and statement_timeout 5 s.
func TestMeasurePostgresUpkeepLockTimeout(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, url)
	upSeed(t, pool, upShape{seq: "outage", history: 200, others: 100, rounds: 5, long: true, backlogs: []int{5}})
	cfg := pool.Config().ConnConfig.Copy()
	var b strings.Builder
	b.WriteString("| lock_timeout | statement_timeout | Fired | After | SQLSTATE | Message | The rebuilding backend waited on | Left behind | Original index |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, sc := range []struct{ lock, stmt string }{{"10s", "2min"}, {"0", "5s"}} {
		snap, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		_, err = snap.Exec(ctx, `BEGIN ISOLATION LEVEL REPEATABLE READ`)
		require.NoError(t, err)
		var n int
		require.NoError(t, snap.QueryRow(ctx, `SELECT count(*) FROM outbox_event`).Scan(&n))
		r, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		_, err = r.Exec(ctx, `SET lock_timeout = '`+sc.lock+`'`)
		require.NoError(t, err)
		_, err = r.Exec(ctx, `SET statement_timeout = '`+sc.stmt+`'`)
		require.NoError(t, err)
		var lt, st string
		require.NoError(t, r.QueryRow(ctx, `SELECT current_setting('lock_timeout'), current_setting('statement_timeout')`).Scan(&lt, &st))
		var pid int
		require.NoError(t, r.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
		errc := make(chan error, 1)
		t0 := time.Now()
		go func() {
			_, err := r.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+upAgentIdx)
			errc <- err
		}()
		// what the backend waits on, read while it waits: polled with no sleep,
		// bounded by the statement itself ending
		waited := "(not seen)"
		var rerr error
	poll:
		for {
			select {
			case rerr = <-errc:
				break poll
			default:
			}
			var wt, we *string
			var lockMode *string
			if err := pool.QueryRow(ctx, `SELECT wait_event_type, wait_event FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&wt, &we); err == nil && wt != nil && *wt == "Lock" && waited == "(not seen)" {
				_ = pool.QueryRow(ctx, `SELECT mode || ' on ' || locktype FROM pg_locks WHERE pid = $1 AND NOT granted LIMIT 1`, pid).Scan(&lockMode)
				waited = fmt.Sprintf("%s %s", *wt, *we)
				if lockMode != nil {
					waited += " (" + *lockMode + ")"
				}
			}
		}
		took := time.Since(t0)
		var pe *pgconn.PgError
		code, msg := "none", ""
		fired := "nothing: the rebuild finished"
		if errors.As(rerr, &pe) {
			code, msg = pe.Code, pe.Message
			switch pe.Code {
			case "55P03":
				fired = "lock_timeout"
			case "57014":
				fired = "statement_timeout"
			default:
				fired = "another error"
			}
		}
		rows, err := pool.Query(ctx, `SELECT c.relname, i.indisvalid, i.indisready FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
			 WHERE i.indrelid = 'outbox_event'::regclass AND (c.relname LIKE '%ccnew%' OR c.relname LIKE '%ccold%' OR c.relname = $1) ORDER BY c.relname`, upAgentIdx)
		require.NoError(t, err)
		var left []string
		original := ""
		for rows.Next() {
			var name string
			var valid, ready bool
			require.NoError(t, rows.Scan(&name, &valid, &ready))
			if name == upAgentIdx {
				original = fmt.Sprintf("%s valid=%v ready=%v", name, valid, ready)
				continue
			}
			left = append(left, fmt.Sprintf("%s (valid=%v, ready=%v)", name, valid, ready))
		}
		require.NoError(t, rows.Err())
		rows.Close()
		leftover := "nothing"
		if len(left) > 0 {
			leftover = strings.Join(left, ", ")
		}
		fmt.Fprintf(&b, "| %s (confirmed %s) | %s (confirmed %s) | %s | %.1f s | %s | %s | %s | %s | %s |\n", sc.lock, lt, sc.stmt, st, fired, took.Seconds(), code, msg, waited, leftover, original)
		t.Logf("MEASURE upt lock_timeout %s statement_timeout %s: %s after %.2f s, SQLSTATE %s %q; waited on %s; left %s; original %s", sc.lock, sc.stmt, fired, took.Seconds(), code, msg, waited, leftover, original)
		// the cleanup the upkeep would do: the leftovers dropped by the snapshot's end
		_, err = snap.Exec(ctx, `ROLLBACK`)
		require.NoError(t, err)
		for _, l := range left {
			name := strings.Fields(l)[0]
			_, err := pool.Exec(ctx, `DROP INDEX CONCURRENTLY `+name)
			require.NoError(t, err, name)
		}
		// and the retry, the snapshot gone
		t1 := time.Now()
		_, err = r.Exec(ctx, `SET lock_timeout = '10s'`)
		require.NoError(t, err)
		_, err = r.Exec(ctx, `SET statement_timeout = '2min'`)
		require.NoError(t, err)
		_, err = r.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+upAgentIdx)
		t.Logf("MEASURE upt the retry with no old snapshot: %v in %s", err, time.Since(t1).Round(time.Millisecond))
		require.NoError(t, err)
		r.Close(ctx)
		snap.Close(ctx)
	}
	t.Logf("MEASURE upt table:\n%s", b.String())
}

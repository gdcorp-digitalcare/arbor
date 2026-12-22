//go:build measure

package load_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
)

// The red the store's own writes reach (TestThePumpsPageAfterAnOutageReadsAsRecorded)
// against candidate A, and what heals it as built.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresPumpPageRedOnA$' -count=1 -v -timeout 120m ./tests/load/
//	go test -tags measure -p 1 -run '^TestMeasurePostgresPumpPageRedHeals$' -count=1 -v -timeout 120m ./tests/load/
//	go test -tags measure -p 1 -run '^TestMeasurePostgresPumpPageRedUnderAutovacuum$' -count=1 -v -timeout 120m ./tests/load/

// redSeed writes seq on pool (c made on it first) through the store's
// calls: 1,000 other sessions and the subject L, 20 rounds, each other
// root a reply a round and L history/20; "outage": nothing delivered, then
// the sweeper's path (StreamBacklog of 500, MarkDelivered of each) until
// none is left; "slow follower": the others' rounds marked 1,000 at a time
// by mark_delivered, L's marks held back and given in order every 100
// turns; "pump": the others the same, L delivered turn by turn the pump's
// way. Then L's backlog of 5 lines.
func redSeed(t *testing.T, pool *pgxpool.Pool, c plantest.Candidate, seq string, history int) *btDB {
	t.Helper()
	return redSeedCand(t, pool, c, seq, history, 20)
}

// redSeedRounds is redSeed as built over rounds rounds.
func redSeedRounds(t *testing.T, pool *pgxpool.Pool, seq string, history, rounds int) *btDB {
	t.Helper()
	return redSeedCand(t, pool, plantest.Candidate{}, seq, history, rounds)
}

func redSeedCand(t *testing.T, pool *pgxpool.Pool, c plantest.Candidate, seq string, history, rounds int) *btDB {
	t.Helper()
	ctx := context.Background()
	others := otherIDs(1000)
	d := openBTDB(t, ctx, pool, c, append([]string{"L"}, others...), func(*btDB) {})
	share := history / rounds
	for range rounds {
		require.NoError(t, btParallel(append([]string{"L"}, others...), 6, func(sid string) error {
			if sid != "L" {
				_, err := d.turn(ctx, sid, d.replies(sid, 1), false)
				return err
			}
			for i := range share {
				if _, err := d.turn(ctx, sid, d.replies(sid, 1), seq == "pump"); err != nil {
					return err
				}
				if seq == "slow follower" && ((i+1)%100 == 0 || i == share-1) {
					if err := deliverAll(ctx, d, "L"); err != nil {
						return err
					}
				}
			}
			return nil
		}))
		if seq != "outage" {
			plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
		}
	}
	if seq == "outage" {
		for {
			rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Limit: 500})
			require.NoError(t, err)
			if len(rows) == 0 {
				break
			}
			for _, e := range rows {
				require.NoError(t, d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at))
			}
		}
	}
	_, err := d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
	require.NoError(t, err)
	return d
}

// pageReading is one plan's page step and prev under a reading.
type pageReading struct {
	outbox, backlog, paths, buffers, prev string
	red                                   bool
}

// readPageOf is the pump's read of sid's plans: first (a fresh
// connection's first call), kept (its 11th) and generic.
func readPageOf(t *testing.T, pool *pgxpool.Pool, call string) map[string]pageReading {
	t.Helper()
	first, kept, generic := planKinds(t, pool, call)
	out := map[string]pageReading{}
	for _, p := range []struct{ name, plans string }{{"first", first}, {"kept", kept}, {"generic", generic}} {
		page := pageStepOf(p.plans)
		o, k, paths, buffers := bloatFacts(page)
		var read, removed int
		fmt.Sscanf(o, "%d (%d)", &read, &removed)
		var prev []string
		for _, s := range strings.Split(p.plans, "\n----\n") {
			if strings.Contains(s, "ORDER BY o.pos DESC LIMIT 64") || strings.Contains(s, plantest.PrevLookupMarker) {
				prev = append(prev, s)
			}
		}
		out[p.name] = pageReading{outbox: o, backlog: k, paths: paths, buffers: buffers, prev: btReads(strings.Join(prev, "\n")), red: read+removed > 5}
	}
	return out
}

func indexState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var parts []string
	for _, r := range plantest.RelSizes(t, pool, "outbox_unpumped_agent_pos_idx", "outbox_unpumped_pos_idx", "outbox_backlog", "outbox_backlog_pkey", "outbox_backlog_pos_idx") {
		parts = append(parts, fmt.Sprintf("%s %d blocks", r.Name, r.Blocks))
	}
	var live int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&live))
	var dead int64
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT coalesce((SELECT n_dead_tup FROM pg_stat_user_tables WHERE relname = 'outbox_backlog'), -1)`).Scan(&dead))
	s := fmt.Sprintf("%s; %d live rows not yet delivered", strings.Join(parts, ", "), live)
	if dead >= 0 {
		s += fmt.Sprintf(", outbox_backlog n_dead_tup %d", dead)
	}
	return s
}

// TestMeasurePostgresPumpPageRedOnA: the outage and the slow follower, as
// built and on A (the backlog table replacing both partial indexes, the
// lateral fetch), at 1,200 and 12,000, with no statistics and after
// ANALYZE: the pump's read of L (its page step, its prev) and the
// sweeper's read, on the first call, the kept plan and the generic plan.
func TestMeasurePostgresPumpPageRedOnA(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Arrangement | Sequence | History | Statistics | Read | Plan | Page step: outbox rows (removed) | backlog rows (heap fetches) | Paths | Buffers | Prev reads | Verdict |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	var states []string
	for _, history := range measureInts(t, "MEASURE_PPR_HISTORIES", []int{1200, 12000}) {
		for _, seq := range []string{"outage", "slow follower"} {
			for _, arr := range []struct {
				name string
				c    plantest.Candidate
			}{{"as built", plantest.Candidate{}}, {"A", plantest.Candidate{Backlog: true, DropPartials: true}}} {
				t.Run(fmt.Sprintf("%s/%s/%d", arr.name, seq, history), func(t *testing.T) {
					pool := plantest.NewPlanPool(t, url)
					redSeed(t, pool, arr.c, seq, history)
					states = append(states, fmt.Sprintf("%s, %s, %d (load %s): %s", arr.name, seq, history, loadAverage(), indexState(t, pool)))
					for _, stats := range []string{"never analyzed", "analyzed"} {
						if stats == "analyzed" {
							_, err := pool.Exec(ctx, `ANALYZE`)
							require.NoError(t, err)
						}
						for _, read := range []struct{ name, call string }{
							{"pump's (L)", `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`},
							{"sweeper's", `SELECT * FROM stream_backlog('', '', 0, false, NULL, 500)`},
						} {
							got := readPageOf(t, pool, read.call)
							for _, p := range []string{"first", "kept", "generic"} {
								r := got[p]
								v := "bounded"
								if r.red {
									v = "RED"
								}
								fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", arr.name, seq, history, stats, read.name, p, r.outbox, r.backlog, r.paths, r.buffers, r.prev, v)
							}
						}
					}
				})
			}
		}
	}
	t.Logf("MEASURE ppr table:\n%s", b.String())
	t.Logf("MEASURE ppr states after the marks:\n%s", strings.Join(states, "\n"))
}

// TestMeasurePostgresPumpPageRedHeals: what makes the as-built red go
// away. Two seeds a reading, each analyzed after the seed: (1) the pump's
// seed (L delivered turn by turn, the others marked 1,000 at a time), read
// after the seed and again after 1, 5, 20 and 55 more turns of L (one
// reply each, delivered the pump's way, then ANALYZE), the 55 my first
// report's cells made before their reading; (2) the outage seed, read
// after the seed, after 100, 1,000 and 5,000 more turns of L and of the
// other sessions alike (ordinary traffic: each a reply delivered the
// pump's way; ANALYZE after each step), and after a VACUUM of outbox_event
// (then ANALYZE). Each reading: the partial indexes' blocks and live rows,
// and the kept and generic plans' verdicts.
func TestMeasurePostgresPumpPageRedHeals(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	history := measureEnv(t, "MEASURE_PPR_HISTORY", 1200)
	var b strings.Builder
	b.WriteString("| Seed | After | Indexes | first | kept | generic |\n|---|---|---|---|---|---|\n")
	reading := func(t *testing.T, pool *pgxpool.Pool, seed, after string) {
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		got := readPageOf(t, pool, `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`)
		v := func(p string) string {
			r := got[p]
			w := "bounded"
			if r.red {
				w = "RED"
			}
			return fmt.Sprintf("%s: %s by %s", w, r.outbox, r.paths)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", seed, after, indexState(t, pool), v("first"), v("kept"), v("generic"))
	}
	t.Run("pump", func(t *testing.T) {
		pool := plantest.NewPlanPool(t, url)
		d := redSeed(t, pool, plantest.Candidate{}, "pump", history)
		reading(t, pool, "pump", "the seed")
		done := 0
		for _, n := range []int{1, 5, 20, 55} {
			// the backlog of 5 delivered with the first turn, as a cell's warm-up would
			for ; done < n; done++ {
				_, err := d.turn(ctx, "L", d.replies("L", 1), true)
				require.NoError(t, err)
				require.NoError(t, deliverAll(ctx, d, "L"))
			}
			_, err := d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
			require.NoError(t, err)
			reading(t, pool, "pump", fmt.Sprintf("%d more turns of L, then a backlog of 5", n))
			require.NoError(t, deliverAll(ctx, d, "L"))
		}
	})
	t.Run("outage", func(t *testing.T) {
		pool := plantest.NewPlanPool(t, url)
		d := redSeed(t, pool, plantest.Candidate{}, "outage", history)
		reading(t, pool, "outage", "the seed")
		require.NoError(t, deliverAll(ctx, d, "L"))
		done := 0
		ids := append([]string{"L"}, otherIDs(1000)...)
		for _, n := range []int{100, 1000, 5000} {
			for ; done < n; done++ {
				sid := ids[done%len(ids)]
				if _, err := d.turn(ctx, sid, d.replies(sid, 1), true); err != nil {
					require.NoError(t, err)
				}
			}
			_, err := d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
			require.NoError(t, err)
			reading(t, pool, "outage", fmt.Sprintf("%d turns of ordinary traffic", n))
			require.NoError(t, deliverAll(ctx, d, "L"))
		}
		_, err := d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
		require.NoError(t, err)
		vacuumAt(t, pool, "after the outage's traffic", "outbox_event")
		reading(t, pool, "outage", "VACUUM outbox_event")
		_, err = pool.Exec(ctx, `REINDEX INDEX outbox_unpumped_agent_pos_idx`)
		require.NoError(t, err)
		reading(t, pool, "outage", "REINDEX outbox_unpumped_agent_pos_idx")
	})
	t.Logf("MEASURE ppr heal (history %d):\n%s", history, b.String())
}

var vacuumAt = plantest.VacuumAt

// TestMeasurePostgresPumpPageRedUnderAutovacuum: the outage seed on a
// database with autovacuum at its defaults on every table
// (integtest.NewPool), as built: the reading after the seed (statistics
// as autovacuum left them), then one second at a time by pg_sleep, at most
// MEASURE_PPR_WAIT (900) seconds, a reading each time pg_stat_user_tables
// shows a new autovacuum or autoanalyze of outbox_event, until the page
// is bounded or the wait ends.
func TestMeasurePostgresPumpPageRedUnderAutovacuum(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	history := measureEnv(t, "MEASURE_PPR_HISTORY", 1200)
	wait := measureEnv(t, "MEASURE_PPR_WAIT", 900)
	pool := integtest.NewPool(t, url)
	began := time.Now()
	redSeed(t, pool, plantest.Candidate{}, "outage", history)
	seeded := time.Since(began).Round(time.Second)
	var lines []string
	stat := func() (vac, an int64, last string) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT autovacuum_count, autoanalyze_count, coalesce(last_autovacuum::text, 'never') || ' / ' || coalesce(last_autoanalyze::text, 'never')
			FROM pg_stat_user_tables WHERE relname = 'outbox_event'`).Scan(&vac, &an, &last))
		return
	}
	read := func(when string) bool {
		got := readPageOf(t, pool, `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`)
		vac, an, last := stat()
		red := got["kept"].red || got["generic"].red || got["first"].red
		lines = append(lines, fmt.Sprintf("%s: outbox_event autovacuums %d, autoanalyzes %d (last %s); %s; first %v %s, kept %v %s, generic %v %s",
			when, vac, an, last, indexState(t, pool), got["first"].red, got["first"].outbox, got["kept"].red, got["kept"].outbox, got["generic"].red, got["generic"].outbox))
		return red
	}
	red := read(fmt.Sprintf("after the seed (%s, load %s)", seeded, loadAverage()))
	v0, a0, _ := stat()
	waited := 0
	for waited < wait {
		_, err := pool.Exec(ctx, `SELECT pg_sleep(1)`)
		require.NoError(t, err)
		waited++
		v, a, _ := stat()
		if v != v0 || a != a0 {
			v0, a0 = v, a
			red = read(fmt.Sprintf("%d s after the seed, a new autovacuum or autoanalyze", waited))
			if !red {
				break
			}
		}
	}
	lines = append(lines, fmt.Sprintf("waited %d s of at most %d; red at the end: %v (load %s)", waited, wait, red, loadAverage()))
	t.Logf("MEASURE ppr autovacuum (history %d):\n%s", history, strings.Join(lines, "\n"))
}

var (
	pprActualRe = regexp.MustCompile(`actual time=[0-9.]+\.\.([0-9.]+) rows`)
	pprHitRe    = regexp.MustCompile(`shared hit=([0-9]+)(?: read=([0-9]+))?`)
)

// redCost is the pump's read of L as a node pays it: StreamBacklog
// through the store (median of 50 after 5), the kept plan's page step
// time (the CTE page's node) and the buffers the whole call touched (the
// outer statement's, which counts its nested statements').
func redCost(t *testing.T, d *btDB) (read time.Duration, page string, buffers int, verdict string) {
	t.Helper()
	ctx := context.Background()
	var ds []time.Duration
	for i := range 55 {
		t0 := time.Now()
		_, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: "L", Limit: 500})
		require.NoError(t, err)
		if i >= 5 {
			ds = append(ds, time.Since(t0))
		}
	}
	calls := explainCalls(t, d.pool, "auto", 11, `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`)
	kept := calls[10]
	for _, n := range strings.Split(kept, "\n----\n") {
		if strings.Contains(n, "WITH page AS MATERIALIZED") {
			if i := strings.Index(n, "CTE page"); i >= 0 {
				if m := pprActualRe.FindStringSubmatch(n[i:]); m != nil {
					page = m[1]
				}
			}
		}
		if strings.Contains(n, "Query Text: SELECT * FROM stream_backlog(") {
			if m := pprHitRe.FindStringSubmatch(n); m != nil {
				var h, r int
				fmt.Sscan(m[1], &h)
				if m[2] != "" {
					fmt.Sscan(m[2], &r)
				}
				buffers = h + r
			}
		}
	}
	o, _, _, _ := bloatFacts(pageStepOf(kept))
	var rd, rm int
	fmt.Sscanf(o, "%d (%d)", &rd, &rm)
	verdict = "bounded"
	if rd+rm > 5 {
		verdict = "RED"
	}
	return median(ds), page, buffers, verdict + " " + o
}

// heldConn is a connection that has made its kept plan of the pump's read
// of L (11 calls), auto_explain on, so its later calls show whether that
// plan was replaced.
type heldConn struct {
	conn    *pgx.Conn
	notices []string
}

func newHeldConn(t *testing.T, pool *pgxpool.Pool) *heldConn {
	t.Helper()
	ctx := context.Background()
	h := &heldConn{}
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { h.notices = append(h.notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(ctx) })
	h.conn = conn
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	for range 10 {
		h.call(t)
	}
	return h
}

// call is one more call on the held connection and its page step's verdict.
func (h *heldConn) call(t *testing.T) string {
	t.Helper()
	h.notices = nil
	rows, err := h.conn.Query(context.Background(), `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`)
	require.NoError(t, err)
	for rows.Next() {
	}
	require.NoError(t, rows.Err())
	rows.Close()
	o, _, paths, _ := bloatFacts(pageStepOf(strings.Join(h.notices, "\n----\n")))
	var rd, rm int
	fmt.Sscanf(o, "%d (%d)", &rd, &rm)
	v := "bounded"
	if rd+rm > 5 {
		v = "RED"
	}
	return fmt.Sprintf("%s %s by %s", v, o, paths)
}

// TestMeasurePostgresPumpPageUpkeep: the as-built red after an outage
// (redSeed's outage, then ANALYZE: the state a node with statistics is in),
// its cost, and each upkeep that might heal it, each on its own seed:
// ANALYZE alone, VACUUM outbox_event, VACUUM then ANALYZE, VACUUM
// (INDEX_CLEANUP ON), and REINDEX INDEX CONCURRENTLY of both partial
// indexes. Sizes: L at 1,200 and 12,000 delivered (1,000 other sessions,
// 20 rounds), and at 1,200 with 100 rounds (about 100,000 rows through the
// index). For each: the red's cost (redCost) before; the upkeep's time and
// WAL bytes, while six goroutines commit and read (the pump's way) on the
// other sessions throughout, their slowest commit and read reported; then,
// with no other step, the page on a fresh connection (first, kept,
// generic) and on a connection that held its red kept plan from before
// (its next call, and the 6th after); the indexes' blocks and relpages;
// and the read's cost after.
func TestMeasurePostgresPumpPageUpkeep(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Size | Upkeep | Before: read ms, page step ms, buffers, verdict | Upkeep time | WAL bytes | Slowest commit / read beside it (n commits) | Fresh: first / kept / generic | Held connection: next call, 6th | Indexes after (blocks, relpages) | After: read ms, page step ms, buffers |\n|---|---|---|---|---|---|---|---|---|---|\n")
	type size struct {
		name            string
		rounds, history int
	}
	for _, sz := range []size{{"1,200 (20 rounds)", 20, 1200}, {"12,000 (20 rounds)", 20, 12000}, {"1,200 (100 rounds, about 100,000 rows)", 100, 1200}} {
		for _, up := range []string{"ANALYZE alone", "VACUUM", "VACUUM then ANALYZE", "VACUUM (INDEX_CLEANUP ON)", "REINDEX CONCURRENTLY"} {
			t.Run(sz.name+"/"+up, func(t *testing.T) {
				pool := plantest.NewPlanPool(t, url)
				d := redSeedRounds(t, pool, "outage", sz.history, sz.rounds)
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				r0, p0, b0, v0 := redCost(t, d)
				held := newHeldConn(t, pool)
				heldBefore := held.call(t)
				// traffic beside the upkeep
				stopTraffic := make(chan struct{})
				var slowC, slowR time.Duration
				var n int
				var mu sync.Mutex
				var wg sync.WaitGroup
				for w := range 6 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for k := 0; ; k++ {
							select {
							case <-stopTraffic:
								return
							default:
							}
							sid := fmt.Sprintf("o%04d", w+6*(k%150)) // each worker its own sessions
							tt, err := d.turn(ctx, sid, d.replies(sid, 1), true)
							if err != nil {
								t.Error(err)
								return
							}
							mu.Lock()
							n++
							slowC, slowR = max(slowC, tt.commit), max(slowR, tt.read)
							mu.Unlock()
						}
					}()
				}
				wal0 := walPos(t, pool)
				t0 := time.Now()
				switch up {
				case "ANALYZE alone":
					_, err = pool.Exec(ctx, `ANALYZE outbox_event`)
				case "VACUUM":
					_, err = pool.Exec(ctx, `VACUUM outbox_event`)
				case "VACUUM then ANALYZE":
					_, err = pool.Exec(ctx, `VACUUM outbox_event`)
					if err == nil {
						_, err = pool.Exec(ctx, `ANALYZE outbox_event`)
					}
				case "VACUUM (INDEX_CLEANUP ON)":
					_, err = pool.Exec(ctx, `VACUUM (INDEX_CLEANUP ON) outbox_event`)
				case "REINDEX CONCURRENTLY":
					_, err = pool.Exec(ctx, `REINDEX INDEX CONCURRENTLY outbox_unpumped_agent_pos_idx`)
					if err == nil {
						_, err = pool.Exec(ctx, `REINDEX INDEX CONCURRENTLY outbox_unpumped_pos_idx`)
					}
				}
				took := time.Since(t0)
				wal := walPos(t, pool) - wal0
				close(stopTraffic)
				wg.Wait()
				require.NoError(t, err, up)
				// mark the table as the test's own vacuum, so the plan
				// helpers' accounting holds
				if strings.Contains(up, "VACUUM") {
					_, err := pool.Exec(ctx, `COMMENT ON TABLE outbox_event IS 'plan test: the test''s own VACUUM at the upkeep'`)
					require.NoError(t, err)
				}
				_, err = d.turn(ctx, "L", []domain.Send{lineSend(6)}, false)
				require.NoError(t, err)
				require.NoError(t, deliverAll(ctx, d, "L"))
				_, err = d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
				require.NoError(t, err)
				heldNext := held.call(t)
				for range 4 {
					held.call(t)
				}
				held6 := held.call(t)
				fresh := readPageOf(t, pool, `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`)
				fv := func(p string) string {
					if fresh[p].red {
						return "RED " + fresh[p].outbox
					}
					return "bounded " + fresh[p].outbox
				}
				var idx []string
				for _, r := range plantest.RelSizes(t, pool, "outbox_unpumped_agent_pos_idx", "outbox_unpumped_pos_idx") {
					idx = append(idx, fmt.Sprintf("%s %d, %d", r.Name, r.Blocks, r.Pages))
				}
				r1, p1, b1, _ := redCost(t, d)
				fmt.Fprintf(&b, "| %s | %s | %s, %s, %d, %s (held conn: %s) | %s | %d | %s / %s (%d) | %s / %s / %s | %s; %s | %s | %s, %s, %d |\n",
					sz.name, up, ms(r0), p0, b0, v0, heldBefore, took.Round(time.Millisecond), wal, ms(slowC), ms(slowR), n,
					fv("first"), fv("kept"), fv("generic"), heldNext, held6, strings.Join(idx, "; "), ms(r1), p1, b1)
				t.Logf("MEASURE ppu %s / %s done (load %s)", sz.name, up, loadAverage())
			})
		}
	}
	t.Logf("MEASURE ppu table:\n%s", b.String())
}

func walPos(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var n int64
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_current_wal_lsn() - '0/0'::pg_lsn`).Scan(&n))
	return n
}

// TestMeasurePostgresPumpPageFirstReportSeed isolates why the first
// report's seed (newBTDB: subjects q, u, L1a, L1b and L2 among 1,000
// other sessions, the others marked 1,000 at a time each round, the
// subjects delivered turn by turn) showed no red: its subject L1a read
// after ANALYZE with a backlog of 1 reply (what the cells read) and of 5
// lines (what the red seeds read), and redSeed's pump seed read the same
// two ways.
func TestMeasurePostgresPumpPageFirstReportSeed(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var lines []string
	read := func(t *testing.T, d *btDB, seed, sid string) {
		for _, bl := range []struct {
			name  string
			sends []domain.Send
		}{{"a backlog of 1 reply", d.replies(sid, 1)}, {"a backlog of 5 lines", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}}} {
			_, err := d.turn(ctx, sid, bl.sends, false)
			require.NoError(t, err)
			_, err = d.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			got := readPageOf(t, d.pool, fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, sid))
			for _, p := range []string{"first", "kept", "generic"} {
				lines = append(lines, fmt.Sprintf("%s, %s, %s, %s: red %v, %s by %s", seed, sid, bl.name, p, got[p].red, got[p].outbox, got[p].paths))
			}
			require.NoError(t, deliverAll(ctx, d, sid))
		}
	}
	t.Run("first report's", func(t *testing.T) {
		d := newBTDB(t, url, plantest.Candidate{}, btConfig{others: 1000, rounds: 20, long1: 1200, long2: 12000, outage: 0, reps: 0, warm: 0})
		read(t, d, "first report's seed", "L1a")
	})
	t.Run("pump", func(t *testing.T) {
		pool := plantest.NewPlanPool(t, url)
		d := redSeed(t, pool, plantest.Candidate{}, "pump", 1200)
		require.NoError(t, deliverAll(ctx, d, "L"))
		read(t, d, "redSeed's pump seed", "L")
	})
	t.Logf("MEASURE ppr first report's seed:\n%s", strings.Join(lines, "\n"))
}

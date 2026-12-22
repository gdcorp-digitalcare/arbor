//go:build measure

package load_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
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

// The backlog table's own bloat (the pump's page's candidate A,
// store/plantest/backlogcand.go; measured on a copy, nothing built): a
// queue table bloats as the partial index did, rows inserted and deleted.
// The claim measured: with the table, every path the planner can choose
// for the pump's page is bounded by the backlog's own size, dead rows
// included, and never by the session's history.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresBacklogBloat$' -count=1 -v -timeout 120m ./tests/load/
//	go test -tags measure -p 1 -run '^TestMeasurePostgresBacklogAutovacuum$' -count=1 -v -timeout 60m ./tests/load/
//
// A database per arrangement and way (autovacuum off on every table since
// before the seed, the backlog table's too): the subject, an exposed root
// with MEASURE_BB_HISTORY (1,200) replies delivered turn by turn, then
// MEASURE_BB_ROWS (100,000) rows through the outbox by 100 other sessions'
// exposed roots, the marks arriving one of two ways: turn by turn (each
// reply marked by the pump's way, its read then MarkDelivered, before the
// session's next is written; six sessions at once) or in bulk (commits of
// 50 replies, every 10,000 rows marked at once by mark_delivered); then
// the subject's backlog of 5 by its commit. Then, with no statistics and
// after ANALYZE, the pump's read of the subject on a connection's first
// call, its kept plan (the 11th) and the generic plan (plan_cache_mode
// forced), and the sweeper's read (every session, 500), each as
// auto_explain gives it (ANALYZE, BUFFERS): the page step's reads of the
// outbox and the backlog (rows, removed, heap fetches, buffers), beside
// the relations' sizes. The as-built store runs the same, for its
// partial indexes.
func TestMeasurePostgresBacklogBloat(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	history := measureEnv(t, "MEASURE_BB_HISTORY", 1200)
	total := measureEnv(t, "MEASURE_BB_ROWS", 100000)
	var b strings.Builder
	b.WriteString("| Arrangement | Marks | Statistics | Read | Plan | Page step: outbox rows (removed) | Page step: backlog rows (heap fetches) | Paths | Buffers of the page's scans |\n|---|---|---|---|---|---|---|---|---|\n")
	var sizes []string
	for _, arr := range []struct {
		name string
		c    plantest.Candidate
	}{{"A, partial indexes dropped", plantest.Candidate{Backlog: true, DropPartials: true}}, {"as built", plantest.Candidate{}}} {
		for _, way := range []string{"turn by turn", "in bulk"} {
			t.Run(arr.name+"/"+way, func(t *testing.T) {
				ctx := context.Background()
				began := time.Now()
				d := newBloatDB(t, url, arr.c, history)
				d.churn(t, total, way == "in bulk")
				_, err := d.d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
				require.NoError(t, err)
				sz := bloatSizes(t, d.d.pool)
				sizes = append(sizes, fmt.Sprintf("%s, %s, after %d rows (seeded in %s, load %s): %s", arr.name, way, total, time.Since(began).Round(time.Second), loadAverage(), sz))
				t.Logf("MEASURE bb sizes %s / %s: %s", arr.name, way, sz)
				for _, stats := range []string{"no statistics", "analyzed"} {
					if stats == "analyzed" {
						_, err := d.d.pool.Exec(ctx, `ANALYZE`)
						require.NoError(t, err)
						sz := bloatSizes(t, d.d.pool)
						sizes = append(sizes, fmt.Sprintf("%s, %s, analyzed: %s", arr.name, way, sz))
					}
					for _, read := range []struct{ name, call string }{
						{"the pump's (L)", `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`},
						{"the sweeper's", `SELECT * FROM stream_backlog('', '', 0, false, NULL, 500)`},
					} {
						first, kept, generic := planKinds(t, d.d.pool, read.call)
						for _, p := range []struct{ name, plans string }{{"first", first}, {"kept", kept}, {"generic", generic}} {
							page := pageStepOf(p.plans)
							o, k, paths, buffers := bloatFacts(page)
							t.Logf("MEASURE bb plan %s / %s / %s / %s / %s:\n%s", arr.name, way, stats, read.name, p.name, page)
							fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", arr.name, way, stats, read.name, p.name, o, k, paths, buffers)
						}
					}
				}
			})
		}
	}
	t.Logf("MEASURE bb table (history %d, %d rows through the outbox):\n%s", history, total, b.String())
	t.Logf("MEASURE bb sizes:\n%s", strings.Join(sizes, "\n"))
}

func lineSend(n int) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, n))}
}

type bloatDB struct {
	d *btDB
}

// newBloatDB is a fresh database with c made on it, the subject L with
// history replies delivered turn by turn, and 100 other sessions opened.
func newBloatDB(t *testing.T, url string, c plantest.Candidate, history int) *bloatDB {
	t.Helper()
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, url)
	return &bloatDB{d: openBTDB(t, ctx, pool, c, append([]string{"L"}, otherIDs(100)...), func(d *btDB) {
		for range history {
			_, err := d.turn(ctx, "L", d.replies("L", 1), true)
			require.NoError(t, err)
		}
	})}
}

func otherIDs(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("o%04d", i))
	}
	return out
}

// churn writes total rows through the outbox by the other sessions:
// turn by turn (each reply read and marked by the pump's way before the
// session's next; six sessions at once), or in bulk (commits of 50,
// every 10,000 rows marked at once).
func (b *bloatDB) churn(t *testing.T, total int, bulk bool) {
	t.Helper()
	ctx := context.Background()
	d := b.d
	others := otherIDs(100)
	if !bulk {
		per := total / len(others)
		require.NoError(t, btParallel(others, 6, func(sid string) error {
			for range per {
				if _, err := d.turn(ctx, sid, d.replies(sid, 1), true); err != nil {
					return err
				}
			}
			return nil
		}))
		return
	}
	for done := 0; done < total; done += 10000 {
		commits := min(10000, total-done) / 50
		var jobs []string
		for c := range commits {
			jobs = append(jobs, others[c%len(others)])
		}
		byRoot := map[string]int{}
		for _, j := range jobs {
			byRoot[j]++
		}
		require.NoError(t, btParallel(others, 6, func(sid string) error {
			for range byRoot[sid] {
				if _, err := d.turn(ctx, sid, d.replies(sid, 50), false); err != nil {
					return err
				}
			}
			return nil
		}))
		plantest.MarkAllDelivered(t, d.pool, `r.session_id LIKE 'o%'`)
	}
}

// bloatSizes is the outbox's and the backlog's relations: their blocks
// now, what pg_class records, and the tables' live and dead tuples.
func bloatSizes(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var parts []string
	for _, r := range plantest.RelSizes(t, pool, "outbox_backlog", "outbox_backlog_pkey", "outbox_backlog_pos_idx", "outbox_unpumped_agent_pos_idx", "outbox_unpumped_pos_idx", "outbox_pos_idx", "outbox_event") {
		if r.Blocks == 0 && r.Pages == 0 && r.Reltuples == 0 {
			continue
		}
		parts = append(parts, r.String())
	}
	var live int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&live))
	return fmt.Sprintf("%d rows not yet delivered; %s", live, strings.Join(parts, "; "))
}

// planKinds is the plans of every statement call runs on a connection's
// first call, its 11th (the kept plan) and a first call with
// plan_cache_mode forced generic, each as auto_explain gives them.
func planKinds(t *testing.T, pool *pgxpool.Pool, call string) (first, kept, generic string) {
	t.Helper()
	calls := explainCalls(t, pool, "auto", 11, call)
	return calls[0], calls[10], explainCalls(t, pool, "force_generic_plan", 1, call)[0]
}

func explainCalls(t *testing.T, pool *pgxpool.Pool, mode string, n int, call string) []string {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`,
		`SET plan_cache_mode = ` + mode} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	var out []string
	for range n {
		notices = nil
		rows, err := conn.Query(ctx, call)
		require.NoError(t, err)
		for rows.Next() {
		}
		require.NoError(t, rows.Err())
		rows.Close()
		out = append(out, strings.Join(notices, "\n----\n"))
	}
	return out
}

// pageStepOf is the page step of a read's plans: the main statement's
// CTE page, and the sweeper's chunk statement (its loop's), whichever
// the read ran.
func pageStepOf(plans string) string {
	var out []string
	for _, p := range strings.Split(plans, "\n----\n") {
		switch {
		case strings.Contains(p, "WITH page AS MATERIALIZED") && strings.Contains(p, "CTE page") && !strings.Contains(p, "unnest(v_bid"):
			i := strings.Index(p, "CTE page")
			page := p[i:]
			if j := strings.Index(page, "CTE bounds"); j >= 0 {
				page = page[:j]
			}
			out = append(out, page)
		case strings.Contains(p, "SELECT o.* FROM"):
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n----\n")
}

var bbBuffersRe = regexp.MustCompile(`Buffers: ([^\n]*)`)

// bloatFacts is the page step's reads of the outbox (rows, removed) and
// of the backlog (rows, heap fetches), the paths, and each scan's
// buffers.
func bloatFacts(page string) (outbox, backlog, paths, buffers string) {
	type f struct{ read, removed, heap int }
	got := map[string]*f{"outbox_event": {}, "outbox_backlog": {}}
	var by, bufs []string
	lines := strings.Split(page, "\n")
	for i, l := range lines {
		m := btNodeRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		name := m[1]
		if m[2] != "" {
			name += " " + m[2]
		} else {
			name += " " + m[3]
		}
		by = append(by, name)
		x := got[m[3]]
		loops := 1
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if r := bbBuffersRe.FindStringSubmatch(n); r != nil {
				bufs = append(bufs, m[1]+": "+r[1])
			}
		}
		if m[1] == "Bitmap Index Scan" {
			continue
		}
		if r := pgRowsRe.FindStringSubmatch(l); r != nil {
			var n int
			fmt.Sscan(r[1], &n)
			fmt.Sscan(r[2], &loops)
			x.read += n * loops
		}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if r := pgRemovedRe.FindStringSubmatch(n); r != nil {
				var k int
				fmt.Sscan(r[1], &k)
				x.removed += k * loops
			}
			if r := btHeapFetchesRe.FindStringSubmatch(n); r != nil {
				var k int
				fmt.Sscan(r[1], &k)
				x.heap += k
			}
		}
	}
	o, k := got["outbox_event"], got["outbox_backlog"]
	return fmt.Sprintf("%d (%d)", o.read, o.removed), fmt.Sprintf("%d (%d)", k.read, k.heap), strings.Join(by, ", "), strings.Join(bufs, "; ")
}

// TestMeasurePostgresBacklogAutovacuum is the same churn (turn by turn)
// on a database with autovacuum at its defaults on every table
// (integtest.NewPool), the backlog table's too, for candidate A and the
// store as built: at the churn's end, what pg_stat_user_tables shows of
// the backlog table and the outbox; then a wait for real autovacuum, one
// second at a time by the server's pg_sleep, until autovacuum has run on
// the table that holds the backlog's rows (outbox_backlog under A, the
// outbox as built) after the churn ended or its dead tuples are gone, at
// most MEASURE_BB_WAIT (300) seconds, reported; then the sizes and the
// plans as autovacuum left the statistics, and after the test's ANALYZE.
func TestMeasurePostgresBacklogAutovacuum(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	history := measureEnv(t, "MEASURE_BB_HISTORY", 1200)
	total := measureEnv(t, "MEASURE_BB_ROWS", 100000)
	wait := measureEnv(t, "MEASURE_BB_WAIT", 300)
	var b strings.Builder
	b.WriteString("| Arrangement | Statistics | Read | Plan | Page step: outbox rows (removed) | Page step: backlog rows (heap fetches) | Paths | Buffers of the page's scans |\n|---|---|---|---|---|---|---|---|\n")
	var notes []string
	for _, arr := range []struct {
		name, table string
		c           plantest.Candidate
	}{{"A, partial indexes dropped", "outbox_backlog", plantest.Candidate{Backlog: true, DropPartials: true, BacklogAutovacuum: true}}, {"as built", "outbox_event", plantest.Candidate{}}} {
		t.Run(arr.name, func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			var setting string
			require.NoError(t, pool.QueryRow(ctx, `SELECT current_setting('autovacuum') || ', naptime ' || current_setting('autovacuum_naptime') || ', threshold ' || current_setting('autovacuum_vacuum_threshold') || ' + ' || current_setting('autovacuum_vacuum_scale_factor') || ' x reltuples'`).Scan(&setting))
			d := &bloatDB{d: openBTDB(t, ctx, pool, arr.c, append([]string{"L"}, otherIDs(100)...), func(d *btDB) {
				for range history {
					_, err := d.turn(ctx, "L", d.replies("L", 1), true)
					require.NoError(t, err)
				}
			})}
			began := time.Now()
			d.churn(t, total, false)
			churned := time.Since(began).Round(time.Second)
			stat := func() (runs int64, live, dead int64, last string) {
				require.NoError(t, pool.QueryRow(ctx, `SELECT autovacuum_count, n_live_tup, n_dead_tup, coalesce(last_autovacuum::text, 'never')
					FROM pg_stat_user_tables WHERE relname = $1`, arr.table).Scan(&runs, &live, &dead, &last))
				return
			}
			runs0, live0, dead0, last0 := stat()
			waited := 0
			runs, live, dead, last := runs0, live0, dead0, last0
			for waited < wait && runs == runs0 && dead > 0 {
				_, err := pool.Exec(ctx, `SELECT pg_sleep(1)`)
				require.NoError(t, err)
				waited++
				runs, live, dead, last = stat()
			}
			note := fmt.Sprintf("%s (autovacuum %s; churn of %d rows in %s, load %s): %s at the churn's end: %d autovacuums (last %s), %d live, %d dead; waited %d s: %d autovacuums (last %s), %d live, %d dead",
				arr.name, setting, total, churned, loadAverage(), arr.table, runs0, last0, live0, dead0, waited, runs, last, live, dead)
			t.Logf("MEASURE bb autovacuum %s", note)
			notes = append(notes, note, "  sizes after the wait: "+bloatSizes(t, pool))
			_, err = d.d.turn(ctx, "L", []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
			require.NoError(t, err)
			for _, stats := range []string{"as autovacuum left them", "analyzed"} {
				if stats == "analyzed" {
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					notes = append(notes, "  sizes analyzed: "+bloatSizes(t, pool))
				}
				for _, read := range []struct{ name, call string }{
					{"the pump's (L)", `SELECT * FROM stream_backlog('L', '', 0, false, NULL, 500)`},
					{"the sweeper's", `SELECT * FROM stream_backlog('', '', 0, false, NULL, 500)`},
				} {
					first, kept, generic := planKinds(t, pool, read.call)
					for _, p := range []struct{ name, plans string }{{"first", first}, {"kept", kept}, {"generic", generic}} {
						page := pageStepOf(p.plans)
						o, k, paths, buffers := bloatFacts(page)
						t.Logf("MEASURE bb autovacuum plan %s / %s / %s / %s:\n%s", arr.name, stats, read.name, p.name, page)
						fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", arr.name, stats, read.name, p.name, o, k, paths, buffers)
					}
				}
			}
		})
	}
	t.Logf("MEASURE bb autovacuum table (history %d, %d rows through the outbox, turn by turn):\n%s", history, total, b.String())
	t.Logf("MEASURE bb autovacuum notes:\n%s", strings.Join(notes, "\n"))
}

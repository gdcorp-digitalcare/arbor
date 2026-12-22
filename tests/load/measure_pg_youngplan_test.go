//go:build measure

package load_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The exposure of a running node to a plan made young and kept
// (docs/read-write.md §4.6, *A plan made young and kept*): a node booted in
// process on an empty embedded Postgres with autovacuum at its defaults
// (asserted: on, a minute's naptime, three workers, analyze after 50 rows
// and 10% of the table changed), on a pool of pgx's defaults (the URL
// parsed as openPostgres's pgxpool.New parses it), taking sessions from the
// load test's driver (`arbor soak --load`, the load app, the scripted model
// at a fixed latency) for MEASURE_EXPOSURE_MINUTES (default 12) of wall
// time: first one session of 120 turns (the subject a heal reads, written
// into the young database), then waves of 10 sessions of 20 turns for the
// first third of the time and waves of 50 for the rest, each wave after the
// one before. Every 10 s it records, on a connection of its own, the
// planner's view of outbox_event, ledger_blob, agent, message, session and
// binding (pg_stat_user_tables: live rows, rows changed since the last
// analyze, the last autovacuum and autoanalyze and their counts; pg_class's
// reltuples and relpages), and then, on every idle connection of the
// node's pool (AcquireAllIdle, so a connection busy with the node is left
// for the next tick), with its backend pid: the pump's read of the subject
// after its last reply is made undelivered again (stream_backlog of the
// session, the backlog, a limit of 500: the read after a commit) and the
// heal's read 100 rows behind on its root's stream, each timed alone and
// then run again with auto_explain on that connection (ANALYZE, timing off,
// nested statements) for its plan: whether any statement of it reads
// outbox_event, ledger_blob or agent by a Seq Scan, and the most rows one
// scan node read. A read is cancelled at 20 s (statement_timeout for that
// read alone) and recorded as cut.
//
// The node's pool is pgx's defaults with two additions for reading: each
// connection's notices are recorded with its pid, and auto_explain is
// loaded on it, off (log_min_duration -1), which changes no plan; the
// sampler turns it on for its own reads only.
//
// MEASURE_EXPOSURE_HOLD=1 holds a repeatable-read transaction open on
// another connection from before the first session to the end (a snapshot
// as old as the run: what blocks a vacuum's cleanup), and
// MEASURE_EXPOSURE_BUSY=3 creates that many decoy tables of 2,000,000 rows
// each, every row then updated (dead rows for autovacuum to clean), with
// autovacuum_vacuum_cost_delay 100 ms on each decoy alone (so its vacuum
// crawls and holds a worker), before the node starts: autovacuum's three
// workers busy elsewhere. MEASURE_EXPOSURE_LATENCY (default 200ms) is the
// model's latency. Reproduce it with:
//
//	go test -p 1 -tags measure -run '^TestMeasurePostgresYoungPlanExposure$' -count=1 -v -timeout 60m ./tests/load/
//
// It waits on real time, since what it measures is autovacuum's timing,
// and it asserts nothing about the values; the measure tag keeps it out of
// every ordinary suite.
func TestMeasurePostgresYoungPlanExposure(t *testing.T) {
	minutes := measureEnv(t, "MEASURE_EXPOSURE_MINUTES", 12)
	latency, err := time.ParseDuration(envOr("MEASURE_EXPOSURE_LATENCY", "200ms"))
	require.NoError(t, err)
	hold := envOr("MEASURE_EXPOSURE_HOLD", "") != ""
	busy := measureEnv(t, "MEASURE_EXPOSURE_BUSY", 0)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	base := integtest.NewPool(t, url)
	var settings []string
	for _, s := range []string{"server_version", "autovacuum", "autovacuum_naptime", "autovacuum_max_workers", "autovacuum_analyze_threshold",
		"autovacuum_analyze_scale_factor", "autovacuum_vacuum_threshold", "autovacuum_vacuum_scale_factor", "autovacuum_vacuum_insert_threshold",
		"autovacuum_vacuum_insert_scale_factor", "autovacuum_vacuum_cost_delay", "autovacuum_vacuum_cost_limit", "plan_cache_mode"} {
		var v string
		require.NoError(t, base.QueryRow(ctx, `SELECT current_setting($1)`, s).Scan(&v))
		settings = append(settings, s+"="+v)
	}
	t.Logf("MEASURE exposure: the server: %s", strings.Join(settings, ", "))
	var on bool
	require.NoError(t, base.QueryRow(ctx, `SELECT current_setting('autovacuum')::bool`).Scan(&on))
	require.True(t, on, "autovacuum on")
	var off int
	require.NoError(t, base.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace
		AND coalesce(reloptions::text, '') <> ''`).Scan(&off))
	require.Zero(t, off, "no table of the schema carries a storage parameter (autovacuum at its defaults on each)")

	if busy > 0 {
		decoys(t, base, busy)
	}
	var holder pgx.Tx
	if hold {
		holder, err = base.Begin(ctx)
		require.NoError(t, err)
		_, err = holder.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ`)
		require.NoError(t, err)
		var x int
		require.NoError(t, holder.QueryRow(ctx, `SELECT count(*) FROM session`).Scan(&x))
		defer holder.Rollback(ctx) //nolint:errcheck
		var xmin string
		require.NoError(t, base.QueryRow(ctx, `SELECT coalesce(backend_xmin::text, '') FROM pg_stat_activity WHERE state = 'idle in transaction' AND datname = current_database() LIMIT 1`).Scan(&xmin))
		t.Logf("MEASURE exposure: a repeatable-read transaction held open from the start, backend_xmin %s", xmin)
	}

	// the node's pool: pgx's defaults, its notices recorded by backend
	cfg := base.Config().Copy()
	var mu sync.Mutex
	notices := map[uint32][]string{}
	cfg.ConnConfig.OnNotice = func(c *pgconn.PgConn, n *pgconn.Notice) {
		mu.Lock()
		defer mu.Unlock()
		notices[c.PID()] = append(notices[c.PID()], n.Message)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_timing = off`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
			if _, err := c.Exec(ctx, set); err != nil {
				return err
			}
		}
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	t.Logf("MEASURE exposure: the node's pool: MaxConns %d, MinConns %d, MaxConnLifetime %v (jitter %v), MaxConnIdleTime %v, HealthCheckPeriod %v, DefaultQueryExecMode %v, StatementCacheCapacity %d, DescriptionCacheCapacity %d",
		cfg.MaxConns, cfg.MinConns, cfg.MaxConnLifetime, cfg.MaxConnLifetimeJitter, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod,
		cfg.ConnConfig.DefaultQueryExecMode, cfg.ConnConfig.StatementCacheCapacity, cfg.ConnConfig.DescriptionCacheCapacity)
	coord, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	eph, _ := integtest.NewEphemeralStore(t, time.Now())
	n := node(t, "node-exposure", latency, arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil))
	app := publish(n)
	loader := n.Identity("loader", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead)
	drive := func(ctx context.Context, sessions, turns int, label string) error {
		out := t.TempDir()
		tf := filepath.Join(t.TempDir(), "turns.txt")
		var lines []string
		for i := range 40 {
			lines = append(lines, fmt.Sprintf("%s, question %d: %s", label, i, strings.Repeat("why ", i%7+1)))
		}
		if err := os.WriteFile(tf, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			return err
		}
		root := cli.NewRoot()
		root.SetArgs([]string{"soak", "--load", "--server", n.URL(), "--token", loader.Token, "--app", app,
			"--sessions", strconv.Itoa(sessions), "--max-turns", strconv.Itoa(turns), "--followers", "1",
			"--turn-timeout", "2m", "--out", out, "--label", label, "--turns", tf})
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		if err := root.ExecuteContext(ctx); err != nil {
			return fmt.Errorf("%s: %w\n%s\n%s", label, err, stdout.String(), stderr.String())
		}
		return nil
	}
	began := time.Now()
	require.NoError(t, drive(ctx, 1, 120, "subject"))
	reader, err := postgres.NewCoordinationStore(ctx, base)
	require.NoError(t, err)
	subs, err := reader.FindSessions(ctx, domain.SessionFilter{App: app, Limit: 5})
	require.NoError(t, err)
	require.Len(t, subs, 1)
	subject := subs[0]
	var rootID string
	require.NoError(t, base.QueryRow(ctx, `SELECT id FROM agent WHERE session_id = $1 AND parent_id IS NULL`, subject.ID).Scan(&rootID))
	t.Logf("MEASURE exposure: the subject %s (root %s) written in %v", subject.ID, rootID, time.Since(began).Round(time.Millisecond))

	deadline := began.Add(time.Duration(minutes) * time.Minute)
	loadCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var waves, waveSessions int
	var waveErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		third := began.Add(time.Duration(minutes) * time.Minute / 3)
		for loadCtx.Err() == nil {
			size := 50
			if time.Now().Before(third) {
				size = 10
			}
			if err := drive(loadCtx, size, 20, fmt.Sprintf("wave %d", waves)); err != nil {
				if loadCtx.Err() == nil {
					waveErr = err
				}
				return
			}
			waves++
			waveSessions += size
		}
	}()

	var samples strings.Builder
	samples.WriteString("| t (s) | Table: live rows / changed since analyze / reltuples, relpages / analyzes (auto) / vacuums (auto) / last autoanalyze (s) | Connections read | Pump's read per pid (ms; plan) | Heal's read per pid (ms; plan) |\n|---|---|---|---|---|\n")
	perPid := map[uint32]*pidLog{}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	sample := func() {
		at := time.Since(began).Seconds()
		stats := tableStats(t, base, began)
		stream, err := reader.StreamBacklog(ctx, domain.StreamQuery{Session: subject.ID, Stream: rootID, Delivered: true})
		require.NoError(t, err)
		require.Greater(t, len(stream), 101, "the subject's stream")
		last := stream[len(stream)-1].Pos
		behind := stream[len(stream)-101].Pos
		_, err = base.Exec(ctx, `UPDATE outbox_event SET pumped_at = NULL WHERE pos = $1`, last)
		require.NoError(t, err)
		conns := pool.AcquireAllIdle(ctx)
		var pumps, heals []string
		for _, c := range conns {
			pid := c.Conn().PgConn().PID()
			l := perPid[pid]
			if l == nil {
				l = &pidLog{first: at}
				perPid[pid] = l
			}
			read := func(sql string, args ...any) (float64, string, bool) {
				ms, cut := timedRead(ctx, c.Conn(), sql, args...)
				if cut {
					return ms, "cut at 20 s", true
				}
				mu.Lock()
				notices[pid] = nil
				mu.Unlock()
				_, err := c.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
				require.NoError(t, err)
				_, _ = timedRead(ctx, c.Conn(), sql, args...)
				_, err = c.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
				require.NoError(t, err)
				mu.Lock()
				plan := planFacts(notices[pid])
				mu.Unlock()
				return ms, plan, strings.Contains(plan, "Seq Scan")
			}
			pm, pplan, pseq := read(`SELECT * FROM stream_backlog($1, '', 0, false, NULL, 500)`, subject.ID)
			hm, hplan, hseq := read(`SELECT * FROM stream_backlog($1, $2, $3, true, NULL, 100)`, subject.ID, rootID, behind)
			c.Release()
			l.reads++
			l.last = at
			if pseq || hseq {
				l.seqLast = at
				if l.seqFirst == 0 {
					l.seqFirst = at
				}
			}
			l.worstPump = max(l.worstPump, pm)
			l.worstHeal = max(l.worstHeal, hm)
			pumps = append(pumps, fmt.Sprintf("%d: %.2f (%s)", pid, pm, pplan))
			heals = append(heals, fmt.Sprintf("%d: %.2f (%s)", pid, hm, hplan))
		}
		samples.WriteString(fmt.Sprintf("| %.0f | %s | %d | %s | %s |\n", at, stats, len(conns), strings.Join(pumps, "; "), strings.Join(heals, "; ")))
	}
	sample()
	for {
		select {
		case <-tick.C:
			sample()
			continue
		case <-done:
		}
		break
	}
	require.NoError(t, waveErr)
	sample()
	t.Logf("MEASURE exposure: %d waves, %d sessions after the subject, %v of wall time; load averages at the end: %s", waves, waveSessions, time.Since(began).Round(time.Second), loadAvg())
	t.Logf("MEASURE exposure, every 10 s:\n%s", samples.String())
	var b strings.Builder
	b.WriteString("| pid | First read (s) | Last read (s) | Reads | A Seq Scan in its plans, first / last (s) | Worst pump's read (ms) | Worst heal's read (ms) |\n|---|---|---|---|---|---|---|\n")
	var pids []int
	for p := range perPid {
		pids = append(pids, int(p))
	}
	sort.Ints(pids)
	for _, p := range pids {
		l := perPid[uint32(p)]
		seq := "never"
		if l.seqFirst > 0 {
			seq = fmt.Sprintf("%.0f / %.0f", l.seqFirst, l.seqLast)
		}
		b.WriteString(fmt.Sprintf("| %d | %.0f | %.0f | %d | %s | %.2f | %.2f |\n", p, l.first, l.last, l.reads, seq, l.worstPump, l.worstHeal))
	}
	t.Logf("MEASURE exposure, by connection:\n%s", b.String())
	t.Logf("MEASURE exposure, the tables at the end: %s", tableStats(t, base, began))
}

// pidLog is what the sampler saw of one connection of the node's pool.
type pidLog struct {
	first, last, seqFirst, seqLast float64
	reads                          int
	worstPump, worstHeal           float64
}

// timedRead is one read of sql on c, every row taken, under a statement
// timeout of 20 s: its time, and whether the timeout cut it.
func timedRead(ctx context.Context, c *pgx.Conn, sql string, args ...any) (float64, bool) {
	if _, err := c.Exec(ctx, `SET statement_timeout = '20s'`); err != nil {
		panic(err)
	}
	defer func() {
		if _, err := c.Exec(ctx, `SET statement_timeout = 0`); err != nil {
			panic(err)
		}
	}()
	began := time.Now()
	rows, err := c.Query(ctx, sql, args...)
	if err == nil {
		for rows.Next() {
		}
		rows.Close()
		err = rows.Err()
	}
	ms := float64(time.Since(began).Microseconds()) / 1000
	if err != nil {
		var pg *pgconn.PgError
		if ok := asPgError(err, &pg); ok && pg.Code == "57014" {
			return ms, true
		}
		panic(err)
	}
	return ms, false
}

func asPgError(err error, out **pgconn.PgError) bool {
	for e := err; e != nil; {
		if p, ok := e.(*pgconn.PgError); ok {
			*out = p
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}

var (
	exposureScanRe = regexp.MustCompile(`((?:Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan)(?: using \S+)? on (?:outbox_event|ledger_blob|agent))\b[^(]*\(cost=[^)]*\) \((?:actual rows=([0-9]+) loops=([0-9]+)|never executed)\)`)
	exposureRemRe  = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck): ([0-9]+)`)
)

// planFacts is what a read's plans say of its reads of outbox_event,
// ledger_blob and agent: every Seq Scan of one (with the rows it read,
// times its loops), else the most rows one index scan of them read.
func planFacts(plans []string) string {
	var seqs []string
	most, mostNode := 0, ""
	for _, p := range plans {
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			m := exposureScanRe.FindStringSubmatch(l)
			if m == nil || m[2] == "" {
				continue
			}
			rows, _ := strconv.Atoi(m[2])
			loops, _ := strconv.Atoi(m[3])
			rem := 0
			for _, d := range lines[i+1 : min(i+5, len(lines))] {
				if strings.Contains(d, "->") {
					break
				}
				if r := exposureRemRe.FindStringSubmatch(d); r != nil {
					v, _ := strconv.Atoi(r[1])
					rem += v
				}
			}
			read := (rows + rem) * loops
			if strings.HasPrefix(m[1], "Seq Scan") {
				seqs = append(seqs, fmt.Sprintf("%s %d", m[1], read))
			} else if read > most {
				most, mostNode = read, m[1]
			}
		}
	}
	if len(seqs) > 0 {
		return strings.Join(seqs, ", ")
	}
	return fmt.Sprintf("by index, at most %d (%s)", most, mostNode)
}

// tableStats is the planner's and autovacuum's view of the tables the
// reads read, now.
func tableStats(t *testing.T, pool *pgxpool.Pool, began time.Time) string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT s.relname, s.n_live_tup, s.n_mod_since_analyze, c.reltuples::bigint, c.relpages,
		       s.analyze_count + s.autoanalyze_count, s.autoanalyze_count, s.vacuum_count + s.autovacuum_count, s.autovacuum_count, s.last_autoanalyze
		  FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid
		 WHERE s.relname IN ('outbox_event', 'ledger_blob', 'agent', 'message', 'session', 'binding') AND s.schemaname = current_schema()
		 ORDER BY s.relname`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		var live, mod, tuples int64
		var pages, an, aan, vac, avac int64
		var lastAn *time.Time
		require.NoError(t, rows.Scan(&name, &live, &mod, &tuples, &pages, &an, &aan, &vac, &avac, &lastAn))
		last := "never"
		if lastAn != nil {
			last = fmt.Sprintf("%.0f", lastAn.Sub(began).Seconds())
		}
		out = append(out, fmt.Sprintf("%s %d/%d/%d,%d/%d(%d)/%d(%d)/%s", name, live, mod, tuples, pages, an, aan, vac, avac, last))
	}
	require.NoError(t, rows.Err())
	return strings.Join(out, " ")
}

// decoys are n tables of 2,000,000 rows each, every row then updated, each
// with autovacuum_vacuum_cost_delay 100 ms (its own storage parameter, the
// kernel's tables keeping the defaults), so autovacuum's workers each take
// one and crawl through it.
func decoys(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	ctx := context.Background()
	for i := range n {
		name := fmt.Sprintf("decoy_%d", i)
		for _, q := range []string{
			fmt.Sprintf(`CREATE TABLE %s (id bigint PRIMARY KEY, v text) WITH (autovacuum_vacuum_cost_delay = 100)`, name),
			fmt.Sprintf(`INSERT INTO %s SELECT g, md5(g::text) FROM generate_series(1, 2000000) g`, name),
			fmt.Sprintf(`UPDATE %s SET v = v || 'x'`, name),
		} {
			_, err := pool.Exec(ctx, q)
			require.NoError(t, err, q)
		}
	}
	t.Logf("MEASURE exposure: %d decoy tables of 2,000,000 rows, every row updated, autovacuum_vacuum_cost_delay 100 ms on each", n)
}

// loadAvg is the machine's load averages.
func loadAvg() string {
	out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}

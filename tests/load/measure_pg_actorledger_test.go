//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestMeasurePostgresActorLedgerRead is the store's ActorLedger read (the
// statement TestActorLedgerReadProbesTheActorsOwnRows covers) on one
// actor's ledger (coordtest.SeedConversations "mine", 1 session, 3 turns:
// 15 entries) beside other sessions' rows in message, ledger_event and
// ledger_blob (and their turn_step and outbox_event rows), written in bulk
// by SQL, two actors a session, to about MEASURE_LEDGER_MESSAGES message
// rows (default 800, 10,000, 100,000, 1,000,000; ledger_event and
// ledger_blob three quarters of it each, as the seed's), on the schema
// MEASURE_OLD_SQL names (a directory of the numbered files, applied in the
// test's own database: "old") and on the embedded one ("new"), with no
// statistics (autovacuum off on every table, never analyzed) and after
// ANALYZE. Each cell: the mean of MEASURE_READS reads through the store
// after MEASURE_WARMUP (median of MEASURE_RUNS), for the four ways the plan
// test asks it; and the plans the store's own connections ran (pgx
// prepares the statement, so its first executions are custom plans and the
// server may settle on the generic one after five), read by auto_explain
// into the server's log: the first execution's and the eleventh's.
func TestMeasurePostgresActorLedgerRead(t *testing.T) {
	oldSQL := os.Getenv("MEASURE_OLD_SQL")
	require.NotEmpty(t, oldSQL, "MEASURE_OLD_SQL: the directory of the old schema's numbered .sql files")
	reads := measureEnv(t, "MEASURE_READS", 50)
	warmup := measureEnv(t, "MEASURE_WARMUP", 10)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	cases := []struct {
		name     string
		from     int64
		limit    int
		backward bool
	}{{"forward", 1, 0, false}, {"a page", 1, 2, false}, {"back from the head", 0, 0, true}, {"back from an index", 3, 2, true}}
	var b strings.Builder
	b.WriteString("| Schema | message / ledger_event / ledger_blob rows | Statistics | Read | Mean (median of runs) | First execution: message ms, message mr, ledger_event, ledger_blob (rows) | Eleventh execution (custom or generic) |\n|---|---|---|---|---|---|---|\n")
	n := 0
	for _, size := range measureInts(t, "MEASURE_LEDGER_MESSAGES", []int{800, 10000, 100000, 1000000}) {
		for _, schema := range []string{"old", "new"} {
			t.Run(fmt.Sprintf("messages=%d/%s", size, schema), func(t *testing.T) {
				ctx := context.Background()
				n++
				dir := ""
				if schema == "old" {
					dir = oldSQL
				}
				pool := ledgerDB(t, url, fmt.Sprintf("ledger_m_%d_%d", os.Getpid(), n), dir)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				coordtest.SeedConversations(t, s, "mine", 1, 3)
				bulkOthers(t, pool, size)
				var counts [3]int
				require.NoError(t, pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM message), (SELECT count(*) FROM ledger_event), (SELECT count(*) FROM ledger_blob)`).Scan(&counts[0], &counts[1], &counts[2]))
				for _, way := range []string{"none", "analyzed"} {
					if way == "analyzed" {
						_, err := pool.Exec(ctx, `ANALYZE`)
						require.NoError(t, err)
					} else {
						var reltuples float64
						require.NoError(t, pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'message'`).Scan(&reltuples))
						require.Equal(t, float64(-1), reltuples, "no statistics")
					}
					for _, c := range cases {
						read := func() error {
							_, err := s.ActorLedger(ctx, "mine-s0", "mine-s0-root", c.from, c.limit, c.backward)
							return err
						}
						got, err := s.ActorLedger(ctx, "mine-s0", "mine-s0-root", c.from, c.limit, c.backward)
						require.NoError(t, err)
						require.NotEmpty(t, got)
						mean := timedReads(t, warmup, reads, runs, read)
						first, eleventh := storePlans(t, pool, func(st *postgres.CoordinationStore) {
							_, err := st.ActorLedger(ctx, "mine-s0", "mine-s0-root", c.from, c.limit, c.backward)
							require.NoError(t, err)
						})
						t.Logf("MEASURE pg actor ledger %s messages=%d stats=%s %s mean=%s\nfirst:\n%s\neleventh:\n%s", schema, size, way, c.name, mean, first, eleventh)
						fmt.Fprintf(&b, "| %s | %d / %d / %d | %s | %s | %s | %s | %s |\n", schema, counts[0], counts[1], counts[2], way, c.name, mean, planKind(first)+"; "+ledgerFacts(first), planKind(eleventh)+"; "+ledgerFacts(eleventh))
					}
				}
			})
		}
	}
	t.Logf("MEASURE pg actor ledger read (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

// ledgerDB is a fresh database on the server at adminURL with the schema
// of dir ("" the embedded one), autovacuum off on every table; dropped at
// the end.
func ledgerDB(t *testing.T, adminURL, name, dir string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	require.NoError(t, admin.Close(ctx))
	cfg, err := pgxpool.ParseConfig(adminURL)
	require.NoError(t, err)
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		pool.Close()
		if a, err := pgx.Connect(ctx, adminURL); err == nil {
			_, _ = a.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
			_ = a.Close(ctx)
		}
	})
	require.NoError(t, postgres.Migrate(ctx, pool, dir))
	_, err = pool.Exec(ctx, `DO $$ DECLARE r record; BEGIN
		FOR r IN SELECT relname FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace LOOP
			EXECUTE format('ALTER TABLE %I SET (autovacuum_enabled = false)', r.relname);
		END LOOP; END $$`)
	require.NoError(t, err)
	return pool
}

// bulkOthers writes other sessions' rows to about messages message rows:
// sessions of two actors, each actor four messages (processed), three
// ledger events, three steps (each with its entries blob) and, for the
// root, three outbox rows (sharing the steps' blobs).
func bulkOthers(t *testing.T, pool *pgxpool.Pool, messages int) {
	t.Helper()
	ctx := context.Background()
	sessions := max(1, messages/8)
	at := coordtest.T0()
	for _, q := range []string{
		`INSERT INTO session (id, app, status, created_at) SELECT 'x-s' || i, 'seed', 'running', $1 FROM generate_series(1, $2) i`,
		`INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at)
		   SELECT 'x-s' || i || r, 'x-s' || i, '/x-s' || i || r, 'seed:a:1', 'running', $1::timestamptz + interval '1 day', $1
		     FROM generate_series(1, $2) i, (VALUES ('-root'), ('-peer')) v(r)`,
		`INSERT INTO message (message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, created_at, processed_at, processed_pos)
		   SELECT 'm-' || i || r || k, 'x-s' || i, 'x-s' || i || r, 'x-s' || i || CASE r WHEN '-root' THEN '-peer' ELSE '-root' END,
		          'peer_msg', '{"text":"a note"}', $1, $1, $1, nextval('ledger_pos')
		     FROM generate_series(1, $2) i, (VALUES ('-root'), ('-peer')) v(r), generate_series(1, 4) k`,
		`INSERT INTO ledger_event (session_id, agent_id, kind, payload, created_at)
		   SELECT 'x-s' || i, 'x-s' || i || r, 'guardrail_warn', '{}', $1
		     FROM generate_series(1, $2) i, (VALUES ('-root'), ('-peer')) v(r), generate_series(1, 3) k`,
		`INSERT INTO ledger_blob (sha, body)
		   SELECT encode(sha256(('x-s' || i || r || k)::bytea), 'hex'), '[{"type":"message","role":"assistant","content":"' || i || r || k || '"}]'
		     FROM generate_series(1, $2) i, (VALUES ('-root'), ('-peer')) v(r), generate_series(1, 3) k WHERE $1::timestamptz IS NOT NULL`,
		`INSERT INTO turn_step (agent_id, session_id, epoch, step, entries_ref, final, committed_at, pos)
		   SELECT 'x-s' || i || r, 'x-s' || i, k, 1, encode(sha256(('x-s' || i || r || k)::bytea), 'hex'), true, $1, nextval('ledger_pos')
		     FROM generate_series(1, $2) i, (VALUES ('-root'), ('-peer')) v(r), generate_series(1, 3) k`,
		`INSERT INTO outbox_event (pos, agent_id, session_id, epoch, kind, payload_ref, created_at, pumped_at)
		   SELECT nextval('ledger_pos'), 'x-s' || i || '-root', 'x-s' || i, k, 'reply', encode(sha256(('x-s' || i || '-root' || k)::bytea), 'hex'), $1, $1
		     FROM generate_series(1, $2) i, generate_series(1, 3) k`,
	} {
		_, err := pool.Exec(ctx, q, at, sessions)
		require.NoError(t, err, q)
	}
}

// storePlans turns auto_explain on for the database's new connections
// (its plans sent to the client as notices), opens a store of its own on a
// fresh pool of one connection, runs read 11 times, and returns the plans
// of the actor ledger's statement at the first and the eleventh
// execution; then turns it off.
func storePlans(t *testing.T, pool *pgxpool.Pool, read func(*postgres.CoordinationStore)) (first, eleventh string) {
	t.Helper()
	ctx := context.Background()
	db := pgx.Identifier{pool.Config().ConnConfig.Database}.Sanitize()
	settings := []string{"session_preload_libraries = 'auto_explain'", "auto_explain.log_min_duration = 0", "auto_explain.log_analyze = on", "auto_explain.log_level = notice"}
	for _, kv := range settings {
		_, err := pool.Exec(ctx, `ALTER DATABASE `+db+` SET `+kv)
		require.NoError(t, err)
	}
	defer func() {
		for _, kv := range settings {
			k, _, _ := strings.Cut(kv, " =")
			_, err := pool.Exec(ctx, `ALTER DATABASE `+db+` RESET `+k)
			require.NoError(t, err)
		}
	}()
	var mu sync.Mutex
	var notices []string
	cfg := pool.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		mu.Lock()
		defer mu.Unlock()
		notices = append(notices, n.Message)
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	defer p.Close()
	s, err := postgres.NewCoordinationStore(ctx, p)
	require.NoError(t, err)
	var plans []string
	for i := 1; i <= 11; i++ {
		mu.Lock()
		notices = nil
		mu.Unlock()
		read(s)
		mu.Lock()
		for _, n := range notices {
			if strings.Contains(n, "FROM actor_ledger l") {
				plans = append(plans, n)
			}
		}
		mu.Unlock()
		require.Len(t, plans, i, "execution %d's plan", i)
	}
	return plans[0], plans[10]
}

// planLines is plan's own lines: those auto_explain indents, but its query
// text.
func planLines(plan string) []string {
	var out []string
	for _, l := range strings.Split(plan, "\n") {
		if strings.Contains(l, "(actual") || strings.Contains(l, "Cond:") || strings.Contains(l, "Filter:") {
			out = append(out, l)
		}
	}
	return out
}

var ledgerScanRe = regexp.MustCompile(`(Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan|Bitmap Index Scan)( Backward)?(?: using (\S+))? on (message|ledger_event|ledger_blob) (\w+)\s.*rows=([0-9]+) loops=([0-9]+)`)

// ledgerFacts is, for each scan of message, ledger_event and ledger_blob in
// plan, its access path and rows × loops.
func ledgerFacts(plan string) string {
	var out []string
	lines := planLines(plan)
	for i, l := range lines {
		m := ledgerScanRe.FindStringSubmatch(l)
		if m == nil || m[1] == "Bitmap Index Scan" {
			continue
		}
		path := m[1]
		if m[3] != "" {
			path += " " + m[3]
		}
		if m[1] == "Bitmap Heap Scan" && i+2 < len(lines) {
			for _, n := range lines[i+1 : min(i+5, len(lines))] {
				if strings.Contains(n, "Bitmap Index Scan on ") {
					_, idx, _ := strings.Cut(n, "Bitmap Index Scan on ")
					path = "Bitmap " + strings.Fields(idx)[0]
					break
				}
			}
		}
		out = append(out, fmt.Sprintf("%s %s: %s (%s×%s)", m[4], m[5], path, m[6], m[7]))
	}
	return strings.Join(out, "; ")
}

// planKind says whether plan was the generic plan (its conditions name
// parameters) or a custom one (the arguments' values).
func planKind(plan string) string {
	if regexp.MustCompile(`\$[0-9]`).MatchString(strings.Join(planLines(plan), "\n")) {
		return "generic"
	}
	return "custom"
}

// TestMeasurePostgresPumpReadBySessionLength is the pump's read
// (StreamBacklog of the session, limit 500: one reply not yet delivered)
// on the session at MEASURE_PUMP_POSITIONS positions (default 1,000,
// 9,000, 90,000) beside 1,000 delivered rows of other sessions, after
// ANALYZE: the mean through the store (median of runs) and the kept plan's
// read of the outbox in its others step (the stream's rows in the page's
// range), whose rows grow with the session when the range is not an index
// condition.
func TestMeasurePostgresPumpReadBySessionLength(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Session positions | StreamBacklog | The others step's read of the outbox | Rows |\n|---|---|---|---|\n")
	for _, positions := range measureInts(t, "MEASURE_PUMP_POSITIONS", []int{1000, 9000, 90000}) {
		t.Run(fmt.Sprintf("positions=%d", positions), func(t *testing.T) {
			ctx := context.Background()
			d := newPumpDB(t, url, positions, false)
			d.others(t, 1000, false)
			d.shape(t, "one", 0)
			_, err := d.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			q := domain.StreamQuery{Session: pumpSID, Limit: 500}
			got, err := d.s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			require.Len(t, got, 1)
			mean := timedReads(t, warmup, reads, runs, func() error { _, err := d.s.StreamBacklog(ctx, q); return err })
			plan := keptPlan(t, d.pool, warmup, fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, pumpSID), "WITH page AS MATERIALIZED")["WITH page AS MATERIALIZED"]
			node, rows := "?", "?"
			if i := strings.Index(plan, "CTE others"); i >= 0 {
				for _, l := range strings.Split(plan[i:], "\n") {
					if strings.Contains(l, "on outbox_event") {
						node, _, _ = strings.Cut(strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->")), "  (cost")
						if m := pgRowsRe.FindStringSubmatch(l); m != nil {
							rows = m[1] + " × " + m[2]
						}
						break
					}
				}
			}
			t.Logf("MEASURE pg pump read positions=%d mean=%s\n%s", positions, mean, plan)
			fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", positions, mean, node, rows)
		})
	}
	t.Logf("MEASURE pg pump read by session length (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

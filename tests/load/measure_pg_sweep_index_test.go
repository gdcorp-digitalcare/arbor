//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The Postgres options for the sweeper's index (docs/read-write.md §4.6),
// each made on the test's own database from the procedure the store's
// schema built (pgOptions: as built, main, (a), (b)); what each returns is
// checked against the store's read as built.
//
//	go test -tags measure -run '^TestMeasurePostgresSweeperIndexOptions$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasurePostgresOutboxWrites$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresSweeperIndexOptions(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Ledger positions (head) | Shape | Option | Mean (median of 3) | Outbox access path | Rows passed / removed by filter | Buffers hit |\n|---|---|---|---|---|---|---|\n")
	for _, positions := range []int{1000, 9000} {
		for _, shape := range []string{"clean", "few", "old", "unbound-50"} {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				db := seedSweepDB(t, s, positions, shape)
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				q := db.sweepQuery()
				want, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				built := builtProcedure(t, pool)
				for _, opt := range pgOptions {
					usePGOption(t, pool, built, opt)
					got, err := s.StreamBacklog(ctx, q)
					require.NoError(t, err)
					require.Equal(t, want, got, "%s returns what main's read returns", opt)
					for range warmup {
						_, err := s.StreamBacklog(ctx, q)
						require.NoError(t, err)
					}
					var means []time.Duration
					for range runs {
						var total time.Duration
						for range reads {
							began := time.Now()
							_, err := s.StreamBacklog(ctx, q)
							require.NoError(t, err)
							total += time.Since(began)
						}
						means = append(means, total/time.Duration(reads))
					}
					plan := explainSweep(t, pool, db, warmup)
					scan, removed, buffers := pgPlanFacts(plan)
					t.Logf("MEASURE pg option %q positions=%d shape=%s means=%v\n%s", opt, positions, shape, means, plan)
					fmt.Fprintf(&b, "| %d (%d) | %s | %s | %s | %s | %s / %s | %s |\n", positions, db.head, shape, opt, median(means), pgAccessPath(plan), scan, removed, buffers)
				}
			})
		}
	}
	t.Logf("MEASURE pg sweeper index options (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

// pgOptions are the Postgres configurations of the sweeper's read that the
// measurements compare: "as built" (stream_backlog with the sweeper's case
// a statement of its own, outbox_unpumped_pos_idx beside
// outbox_unpumped_idx); "main" (main's procedure, the one statement, and
// outbox_unpumped_idx alone); "(a)" (the sweeper's statement over
// outbox_unpumped_idx alone); "(b)" (the sweeper's statement over
// outbox_unpumped_pos_idx alone).
var pgOptions = []string{"as built", "main", "(a)", "(b)"}

const (
	pgPosIndex     = `CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'`
	pgCreatedIndex = `CREATE INDEX IF NOT EXISTS outbox_unpumped_idx ON outbox_event (created_at) WHERE pumped_at IS NULL`
)

// builtProcedure is stream_backlog as the store's schema made it.
func builtProcedure(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var def string
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_get_functiondef('stream_backlog'::regproc)`).Scan(&def))
	require.Contains(t, def, "IF p_session = '' AND NOT p_delivered THEN", "the sweeper's statement of its own")
	return def
}

// mainProcedure is built with the sweeper's and the pump's statements
// taken out: the one statement every read ran before either.
func mainProcedure(t *testing.T, built string) string {
	t.Helper()
	i := strings.Index(built, "IF p_session = '' AND NOT p_delivered THEN")
	j := strings.LastIndex(built, "END IF;")
	require.Positive(t, i)
	require.Greater(t, j, i)
	return built[:i] + built[j+len("END IF;"):]
}

// usePGOption puts opt's procedure and indexes on the test's database,
// analyzed again.
func usePGOption(t *testing.T, pool *pgxpool.Pool, built, opt string) {
	t.Helper()
	def, stmts := built, []string{}
	switch opt {
	case "as built":
		stmts = []string{pgPosIndex, pgCreatedIndex}
	case "main":
		def = mainProcedure(t, built)
		stmts = []string{`DROP INDEX IF EXISTS outbox_unpumped_pos_idx`, pgCreatedIndex}
	case "(a)":
		stmts = []string{`DROP INDEX IF EXISTS outbox_unpumped_pos_idx`, pgCreatedIndex}
	case "(b)":
		stmts = []string{pgPosIndex, `DROP INDEX IF EXISTS outbox_unpumped_idx`}
	default:
		t.Fatalf("no option %q", opt)
	}
	ctx := context.Background()
	for _, stmt := range append(append([]string{def}, stmts...), `ANALYZE outbox_event`) {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err)
	}
	pool.Reset() // every connection plans again
}

// explainSweep is auto_explain's plan (ANALYZE, BUFFERS) of the
// procedure's sweeper statement, on a connection that made warmup reads
// first (its kept plan).
func explainSweep(t *testing.T, pool *pgxpool.Pool, db sweepDB, warmup int) string {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)`
	for range warmup {
		rows, err := conn.Query(ctx, call, db.olderThan())
		require.NoError(t, err)
		rows.Close()
	}
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	rows, err := conn.Query(ctx, call, db.olderThan())
	require.NoError(t, err)
	rows.Close()
	for _, m := range notices {
		if strings.Contains(m, "WITH page AS MATERIALIZED") {
			return m
		}
	}
	return "?"
}

// TestMeasurePostgresOutboxWrites is the write side of the sweeper's
// index on Postgres (docs/read-write.md §4.6): a CommitStep writing one
// reply to the outside (the common turn) and one writing a burst (120
// lines and, every tenth, a whisper to each of two participants: 144
// rows, the shape of tests/scenarios' OutboxRebuild), and MarkDelivered
// for each of those rows, with the outbox's partial index of undelivered
// rows as main has it (outbox_unpumped_idx (created_at) WHERE pumped_at IS
// NULL) alone, with none, with (b)'s alone (outbox_unpumped_pos_idx
// (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'), and with both as
// the schema built them until 2026-11-13, each made on the test's own
// database (the schema has built (b)'s alone since; the others are made
// from it). The database is the sweeper's clean shape at
// 9,000 positions; each run makes MEASURE_COMMITS (default 200) one-reply
// commits and MEASURE_BURSTS (default 20) bursts after MEASURE_WARMUP
// (default 20) commits not timed, marks every row of them delivered, each
// call timed by the wall clock; the table is the median of three runs'
// means.
func TestMeasurePostgresOutboxWrites(t *testing.T) {
	commits := measureEnv(t, "MEASURE_COMMITS", 200)
	bursts := measureEnv(t, "MEASURE_BURSTS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Index of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |\n|---|---|---|---|---|\n")
	for _, set := range []struct{ name, ddl string }{
		{"main: outbox_unpumped_idx (created_at) WHERE pumped_at IS NULL alone", `DROP INDEX outbox_unpumped_pos_idx; ` + pgCreatedIndex},
		{"none", `DROP INDEX outbox_unpumped_pos_idx`},
		{"(b) alone: outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND for_whom <> '@none' (as built since 2026-11-13)", ``},
		{"both (as built until 2026-11-13)", pgCreatedIndex},
	} {
		var one, oneMark, burst, burstMark []time.Duration
		for run := 1; run <= runs; run++ {
			t.Run(fmt.Sprintf("%s/run=%d", strings.Fields(set.name)[0], run), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				db := seedSweepDB(t, s, 9000, "clean")
				if set.ddl != "" {
					_, err := pool.Exec(ctx, set.ddl)
					require.NoError(t, err)
				}
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				w := outboxWriter{t: t, s: s, at: db.now}
				for range warmup {
					w.commit(w.reply())
				}
				w.markAll()
				o, om := w.timed(commits, w.reply)
				bu, bm := w.timed(bursts, w.burst)
				one, oneMark, burst, burstMark = append(one, o), append(oneMark, om), append(burst, bu), append(burstMark, bm)
				t.Logf("MEASURE pg writes %q run=%d one=%s mark=%s burst=%s burst_mark=%s", set.name, run, o, om, bu, bm)
			})
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", set.name, median(one), median(oneMark), median(burst), median(burstMark))
	}
	t.Logf("MEASURE pg outbox writes (median of %d runs: %d one-reply commits, %d bursts):\n%s", runs, commits, bursts, b.String())
}

// outboxWriter commits as session w-s0's exposed root and marks its rows
// delivered as the pump does.
type outboxWriter struct {
	t  *testing.T
	s  domain.CoordinationStore
	at time.Time
	n  int
}

const writerRoot = "w-s0-root"

func (w *outboxWriter) reply() []domain.Send {
	return []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}}
}

func (w *outboxWriter) burst() []domain.Send {
	var sends []domain.Send
	for i := 1; i <= 120; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(`{"n":` + strconv.Itoa(i) + `}`)})
		if i%10 == 0 {
			for _, p := range []string{"p1", "p2"} {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant(p)})
			}
		}
	}
	return sends
}

// commit is one claimed step of the root writing sends; the CommitStep's
// time.
func (w *outboxWriter) commit(sends []domain.Send) time.Duration {
	ctx := context.Background()
	w.n++
	w.at = w.at.Add(time.Millisecond)
	c, ok, err := w.s.ClaimAgent(ctx, writerRoot, "seed-node", 24*time.Hour, w.at)
	require.NoError(w.t, err)
	require.True(w.t, ok)
	st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"measured"}]`), Send: sends, State: []byte(`{"n":` + strconv.Itoa(w.n) + `}`), Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	began := time.Now()
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: writerRoot, Epoch: c.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, w.at))
	return time.Since(began)
}

// markAll marks every row of the root's backlog delivered: the calls'
// summed time and their count.
func (w *outboxWriter) markAll() (time.Duration, int) {
	ctx := context.Background()
	rows, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: "w-s0"})
	require.NoError(w.t, err)
	var total time.Duration
	for _, e := range rows {
		began := time.Now()
		require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, w.at))
		total += time.Since(began)
	}
	return total, len(rows)
}

// timed makes n commits of sends(), each followed by the marking of its
// rows: the mean commit and the mean marking of one row.
func (w *outboxWriter) timed(n int, sends func() []domain.Send) (time.Duration, time.Duration) {
	var commits, marks time.Duration
	marked := 0
	for range n {
		commits += w.commit(sends())
		d, k := w.markAll()
		marks += d
		marked += k
	}
	return commits / time.Duration(n), marks / time.Duration(max(marked, 1))
}

// TestMeasurePostgresPumpReadWithoutTheOldIndex is the evidence for
// keeping or removing outbox_unpumped_idx (docs/read-write.md §4.6): the
// pump's read of one session (stream_backlog('w-s0', ”, 0, false, NULL,
// 500), the read after every commit), on the sweeper's few shape at 9,000
// positions (w-s0 holds one row not yet delivered) with no statistics
// (autovacuum off on the outbox, never analyzed), with the index and with
// it dropped on a second database seeded the same way. For each: the plan
// of a connection's first call (planned for its arguments) and of the
// plan it keeps, by auto_explain, their page's read of the outbox and the
// rows its filter removed; the first call's time, a fresh connection each
// (MEASURE_READS of them), and the kept plan's, through the store after
// MEASURE_WARMUP reads; the median of three runs.
func TestMeasurePostgresPumpReadWithoutTheOldIndex(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 50)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| outbox_unpumped_idx | Call | Mean (median of 3) | Page's read of the outbox | Rows removed by filter |\n|---|---|---|---|---|\n")
	for _, with := range []bool{true, false} {
		t.Run(fmt.Sprintf("with=%v", with), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			_, err := pool.Exec(ctx, `ALTER TABLE outbox_event SET (autovacuum_enabled = false)`)
			require.NoError(t, err)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			seedSweepDB(t, s, 9000, "few")
			if with { // the schema has not built it since 2026-11-13
				_, err := pool.Exec(ctx, pgCreatedIndex)
				require.NoError(t, err)
			}
			var reltuples float64
			require.NoError(t, pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'outbox_event'`).Scan(&reltuples))
			require.Equal(t, float64(-1), reltuples, "no statistics")
			q := domain.StreamQuery{Session: "w-s0", Limit: 500}
			call := `SELECT * FROM stream_backlog('w-s0', '', 0, false, NULL, 500)`
			first, kept := pumpPlans(t, pool, call)
			var firstMeans, keptMeans []time.Duration
			for range runs {
				var total time.Duration
				for range reads {
					conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
					require.NoError(t, err)
					began := time.Now()
					rows, err := conn.Query(ctx, call)
					require.NoError(t, err)
					for rows.Next() {
					}
					require.NoError(t, rows.Err())
					rows.Close()
					total += time.Since(began)
					require.NoError(t, conn.Close(ctx))
				}
				firstMeans = append(firstMeans, total/time.Duration(reads))
			}
			for range warmup {
				_, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
			}
			for range runs {
				began := time.Now()
				for range reads {
					_, err := s.StreamBacklog(ctx, q)
					require.NoError(t, err)
				}
				keptMeans = append(keptMeans, time.Since(began)/time.Duration(reads))
			}
			for _, p := range []struct {
				name, plan string
				means      []time.Duration
			}{{"the first call", first, firstMeans}, {"the kept plan", kept, keptMeans}} {
				scan, removed, _ := pgPlanFacts(p.plan)
				t.Logf("MEASURE pump read with=%v %s means=%v %s removed=%s\n%s", with, p.name, p.means, scan, removed, p.plan)
				fmt.Fprintf(&b, "| %v | %s | %s | %s | %s |\n", map[bool]string{true: "kept", false: "dropped"}[with], p.name, median(p.means), pgAccessPath(p.plan), removed)
			}
		})
	}
	t.Logf("MEASURE pg pump read, no statistics (median of %d runs of %d reads):\n%s", runs, reads, b.String())
}

// pumpPlans is auto_explain's plans (ANALYZE, BUFFERS) of
// stream_backlog's statement for call on a fresh connection: its first
// call's and its eleventh's (the plan the connection keeps).
func pumpPlans(t *testing.T, pool *pgxpool.Pool, call string) (string, string) {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	var plans []string
	for range 11 {
		notices = nil
		rows, err := conn.Query(ctx, call)
		require.NoError(t, err)
		rows.Close()
		for _, m := range notices {
			if strings.Contains(m, "WITH page AS MATERIALIZED") {
				plans = append(plans, m)
			}
		}
	}
	require.Len(t, plans, 11)
	return plans[0], plans[10]
}

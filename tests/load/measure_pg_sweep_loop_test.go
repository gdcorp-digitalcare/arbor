//go:build measure

package load_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The sweeper's read as a loop over the position index (docs/read-write.md
// §4.6, *The sweeper's read, a loop*), before and after, through
// StreamBacklog as the sweeper calls it (runtime/pump.go, Sweep: no
// session, OlderThan, Limit 500) on one held connection whose plan was
// kept from the quiet shape, then met by an outage.
//
//	go test -tags measure -run '^TestMeasurePostgresSweeperLoop$' -count=1 -v -timeout 180m ./tests/load/
//	go test -tags measure -run '^TestMeasureSQLiteSweeperLoop$' -count=1 -v -timeout 60m ./tests/load/
//
// Each database is the quiet shape of the sweeper's plan test (120
// sessions whose exposed root replied in each of 8 turns, each reply
// delivered, then "mine" with 8 delivered replies and 5 rows not yet
// delivered), autovacuum off on every table, with or without a VACUUM of
// agent after session 91 (the flip of CI run 43516399289), with no
// statistics or after ANALYZE; then each statement's held connection makes
// 12 sweeps, so its plan is the kept one; then the outage is written (100
// new sessions, 50,000 delivered rows, MEASURE_UNDELIVERED rows not yet
// delivered, default 5,000 and 50,000) and each connection sweeps again.
// The statements: "before", origin/main's _stream_backlog_undelivered (its
// text below, created by the test in a schema of its own, with a copy of
// the dispatcher calling it, reached by the connection's search_path);
// "after" the store's as built, a chunk of 500; "after, chunk N" the same
// with its chunk's cap N. The bodies: "distinct" (every reply its own
// ledger_blob row, in the quiet shape and the outage), "same" (every reply
// one body, the investigation's shape), "few blobs kept" (the quiet shape
// with one body, the outage distinct: the plan kept after an ANALYZE that
// saw few blobs). A call's time is the mean of MEASURE_READS (default 20)
// calls, or one call when one takes more than 0.5 s; the page step's
// figures come from auto_explain on that connection for one more call.
// Every statement's rows are checked equal to the store's as built.
func TestMeasurePostgresSweeperLoop(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	sizes := measureInts(t, "MEASURE_UNDELIVERED", []int{5000, 50000})
	bodies := strings.Split(envOr("MEASURE_BODIES", "distinct,same,few blobs kept"), ",")
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Undelivered | Bodies | Statistics when kept | VACUUM agent mid-seed | Statement | Quiet: per call | Outage: per call | Page step: outbox index rows read | Sort above an outbox read | Body join in the page step |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, size := range sizes {
		for _, body := range bodies {
			for _, analyzed := range []bool{false, true} {
				for _, vac := range []bool{false, true} {
					name := fmt.Sprintf("undelivered=%d/bodies=%s/analyzed=%v/vacuum=%v", size, body, analyzed, vac)
					t.Run(name, func(t *testing.T) {
						for _, r := range sweepLoopCell(t, url, size, body, analyzed, vac, reads) {
							stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
							fmt.Fprintf(&b, "| %d | %s | %s | %v | %s | %s | %s | %s | %s | %s |\n", size, body, stats, vac, r.variant, r.quiet, r.outage, r.read, r.sort, r.blob)
						}
					})
				}
			}
		}
	}
	t.Logf("MEASURE pg sweeper loop:\n%s", b.String())
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// sweepLoopVariants are the statements measured: the schema each lives in
// ("" the store's own) and the chunk's cap ("" as built).
var sweepLoopVariants = []struct {
	name, schema string
	chunk        int
}{
	{"before (origin/main)", "before", 0},
	{"after, chunk 500 (as built)", "", 0},
	{"after, chunk 100", "c100", 100},
	{"after, chunk 250", "c250", 250},
}

// sweepLoopHangGuard is the longest one sweep may take before the
// measurement fails instead of hanging.
const sweepLoopHangGuard = 30 * time.Minute

type sweepLoopRow struct{ variant, quiet, outage, read, sort, blob string }

func sweepLoopCell(t *testing.T, url string, size int, body string, analyzed, vac bool, reads int) []sweepLoopRow {
	t.Helper()
	ctx := context.Background()
	pool := integtest.NewPool(t, url)
	var tables []string
	rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema()`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		tables = append(tables, n)
	}
	rows.Close()
	for _, n := range tables {
		_, err := pool.Exec(ctx, `ALTER TABLE `+pgx.Identifier{n}.Sanitize()+` SET (autovacuum_enabled = false, toast.autovacuum_enabled = false)`)
		require.NoError(t, err)
	}
	seed, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	w := &loopWriter{t: t, s: seed, distinct: body == "distinct"}
	for i := range 120 {
		w.chatty(fmt.Sprintf("other-%d", i), 8, 0)
		if vac && i+1 == 91 {
			_, err := pool.Exec(ctx, `VACUUM agent`)
			require.NoError(t, err)
		}
	}
	w.chatty("mine", 8, 5)
	if analyzed {
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	installSweepLoopVariants(t, pool)

	older := coordtest.T0().Add(time.Hour)
	q := domain.StreamQuery{OlderThan: older, Limit: 500}
	type held struct {
		pool    *pgxpool.Pool
		s       *postgres.CoordinationStore
		notices *[]string
	}
	var conns []held
	for _, v := range sweepLoopVariants {
		var notices []string
		cfg := pool.Config().Copy()
		cfg.MaxConns, cfg.MinConns = 1, 1
		cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
		schema := v.schema
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			sets := []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
				`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`}
			if schema != "" {
				sets = append(sets, `SET search_path = `+schema+`, public`)
			}
			for _, set := range sets {
				if _, err := c.Exec(ctx, set); err != nil {
					return err
				}
			}
			return nil
		}
		sp, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(sp.Close)
		s, err := postgres.NewCoordinationStore(ctx, sp)
		require.NoError(t, err)
		conns = append(conns, held{sp, s, &notices})
	}
	sweep := func(h held) []domain.StreamEntry {
		// a hang guard, never a wait: the old statement's slowest call
		// measured is 4 min 38 s
		gctx, cancel := context.WithTimeout(ctx, sweepLoopHangGuard)
		defer cancel()
		got, err := h.s.StreamBacklog(gctx, q)
		require.NoError(t, err)
		return got
	}
	timed := func(h held) time.Duration {
		one := time.Now()
		sweep(h)
		if d := time.Since(one); d > 500*time.Millisecond {
			return d
		}
		began := time.Now()
		for range reads {
			sweep(h)
		}
		return time.Since(began) / time.Duration(reads)
	}
	explained := func(h held) []string {
		_, err := h.pool.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
		require.NoError(t, err)
		*h.notices = nil
		sweep(h)
		_, err = h.pool.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
		require.NoError(t, err)
		return append([]string(nil), *h.notices...)
	}
	out := make([]sweepLoopRow, len(conns))
	for i, h := range conns {
		for range 12 {
			sweep(h)
		}
		out[i].variant = sweepLoopVariants[i].name
		out[i].quiet = timed(h).String()
	}
	want := sweep(conns[1])
	require.Len(t, want, 5)
	for _, h := range conns {
		require.Equal(t, want, sweep(h), "every statement returns the store's rows")
	}

	w.distinct = body != "same"
	w.outage(100, 50000, size, pool)
	want = sweep(conns[1])
	require.Len(t, want, 500)
	for i, h := range conns {
		require.Equal(t, want, sweep(h), "%s returns the store's rows in the outage", sweepLoopVariants[i].name)
		plans := explained(h)
		read, sorted, blob := sweepLoopFacts(plans)
		out[i].outage, out[i].read, out[i].sort, out[i].blob = timed(h).String(), read, sorted, blob
		t.Logf("MEASURE pg sweeper loop %s %s: quiet %s, outage %s, read %s, sort %s, blob %s\n%s", t.Name(), out[i].variant, out[i].quiet,
			out[i].outage, read, sorted, blob, strings.Join(sweepLoopPageStep(plans), "\n----\n"))
	}
	return out
}

// installSweepLoopVariants creates every variant's schema: a copy of the
// dispatcher calling the variant's own _stream_backlog_undelivered, which
// is origin/main's (before) or the store's with its chunk's cap changed.
func installSweepLoopVariants(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	def := func(fn string) string {
		var s string
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&s))
		return s
	}
	dispatcher, built := def("public.stream_backlog"), def("public._stream_backlog_undelivered")
	require.Contains(t, built, "least(500, p_limit - v_n)", "the store's chunk")
	for _, v := range sweepLoopVariants {
		if v.schema == "" {
			continue
		}
		var fn string
		if v.schema == "before" {
			fn = strings.Replace(originMainSweeper, "FUNCTION _stream_backlog_undelivered(", "FUNCTION before._stream_backlog_undelivered(", 1)
		} else {
			fn = strings.Replace(built, "FUNCTION public._stream_backlog_undelivered(", "FUNCTION "+v.schema+"._stream_backlog_undelivered(", 1)
			fn = strings.Replace(fn, "least(500, p_limit - v_n)", fmt.Sprintf("least(%d, p_limit - v_n)", v.chunk), 1)
			fn = strings.Replace(fn, "ELSE 500 END", fmt.Sprintf("ELSE %d END", v.chunk), 1)
		}
		d := strings.Replace(dispatcher, "FUNCTION public.stream_backlog(", "FUNCTION "+v.schema+".stream_backlog(", 1)
		require.Contains(t, d, "FROM _stream_backlog_undelivered(")
		d = strings.Replace(d, "FROM _stream_backlog_undelivered(", "FROM "+v.schema+"._stream_backlog_undelivered(", 1)
		for _, stmt := range []string{`CREATE SCHEMA ` + v.schema, fn, d} {
			_, err := pool.Exec(ctx, stmt)
			require.NoError(t, err, "%s", v.name)
		}
	}
}

// loopWriter commits the seed's rows through the store's own calls.
type loopWriter struct {
	t        *testing.T
	s        *postgres.CoordinationStore
	distinct bool
	n        int
}

func (w *loopWriter) body() []byte {
	w.n++
	if !w.distinct {
		return []byte(`{"text":"a reply"}`)
	}
	return []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, w.n, strings.Repeat("x", 40)))
}

func (w *loopWriter) session(id string) string {
	ctx := context.Background()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(w.t, w.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	return root.ID
}

func (w *loopWriter) commit(agent string, sends ...domain.Send) {
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := w.s.ClaimAgent(ctx, agent, "n", time.Hour, at)
	require.NoError(w.t, err)
	require.True(w.t, ok)
	st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(w.t, w.s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// chatty is the plan test's chattySession: turns replies, each delivered,
// then burst lines not yet delivered (a whisper to each of two
// participants every tenth).
func (w *loopWriter) chatty(id string, turns, burst int) {
	ctx := context.Background()
	root := w.session(id)
	for range turns {
		w.commit(root, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
		backlog, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
		require.NoError(w.t, err)
		for _, e := range backlog {
			require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
		}
	}
	var sends []domain.Send
	for i := 1; i <= burst; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	if len(sends) > 0 {
		w.commit(root, sends...)
	}
}

// outage is sessions new sessions' delivered rows, then undelivered rows
// not yet delivered, 50 a commit across the sessions.
func (w *loopWriter) outage(sessions, delivered, undelivered int, pool *pgxpool.Pool) {
	ctx := context.Background()
	var roots []string
	for i := range sessions {
		roots = append(roots, w.session(fmt.Sprintf("o-%d", i)))
	}
	write := func(rows int) {
		for c := 0; c*50 < rows; c++ {
			var sends []domain.Send
			for range min(50, rows-c*50) {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(roots[c%len(roots)], sends...)
		}
	}
	write(delivered)
	_, err := pool.Exec(ctx, `UPDATE outbox_event SET pumped_at = $1 WHERE pumped_at IS NULL AND agent_id LIKE 'o-%'`, coordtest.T0())
	require.NoError(w.t, err)
	write(undelivered)
}

var (
	loopRowsRe    = regexp.MustCompile(`rows=([0-9]+) loops=([0-9]+)`)
	loopRemovedRe = regexp.MustCompile(`Rows Removed by Filter: ([0-9]+)`)
	loopSortRe    = regexp.MustCompile(`^(\s*)(?:->\s+)?(?:Incremental )?Sort\s+\(`)
)

// sweepLoopPageStep is the page step in a sweep's plans: the main
// statement's CTE page, every other statement reading the outbox but the
// prev search, and the loop's statement over a chunk.
func sweepLoopPageStep(plans []string) []string {
	var out []string
	for _, p := range plans {
		switch {
		case strings.Contains(p, "WITH page AS MATERIALIZED"):
			if i := strings.Index(p, "CTE page"); i >= 0 {
				page := p[i:]
				if j := strings.Index(page, "CTE bounds"); j >= 0 {
					page = page[:j]
				}
				out = append(out, page)
			}
		case strings.Contains(p, "ORDER BY o.pos DESC LIMIT 64"):
		case strings.Contains(p, " on outbox_event"), strings.Contains(p, "_stream_backlog_undelivered_chunk("):
			out = append(out, p)
		}
	}
	return out
}

// sweepLoopFacts is the page step's outbox index rows read (rows and rows
// removed, times loops, of every scan of outbox_event but a probe of its
// key), whether a Sort stands above a read of the outbox (with its rows),
// and its reads of ledger_blob (each access path, rows read).
func sweepLoopFacts(plans []string) (read, sorted, blob string) {
	n := 0
	sorts := []string{}
	blobs := map[string]int{}
	var order []string
	for _, p := range sweepLoopPageStep(plans) {
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			if strings.Contains(l, " on outbox_event") && !strings.Contains(l, "outbox_event_pkey") {
				if m := loopRowsRe.FindStringSubmatch(l); m != nil {
					r, _ := strconv.Atoi(m[1])
					k, _ := strconv.Atoi(m[2])
					removed := 0
					for _, d := range lines[i+1 : min(i+6, len(lines))] {
						if strings.Contains(d, "->") {
							break
						}
						if rm := loopRemovedRe.FindStringSubmatch(d); rm != nil {
							removed, _ = strconv.Atoi(rm[1])
						}
					}
					n += (r + removed) * k
				}
			}
			if strings.Contains(l, " on ledger_blob") {
				node := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
				node, _, _ = strings.Cut(node, "  (")
				if _, ok := blobs[node]; !ok {
					order = append(order, node)
				}
				if m := loopRowsRe.FindStringSubmatch(l); m != nil {
					r, _ := strconv.Atoi(m[1])
					k, _ := strconv.Atoi(m[2])
					blobs[node] += r * k
				}
			}
			if m := loopSortRe.FindStringSubmatch(l); m != nil {
				for _, d := range lines[i+1:] {
					if strings.TrimSpace(d) != "" && len(d)-len(strings.TrimLeft(d, " ")) <= len(m[1]) {
						break
					}
					if strings.Contains(d, " on outbox_event") {
						rows := ""
						if rm := loopRowsRe.FindStringSubmatch(l); rm != nil {
							rows = rm[1]
						}
						sorts = append(sorts, "Sort of "+rows)
						break
					}
				}
			}
		}
	}
	var bs []string
	for _, o := range order {
		bs = append(bs, fmt.Sprintf("%s: %d rows", o, blobs[o]))
	}
	if len(sorts) == 0 {
		sorts = []string{"none"}
	}
	return strconv.Itoa(n), strings.Join(sorts, ", "), strings.Join(bs, "; ")
}

// TestMeasureSQLiteSweeperLoop is SQLite's sweeper read at the same
// shapes, for comparison: its loop in chunks of the limit is unchanged.
// The quiet shape and the outage as TestMeasurePostgresSweeperLoop's (the
// outage's delivered rows marked in one statement), the read through
// StreamBacklog as the sweeper calls it, the mean of MEASURE_READS calls
// (default 20), or one call when one takes more than 0.5 s.
func TestMeasureSQLiteSweeperLoop(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	sizes := measureInts(t, "MEASURE_UNDELIVERED", []int{5000, 50000})
	var b strings.Builder
	b.WriteString("| Undelivered | Bodies | Quiet: per call | Outage: per call |\n|---|---|---|---|\n")
	for _, size := range sizes {
		for _, body := range []string{"distinct", "same"} {
			t.Run(fmt.Sprintf("undelivered=%d/bodies=%s", size, body), func(t *testing.T) {
				ctx := context.Background()
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				w := &sqliteLoopWriter{loopWriter{t: t, distinct: body == "distinct"}, s}
				for i := range 120 {
					w.chatty(fmt.Sprintf("other-%d", i), 8, 0)
				}
				w.chatty("mine", 8, 5)
				q := domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}
				ctx, cancel := context.WithTimeout(ctx, sweepLoopHangGuard) // a hang guard, never a wait
				defer cancel()
				timed := func() time.Duration {
					one := time.Now()
					_, err := s.StreamBacklog(ctx, q)
					require.NoError(t, err)
					if d := time.Since(one); d > 500*time.Millisecond {
						return d
					}
					began := time.Now()
					for range reads {
						_, err := s.StreamBacklog(ctx, q)
						require.NoError(t, err)
					}
					return time.Since(began) / time.Duration(reads)
				}
				quiet := timed()
				w.outage(100, 50000, size)
				got, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, got, 500)
				outage := timed()
				t.Logf("MEASURE sqlite sweeper loop %s: quiet %s, outage %s", t.Name(), quiet, outage)
				fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", size, body, quiet, outage)
			})
		}
	}
	t.Logf("MEASURE sqlite sweeper loop:\n%s", b.String())
}

// sqliteLoopWriter is loopWriter on a SQLite store.
type sqliteLoopWriter struct {
	loopWriter
	sq domain.CoordinationStore
}

func (w *sqliteLoopWriter) session(id string) string {
	ctx := context.Background()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(w.t, w.sq.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	return root.ID
}

func (w *sqliteLoopWriter) commit(agent string, sends ...domain.Send) {
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := w.sq.ClaimAgent(ctx, agent, "n", time.Hour, at)
	require.NoError(w.t, err)
	require.True(w.t, ok)
	st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.sq.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(w.t, w.sq.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

func (w *sqliteLoopWriter) chatty(id string, turns, burst int) {
	ctx := context.Background()
	root := w.session(id)
	for range turns {
		w.commit(root, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
		backlog, err := w.sq.StreamBacklog(ctx, domain.StreamQuery{Session: id})
		require.NoError(w.t, err)
		for _, e := range backlog {
			require.NoError(w.t, w.sq.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
		}
	}
	var sends []domain.Send
	for i := 1; i <= burst; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	if len(sends) > 0 {
		w.commit(root, sends...)
	}
}

func (w *sqliteLoopWriter) outage(sessions, delivered, undelivered int) {
	var roots []string
	for i := range sessions {
		roots = append(roots, w.session(fmt.Sprintf("o-%d", i)))
	}
	write := func(rows int) {
		for c := 0; c*50 < rows; c++ {
			var sends []domain.Send
			for range min(50, rows-c*50) {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(roots[c%len(roots)], sends...)
		}
	}
	write(delivered)
	db := w.sq.(interface{ DB() *sql.DB }).DB()
	_, err := db.Exec(`UPDATE outbox_event SET pumped_at = ? WHERE pumped_at IS NULL AND agent_id LIKE 'o-%'`, coordtest.T0().UnixNano())
	require.NoError(w.t, err)
	write(undelivered)
}

// originMainSweeper is origin/main's _stream_backlog_undelivered (before
// the loop), the "before" of the measurement, created by the test itself.
const originMainSweeper = `CREATE OR REPLACE FUNCTION _stream_backlog_undelivered(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                                       p_older_than timestamptz, p_limit integer)
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE AS $$
BEGIN
    RETURN QUERY
    WITH page AS MATERIALIZED (
        SELECT g.bound, g.id AS bid, a.session_id AS sid, g.target_stream AS tstream, o.pos AS rpos, o.kind AS rkind,
               o.payload AS rpayload, o.for_whom AS rfor, o.trace_context AS rtrace, o.created_at AS rat
          FROM outbox_read o
          JOIN agent a ON a.id = o.agent_id
          CROSS JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                               WHERE b.session_id = a.session_id AND b.target_stream <> ''
                                 AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, a) IS NOT NULL
                               ORDER BY b.id LIMIT 1) g
         WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'
           AND (p_stream = '' OR g.target_stream = p_stream)
           AND o.pos > p_after
           AND (p_older_than IS NULL OR o.created_at < p_older_than)
         ORDER BY o.pos
         LIMIT CASE WHEN p_limit > 0 THEN p_limit END
    ),
    bounds AS MATERIALIZED (
        SELECT pg.bid, (array_agg(pg.bound))[1] AS bound, min(pg.rpos) AS lo, max(pg.rpos) AS hi
          FROM page pg GROUP BY pg.bid
    ),
    -- the stream's rows in a page's range that the page does not hold (the
    -- read's filters left them out: delivered ones, older ones); few or
    -- none for the pump's read
    others AS MATERIALIZED (
        SELECT x.bid, pa AS src, p.pos AS opos, p.kind AS okind, p.payload AS opayload
          FROM bounds x
          JOIN agent pa ON pa.session_id = (x.bound).session_id AND _binding_depth(x.bound, pa) IS NOT NULL
          -- each actor's rows in the range, in a lateral its ORDER BY keeps
          -- from being flattened into the join, so the range and the actor
          -- are both the read's index condition on outbox_pos_idx (agent_id,
          -- pos), parameterized by the bounds and the actor: written as a
          -- join (plainly or as row comparisons), the plan a connection keeps
          -- seeks the actor's whole outbox and tests the range as a join
          -- filter (docs/read-write.md §4.6)
          CROSS JOIN LATERAL (SELECT r.pos, r.kind, r.payload FROM outbox_read r
                               WHERE r.agent_id = pa.id AND r.pos BETWEEN x.lo AND x.hi AND r.for_whom <> '@none'
                               ORDER BY r.pos) p
         WHERE NOT EXISTS (SELECT 1 FROM page q WHERE q.rpos = p.pos)
    ),
    chain AS MATERIALIZED (
        SELECT r.bid, r.cpos, lag(r.cpos) OVER (PARTITION BY r.bid ORDER BY r.cpos) AS cprev
          FROM (SELECT pg.bid, pg.rpos AS cpos FROM page pg
                UNION ALL
                SELECT o.bid, o.opos
                  FROM others o
                  CROSS JOIN LATERAL (SELECT b.id FROM binding b
                                       WHERE b.session_id = (o.src).session_id AND b.target_stream <> ''
                                         AND _binding_types(b, 'outbox', o.okind, o.opayload) AND _binding_depth(b, o.src) IS NOT NULL
                                       ORDER BY b.id LIMIT 1) gb
                 WHERE gb.id = o.bid
                UNION ALL
                SELECT x.bid, _stream_prev(x.bound, x.lo) FROM bounds x) r
    )
    SELECT pg.bid, pg.sid, pg.tstream, pg.rpos, pg.rkind, pg.rpayload, pg.rfor, pg.rtrace, pg.rat, coalesce(c.cprev, 0)
      FROM page pg
      JOIN chain c ON c.bid = pg.bid AND c.cpos = pg.rpos
     ORDER BY pg.rpos;
END;
$$;
`

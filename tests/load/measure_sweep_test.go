//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The sweeper's backlog read of docs/read-write.md §4.6: the read the
// node makes every sweep tick (runtime/pump.go, Sweep:
// StreamQuery{OlderThan: now - RepumpAge, Limit: 500}), every session's
// outbox rows not yet delivered and older than the repump age, on a
// database of sweepSessions sessions at about 1,000 and about 9,000
// ledger positions in all, in the shapes of sweepShapes. It asserts
// nothing about the values; it prints one line per cell, the plan of the
// statements the read runs, the rows they touch, and the table:
//
//	go test -tags measure -run '^TestMeasureSweeperBacklogRead$' -count=1 -v -timeout 30m ./tests/load/
//	go test -tags measure -run '^TestMeasureSweeperBacklogReadOnPostgres$' -count=1 -v -timeout 60m ./tests/load/
//
// MEASURE_READS (default 300 on SQLite, 100 on Postgres) is the reads a
// run measures, after MEASURE_WARMUP (default 20) that are not timed;
// MEASURE_RUNS (default 3) runs a cell, on the one seeded database, the
// table giving the median of the runs' means.

// sweepSessions is how many sessions every shape's database holds.
const sweepSessions = 50

// sweepRepumpAge is the node's default repump age (runtime/node.go: two
// lease TTLs of 30s).
const sweepRepumpAge = time.Minute

// sweepShapes (docs/read-write.md §4.6):
//
//   - clean: every stream row delivered, nothing unbound; the read finds
//     nothing;
//   - few: clean, with the last reply of 5 sessions (0, 10, 20, 30, 40)
//     not delivered, all older than the repump age;
//   - unbound-10, unbound-50: 5 and 25 of the 50 sessions have a root that
//     is not exposed (no stream binding), so their replies, 10% and 50% of
//     the outbox's rows, are rows no stream carries, never delivered; every
//     stream row delivered;
//   - old: 47 sessions closed long ago (their rows delivered, written 30
//     days before the read), then 3 live sessions written in the last
//     seconds, their last reply not yet delivered and younger than the
//     repump age; nothing unbound;
//   - old-unbound: old, with 5 of the 47 closed sessions not exposed (10%
//     of the rows unbound).
var sweepShapes = []string{"clean", "few", "unbound-10", "unbound-50", "old", "old-unbound"}

// sweepDB is what a shape's seed made.
type sweepDB struct {
	head    int64     // the database's last ledger position
	outbox  int       // outbox rows in all
	now     time.Time // the sweep's now
	want    int       // the rows the sweeper's read returns
	closed  int       // sessions closed
	unbound int       // sessions whose root no stream binding carries
}

func (d sweepDB) olderThan() time.Time { return d.now.Add(-sweepRepumpAge) }

// sweepQuery is the sweeper's read (runtime/pump.go, Sweep).
func (d sweepDB) sweepQuery() domain.StreamQuery {
	return domain.StreamQuery{OlderThan: d.olderThan(), Limit: 500}
}

// seedSweepDB fills s in shape through the store's own calls: 50 sessions
// of a root and a peer exchanging notes, nine positions a turn as
// coordtest.SeedConversations writes them (a note each way, an event
// each, the root's reply to the outside), each exposed root's replies
// delivered as the pump would (MarkDelivered) unless the shape keeps one
// back; turns a session is about positions / (50 × 9), less the closes'
// positions in the old shapes.
func seedSweepDB(t *testing.T, s domain.CoordinationStore, positions int, shape string) sweepDB {
	t.Helper()
	ctx := context.Background()
	old := strings.HasPrefix(shape, "old")
	target := positions
	if old {
		target -= (sweepSessions - 3) * 9 // a closed session's close is about nine positions
	}
	turns := max(1, (target+sweepSessions*9/2)/(sweepSessions*9))
	t0 := coordtest.T0()
	recent := t0.Add(30 * 24 * time.Hour)
	d := sweepDB{now: t0.Add(time.Hour)}
	if old {
		d.now = recent.Add(10 * time.Second)
	}
	unbound := map[int]bool{}
	switch shape {
	case "unbound-10", "old-unbound":
		for i := range 5 {
			unbound[i*9+1] = true // among the closed ones in old-unbound (1, 10, ..., 37)
		}
	case "unbound-50":
		for i := range 25 {
			unbound[i*2] = true
		}
	}
	const node, ttl = "seed-node", 24 * time.Hour
	reply := domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}
	// MEASURE_DISTINCT_BODIES set: every reply and every step's entries its
	// own ledger_blob row (docs/read-write.md §10: seeds use distinct bodies)
	distinct, written := envOr("MEASURE_DISTINCT_BODIES", "") != "", 0
	replyOf := func() domain.Send {
		written++
		if !distinct {
			return reply
		}
		return domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, written, strings.Repeat("x", 40)))}
	}
	entriesOf := func() []byte {
		written++
		if !distinct {
			return []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`)
		}
		return []byte(fmt.Sprintf(`[{"type":"message","role":"assistant","content":"turn %07d"}]`, written))
	}
	for i := range sweepSessions {
		sid := fmt.Sprintf("w-s%d", i)
		root, peer := sid+"-root", sid+"-peer"
		live := old && i >= sweepSessions-3
		at := t0
		if live {
			at = recent
		}
		var exposed map[string]json.RawMessage
		if !unbound[i] {
			exposed = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
		} else {
			d.unbound++
		}
		agents := []domain.Agent{
			{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				Granted: []domain.Address{domain.Address(peer)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
			{ID: peer, SessionID: sid, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`),
				Granted: []domain.Address{domain.Address(root)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
		}
		boots := []domain.Message{
			{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			{ID: peer + "-boot", SessionID: sid, ToAgent: peer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
		commit := func(id string, status domain.AgentStatus, sends ...domain.Send) {
			c, ok, err := s.ClaimAgent(ctx, id, node, ttl, at)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", id)
			st := domain.Step{Recorded: entriesOf(), Send: sends, State: []byte(`{}`), Done: true, Status: status}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if st.Status == "" && c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
		}
		deliver := func() {
			rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid})
			require.NoError(t, err)
			for _, e := range rows {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
			}
		}
		keepLast := (shape == "few" && i%10 == 0) || live
		for turn := 1; turn <= turns; turn++ {
			for _, a := range []struct{ id, other string }{{root, peer}, {peer, root}} {
				sends := []domain.Send{
					{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
					domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
				}
				if a.id == root {
					sends = append(sends, replyOf())
					d.outbox++
				}
				commit(a.id, "", sends...)
				if a.id == root && !(keepLast && turn == turns) {
					deliver()
				}
			}
		}
		if shape == "few" && keepLast {
			d.want++
		}
		if old && !live {
			// closed: each actor closes (a terminate to itself), then its
			// last turn takes it and ends; the root's outcome is delivered
			for _, id := range []string{root, peer} {
				commit(id, domain.AgentClosing, domain.MessageSend(domain.Message{ID: id + "-end", SessionID: sid, ToAgent: id, FromAgent: id,
					Kind: domain.KindTerminate, Payload: []byte(`{"reason":"resolved"}`), DeliverAt: at, CreatedAt: at}))
				commit(id, domain.AgentClosed)
			}
			d.outbox++ // the root's close writes its outcome for the outside
			deliver()
			ses, err := s.GetSession(ctx, sid)
			require.NoError(t, err)
			require.Equal(t, domain.SessionClosed, ses.Status, "session %s closed", sid)
			d.closed++
		} else {
			commit(peer, "") // the peer takes the root's last note
		}
	}
	rows, err := s.LedgerSince(ctx, fmt.Sprintf("w-s%d", sweepSessions-1), 0, 0)
	require.NoError(t, err)
	d.head = rows[len(rows)-1].Pos
	return d
}

// sweepStatementMain is the SQLite store's statement for the sweeper's
// read as main had it before the sweeper's index (2026-11-13: a walk of
// the outbox's key), for the candidates' before; sweepStatement is the
// store's statement now (store/sqlite/binding.go, streamBacklogQuery with
// OlderThan and Limit: the partial index of undelivered rows by position
// named, in chunks of the limit). Both are copied here since the statement's export
// (export_test.go) is the store package's own tests'; the test checks the
// copy hands the loop at least the rows the store's read returns.
var sweepStatement = sweepIndexedBy("outbox_unpumped_pos_idx")

// sweepStatementOne is candidate (i): one statement over the per-actor
// partial index, sorted, no limit (the store's read for a while on
// 2026-11-13, before the outage shape).
var sweepStatementOne = strings.TrimSuffix(sweepIndexedBy("outbox_unpumped_agent_pos_idx"), " LIMIT ?")

const sweepStatementMain = `SELECT e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE e.for_whom <> '@none' AND e.pumped_at IS NULL AND e.created_at < ? AND e.pos > ? ORDER BY e.pos LIMIT ?`

// sweepCell is one cell's figures.
type sweepCell struct {
	positions int
	shape     string
	db        sweepDB
	means     []time.Duration
	rows      string // the rows the read touched
	matches   string // the binding match's runs
	buffers   string // Postgres: the read's buffers
	plan      string // the access path, short
}

func (c sweepCell) mean() time.Duration { return median(c.means) }

// TestMeasureSweeperBacklogRead is the SQLite cells: a fresh file per
// cell, the store's own counters (sqlite.Contention) for each read's work.
// The rows the read touched are counted the only way the store lets a
// test outside it: the store's statement (sweepStatement) is run in the
// store's own chunked loop to count the rows it hands the loop (each one
// decoded and run through the binding match, streamMatcher.of), and the
// rows its access path visits are counted with a count(*) over that
// path's predicate (the plan below says which), not read off a counter.
func TestMeasureSweeperBacklogRead(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 300)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	var cells []sweepCell
	for _, positions := range []int{1000, 9000} {
		for _, shape := range sweepShapes {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				ctx := context.Background()
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				db := seedSweepDB(t, s, positions, shape)
				q := db.sweepQuery()
				got, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, got, db.want, "the sweeper's backlog of shape %s", shape)

				// the plan of the store's statement, first chunk
				args := []any{db.olderThan().UnixNano(), int64(0)}
				if strings.HasSuffix(sweepStatement, "LIMIT ?") {
					args = append(args, 500)
				}
				p := sqlitePlan(t, s, sweepStatement, args...)
				t.Logf("plan:\n%s", strings.Join(p, "\n"))
				handed, chunks := sqliteChunkRows(t, s, db.olderThan().UnixNano())
				require.GreaterOrEqual(t, handed, len(got), "the statement hands the loop at least the rows the read returns")
				var all, undelivered, unpumpedIdx int
				require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event`).Scan(&all))
				require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL`).Scan(&undelivered))
				require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&unpumpedIdx))
				plan := strings.Join(p, "; ")
				var visited int
				switch {
				case strings.Contains(plan, "outbox_unpumped"):
					visited = unpumpedIdx // a walk of the partial index of undelivered rows
				default:
					visited = all // a walk of the outbox's key from position 0
				}
				t.Logf("rows: outbox=%d undelivered=%d undelivered_not_none=%d; the access path visits %d (count(*) over its predicate); the statement handed the loop %d in %d chunk(s); the read returned %d",
					all, undelivered, unpumpedIdx, visited, handed, chunks, len(got))

				for range warmup {
					_, err := s.StreamBacklog(ctx, q)
					require.NoError(t, err)
				}
				c := sweepCell{positions: positions, shape: shape, db: db,
					rows:    fmt.Sprintf("%d visited of %d; %d handed to the loop", visited, all, handed),
					matches: fmt.Sprintf("%d", handed), plan: shortSQLitePlan(p)}
				for run := 1; run <= runs; run++ {
					before := methodOf(s.Contention(), "StreamBacklog")
					for range reads {
						if _, err := s.StreamBacklog(ctx, q); err != nil {
							t.Fatal(err)
						}
					}
					after := methodOf(s.Contention(), "StreamBacklog")
					mean := time.Duration(int64(after.Work-before.Work) / max(after.Calls-before.Calls, 1))
					c.means = append(c.means, mean)
					t.Logf("MEASURE sweep sqlite positions=%d (head %d) shape=%s run=%d reads=%d mean_work=%s", positions, db.head, shape, run, after.Calls-before.Calls, mean)
				}
				_, err = s.DB().Exec(`ANALYZE`)
				require.NoError(t, err)
				t.Logf("plan after ANALYZE (the store never runs it):\n%s", strings.Join(sqlitePlan(t, s, sweepStatement, args...), "\n"))
				cells = append(cells, c)
			})
		}
	}
	t.Logf("MEASURE sweep sqlite table (%d sessions; %d reads a run after %d; median of %d runs):\n%s", sweepSessions, reads, warmup, runs, sweepTable(cells, false))
}

// sqliteChunkRows runs sweepStatement as StreamBacklog's loop runs its
// statement (one statement with no limit; main's in chunks of 500 after
// the last position read, until a chunk is short; on these databases the
// read never reaches 500 matched rows, so it never stops early): the rows
// it hands the loop, and the statements.
func sqliteChunkRows(t *testing.T, s *sqlite.Store, olderThan int64) (int, int) {
	t.Helper()
	var after int64
	total, chunks := 0, 0
	chunked := strings.HasSuffix(sweepStatement, "LIMIT ?")
	for {
		args := []any{olderThan, after}
		if chunked {
			args = append(args, 500)
		}
		rows, err := s.DB().Query(sweepStatement, args...)
		require.NoError(t, err)
		n := 0
		for rows.Next() {
			var pos, at int64
			var agent, sid, kind, forWhom, trace string
			var payload, rekey any
			require.NoError(t, rows.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
			after = pos
			n++
		}
		require.NoError(t, rows.Err())
		rows.Close()
		total += n
		chunks++
		if !chunked || n < 500 {
			return total, chunks
		}
	}
}

func sqlitePlan(t *testing.T, s *sqlite.Store, q string, args ...any) []string {
	t.Helper()
	rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		out = append(out, detail)
	}
	require.NoError(t, rows.Err())
	return out
}

// shortSQLitePlan is the plan's line for the outbox.
func shortSQLitePlan(p []string) string {
	for _, l := range p {
		if strings.Contains(l, " o ") || strings.HasSuffix(l, " o") || strings.Contains(l, "outbox") {
			return l
		}
	}
	return strings.Join(p, "; ")
}

// TestMeasureSweeperBacklogReadOnPostgres is the Postgres cells: an
// embedded Postgres 17 through integtest, a fresh database per cell,
// ANALYZE after the seed (as the existing Postgres measurement does),
// each read timed by the wall clock around the store's call. The plan is
// auto_explain's (ANALYZE, BUFFERS, nested statements) of the
// procedure's own query, as the procedure runs it on a connection that
// has made MEASURE_WARMUP reads before (its kept plan); the binding
// match's runs are the function statistics of one read
// (track_functions, pg_stat_get_xact_function_calls).
func TestMeasureSweeperBacklogReadOnPostgres(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var cells []sweepCell
	for _, positions := range []int{1000, 9000} {
		for _, shape := range sweepShapes {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				db := seedSweepDB(t, s, positions, shape)
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				q := db.sweepQuery()
				got, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, got, db.want, "the sweeper's backlog of shape %s", shape)

				c := sweepCell{positions: positions, shape: shape, db: db}
				for range warmup {
					if _, err := s.StreamBacklog(ctx, q); err != nil {
						t.Fatal(err)
					}
				}
				for run := 1; run <= runs; run++ {
					var total time.Duration
					for range reads {
						began := time.Now()
						if _, err := s.StreamBacklog(ctx, q); err != nil {
							t.Fatal(err)
						}
						total += time.Since(began)
					}
					mean := total / time.Duration(reads)
					c.means = append(c.means, mean)
					t.Logf("MEASURE sweep pg positions=%d (head %d) shape=%s run=%d reads=%d mean=%s", positions, db.head, shape, run, reads, mean)
				}

				// the plan and the function calls, on a connection of its own
				var notices []string
				cfg := pool.Config().ConnConfig.Copy()
				cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
				conn, err := pgx.ConnectConfig(ctx, cfg)
				require.NoError(t, err)
				defer conn.Close(ctx)
				call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)` // the store's call (store/postgres/coordination.go)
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
				tx, err := conn.Begin(ctx)
				require.NoError(t, err)
				_, err = tx.Exec(ctx, `SET LOCAL track_functions = 'all'`)
				require.NoError(t, err)
				rows, err := tx.Query(ctx, call, db.olderThan())
				require.NoError(t, err)
				n := 0
				for rows.Next() {
					n++
				}
				require.NoError(t, rows.Err())
				rows.Close()
				require.Equal(t, db.want, n)
				calls := map[string]int64{}
				fr, err := tx.Query(ctx, `SELECT p.proname, coalesce(pg_stat_get_xact_function_calls(p.oid), 0) FROM pg_proc p
					WHERE p.proname IN ('stream_backlog', '_stream_prev', '_stream_binding_of', '_binding_types', '_binding_depth')`)
				require.NoError(t, err)
				for fr.Next() {
					var name string
					var k int64
					require.NoError(t, fr.Scan(&name, &k))
					calls[name] += k
				}
				require.NoError(t, fr.Err())
				fr.Close()
				require.NoError(t, tx.Rollback(ctx))

				var inner string
				for _, m := range notices {
					if strings.Contains(m, "WITH page AS MATERIALIZED") {
						inner = m
					}
				}
				t.Logf("auto_explain notices: %d; the procedure's query's plan:\n%s", len(notices), inner)
				var all, undelivered int
				require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE pumped_at IS NULL) FROM outbox_event`).Scan(&all, &undelivered))
				scan, removed, buffers := pgPlanFacts(inner)
				t.Logf("rows: outbox=%d undelivered=%d; function calls in one read: %v", all, undelivered, calls)
				c.rows = fmt.Sprintf("%s; removed by filter %s (outbox %d)", scan, removed, all)
				c.matches = fmt.Sprintf("_binding_depth %d, _binding_types %d, _stream_prev %d", calls["_binding_depth"], calls["_binding_types"], calls["_stream_prev"])
				c.buffers = buffers
				c.plan = pgAccessPath(inner)
				cells = append(cells, c)
			})
		}
	}
	t.Logf("MEASURE sweep pg table (%d sessions; %d reads a run after %d; median of %d runs):\n%s", sweepSessions, reads, warmup, runs, sweepTable(cells, true))
}

var (
	pgRowsRe    = regexp.MustCompile(`actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=([0-9]+)`)
	pgRemovedRe = regexp.MustCompile(`Rows Removed by Filter: ([0-9]+)`)
	pgBuffersRe = regexp.MustCompile(`Buffers: (shared [^\n]*)`)
)

// pgAccessPath is the plan's first line that reads the outbox in the
// page step.
func pgAccessPath(plan string) string {
	for _, l := range strings.Split(plan, "\n") {
		if strings.Contains(l, "outbox_event") {
			return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
		}
	}
	return "?"
}

// pgPlanFacts reads, off the page step's scan of the outbox, its actual
// rows and loops and the rows its filter removed, and the plan's first
// (the top node's) buffers line.
func pgPlanFacts(plan string) (scan, removed, buffers string) {
	lines := strings.Split(plan, "\n")
	scan, removed, buffers = "?", "0", "?"
	for i, l := range lines {
		if !strings.Contains(l, "outbox_event") {
			continue
		}
		if m := pgRowsRe.FindStringSubmatch(l); m != nil {
			scan = "outbox node rows=" + m[1] + " loops=" + m[2]
		}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if m := pgRemovedRe.FindStringSubmatch(n); m != nil {
				removed = m[1]
			}
		}
		break
	}
	if m := pgBuffersRe.FindStringSubmatch(plan); m != nil {
		buffers = m[1]
	}
	return scan, removed, buffers
}

func sweepTable(cells []sweepCell, pg bool) string {
	var b strings.Builder
	b.WriteString("| Ledger positions (head) | Shape | Outbox rows | Closed / unbound sessions | Returned | Mean (median of runs) | Runs | Rows touched | Binding matches | Buffers | Access path |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range cells {
		ms := slices.Clone(c.means)
		slices.Sort(ms)
		var rs []string
		for _, m := range ms {
			rs = append(rs, m.String())
		}
		buf := c.buffers
		if !pg {
			buf = "-"
		}
		fmt.Fprintf(&b, "| %d (%d) | %s | %d | %d / %d | %d | %s | %s | %s | %s | %s | %s |\n", c.positions, c.db.head, c.shape, c.db.outbox, c.db.closed, c.db.unbound,
			c.db.want, c.mean(), strings.Join(rs, ", "), c.rows, c.matches, buf, c.plan)
	}
	return b.String()
}

// TestMeasureLoadRunOutbox is the count of docs/read-write.md §4.6 from a
// real run: the load test's own nodes and run (tests/load: measure, a
// configuration's nodes booted in process, `arbor soak --load` against
// them), on SQLite and on embedded Postgres, and from the run's own
// database before it is torn down, the outbox's rows, how many are not
// delivered, and how many of those no stream binding carries (a raw count
// on the test's database handle against the store's StreamBacklog of
// every session). MEASURE_LOAD_SESSIONS (default 50) and
// MEASURE_LOAD_TURNS (default 20) size the run.
//
//	go test -tags measure -run '^TestMeasureLoadRunOutbox$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureLoadRunOutbox(t *testing.T) {
	sessions := measureEnv(t, "MEASURE_LOAD_SESSIONS", 50)
	turns := measureEnv(t, "MEASURE_LOAD_TURNS", 20)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	type counts struct{ all, undelivered, none, undeliveredNotNone int }
	report := func(t *testing.T, name string, c counts, coord domain.CoordinationStore) {
		ctx := context.Background()
		carried, err := coord.StreamBacklog(ctx, domain.StreamQuery{})
		require.NoError(t, err)
		sweep, err := coord.StreamBacklog(ctx, domain.StreamQuery{OlderThan: time.Now().Add(-sweepRepumpAge), Limit: 500})
		require.NoError(t, err)
		t.Logf("MEASURE load run %s: %d sessions x %d turns: outbox rows %d; for no one %d; not delivered %d, of them not for no one %d; StreamBacklog of every session (no age, no limit) %d; so not carried by any stream binding %d; the sweeper's read now %d",
			name, sessions, turns, c.all, c.none, c.undelivered, c.undeliveredNotNone, len(carried), c.undeliveredNotNone-len(carried), len(sweep))
	}
	const countSQL = `SELECT count(*), count(*) FILTER (WHERE pumped_at IS NULL), count(*) FILTER (WHERE for_whom = '@none'),
		count(*) FILTER (WHERE pumped_at IS NULL AND for_whom <> '@none') FROM outbox_event`
	const countSQLite = `SELECT count(*), coalesce(sum(pumped_at IS NULL), 0), coalesce(sum(for_whom = '@none'), 0),
		coalesce(sum(pumped_at IS NULL AND for_whom <> '@none'), 0) FROM outbox_event`

	t.Run("sqlite", func(t *testing.T) {
		var coord *sqlite.Store
		cfg := config{name: "sqlite", notes: []string{"store: SQLite (modernc, WAL), the measure's count"}, nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
			coord = arbortest.OpenSQLite(t, "")
			return []*arbortest.Node{node(t, "node-sqlite", latency, arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))}
		}}
		began := time.Now()
		rep := measure(t, load{cfg: cfg, sessions: sessions, turns: turns, run: 1}, "the measure's")
		t.Logf("the run: %s, %d replies of %d posts", time.Since(began).Round(time.Second), rep.Replies, rep.Posts)
		var c counts
		require.NoError(t, coord.DB().QueryRow(countSQLite).Scan(&c.all, &c.undelivered, &c.none, &c.undeliveredNotNone))
		report(t, "sqlite", c, coord)
	})
	t.Run("postgres", func(t *testing.T) {
		pool := integtest.NewPool(t, url)
		coord, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		cfg := config{name: "postgres", notes: []string{"store: embedded Postgres 17, the measure's count"}, nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
			eph, _ := integtest.NewEphemeralStore(t, time.Now())
			return []*arbortest.Node{node(t, "node-postgres", latency, arbor.WithStores(coord, eph, memory.NewArtifactStore(), nil))}
		}}
		began := time.Now()
		rep := measure(t, load{cfg: cfg, sessions: sessions, turns: turns, run: 1}, "the measure's")
		t.Logf("the run: %s, %d replies of %d posts", time.Since(began).Round(time.Second), rep.Replies, rep.Posts)
		var c counts
		require.NoError(t, pool.QueryRow(context.Background(), countSQL).Scan(&c.all, &c.undelivered, &c.none, &c.undeliveredNotNone))
		report(t, "postgres", c, coord)
	})
}

// sweepIndexedBy is the sweeper's statement over outbox_event itself (the
// view outbox_read written out: its blob, agent and session joins), so an
// index can be named for it (INDEXED BY is refused on a view).
func sweepIndexedBy(index string) string {
	return `SELECT o.pos, o.agent_id, a.session_id, o.kind, b.body, o.for_whom, o.trace_context, o.created_at,
       CASE WHEN o.pos <= s.fork_end THEN s.fork_ids END
  FROM outbox_event o INDEXED BY ` + index + `
  JOIN agent a ON a.id = o.agent_id
  LEFT JOIN ledger_blob b ON b.sha = o.payload_ref
  LEFT JOIN session s ON s.id = a.session_id
 WHERE o.for_whom <> '@none' AND o.pumped_at IS NULL AND o.created_at < ? AND o.pos > ? ORDER BY o.pos LIMIT ?`
}

// TestMeasureSweeperIndexCandidates is condition 1 of the sweeper's index
// (docs/read-write.md §4.6) on SQLite: the sweeper's statement alone, run
// in the store's chunked loop on the store's database handle, as it is
// (the walk of the outbox's key), as (i) the existing partial index by
// actor and position named for it (every undelivered row read, sorted,
// the limit after), and as (ii) a new partial index by position over the
// same rows; the plans with no ANALYZE, and the times (the median of
// MEASURE_RUNS runs of the mean of MEASURE_READS loops, after
// MEASURE_WARMUP), in the clean, few, old and unbound-50 cells.
//
//	go test -tags measure -run '^TestMeasureSweeperIndexCandidates$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureSweeperIndexCandidates(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 300)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	const newIndex = `CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'`
	var b strings.Builder
	b.WriteString("| Ledger positions (head) | Shape | Undelivered rows | main's statement (the walk of the key) | (i) existing (agent_id, pos) index, sorted, chunks of 500 | (i) one pass, no limit | (ii) new (pos) index |\n|---|---|---|---|---|---|---|\n")
	for _, positions := range measureInts(t, "MEASURE_CAND_POSITIONS", []int{1000, 9000}) {
		for _, shape := range []string{"clean", "few", "old", "unbound-50"} {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				db := seedSweepDB(t, s, positions, shape)
				older := db.olderThan().UnixNano()
				// main's schema first: no index by position until (ii)
				_, err := s.DB().Exec(`DROP INDEX IF EXISTS outbox_unpumped_pos_idx`)
				require.NoError(t, err)
				var undelivered int
				require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&undelivered))
				loop := func(stmt string) (int, time.Duration) {
					var after int64
					total := 0
					began := time.Now()
					chunked := strings.HasSuffix(stmt, "LIMIT ?")
					for {
						args := []any{older, after}
						if chunked {
							args = append(args, 500)
						}
						rows, err := s.DB().Query(stmt, args...)
						require.NoError(t, err)
						n := 0
						for rows.Next() {
							var pos, at int64
							var agent, sid, kind, forWhom, trace string
							var payload, rekey any
							require.NoError(t, rows.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
							after = pos
							n++
						}
						require.NoError(t, rows.Err())
						rows.Close()
						total += n
						if !chunked || n < 500 {
							return total, time.Since(began)
						}
					}
				}
				timeIt := func(name, stmt string) time.Duration {
					planArgs := []any{older, int64(0)}
					if strings.HasSuffix(stmt, "LIMIT ?") {
						planArgs = append(planArgs, 500)
					}
					t.Logf("%s plan:\n%s", name, strings.Join(sqlitePlan(t, s, stmt, planArgs...), "\n"))
					want, _ := loop(sweepStatement)
					got, _ := loop(stmt)
					require.Equal(t, want, got, "%s hands the loop the rows the store's statement does", name)
					for range warmup {
						loop(stmt)
					}
					var means []time.Duration
					for range runs {
						var total time.Duration
						for range reads {
							_, d := loop(stmt)
							total += d
						}
						means = append(means, total/time.Duration(reads))
					}
					t.Logf("MEASURE candidate %s positions=%d shape=%s handed=%d means=%v", name, positions, shape, got, means)
					return median(means)
				}
				asIs := timeIt("as main had it", sweepStatementMain)
				one := timeIt("(i)", sweepIndexedBy("outbox_unpumped_agent_pos_idx"))
				onePass := timeIt("(i) one pass", sweepStatementOne)
				_, err = s.DB().Exec(newIndex)
				require.NoError(t, err)
				two := timeIt("(ii) main's statement", sweepStatementMain)
				twoNamed := timeIt("(ii) named", sweepIndexedBy("outbox_unpumped_pos_idx"))
				fmt.Fprintf(&b, "| %d (%d) | %s | %d | %s | %s | %s | %s (named: %s) |\n", positions, db.head, shape, undelivered, asIs, one, onePass, two, twoNamed)
			})
		}
	}
	t.Logf("MEASURE candidates (the statement alone; median of %d runs of %d loops after %d):\n%s", runs, reads, warmup, b.String())
}

// measureInts is a list setting (MEASURE_CAND_POSITIONS=1000,90000), or def.
func measureInts(t *testing.T, name string, def []int) []int {
	t.Helper()
	var out []int
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	for _, v := range strings.Split(raw, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		require.NoError(t, err, name)
		out = append(out, n)
	}
	if len(out) == 0 {
		return def
	}
	return out
}

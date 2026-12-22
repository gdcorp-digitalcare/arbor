//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	arborruntime "github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// The pump's read of one session on Postgres (docs/read-write.md §4.6):
// StreamBacklog(StreamQuery{Session, Limit: 500}), the read after every
// commit that wrote for the outside (runtime/pump.go). Each database is
// one session, p-s0, of an exposed root and a peer exchanging notes, nine
// positions a turn, the root replying every turn and each reply delivered,
// to about 1,000 or 9,000 of the session's positions; then the outbox rows
// of other sessions, written through the store's own calls (100 sessions,
// 50 replies a commit) and marked delivered in one statement (the seed's
// speed; what is read is the same); then the session's last commit in its
// shape. So every other session's rows lie between the session's last
// delivered reply and its new rows, as for a session that waited while
// others wrote.
//
//	go test -tags measure -run '^TestMeasurePostgresPumpIndexCandidates$' -count=1 -v -timeout 120m ./tests/load/
//	go test -tags measure -run '^TestMeasurePostgresHealRead$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasurePostgresCommitCost$' -count=1 -v -timeout 60m ./tests/load/
//	MEASURE_PG_PROC=main go test -tags measure -run '^TestMeasurePostgresCommitCost$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasurePostgresPumpIndexWrites$' -count=1 -v -timeout 60m ./tests/load/
//
// MEASURE_READS (default 100) is the reads a run measures, after
// MEASURE_WARMUP (default 20) that are not timed; MEASURE_RUNS (default 3)
// runs a cell, the table giving the median of the runs' means. The tests
// assert nothing about the values; they check that every candidate
// returns what the store's read as built returns.

const (
	pumpSID  = "p-s0"
	pumpRoot = pumpSID + "-root"
	pumpPeer = pumpSID + "-peer"
)

// pumpDB is a seeded database and what its seed made.
type pumpDB struct {
	pool *pgxpool.Pool
	s    *postgres.CoordinationStore
	at   time.Time
	n    int // commits made, for distinct bodies
}

// newPumpDB is a fresh database with the session's delivered history to
// about positions; with noStats, autovacuum is off on the tables the read
// reads, so it has no statistics until the test runs ANALYZE.
func newPumpDB(t *testing.T, url string, positions int, noStats bool) *pumpDB {
	t.Helper()
	ctx := context.Background()
	pool := integtest.NewPool(t, url)
	if noStats {
		for _, tbl := range []string{"outbox_event", "agent", "binding", "session", "ledger_blob"} {
			_, err := pool.Exec(ctx, `ALTER TABLE `+tbl+` SET (autovacuum_enabled = false)`)
			require.NoError(t, err)
		}
	}
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	d := &pumpDB{pool: pool, s: s, at: coordtest.T0()}
	newPumpSession(t, d, positions)
	return d
}

// newPumpSession writes the pump's session on d: its delivered history to
// about positions.
func newPumpSession(t *testing.T, d *pumpDB, positions int) {
	t.Helper()
	ctx := context.Background()
	s := d.s
	const ttl = 24 * time.Hour
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	at := d.at
	agents := []domain.Agent{
		{ID: pumpRoot, SessionID: pumpSID, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
			Granted: []domain.Address{domain.Address(pumpPeer)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
		{ID: pumpPeer, SessionID: pumpSID, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Granted: []domain.Address{domain.Address(pumpRoot)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
	}
	boots := []domain.Message{
		{ID: pumpRoot + "-boot", SessionID: pumpSID, ToAgent: pumpRoot, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		{ID: pumpPeer + "-boot", SessionID: pumpSID, ToAgent: pumpPeer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
	}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: pumpSID, EntryAgent: pumpRoot, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
	for turn := 1; turn <= positions/9; turn++ {
		for _, a := range []struct{ id, other string }{{pumpRoot, pumpPeer}, {pumpPeer, pumpRoot}} {
			sends := []domain.Send{
				{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
			}
			if a.id == pumpRoot {
				sends = append(sends, pumpReply(turn))
			}
			d.commit(t, a.id, sends...)
			if a.id == pumpRoot {
				d.deliver(t)
			}
		}
	}
	d.commit(t, pumpPeer) // the peer takes the root's last note
}

func pumpReply(n int) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, n, strings.Repeat("x", 40)))}
}

// commit is one claimed step of agent id writing sends.
func (d *pumpDB) commit(t *testing.T, id string, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	d.n++
	c, ok, err := d.s.ClaimAgent(ctx, id, "seed-node", 24*time.Hour, d.at)
	require.NoError(t, err)
	require.True(t, ok, "claim %s", id)
	st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`), Send: sends, State: []byte(`{}`), Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(t, d.s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, d.at))
}

// deliver marks the session's backlog delivered, as the pump does.
func (d *pumpDB) deliver(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID})
	require.NoError(t, err)
	for _, e := range rows {
		require.NoError(t, d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at))
	}
}

// others writes rows outbox rows of other sessions (100 sessions, each an
// exposed root, 50 replies a commit), marked delivered unless undelivered.
func (d *pumpDB) others(t *testing.T, rows int, undelivered bool) {
	t.Helper()
	ctx := context.Background()
	const sessions, perCommit = 100, 50
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	for i := range sessions {
		sid := fmt.Sprintf("o-%d", i)
		root := sid + "-root"
		var n int
		require.NoError(t, d.pool.QueryRow(ctx, `SELECT count(*) FROM session WHERE id = $1`, sid).Scan(&n))
		if n > 0 {
			continue
		}
		require.NoError(t, d.s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: d.at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: d.at.Add(24 * time.Hour), CreatedAt: d.at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: d.at, CreatedAt: d.at}}, nil))
	}
	for c := 0; c*perCommit < rows; c++ {
		var sends []domain.Send
		for k := range min(perCommit, rows-c*perCommit) {
			sends = append(sends, pumpReply(d.n*perCommit+k))
		}
		d.commit(t, fmt.Sprintf("o-%d-root", c%sessions), sends...)
	}
	if !undelivered {
		_, err := d.pool.Exec(ctx, `UPDATE outbox_event SET pumped_at = $1 WHERE pumped_at IS NULL AND agent_id LIKE 'o-%'`, d.at)
		require.NoError(t, err)
	}
}

// shape makes the session's last commit: none (nothing for the outside),
// one (a reply), burst (120 lines and, every tenth, a whisper to each of
// two participants: 144 rows), or rows (n replies, 50 a commit); it is how
// many rows the pump's read then returns at most (its limit is 500).
func (d *pumpDB) shape(t *testing.T, shape string, n int) int {
	t.Helper()
	switch shape {
	case "none":
		d.commit(t, pumpRoot)
		return 0
	case "one":
		d.commit(t, pumpRoot, pumpReply(d.n))
		return 1
	case "burst":
		var sends []domain.Send
		for i := 1; i <= 120; i++ {
			sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(`{"n":` + strconv.Itoa(i) + `}`)})
			if i%10 == 0 {
				for _, p := range []string{"p1", "p2"} {
					sends = append(sends, domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant(p)})
				}
			}
		}
		d.commit(t, pumpRoot, sends...)
		return len(sends)
	case "rows":
		for c := 0; c*50 < n; c++ {
			var sends []domain.Send
			for k := range min(50, n-c*50) {
				sends = append(sends, pumpReply(d.n*50+k))
			}
			d.commit(t, pumpRoot, sends...)
		}
		return min(n, 500)
	}
	t.Fatalf("no shape %q", shape)
	return 0
}

// outboxCount is the outbox rows of other sessions and the database's.
func (d *pumpDB) outboxCount(t *testing.T) (others, all int) {
	t.Helper()
	require.NoError(t, d.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE agent_id LIKE 'o-%'), count(*) FROM outbox_event`).Scan(&others, &all))
	return others, all
}

// pumpCandidates are the configurations of the pump's read compared
// (docs/read-write.md §4.6), each made on the test's database from the
// functions the store's schema built: "main" (stream_backlog without the
// pump's case: every session's read runs _stream_backlog_general);
// "(i)" (the pump's statement over outbox_pos_idx (agent_id, pos), its
// test of a row not yet delivered written as the general one's, so no
// partial index serves it and the delivered rows past after are read and
// filtered); "(ii)" (as built: the pump's statement over
// outbox_unpumped_agent_pos_idx); "(iii)" (the sweeper's statement with
// the session tested as a literal, over outbox_unpumped_pos_idx (pos), the
// session's rows found among every undelivered row by position).
var pumpCandidates = []string{"main", "(i)", "(ii)", "(iii)"}

// pumpFunctions is the definitions of the functions the candidates are
// made from, as the store's schema built them.
type pumpFunctions struct{ dispatcher, session, sweeper string }

func builtPumpFunctions(t *testing.T, pool *pgxpool.Pool) pumpFunctions {
	t.Helper()
	def := func(fn string) string {
		var s string
		require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&s))
		return s
	}
	// the sweeper's statement as it was before its loop (2026-11-13), which
	// candidate (iii) is made from
	f := pumpFunctions{dispatcher: def("stream_backlog"), session: def("_stream_backlog_session"), sweeper: originMainSweeper}
	require.Contains(t, f.dispatcher, pumpCase, "the pump's case")
	require.Contains(t, f.session, pumpLiteral, "the pump's statement")
	require.Contains(t, f.sweeper, sweepLiteral, "the sweeper's statement")
	return f
}

const (
	pumpCase     = "IF p_session <> '' AND NOT p_delivered THEN"
	pumpLiteral  = `WHERE o.agent_id = a.id AND o.pumped_at IS NULL AND o.for_whom <> '@none'`
	sweepLiteral = `WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'`
)

// usePumpCandidate puts c's functions on the database (the built ones put
// back first) and makes every connection plan again.
func usePumpCandidate(t *testing.T, pool *pgxpool.Pool, f pumpFunctions, c string) {
	t.Helper()
	defs := []string{f.dispatcher, f.session}
	switch c {
	case "main":
		i := strings.Index(f.dispatcher, pumpCase)
		j := strings.Index(f.dispatcher[i:], "END IF;")
		defs[0] = f.dispatcher[:i] + f.dispatcher[i+j+len("END IF;"):]
	case "(i)":
		defs[1] = strings.Replace(f.session, pumpLiteral,
			`WHERE o.agent_id = a.id AND (p_delivered OR o.pumped_at IS NULL) AND o.for_whom <> '@none'`, 1)
	case "(ii)":
	case "(iii)":
		s := strings.Replace(f.sweeper, "_stream_backlog_undelivered(", "_stream_backlog_session(", 1)
		defs[1] = strings.Replace(s, sweepLiteral, sweepLiteral+` AND a.session_id = p_session`, 1)
	default:
		t.Fatalf("no candidate %q", c)
	}
	ctx := context.Background()
	for _, d := range defs {
		_, err := pool.Exec(ctx, d)
		require.NoError(t, err)
	}
	pool.Reset()
}

// keptPlan is auto_explain's plans (ANALYZE, BUFFERS) of the statements
// holding each marker, made by one call of call on a connection that made
// warmup calls first (its kept plan); the call's own time by the wall
// clock beside.
func keptPlan(t *testing.T, pool *pgxpool.Pool, warmup int, call string, markers ...string) map[string]string {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	run := func() {
		rows, err := conn.Query(ctx, call)
		require.NoError(t, err)
		for rows.Next() {
		}
		require.NoError(t, rows.Err())
		rows.Close()
	}
	for range warmup {
		run()
	}
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	notices = nil
	run()
	out := map[string]string{}
	for _, m := range markers {
		var plans []string
		for _, n := range notices {
			if strings.Contains(n, m) {
				plans = append(plans, n)
			}
		}
		out[m] = strings.Join(plans, "\n----\n")
	}
	return out
}

// prevFacts is the backward search's reads in a read's plans (every
// _stream_prev statement it ran): the rows its scans read and the rows
// their filters removed, summed.
func prevFacts(plans string) string {
	if plans == "" {
		return "not run"
	}
	read, removed := 0, 0
	for _, p := range strings.Split(plans, "\n----\n") {
		for _, l := range strings.Split(p, "\n") {
			if strings.Contains(l, "on outbox_event") {
				if m := pgRowsRe.FindStringSubmatch(l); m != nil {
					r, _ := strconv.Atoi(m[1])
					k, _ := strconv.Atoi(m[2])
					read += r * k
				}
			}
			if m := pgRemovedRe.FindStringSubmatch(l); m != nil {
				r, _ := strconv.Atoi(m[1])
				removed += r
			}
		}
	}
	return fmt.Sprintf("%d read, %d removed", read, removed)
}

// timedReads is the median of runs means of reads calls of read, after
// warmup calls not timed.
func timedReads(t *testing.T, warmup, reads, runs int, read func() error) time.Duration {
	t.Helper()
	for range warmup {
		require.NoError(t, read())
	}
	var means []time.Duration
	for range runs {
		began := time.Now()
		for range reads {
			require.NoError(t, read())
		}
		means = append(means, time.Since(began)/time.Duration(reads))
	}
	return median(means)
}

type pumpCell struct {
	name      string
	positions int
	others    int // delivered rows of other sessions
	backlog   int // undelivered, deliverable rows of other sessions
	own       int // undelivered rows of the session itself (shape rows)
	shapes    []string
}

// TestMeasurePostgresPumpIndexCandidates is §4.6's table of the pump's
// read's candidates: the quiet shapes (none, one, burst) at 1,000 and
// 9,000 of the session's positions on 1,000, 9,000 and 90,000 delivered
// rows of other sessions; the outage shapes, 5,000 and 50,000 rows not yet
// delivered and deliverable across other sessions (the session's own shape
// one), and within the session itself. Each cell: the store's read
// (StreamBacklog through the store), the kept plan's page read of the
// outbox (its access path, the rows it read and removed by filter, the
// statement's buffers), and the backward search for the page's prev.
// ANALYZE is run after the seed.
func TestMeasurePostgresPumpIndexCandidates(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var cells []pumpCell
	for _, positions := range measureInts(t, "MEASURE_PUMP_POSITIONS", []int{1000, 9000}) {
		for _, others := range measureInts(t, "MEASURE_PUMP_OTHERS", []int{1000, 9000, 90000}) {
			cells = append(cells, pumpCell{name: "quiet", positions: positions, others: others, shapes: []string{"none", "one", "burst"}})
		}
	}
	for _, n := range measureInts(t, "MEASURE_PUMP_BACKLOG", []int{5000, 50000}) {
		cells = append(cells, pumpCell{name: "outage, other sessions", positions: 1000, others: 1000, backlog: n, shapes: []string{"one"}})
		cells = append(cells, pumpCell{name: "outage, the session", positions: 1000, others: 1000, own: n, shapes: []string{"rows"}})
	}
	var b strings.Builder
	b.WriteString("| Cell | Session positions | Other sessions' rows (delivered + undelivered) | Shape | Returned | Candidate | StreamBacklog (median of runs) | Page's read of the outbox | Rows read / removed by filter | Buffers | Prev search |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range cells {
		t.Run(fmt.Sprintf("%s/positions=%d/others=%d+%d/own=%d", c.name, c.positions, c.others, c.backlog, c.own), func(t *testing.T) {
			ctx := context.Background()
			d := newPumpDB(t, url, c.positions, false)
			d.others(t, c.others, false)
			if c.backlog > 0 {
				d.others(t, c.backlog, true)
			}
			fns := builtPumpFunctions(t, d.pool)
			for _, shape := range c.shapes {
				want := d.shape(t, shape, c.own)
				_, err := d.pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				q := domain.StreamQuery{Session: pumpSID, Limit: 500}
				built, err := d.s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, built, want, "the read of shape %s", shape)
				others, all := d.outboxCount(t)
				for _, cand := range pumpCandidates {
					usePumpCandidate(t, d.pool, fns, cand)
					got, err := d.s.StreamBacklog(ctx, q)
					require.NoError(t, err)
					require.Equal(t, built, got, "%s returns what the read as built returns", cand)
					mean := timedReads(t, warmup, reads, runs, func() error { _, err := d.s.StreamBacklog(ctx, q); return err })
					plans := keptPlan(t, d.pool, warmup, `SELECT * FROM stream_backlog('`+pumpSID+`', '', 0, false, NULL, 500)`,
						"WITH page AS MATERIALIZED", "ORDER BY o.pos DESC LIMIT 64")
					page := plans["WITH page AS MATERIALIZED"]
					scan, removed, buffers := pgPlanFacts(page)
					t.Logf("MEASURE pg pump %s positions=%d others=%d/%d shape=%s cand=%s mean=%s\n%s\n%s", c.name, c.positions, others, all, shape, cand, mean, page, plans["ORDER BY o.pos DESC LIMIT 64"])
					fmt.Fprintf(&b, "| %s | %d | %d + %d (%d in all) | %s | %d | %s | %s | %s | %s / %s | %s | %s |\n", c.name, c.positions, c.others, c.backlog, all, shape, want, cand, mean,
						pgAccessPath(page), strings.TrimPrefix(scan, "outbox node "), removed, buffers, prevFacts(plans["ORDER BY o.pos DESC LIMIT 64"]))
				}
				usePumpCandidate(t, d.pool, fns, "(ii)")
				if shape == "one" || shape == "burst" {
					d.deliver(t) // the next shape starts from a delivered history
				}
			}
		})
	}
	t.Logf("MEASURE pg pump candidates (median of %d runs of %d reads after %d; ANALYZEd):\n%s", runs, reads, warmup, b.String())
}

// TestMeasurePostgresHealRead is §4.6's figures for a tail's heal (on
// _stream_backlog_general when it was written; on _stream_backlog_stream
// since 2026-11-13, measured beside main by
// TestMeasurePostgresHealStatement): StreamBacklog with the
// session, the root's stream, the tail's cursor, Delivered and a page of
// usecase.TailHealPage (100) rows, from the start (cursor 0) and from the
// session's last delivered reply but one (a tail one row behind), on the
// session at 1,000 positions beside 1,000, 9,000 and 90,000 delivered rows
// of other sessions written after its history, with no statistics
// (autovacuum off on the tables the read reads, never analyzed, asserted)
// and after ANALYZE: the store's read and the kept plan's page read of the
// outbox, its rows read and removed, the statement's buffers.
func TestMeasurePostgresHealRead(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Other sessions' rows | Statistics | Cursor | Returned | StreamBacklog (median of runs) | Page's read of the outbox | Rows read / removed by filter | Buffers |\n|---|---|---|---|---|---|---|---|\n")
	for _, others := range measureInts(t, "MEASURE_PUMP_OTHERS", []int{1000, 9000, 90000}) {
		t.Run(fmt.Sprintf("others=%d", others), func(t *testing.T) {
			ctx := context.Background()
			d := newPumpDB(t, url, 1000, true)
			d.others(t, others, false)
			replies, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, Delivered: true})
			require.NoError(t, err)
			require.Greater(t, len(replies), 2)
			cursors := []struct {
				name  string
				after int64
			}{{"from the start", 0}, {"one row behind", replies[len(replies)-2].Pos}}
			for _, way := range []string{"none", "analyzed"} {
				if way == "analyzed" {
					_, err := d.pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				} else {
					var reltuples float64
					require.NoError(t, d.pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'outbox_event'`).Scan(&reltuples))
					require.Equal(t, float64(-1), reltuples, "no statistics")
				}
				for _, cur := range cursors {
					q := domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: cur.after, Delivered: true, Limit: 100}
					got, err := d.s.StreamBacklog(ctx, q)
					require.NoError(t, err)
					mean := timedReads(t, warmup, reads, runs, func() error { _, err := d.s.StreamBacklog(ctx, q); return err })
					call := fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '%s', %d, true, NULL, 100)`, pumpSID, pumpRoot, cur.after)
					page := keptPlan(t, d.pool, warmup, call, "WITH page AS MATERIALIZED")["WITH page AS MATERIALIZED"]
					scan, removed, buffers := pgPlanFacts(page)
					t.Logf("MEASURE pg heal others=%d stats=%s cursor=%s rows=%d mean=%s\n%s", others, way, cur.name, len(got), mean, page)
					fmt.Fprintf(&b, "| %d | %s | %s | %d | %s | %s | %s / %s | %s |\n", others, way, cur.name, len(got), mean, pgAccessPath(page), strings.TrimPrefix(scan, "outbox node "), removed, buffers)
				}
			}
		})
	}
	t.Logf("MEASURE pg heal read (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

// mainStreamBacklogDispatcher is stream_backlog as main had it on
// 2026-11-13 after pull request 128 (store/postgres/sql/002_procs.sql at
// 239c204a): the sweeper's case its own statement, every other read,
// the pump's among them, _stream_backlog_general.
const mainStreamBacklogDispatcher = `CREATE OR REPLACE FUNCTION stream_backlog(p_session text, p_stream text, p_after bigint, p_delivered boolean,
                                          p_older_than timestamptz, p_limit integer)
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz, prev bigint)
LANGUAGE plpgsql STABLE AS $$
BEGIN
    IF p_session = '' AND NOT p_delivered THEN
        RETURN QUERY SELECT * FROM _stream_backlog_undelivered(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit);
        RETURN;
    END IF;
    RETURN QUERY SELECT * FROM _stream_backlog_general(p_session, p_stream, p_after, p_delivered, p_older_than, p_limit);
END;
$$`

// mainStreamPrev is _stream_prev as main had it at 239c204a: its search
// written plainly, which the plan a connection keeps reads by a walk of
// the outbox's key.
const mainStreamPrev = `CREATE OR REPLACE FUNCTION _stream_prev(p_b binding, p_pos bigint)
RETURNS bigint LANGUAGE plpgsql STABLE AS $$
DECLARE
    v_best   bigint := 0;
    v_agent  agent;
    v_before bigint;
    v_row    record;
    v_rows   integer;
    -- a row's body matters to the binding test only when a stream binding
    -- of the session names types (a heard entry's kind); otherwise the
    -- search reads no body at all
    v_bodies boolean := EXISTS (SELECT 1 FROM binding b WHERE b.session_id = p_b.session_id AND b.target_stream <> ''
                                                        AND cardinality(b.types) > 0);
BEGIN
    FOR v_agent IN SELECT pa.* FROM agent pa
                    WHERE pa.session_id = p_b.session_id AND _binding_depth(p_b, pa) IS NOT NULL
                    ORDER BY pa.id LOOP
        v_before := p_pos;
        <<agent_rows>>
        LOOP
            v_rows := 0;
            FOR v_row IN SELECT o.pos, o.kind FROM outbox_event o
                          WHERE o.agent_id = v_agent.id AND o.pos < v_before AND o.pos > v_best AND o.for_whom <> '@none'
                          ORDER BY o.pos DESC LIMIT 64 LOOP
                v_rows := v_rows + 1;
                v_before := v_row.pos;
                -- _stream_binding_of written out, so plpgsql keeps its plan
                -- (a SQL function called from here is planned again each call);
                -- coordtest's StreamPrevWhereTwoBindingsShareAnActor fails this
                -- copy if it and the read's test disagree
                IF (SELECT b.id FROM binding b
                     WHERE b.session_id = v_agent.session_id AND b.target_stream <> ''
                       AND _binding_types(b, 'outbox', v_row.kind,
                                          CASE WHEN v_bodies THEN (SELECT r.payload FROM outbox_read r WHERE r.pos = v_row.pos) END)
                       AND _binding_depth(b, v_agent) IS NOT NULL
                     ORDER BY b.id LIMIT 1) = p_b.id THEN
                    v_best := v_row.pos;
                    EXIT agent_rows;
                END IF;
            END LOOP;
            EXIT agent_rows WHEN v_rows < 64;
        END LOOP;
    END LOOP;
    RETURN v_best;
END;
$$`

// TestMeasurePostgresCommitCost is a turn's reply's whole cost (§4.6): a
// claim, then the CommitStep of one reply to the outside, the pump's read
// (StreamBacklog with the session and its limit), the append of the read's
// row to the root's stream on the in-memory ephemeral store, and its
// MarkDelivered, each timed by the wall clock, MEASURE_COMMITS (default
// 200) turns after MEASURE_WARMUP (default 20), on the session at 1,000
// positions beside 1,000, 9,000 and 90,000 delivered rows of other
// sessions, ANALYZEd; the median of three runs' means, a fresh database a
// run. MEASURE_PG_PROC=main runs main's procedures (stream_backlog and
// _stream_prev, copied above) and main's indexes
// (outbox_unpumped_agent_pos_idx dropped) instead.
func TestMeasurePostgresCommitCost(t *testing.T) {
	commits := measureEnv(t, "MEASURE_COMMITS", 200)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	proc := strings.TrimSpace(os.Getenv("MEASURE_PG_PROC"))
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	cfg := arborruntime.DefaultConfig("measure")
	opts := domain.AppendOpts{MaxLen: cfg.OutboxMaxLen, TTL: cfg.StreamTTL}
	var b strings.Builder
	b.WriteString("| Procedure | Other sessions' rows | CommitStep | The pump's read | AppendStream | MarkDelivered | The turn's whole |\n|---|---|---|---|---|---|---|\n")
	for _, others := range measureInts(t, "MEASURE_PUMP_OTHERS", []int{1000, 9000, 90000}) {
		var cs, rs, as, ms, ws []time.Duration
		for run := 1; run <= runs; run++ {
			t.Run(fmt.Sprintf("others=%d/run=%d", others, run), func(t *testing.T) {
				ctx := context.Background()
				d := newPumpDB(t, url, 1000, false)
				d.others(t, others, false)
				if proc == "main" {
					for _, stmt := range []string{mainStreamBacklogDispatcher, mainStreamPrev, `DROP INDEX outbox_unpumped_agent_pos_idx`} {
						_, err := d.pool.Exec(ctx, stmt)
						require.NoError(t, err)
					}
				}
				_, err := d.pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				d.pool.Reset()
				eph := memory.NewEphemeralStore()
				var c, r, a, m time.Duration
				turn := func() (time.Duration, time.Duration, time.Duration, time.Duration) {
					d.n++
					d.at = d.at.Add(time.Millisecond)
					cl, ok, err := d.s.ClaimAgent(ctx, pumpRoot, "seed-node", 24*time.Hour, d.at)
					require.NoError(t, err)
					require.True(t, ok)
					st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"measured"}]`), Send: []domain.Send{pumpReply(d.n)},
						State: []byte(`{"n":` + strconv.Itoa(d.n) + `}`), Done: true}
					for _, msg := range cl.Due {
						st.Consumed = append(st.Consumed, msg.Seq)
					}
					t0 := time.Now()
					require.NoError(t, d.s.CommitStep(ctx, domain.StepCommit{AgentID: pumpRoot, Epoch: cl.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, d.at))
					t1 := time.Now()
					rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Limit: 500})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					t2 := time.Now()
					id := domain.StreamEntryID(rows[0].Pos)
					_, err = eph.AppendStream(ctx, domain.OutboxStreamKey(rows[0].SessionID, rows[0].Stream), &id, domain.StreamFields(rows[0]), opts, d.at)
					require.NoError(t, err)
					t3 := time.Now()
					require.NoError(t, d.s.MarkDelivered(ctx, rows[0].Binding, rows[0].Pos, d.at))
					t4 := time.Now()
					return t1.Sub(t0), t2.Sub(t1), t3.Sub(t2), t4.Sub(t3)
				}
				for range warmup {
					turn()
				}
				for range commits {
					ci, ri, ai, mi := turn()
					c, r, a, m = c+ci, r+ri, a+ai, m+mi
				}
				n := time.Duration(commits)
				cs, rs, as, ms, ws = append(cs, c/n), append(rs, r/n), append(as, a/n), append(ms, m/n), append(ws, (c+r+a+m)/n)
				t.Logf("MEASURE pg commit cost proc=%q others=%d run=%d commit=%s read=%s append=%s mark=%s", proc, others, run, c/n, r/n, a/n, m/n)
			})
		}
		name := "as built"
		if proc == "main" {
			name = "main"
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s |\n", name, others, median(cs), median(rs), median(as), median(ms), median(ws))
	}
	t.Logf("MEASURE pg commit cost (proc %q; median of %d runs of %d turns after %d):\n%s", proc, runs, commits, warmup, b.String())
}

// TestMeasurePostgresPumpIndexWrites is the write side of the pump's
// index (§4.6), as TestMeasurePostgresOutboxWrites: the sweeper's clean
// shape at 9,000 positions, then MEASURE_COMMITS (default 200) commits of
// one reply and MEASURE_BURSTS (default 20) bursts of 144 rows by one
// exposed root, each row marked delivered after, each call timed; main's
// indexes of undelivered rows (outbox_unpumped_idx and
// outbox_unpumped_pos_idx) and as built (outbox_unpumped_agent_pos_idx
// beside them); the median of three runs' means, a fresh database a run.
// outbox_unpumped_idx is made by the test in both since the schema stopped
// building it (2026-11-13).
func TestMeasurePostgresPumpIndexWrites(t *testing.T) {
	commits := measureEnv(t, "MEASURE_COMMITS", 200)
	bursts := measureEnv(t, "MEASURE_BURSTS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |\n|---|---|---|---|---|\n")
	for _, set := range []struct{ name, ddl string }{
		{"main: outbox_unpumped_idx and outbox_unpumped_pos_idx", `DROP INDEX outbox_unpumped_agent_pos_idx; ` + pgCreatedIndex},
		{"as built: and outbox_unpumped_agent_pos_idx", pgCreatedIndex},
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
				t.Logf("MEASURE pg pump index writes %q run=%d one=%s mark=%s burst=%s burst_mark=%s", set.name, run, o, om, bu, bm)
			})
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", set.name, median(one), median(oneMark), median(burst), median(burstMark))
	}
	t.Logf("MEASURE pg pump index writes (median of %d runs: %d one-reply commits, %d bursts):\n%s", runs, commits, bursts, b.String())
}

// TestMeasurePostgresPumpPlanKeptIntoAnOutage is the case a connection's
// kept plan meets when the data under it changes: each candidate's
// statement, made as a function of its own name on one database (the
// session at 1,000 positions, 9,000 delivered rows of other sessions,
// ANALYZEd, the session's last reply not yet delivered), is called
// MEASURE_WARMUP times on a connection of its own, so that connection
// keeps its plan; then MEASURE_PUMP_BACKLOG (default 50,000) rows not yet
// delivered are written to other sessions, with autovacuum off on the
// outbox so no ANALYZE replans it, and each connection reads again: the
// mean of MEASURE_READS calls of the statement through that connection,
// and auto_explain's plan of one more.
func TestMeasurePostgresPumpPlanKeptIntoAnOutage(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	backlog := measureEnv(t, "MEASURE_PUMP_BACKLOG", 50000)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	d := newPumpDB(t, url, 1000, false)
	_, err = d.pool.Exec(ctx, `ALTER TABLE outbox_event SET (autovacuum_enabled = false)`)
	require.NoError(t, err)
	d.others(t, 9000, false)
	d.shape(t, "one", 0)
	_, err = d.pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	fns := builtPumpFunctions(t, d.pool)
	general := func() string {
		var s string
		require.NoError(t, d.pool.QueryRow(ctx, `SELECT pg_get_functiondef('_stream_backlog_general'::regproc)`).Scan(&s))
		return s
	}()
	defs := map[string]string{
		"main":  strings.Replace(general, "_stream_backlog_general(", "_pump_cand_main(", 1),
		"(i)":   strings.Replace(strings.Replace(fns.session, "_stream_backlog_session(", "_pump_cand_i(", 1), pumpLiteral, `WHERE o.agent_id = a.id AND (p_delivered OR o.pumped_at IS NULL) AND o.for_whom <> '@none'`, 1),
		"(ii)":  strings.Replace(fns.session, "_stream_backlog_session(", "_pump_cand_ii(", 1),
		"(iii)": strings.Replace(strings.Replace(fns.sweeper, "_stream_backlog_undelivered(", "_pump_cand_iii(", 1), sweepLiteral, sweepLiteral+` AND a.session_id = p_session`, 1),
	}
	fnName := map[string]string{"main": "_pump_cand_main", "(i)": "_pump_cand_i", "(ii)": "_pump_cand_ii", "(iii)": "_pump_cand_iii"}
	for _, c := range pumpCandidates {
		_, err := d.pool.Exec(ctx, defs[c])
		require.NoError(t, err)
	}
	type held struct {
		conn    *pgx.Conn
		notices *[]string
	}
	conns := map[string]held{}
	call := func(c string) string {
		return `SELECT * FROM ` + fnName[c] + `('` + pumpSID + `', '', 0, false, NULL, 500)`
	}
	run := func(h held, q string) int {
		rows, err := h.conn.Query(ctx, q)
		require.NoError(t, err)
		n := 0
		for rows.Next() {
			n++
		}
		require.NoError(t, rows.Err())
		rows.Close()
		return n
	}
	for _, c := range pumpCandidates {
		var notices []string
		cfg := d.pool.Config().ConnConfig.Copy()
		cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
		conn, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close(ctx) })
		h := held{conn: conn, notices: &notices}
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_analyze = on`, `SET auto_explain.log_buffers = on`,
			`SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`, `SET auto_explain.log_min_duration = -1`} {
			_, err := conn.Exec(ctx, set)
			require.NoError(t, err)
		}
		for range warmup {
			require.Equal(t, 1, run(h, call(c)), "%s: the session's one row", c)
		}
		conns[c] = h
	}
	d.others(t, backlog, true)
	var b strings.Builder
	b.WriteString("| Candidate | The statement through its warm connection (mean) | Page's read of the outbox | Rows read / removed by filter | Buffers |\n|---|---|---|---|---|\n")
	for _, c := range pumpCandidates {
		h := conns[c]
		began := time.Now()
		for range reads {
			require.Equal(t, 1, run(h, call(c)), "%s: the session's one row", c)
		}
		mean := time.Since(began) / time.Duration(reads)
		_, err := h.conn.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
		require.NoError(t, err)
		*h.notices = nil
		run(h, call(c))
		var page string
		for _, n := range *h.notices {
			if strings.Contains(n, "WITH page AS MATERIALIZED") {
				page = n
			}
		}
		scan, removed, buffers := pgPlanFacts(page)
		t.Logf("MEASURE pg pump plan kept into an outage cand=%s mean=%s\n%s", c, mean, page)
		fmt.Fprintf(&b, "| %s | %s | %s | %s / %s | %s |\n", c, mean, pgAccessPath(page), strings.TrimPrefix(scan, "outbox node "), removed, buffers)
	}
	t.Logf("MEASURE pg pump plan kept into an outage (%d rows not yet delivered written after %d warm calls; %d reads):\n%s", backlog, warmup, reads, b.String())
}

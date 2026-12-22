//go:build measure

package load_test

import (
	"context"
	"fmt"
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

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The outbox reads with distinct message bodies, each reply its own
// ledger_blob row, on a connection whose plans were kept while the
// database was young (few blobs) and that is then used as the session and
// the database grow. Reproduce it with:
//
//	go test -tags measure -run '^TestMeasurePostgresBlobJoin$' -count=1 -v -timeout 240m ./tests/load/
//
// MEASURE_BLOB_KEPT (default none,few,1000) is the statistics state the
// held connection plans in: "none" (autovacuum off on every table, never
// analyzed), "few" (ANALYZE run in the young database, which holds a few
// blobs), "1000" (other sessions' delivered replies written until
// ledger_blob holds 1,000 rows, then ANALYZE, as an autoanalyze would).
// MEASURE_BLOB_POSITIONS (default 100,1000,9000) is the pump session's
// positions after its growth, MEASURE_BLOB_TOTALS (default
// 1000,10000,100000) the ledger_blob rows in all at which each cell is
// read. Every table has autovacuum off from before the first row.
//
// Each (kept, positions) is one database: the pump's session p-s0 (an
// exposed root and a peer, nine positions a turn, a reply every turn, the
// replies distinct, the steps' entries one shared blob) with two turns
// delivered and its third reply not; the young state's ANALYZE, if any;
// then a store on a pool of one connection (lifetime and idle time 24 h, so
// the pool never replaces it; its backend pid checked at the end) makes
// MEASURE_BLOB_WARMUP (default 20) of each read and of the whole turn, so
// its plans are kept from the young database. Then, through another pool,
// the session grows to its positions and other sessions' delivered
// replies (100 sessions, 50 a commit, each body distinct) are written until
// ledger_blob holds each total; at each, the session's last reply is left
// undelivered and the held connection reads:
//
//   - the pump's read after a commit, StreamBacklog{Session, Limit: 500}
//     (runtime/pump.go, pump);
//   - a fresh connection's same read (a pool of its own, MEASURE_BLOB_WARMUP
//     calls, then timed), planned in the grown database;
//   - the heal's read, StreamBacklog{Session, Stream: root, After, Delivered,
//     Limit: 100} (usecase/tail.go, healPage), one row behind and 100 rows
//     behind;
//   - a whole turn of one reply as a node makes it: ClaimAgent, CommitStep,
//     the pump's read, MarkDelivered, on the held connection;
//   - in the cell of 9,000 positions at the largest total only: a
//     follower's ledger read at the tip and one turn behind (SessionSnapshot
//     as ReadLedger asks it), OutsideSince one row behind, the actor ledger
//     back from its head (a page of 50), Activity's snapshot of the session's
//     steps; then a VACUUM of outbox_event and an ANALYZE, each followed by
//     the held connection's pump read again.
//
// A read's time: one call, alone if it took over 5 s, the median of three
// more if it took over 0.5 s; otherwise the median of three runs of the mean of 30 calls after 3.
// A turn's time: the median of MEASURE_BLOB_TURNS (default 20) turns, 3
// when a turn's read took over 0.5 s. Each read's plans are auto_explain's
// (ANALYZE, BUFFERS, nested statements) of one more call on the same
// connection; from them, every read of ledger_blob: its statement and CTE,
// its access path, rows × loops, and the join above it with the rows its
// join filter removed. It asserts nothing about the values.
func TestMeasurePostgresBlobJoin(t *testing.T) {
	kepts := strings.Split(envOr("MEASURE_BLOB_KEPT", "none,few,1000"), ",")
	positions := measureInts(t, "MEASURE_BLOB_POSITIONS", []int{100, 1000, 9000})
	totals := measureInts(t, "MEASURE_BLOB_TOTALS", []int{1000, 10000, 100000})
	warmup := measureEnv(t, "MEASURE_BLOB_WARMUP", 20)
	turns := measureEnv(t, "MEASURE_BLOB_TURNS", 20)
	pumpOnly = envOr("MEASURE_BLOB_PUMP_ONLY", "") != ""
	skipHeal = envOr("MEASURE_BLOB_SKIP_HEAL", "") != ""
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var pump, heal, turn, extra strings.Builder
	pump.WriteString("| Kept | Session positions | Blobs (target / in all) | Pump's read, held | Its ledger_blob reads | Fresh connection | Its ledger_blob reads |\n|---|---|---|---|---|---|---|\n")
	heal.WriteString("| Kept | Session positions | Blobs (target / in all) | Cursor | Heal's read, held (rows) | Its ledger_blob reads |\n|---|---|---|---|---|---|\n")
	turn.WriteString("| Kept | Session positions | Blobs (target / in all) | Claim | CommitStep | Pump's read | MarkDelivered | Whole turn | Commit's ledger_blob reads |\n|---|---|---|---|---|---|---|---|---|\n")
	extra.WriteString("| Kept | Read | Time | Rows | Its ledger_blob reads |\n|---|---|---|---|---|\n")
	sort.Ints(totals)
	for _, kept := range kepts {
		for _, pos := range positions {
			t.Run(fmt.Sprintf("kept=%s/positions=%d", kept, pos), func(t *testing.T) {
				blobJoinDB(t, url, kept, pos, totals, warmup, turns, pos == positions[len(positions)-1], &pump, &heal, &turn, &extra)
			})
		}
	}
	t.Logf("MEASURE pg blob join, the pump's read:\n%s", pump.String())
	t.Logf("MEASURE pg blob join, the heal's read:\n%s", heal.String())
	t.Logf("MEASURE pg blob join, a whole turn:\n%s", turn.String())
	t.Logf("MEASURE pg blob join, the other reads and the invalidation (9,000 positions, the largest total):\n%s", extra.String())
}

// pumpOnly (MEASURE_BLOB_PUMP_ONLY set) leaves out the heal's reads and
// the other reads: the pump's read and the whole turn alone.
var pumpOnly bool

// skipHeal (MEASURE_BLOB_SKIP_HEAL set) leaves out the heal's reads alone.
var skipHeal bool

// heldStore is a store on a pool of one connection with auto_explain
// loaded and off, its notices collected.
type heldStore struct {
	pool    *pgxpool.Pool
	s       *postgres.CoordinationStore
	mu      sync.Mutex
	notices []string
}

func newHeldStore(t *testing.T, base *pgxpool.Pool) *heldStore {
	t.Helper()
	ctx := context.Background()
	h := &heldStore{}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 24*time.Hour, 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.notices = append(h.notices, n.Message)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
			if _, err := c.Exec(ctx, set); err != nil {
				return err
			}
		}
		return nil
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	h.pool = p
	h.s, err = postgres.NewCoordinationStore(ctx, p)
	require.NoError(t, err)
	return h
}

func (h *heldStore) pid(t *testing.T) int {
	t.Helper()
	var pid int
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid))
	return pid
}

// explain is auto_explain's plans of every statement call ran.
func (h *heldStore) explain(t *testing.T, call func()) []string {
	t.Helper()
	ctx := context.Background()
	_, err := h.pool.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
	require.NoError(t, err)
	h.mu.Lock()
	h.notices = nil
	h.mu.Unlock()
	call()
	_, err = h.pool.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
	require.NoError(t, err)
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, n := range h.notices {
		if strings.Contains(n, "plan:") && !strings.Contains(n, "auto_explain.log_min_duration") {
			out = append(out, n)
		}
	}
	return out
}

// blobRead is one call's time as the doc's tests take it.
func blobRead(t *testing.T, read func() error) time.Duration {
	t.Helper()
	one := time.Now()
	require.NoError(t, read())
	if d := time.Since(one); d > 5*time.Second {
		return d // one call: a read this slow is not repeated
	} else if d > 500*time.Millisecond {
		var ds []time.Duration
		for range 3 {
			began := time.Now()
			require.NoError(t, read())
			ds = append(ds, time.Since(began))
		}
		return median(ds)
	}
	return timedReads(t, 3, 30, 3, read)
}

var (
	blobNodeRe     = regexp.MustCompile(`^(\s*)(?:->\s+)?(.*? on ledger_blob \w+)\s+\(cost=[^)]*\)\s+\((?:actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=([0-9]+)|never executed)\)`)
	planNodeRe     = regexp.MustCompile(`^(\s*)(?:->\s+)?(.+?)\s+\(cost=`)
	joinRemovedRe  = regexp.MustCompile(`Rows Removed by Join Filter: ([0-9]+)`)
	cteRe          = regexp.MustCompile(`^(\s*)(CTE \w+|SubPlan \d+|InitPlan \d+)`)
	durationRe     = regexp.MustCompile(`duration: ([0-9.]+) ms`)
	blobStatements = []struct{ marker, name string }{
		{"FROM unnest(v_bid", "the sweeper's last statement"},
		{"WITH page AS MATERIALIZED", "page statement"},
		{"ORDER BY o.pos DESC LIMIT 64", "_stream_prev's chunk"},
		{"FROM _stream_backlog_undelivered_chunk(", "the sweeper's chunk match"},
		{"_binding_types(b, 'outbox', v_row.kind", "_stream_prev's binding test"},
		{"WITH e AS (", "_deliver"},
		{"FROM v_conversation_flow v", "ledgerSince"},
		{"FROM turn_step_read t JOIN agent a", "the steps' read"},
		{"FROM actor_ledger l", "the actor ledger"},
		{"'emitted'::text AS entry", "outside_since"},
	}
)

// statementName is the statement a plan is of.
func statementName(plan string) string {
	for _, s := range blobStatements {
		if strings.Contains(plan, s.marker) {
			return s.name
		}
	}
	if i := strings.Index(plan, "Query Text:"); i >= 0 {
		q := strings.Join(strings.Fields(plan[i+len("Query Text:"):]), " ")
		return q[:min(len(q), 50)]
	}
	return "?"
}

// blobReads is every read of ledger_blob in plans: the statement and CTE,
// the node, its rows × loops, the join above it and the rows that join's
// filter removed; summed over equal keys.
func blobReads(plans []string) string {
	type agg struct {
		rows, loops, removed, n int
		never                   bool
	}
	got := map[string]*agg{}
	var order []string
	for _, p := range plans {
		stmt := statementName(p)
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			m := blobNodeRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			indent := len(m[1])
			ctx := "main"
			for j := i - 1; j >= 0; j-- {
				if c := cteRe.FindStringSubmatch(lines[j]); c != nil && len(c[1]) < indent {
					ctx = c[2]
					break
				}
			}
			parent, removed := "top", 0
			for j := i - 1; j >= 0; j-- {
				pm := planNodeRe.FindStringSubmatch(lines[j])
				if pm == nil || len(pm[1]) >= indent {
					continue
				}
				parent = pm[2]
				for _, d := range lines[j+1 : i] {
					if planNodeRe.MatchString(d) {
						break
					}
					if r := joinRemovedRe.FindStringSubmatch(d); r != nil {
						removed, _ = strconv.Atoi(r[1])
					}
				}
				break
			}
			key := fmt.Sprintf("%s/%s: %s under %s", stmt, ctx, m[2], parent)
			a, ok := got[key]
			if !ok {
				a = &agg{}
				got[key] = a
				order = append(order, key)
			}
			a.n++
			if m[3] == "" {
				a.never = true
				continue
			}
			r, _ := strconv.Atoi(m[3])
			k, _ := strconv.Atoi(m[4])
			a.rows += r * k
			a.loops += k
			a.removed += removed
		}
	}
	if len(order) == 0 {
		return "no read of ledger_blob"
	}
	var out []string
	for _, k := range order {
		a := got[k]
		s := fmt.Sprintf("%s: %d rows over %d loops", k, a.rows, a.loops)
		if a.removed > 0 {
			s += fmt.Sprintf(", %d removed by the join filter", a.removed)
		}
		if a.loops == 0 && a.never {
			s = k + ": never executed"
		}
		if a.n > 1 {
			s += fmt.Sprintf(" (%d nodes)", a.n)
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

// statementTimes is each plan's statement and its duration.
func statementTimes(plans []string) string {
	var out []string
	for _, p := range plans {
		m := durationRe.FindStringSubmatch(p)
		if m == nil {
			continue
		}
		name := statementName(p)
		if f, _ := strconv.ParseFloat(m[1], 64); f < 1 && !strings.Contains(name, " ") {
			continue
		}
		if f, _ := strconv.ParseFloat(m[1], 64); f < 1 && strings.HasPrefix(name, "SELECT") {
			continue
		}
		out = append(out, name+" "+m[1]+" ms")
	}
	return strings.Join(out, "; ")
}

// statsState is the statistics state of the tables the reads read.
func statsState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT c.relname, c.reltuples::bigint, c.relpages,
		       coalesce(s.analyze_count + s.autoanalyze_count, 0), coalesce(s.vacuum_count + s.autovacuum_count, 0),
		       (SELECT count(*) FROM pg_stats p WHERE p.tablename = c.relname AND p.schemaname = current_schema())
		  FROM pg_class c LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid
		 WHERE c.relname IN ('ledger_blob', 'outbox_event', 'agent', 'session', 'binding', 'turn_step') AND c.relnamespace = current_schema()::regnamespace
		 ORDER BY c.relname`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		var tuples int64
		var pages, analyzes, vacuums, stats int
		require.NoError(t, rows.Scan(&name, &tuples, &pages, &analyzes, &vacuums, &stats))
		out = append(out, fmt.Sprintf("%s reltuples=%d relpages=%d analyzed=%d vacuumed=%d pg_stats=%d", name, tuples, pages, analyzes, vacuums, stats))
	}
	require.NoError(t, rows.Err())
	return strings.Join(out, "; ")
}

// autovacuumOffEverywhere turns autovacuum off on every table of the
// database (and its toast), and asserts it.
func autovacuumOffEverywhere(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `DO $$ DECLARE r record; BEGIN
		FOR r IN SELECT relname FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace LOOP
			EXECUTE format('ALTER TABLE %I SET (autovacuum_enabled = false, toast.autovacuum_enabled = false)', r.relname);
		END LOOP; END $$`)
	require.NoError(t, err)
	var on int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace
		AND NOT coalesce(reloptions @> ARRAY['autovacuum_enabled=false'], false)`).Scan(&on))
	require.Zero(t, on, "autovacuum off on every table")
}

func blobCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM ledger_blob`).Scan(&n))
	return n
}

// growTurns is turns more turns of the pump's session, each reply
// delivered, as newPumpDB writes them.
func (d *pumpDB) growTurns(t *testing.T, from, to int) {
	t.Helper()
	for turn := from; turn <= to; turn++ {
		for _, a := range []struct{ id, other string }{{pumpRoot, pumpPeer}, {pumpPeer, pumpRoot}} {
			sends := []domain.Send{
				{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
			}
			if a.id == pumpRoot {
				sends = append(sends, pumpReply(1_000_000+turn))
			}
			d.commit(t, a.id, sends...)
			if a.id == pumpRoot {
				d.deliver(t)
			}
		}
	}
	d.commit(t, pumpPeer)
}

// othersTo writes other sessions' delivered replies until ledger_blob holds
// at least total rows.
func (d *pumpDB) othersTo(t *testing.T, total int) {
	t.Helper()
	if n := blobCount(t, d.pool); n < total {
		d.others(t, (total-n+49)/50*50, false)
	}
}

func blobJoinDB(t *testing.T, url, kept string, positions int, totals []int, warmup, turns int, extras bool, pump, heal, turnB, extra *strings.Builder) {
	ctx := context.Background()
	pool := integtest.NewPool(t, url)
	autovacuumOffEverywhere(t, pool)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	d := &pumpDB{pool: pool, s: s, at: coordtest.T0()}
	newPumpSession(t, d, 18) // two turns, delivered
	switch kept {
	case "none":
	case "few":
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	case "1000":
		d.othersTo(t, 1000)
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	default:
		t.Fatalf("no kept state %q", kept)
	}
	d.shape(t, "one", 0)
	young := statsState(t, pool)
	youngBlobs := blobCount(t, pool)
	t.Logf("MEASURE pg blob join kept=%s young: %d blobs; %s", kept, youngBlobs, young)
	if kept == "none" {
		var analyzed int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_class c WHERE c.relkind = 'r' AND c.relnamespace = current_schema()::regnamespace AND c.reltuples >= 0`).Scan(&analyzed))
		require.Zero(t, analyzed, "no table has statistics")
	}

	h := newHeldStore(t, pool)
	pid := h.pid(t)
	pumpQ := domain.StreamQuery{Session: pumpSID, Limit: 500}
	replies := func() []domain.StreamEntry {
		rs, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, Delivered: true})
		require.NoError(t, err)
		return rs
	}
	healQ := func(back int) domain.StreamQuery {
		rs := replies()
		back = min(back, len(rs)-1)
		return domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: rs[len(rs)-1-back].Pos, Delivered: true, Limit: 100}
	}
	snapshotQ := func(behind int64) domain.SnapshotQuery {
		snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{pumpSID}})
		require.NoError(t, err)
		return domain.SnapshotQuery{SessionIDs: []string{pumpSID}, Ledger: true, AfterPos: snap.Head - behind, Limit: 200, Steps: true}
	}
	activityQ := domain.SnapshotQuery{SessionIDs: []string{pumpSID}, Steps: true, StepsCommittedSince: coordtest.T0().Add(-time.Minute), StepLimit: 10_000,
		EventKinds: []string{domain.LedgerEventPark, domain.LedgerEventTurnCrashed}}
	// each read's arguments are taken before it is timed (through the seed's
	// pool, whose own connections keep plans of their own)
	type otherRead struct {
		name string
		args func()
		read func() (int, error)
	}
	var tipQ, behindQ domain.SnapshotQuery
	var outsideAfter int64
	otherReads := []otherRead{
		{"a follower's ledger read at the tip", func() { tipQ = snapshotQ(0) }, func() (int, error) {
			snap, err := domain.SessionSnapshotOf(ctx, h.s, tipQ)
			return len(snap.Entries), err
		}},
		{"a follower's ledger read one turn behind", func() { behindQ = snapshotQ(9) }, func() (int, error) {
			snap, err := domain.SessionSnapshotOf(ctx, h.s, behindQ)
			return len(snap.Entries), err
		}},
		{"OutsideSince one row behind", func() { rs := replies(); outsideAfter = rs[len(rs)-2].Pos }, func() (int, error) {
			out, err := h.s.OutsideSince(ctx, pumpSID, outsideAfter, 0)
			return len(out), err
		}},
		{"the actor ledger back from its head, a page of 50", func() {}, func() (int, error) {
			out, err := h.s.ActorLedger(ctx, pumpSID, pumpRoot, 0, 50, true)
			return len(out), err
		}},
		{"Activity's snapshot of the session's steps", func() {}, func() (int, error) {
			snap, err := domain.SessionSnapshotOf(ctx, h.s, activityQ)
			return len(snap.Steps), err
		}},
	}

	// the held connection's plans, kept from the young database
	oneTurn := func() (claim, commit, read, mark time.Duration) {
		d.n++
		d.at = d.at.Add(time.Millisecond)
		t0 := time.Now()
		cl, ok, err := h.s.ClaimAgent(ctx, pumpRoot, "seed-node", 24*time.Hour, d.at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`), Send: []domain.Send{pumpReply(2_000_000 + d.n)},
			State: []byte(`{}`), Done: true}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		t1 := time.Now()
		require.NoError(t, h.s.CommitStep(ctx, domain.StepCommit{AgentID: pumpRoot, Epoch: cl.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, d.at))
		t2 := time.Now()
		rows, err := h.s.StreamBacklog(ctx, pumpQ)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		t3 := time.Now()
		require.NoError(t, h.s.MarkDelivered(ctx, rows[0].Binding, rows[0].Pos, d.at))
		return t1.Sub(t0), t2.Sub(t1), t3.Sub(t2), time.Since(t3)
	}
	for range warmup {
		got, err := h.s.StreamBacklog(ctx, pumpQ)
		require.NoError(t, err)
		require.Len(t, got, 1)
		for _, back := range []int{1, 2} {
			_, err := h.s.StreamBacklog(ctx, healQ(back))
			require.NoError(t, err)
		}
		for _, r := range otherReads {
			r.args()
			_, err := r.read()
			require.NoError(t, err)
		}
	}
	d.deliver(t)
	for range warmup {
		oneTurn()
	}

	// the growth, through the seed's pool
	d.growTurns(t, 4, positions/9)
	for _, total := range totals {
		d.othersTo(t, total)
		d.shape(t, "one", 0)
		blobs := blobCount(t, pool)
		state := statsState(t, pool)
		var own int
		require.NoError(t, pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1)
			+ (SELECT count(*) FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = $1)
			+ (SELECT count(*) FROM message m WHERE m.session_id = $1) + (SELECT count(*) FROM ledger_event e WHERE e.session_id = $1)`, pumpSID).Scan(&own))
		cell := fmt.Sprintf("%s | %d (%d rows) | %d / %d", kept, positions, own, total, blobs)
		t.Logf("MEASURE pg blob join cell %s: %s", cell, state)

		read := func() error {
			got, err := h.s.StreamBacklog(ctx, pumpQ)
			if err == nil && len(got) != 1 {
				err = fmt.Errorf("the pump's read returned %d rows", len(got))
			}
			return err
		}
		held := blobRead(t, read)
		plans := h.explain(t, func() { require.NoError(t, read()) })
		fresh := newHeldStore(t, pool)
		freshRead := func() error { _, err := fresh.s.StreamBacklog(ctx, pumpQ); return err }
		for range warmup {
			require.NoError(t, freshRead())
		}
		freshTime := blobRead(t, freshRead)
		freshPlans := fresh.explain(t, func() { require.NoError(t, freshRead()) })
		fresh.pool.Close()
		t.Logf("MEASURE pg blob join pump %s: held %s (%s), fresh %s (%s)\nheld plans:\n%s\nfresh plans:\n%s", cell, held, statementTimes(plans), freshTime,
			statementTimes(freshPlans), strings.Join(plans, "\n----\n"), strings.Join(freshPlans, "\n----\n"))
		fmt.Fprintf(pump, "| %s | %s | %s | %s | %s |\n", cell, held, blobReads(plans), freshTime, blobReads(freshPlans))

		for _, c := range []struct {
			name string
			back int
		}{{"one row behind", 1}, {"100 rows behind", 100}} {
			if pumpOnly || skipHeal {
				break
			}
			q := healQ(c.back)
			var n int
			r := func() error { got, err := h.s.StreamBacklog(ctx, q); n = len(got); return err }
			ht := blobRead(t, r)
			hp := h.explain(t, func() { require.NoError(t, r()) })
			t.Logf("MEASURE pg blob join heal %s %s: %s rows=%d (%s)\n%s", cell, c.name, ht, n, statementTimes(hp), strings.Join(hp, "\n----\n"))
			fmt.Fprintf(heal, "| %s | %s | %s (%d) | %s |\n", cell, c.name, ht, n, blobReads(hp))
		}

		d.deliver(t)
		var cs, ms, rs, ks, ws []time.Duration
		n := turns
		for i := 0; i < n; i++ {
			c, m, r, k := oneTurn()
			if i == 0 && r > 500*time.Millisecond {
				n = 3
			}
			cs, ms, rs, ks, ws = append(cs, c), append(ms, m), append(rs, r), append(ks, k), append(ws, c+m+r+k)
		}
		var tp []string
		tp = h.explain(t, func() { oneTurn() })
		var commitPlans []string
		for _, p := range tp {
			if !strings.Contains(p, "WITH page AS MATERIALIZED") && !strings.Contains(p, "ORDER BY o.pos DESC LIMIT 64") {
				commitPlans = append(commitPlans, p)
			}
		}
		t.Logf("MEASURE pg blob join turn %s: claim %s commit %s read %s mark %s whole %s (%s)", cell, median(cs), median(ms), median(rs), median(ks), median(ws), statementTimes(tp))
		fmt.Fprintf(turnB, "| %s | %s | %s | %s | %s | %s | %s |\n", cell, median(cs), median(ms), median(rs), median(ks), median(ws), blobReads(commitPlans))

		if extras && !pumpOnly && total == totals[len(totals)-1] {
			d.shape(t, "one", 0)
			for _, r := range otherReads {
				r.args()
				var rows int
				rd := func() error { var err error; rows, err = r.read(); return err }
				tm := blobRead(t, rd)
				pl := h.explain(t, func() { require.NoError(t, rd()) })
				t.Logf("MEASURE pg blob join other %s %s: %s rows=%d (%s)\n%s", cell, r.name, tm, rows, statementTimes(pl), strings.Join(pl, "\n----\n"))
				fmt.Fprintf(extra, "| %s | %s | %s | %d | %s |\n", kept, r.name, tm, rows, blobReads(pl))
			}
			for _, inval := range []string{`VACUUM outbox_event`, `ANALYZE`} {
				_, err := pool.Exec(ctx, inval)
				require.NoError(t, err)
				tm := blobRead(t, read)
				pl := h.explain(t, func() { require.NoError(t, read()) })
				t.Logf("MEASURE pg blob join after %s %s: %s (%s); %s\n%s", inval, cell, tm, statementTimes(pl), statsState(t, pool), strings.Join(pl, "\n----\n"))
				fmt.Fprintf(extra, "| %s | the pump's read on the held connection after %s by another connection | %s | 1 | %s |\n", kept, inval, tm, blobReads(pl))
			}
		}
	}
	require.Equal(t, pid, h.pid(t), "the held connection is the one that planned in the young database")
}

// TestMeasurePostgresSweeperLoopStatements is where the sweeper's read as
// built spends its time in the few-blobs-kept shape of
// TestMeasurePostgresSweeperLoop (the quiet shape with one body, ANALYZE
// run there, 12 sweeps on a held connection, then the outage with every
// body distinct): with and without the VACUUM of agent mid-seed, at
// MEASURE_UNDELIVERED (default 5000,50000) rows not yet delivered; the
// read's time as blobRead takes it, then auto_explain's plan of every
// statement of one more call on the held connection, each with its
// duration and its reads of ledger_blob. It asserts nothing about the
// values.
//
//	go test -tags measure -run '^TestMeasurePostgresSweeperLoopStatements$' -count=1 -v -timeout 120m ./tests/load/
func TestMeasurePostgresSweeperLoopStatements(t *testing.T) {
	sizes := measureInts(t, "MEASURE_UNDELIVERED", []int{5000, 50000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Undelivered | VACUUM agent mid-seed | The read, held | Statement | Duration | Its ledger_blob reads |\n|---|---|---|---|---|---|\n")
	for _, size := range sizes {
		for _, vac := range []bool{false, true} {
			t.Run(fmt.Sprintf("undelivered=%d/vacuum=%v", size, vac), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				autovacuumOffEverywhere(t, pool)
				seed, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				w := &loopWriter{t: t, s: seed}
				for i := range 120 {
					w.chatty(fmt.Sprintf("other-%d", i), 8, 0)
					if vac && i+1 == 91 {
						_, err := pool.Exec(ctx, `VACUUM agent`)
						require.NoError(t, err)
					}
				}
				w.chatty("mine", 8, 5)
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				t.Logf("MEASURE pg sweeper statements kept: %d blobs; %s", blobCount(t, pool), statsState(t, pool))
				h := newHeldStore(t, pool)
				pid := h.pid(t)
				q := domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}
				sweep := func() error {
					got, err := h.s.StreamBacklog(ctx, q)
					if err == nil && len(got) != 5 && len(got) != 500 {
						err = fmt.Errorf("the sweep returned %d rows", len(got))
					}
					return err
				}
				for range 12 {
					require.NoError(t, sweep())
				}
				w.distinct = true
				w.outage(100, 50000, size, pool)
				t.Logf("MEASURE pg sweeper statements outage: %d blobs; %s", blobCount(t, pool), statsState(t, pool))
				read := blobRead(t, sweep)
				plans := h.explain(t, func() { require.NoError(t, sweep()) })
				require.Equal(t, pid, h.pid(t), "the held connection")
				t.Logf("MEASURE pg sweeper statements undelivered=%d vacuum=%v read %s (%s)\n%s", size, vac, read, statementTimes(plans), strings.Join(plans, "\n----\n"))
				for _, p := range plans {
					m := durationRe.FindStringSubmatch(p)
					if m == nil {
						continue
					}
					if f, _ := strconv.ParseFloat(m[1], 64); f < 0.5 {
						continue
					}
					fmt.Fprintf(&b, "| %d | %v | %s | %s | %s ms | %s |\n", size, vac, read, statementName(p), m[1], blobReads([]string{p}))
				}
			})
		}
	}
	t.Logf("MEASURE pg sweeper loop statements (few blobs kept, analyzed):\n%s", b.String())
}

// blobCures are the cures tried on the pump's read (measure only, never in
// 002_procs.sql): each a schema the test creates, reached by a held
// connection's search_path, holding copies of the store's functions with
// one change. "custom": _stream_backlog_session and _stream_prev with SET
// plan_cache_mode = force_custom_plan (each call planned for its arguments
// on the tables as they are). "noseq": _stream_backlog_session with SET
// enable_seqscan = off. "blobfn": the view outbox_read with its body read
// by a function, _blob_body(sha), plpgsql with SET enable_seqscan = off
// (one plan: the key's probe), in place of the join to ledger_blob.
var blobCures = []string{"as built", "custom", "noseq", "blobfn"}

func installBlobCures(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	def := func(fn string) string {
		var s string
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&s))
		return s
	}
	var view string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_viewdef('public.outbox_read'::regclass, true)`).Scan(&view))
	dispatcher, session, prev := def("public.stream_backlog"), def("public._stream_backlog_session"), def("public._stream_prev")
	in := func(schema, fn, name string) string {
		return strings.Replace(fn, "FUNCTION public."+name+"(", "FUNCTION "+schema+"."+name+"(", 1)
	}
	set := func(fn, setting string) string {
		i := strings.Index(fn, "\nAS $function$")
		require.GreaterOrEqual(t, i, 0)
		return fn[:i] + "\n SET " + setting + fn[i:]
	}
	stmts := map[string][]string{
		"custom": {in("custom", set(session, "plan_cache_mode TO 'force_custom_plan'"), "_stream_backlog_session"),
			in("custom", set(prev, "plan_cache_mode TO 'force_custom_plan'"), "_stream_prev")},
		"noseq": {in("noseq", set(session, "enable_seqscan TO 'off'"), "_stream_backlog_session")},
	}
	blobView := strings.Replace(view, "LEFT JOIN ledger_blob b ON b.sha = o.payload_ref", "", 1)
	require.NotEqual(t, view, blobView, "the view's join to ledger_blob")
	blobView = strings.ReplaceAll(blobView, "b.body", "blobfn._blob_body(o.payload_ref)")
	stmts["blobfn"] = []string{`CREATE FUNCTION blobfn._blob_body(p_sha text) RETURNS text LANGUAGE plpgsql STABLE SET enable_seqscan = off AS $$
		BEGIN RETURN (SELECT b.body FROM public.ledger_blob b WHERE b.sha = p_sha); END $$`,
		`CREATE VIEW blobfn.outbox_read AS ` + blobView}
	for _, c := range blobCures[1:] {
		_, err := pool.Exec(ctx, `CREATE SCHEMA `+c)
		require.NoError(t, err)
		for _, s := range stmts[c] {
			_, err := pool.Exec(ctx, s)
			require.NoError(t, err, "%s: %s", c, s)
		}
		if c != "blobfn" {
			// the dispatcher in the schema, calling the schema's statement
			d := in(c, dispatcher, "stream_backlog")
			d = strings.Replace(d, "FROM _stream_backlog_session(", "FROM "+c+"._stream_backlog_session(", 1)
			_, err := pool.Exec(ctx, d)
			require.NoError(t, err)
		}
	}
}

// TestMeasurePostgresBlobJoinCures is the cures of blobCures tried on the
// pump's read in TestMeasurePostgresBlobJoin's shape: the young database
// (MEASURE_BLOB_KEPT, default few), a held connection per cure (its
// search_path the cure's schema first) making MEASURE_BLOB_WARMUP pump
// reads there, then the session grown to MEASURE_BLOB_POSITIONS (default
// 9000) and the database to MEASURE_BLOB_TOTALS (default 1000,10000,100000)
// blobs; at each, every connection's pump read (blobRead) and its plans'
// reads of ledger_blob, each cure's rows checked equal to the store's. It
// asserts nothing about the values.
//
//	go test -tags measure -run '^TestMeasurePostgresBlobJoinCures$' -count=1 -v -timeout 120m ./tests/load/
func TestMeasurePostgresBlobJoinCures(t *testing.T) {
	kepts := strings.Split(envOr("MEASURE_BLOB_KEPT", "few"), ",")
	positions := measureInts(t, "MEASURE_BLOB_POSITIONS", []int{9000})
	totals := measureInts(t, "MEASURE_BLOB_TOTALS", []int{1000, 10000, 100000})
	warmup := measureEnv(t, "MEASURE_BLOB_WARMUP", 20)
	sort.Ints(totals)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Kept | Session positions | Blobs (target / in all) | Cure | Pump's read, held | Statements | Its ledger_blob reads |\n|---|---|---|---|---|---|---|\n")
	for _, kept := range kepts {
		for _, pos := range positions {
			t.Run(fmt.Sprintf("kept=%s/positions=%d", kept, pos), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				autovacuumOffEverywhere(t, pool)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				d := &pumpDB{pool: pool, s: s, at: coordtest.T0()}
				newPumpSession(t, d, 18)
				installBlobCures(t, pool)
				autovacuumOffEverywhere(t, pool)
				switch kept {
				case "none":
				case "few":
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				case "1000":
					d.othersTo(t, 1000)
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				d.shape(t, "one", 0)
				t.Logf("MEASURE pg blob cures kept=%s young: %d blobs; %s", kept, blobCount(t, pool), statsState(t, pool))
				pumpQ := domain.StreamQuery{Session: pumpSID, Limit: 500}
				held := map[string]*heldStore{}
				for _, c := range blobCures {
					cfg := pool.Config().Copy()
					if c != "as built" {
						cfg.ConnConfig.RuntimeParams["search_path"] = c + ", public"
					}
					p, err := pgxpool.NewWithConfig(ctx, cfg)
					require.NoError(t, err)
					h := newHeldStore(t, p)
					p.Close()
					held[c] = h
					for range warmup {
						got, err := h.s.StreamBacklog(ctx, pumpQ)
						require.NoError(t, err)
						require.Len(t, got, 1)
					}
				}
				d.deliver(t)
				d.growTurns(t, 4, pos/9)
				for _, total := range totals {
					d.othersTo(t, total)
					d.shape(t, "one", 0)
					blobs := blobCount(t, pool)
					want, err := s.StreamBacklog(ctx, pumpQ)
					require.NoError(t, err)
					require.Len(t, want, 1)
					for _, c := range blobCures {
						h := held[c]
						var sp string
						require.NoError(t, h.pool.QueryRow(ctx, `SHOW search_path`).Scan(&sp))
						got, err := h.s.StreamBacklog(ctx, pumpQ)
						require.NoError(t, err)
						require.Equal(t, want, got, "%s returns the store's rows", c)
						read := func() error { _, err := h.s.StreamBacklog(ctx, pumpQ); return err }
						tm := blobRead(t, read)
						plans := h.explain(t, func() { require.NoError(t, read()) })
						t.Logf("MEASURE pg blob cures kept=%s positions=%d blobs=%d cure=%s (search_path %s): %s (%s)\n%s", kept, pos, blobs, c, sp, tm, statementTimes(plans), strings.Join(plans, "\n----\n"))
						fmt.Fprintf(&b, "| %s | %d | %d / %d | %s | %s | %s | %s |\n", kept, pos, total, blobs, c, tm, statementTimes(plans), blobReads(plans))
					}
					d.deliver(t)
				}
			})
		}
	}
	t.Logf("MEASURE pg blob join cures (the pump's read):\n%s", b.String())
}

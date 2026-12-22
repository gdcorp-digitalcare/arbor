//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// Every reader of outbox_read and of turn_step_read reads the blob a row
// names by its key, one row of ledger_blob at most for each row it reads,
// whatever ledger_blob held when the connection made the plan it keeps
// (docs/tasks.md K-25, docs/read-write.md §4.6): the sweeper's, the pump's
// and the heal's reads, outside_since, the commit's delivery and the close's
// reads, LedgerSince, the actor's ledger, load_steps and resume_steps. The
// sequence is TestTheSweepersStatementsReadTheBlobsByKeyWhateverTheBodies':
// a connection that planned over a quiet database whose replies shared one
// body (or each its own, the control) and read twelve times, then an outage
// of 1,000 delivered and 600 undelivered replies, each its own blob, written
// through the store, then the same connection's read of a session of the
// outage; with no statistics and after the test's own ANALYZE. For each
// read, the plan kept through the outage, a fresh connection's first call
// and a fresh connection's generic plan: every ledger_blob node of every
// statement is an Index Scan with the row's reference as its Index Cond, its
// rows no more than one for a loop.
func TestEveryReaderOfTheLedgersBlobsReadsThemByKeyWhateverTheBodies(t *testing.T) {
	readersOverTheOutage(t, blobReaders(), func(t *testing.T, name string, plans []string, _ func(string) float64) {
		assertBlobsEachByKey(t, name, plans)
	})
}

// The readers of the ledger the store sends as procedures (LedgerSince's
// ledger_since_rows and ledger_since_steps, the actor's ledger's
// actor_ledger_page and the session snapshot's session_steps) read no table
// once for each row they return, whatever the tables held when the
// connection made the plan it keeps (docs/tasks.md K-25, docs/read-write.md
// §4.6). What it forbids, in the plan of every statement of the call, on the
// sequence above: a node inside a loop that is a sequential scan or reads
// more than a few rows a loop, and a relation read, over the statement, past
// a few times the rows returned unless that is no more than the table's own
// rows once over (and a few a row returned, by key). What it allows, and
// does not look at: a table read once over, whole, by one node: that is a
// choice by cost with scans off, the young-plan survey's business
// (youngplan_red_test.go), and cure 3's plans still make it (LedgerSince's
// rows read outbox_event once by a bitmap scan; the snapshot's steps walk
// turn_step_pos_idx whole). The first cure tried, a lookup function for the
// blob alone, made the blob's test above green and left LedgerSince's read
// at 277 to 284 ms of the 372 to 421 it began at: the statement scanned
// outbox_event once a row too, a second scan a test of one relation passes
// over, which is why this test reads every relation and not the blob's.
func TestTheLedgerReadsReadNoTableOnceForEachRowTheyReturn(t *testing.T) {
	var readers []blobReaderCall
	for _, r := range blobReaders() {
		if r.proportional {
			readers = append(readers, r)
		}
	}
	require.Len(t, readers, 3)
	readersOverTheOutage(t, readers, assertEveryRelationInProportion)
}

// readersOverTheOutage runs the readers on the sequence above and checks
// every plan of each call with check.
func readersOverTheOutage(t *testing.T, readers []blobReaderCall, check func(t *testing.T, name string, plans []string, rowsOf func(relation string) float64)) {
	for _, shape := range []string{"few blobs kept", "distinct from the start"} {
		for _, analyzed := range []bool{false, true} {
			name := fmt.Sprintf("%s, analyzed %v", shape, analyzed)
			t.Run(name, func(t *testing.T) {
				ctx := plantest.ReadGuard(t)
				base := newPlanPool(t)
				seed, err := postgres.NewCoordinationStore(ctx, base)
				require.NoError(t, err)
				kept := newBlobReader(t, base, "auto")
				fresh := newBlobReader(t, base, "auto")
				generic := newBlobReader(t, base, "force_generic_plan")
				w := &blobWriter{t: t, s: seed, distinct: shape == "distinct from the start"}
				for i := range 20 {
					w.chatty(fmt.Sprintf("other-%d", i), 4, 0)
				}
				w.chatty("mine", 4, 5)
				w.steps("o-steps", 0, 3)
				if analyzed {
					_, err := base.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					plantest.AnalyzedByTheTest(t, base)
				} else {
					plantest.NeverAnalyzed(t, base)
				}
				plantest.AssertPlanSteady(t, base)
				for range 12 {
					for _, r := range readers {
						require.NoError(t, r.run(ctx, kept, "mine", "mine-root"), r.name)
					}
				}
				w.distinct = true
				w.outage(30, 1000, 600)
				w.steps("o-steps", 3, 63)
				plantest.AssertPlanSteady(t, base)
				for _, c := range []struct {
					which string
					r     *blobReader
				}{{"the plan kept through the outage", kept}, {"a first call", fresh}, {"the generic plan", generic}} {
					for _, rd := range readers {
						plans := c.r.explain(t, func() { require.NoError(t, rd.run(ctx, c.r, "o-0", "o-0-root"), rd.name) })
						if only, ok := onlyStatement[rd.name]; ok {
							var of []string
							for _, p := range plans {
								if strings.Contains(p, only) {
									of = append(of, p)
								}
							}
							require.NotEmpty(t, of, "%s: a statement of the call holds %q", rd.name, only)
							plans = of
						}
						check(t, name+", "+rd.name+", "+c.which, plans, func(rel string) float64 {
							var n float64
							require.NoError(t, base.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{rel}.Sanitize()).Scan(&n))
							return n
						})
					}
				}
			})
		}
	}
}

// blobReader is one connection under auto_explain: the store's own calls
// on it, and the plans of the statements a call ran.
type blobReader struct {
	pool    *pgxpool.Pool
	s       *postgres.CoordinationStore
	mu      sync.Mutex
	notices []string
}

func newBlobReader(t *testing.T, base *pgxpool.Pool, mode string) *blobReader {
	t.Helper()
	ctx := context.Background()
	r := &blobReader{}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 24*time.Hour, 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.notices = append(r.notices, n.Message)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`, `SET plan_cache_mode = ` + mode} {
			if _, err := c.Exec(ctx, set); err != nil {
				return err
			}
		}
		return nil
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	r.pool = p
	r.s, err = postgres.NewCoordinationStore(ctx, p) // pings: the connection, made now
	require.NoError(t, err)
	return r
}

func (r *blobReader) explain(t *testing.T, call func()) []string {
	t.Helper()
	ctx := context.Background()
	_, err := r.pool.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
	require.NoError(t, err)
	r.mu.Lock()
	r.notices = nil
	r.mu.Unlock()
	call()
	_, err = r.pool.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
	require.NoError(t, err)
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, n := range r.notices {
		if strings.Contains(n, "plan:") && !strings.Contains(n, "auto_explain.log_min_duration") {
			out = append(out, n)
		}
	}
	return out
}

type blobReaderCall struct {
	name string
	// proportional is a reader of the ledger that
	// TestTheLedgerReadsReadNoTableOnceForEachRowTheyReturn also reads
	proportional bool
	run          func(ctx context.Context, r *blobReader, session, root string) error
}

// onlyStatement names, for a reader that is a call of the store running
// other statements besides, the text of the one whose plans are checked.
var onlyStatement = map[string]string{"the snapshot's steps": "FROM k JOIN turn_step t"}

// blobReaders are the readers of outbox_read and turn_step_read: through
// the store's methods where the store sends the statement, through the
// procedure's own call (in a transaction rolled back, for those that write)
// where a procedure is the reader.
func blobReaders() []blobReaderCall {
	exec := func(sql string, args func(session, root string) []any) func(context.Context, *blobReader, string, string) error {
		return func(ctx context.Context, r *blobReader, session, root string) error {
			rows, err := r.pool.Query(ctx, sql, args(session, root)...)
			if err != nil {
				return err
			}
			rows.Close()
			return rows.Err()
		}
	}
	inTx := func(sql string, args func(session, root string) []any) func(context.Context, *blobReader, string, string) error {
		return func(ctx context.Context, r *blobReader, session, root string) error {
			tx, err := r.pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(ctx) }()
			_, err = tx.Exec(ctx, sql, args(session, root)...)
			return err
		}
	}
	older := coordtest.T0().Add(time.Hour)
	return []blobReaderCall{
		{"the sweeper's read", false, func(ctx context.Context, r *blobReader, _, _ string) error {
			_, err := r.s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: older, Limit: 500})
			return err
		}},
		{"the pump's read of a session", false, func(ctx context.Context, r *blobReader, session, _ string) error {
			_, err := r.s.StreamBacklog(ctx, domain.StreamQuery{Session: session, Limit: 500})
			return err
		}},
		{"a tail's heal", false, exec(`SELECT * FROM stream_backlog($1, $2, 0, true, NULL, 100)`, func(s, root string) []any { return []any{s, root} })},
		{"the session's whole backlog, delivered too", false, exec(`SELECT * FROM stream_backlog($1, '', 0, true, NULL, 100)`, func(s, _ string) []any { return []any{s} })},
		{"outside_since", false, func(ctx context.Context, r *blobReader, session, _ string) error {
			_, err := r.s.OutsideSince(ctx, session, 0, 50)
			return err
		}},
		{"_deliver", false, inTx(`SELECT _deliver($1, 0, 'n', NULL)`, func(s, _ string) []any { return []any{s} })},
		{"_maybe_close_session", false, inTx(`SELECT _maybe_close_session($1, $2)`, func(s, _ string) []any { return []any{s, older} })},
		{"_keep_outcome", false, inTx(`SELECT _keep_outcome($1)`, func(s, _ string) []any { return []any{s} })},
		{"LedgerSince", true, func(ctx context.Context, r *blobReader, session, _ string) error {
			_, err := r.s.LedgerSince(ctx, session, 0, 500)
			return err
		}},
		{"the actor's ledger", true, func(ctx context.Context, r *blobReader, session, root string) error {
			_, err := r.s.ActorLedger(ctx, session, root, 0, 500, false)
			return err
		}},
		{"the snapshot's steps", true, func(ctx context.Context, r *blobReader, session, _ string) error {
			// of the session of many steps (readersOverTheOutage writes it)
			_, err := domain.SessionSnapshotOf(ctx, r.s, domain.SnapshotQuery{SessionIDs: []string{"o-steps"}, Steps: true})
			return err
		}},
		// the claim's statement of the turn it resumes (coordination.go,
		// queryResume): blob-read by key like the rest; not a proportional
		// reader, which reads the actor's every step whatever it returns (a
		// finding, docs/read-write.md §4.6)
		{"the claim's resumed turn", false, exec(`SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.meter, t.pos, t.notes FROM resume_steps($1, $2) t`,
			func(_, root string) []any { return []any{root, int64(99)} })},
		{"load_steps", false, func(ctx context.Context, r *blobReader, _, root string) error {
			_, err := r.s.LoadSteps(ctx, root, 1)
			return err
		}},
		{"resume_steps", false, exec(`SELECT * FROM resume_steps($1, 99)`, func(_, root string) []any { return []any{root} })},
	}
}

var (
	blobAnyNodeRe  = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan|Bitmap Index Scan)( using (\S+))? on ledger_blob\b`)
	blobRemovedRe  = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck|Join Filter): ([0-9]+)`)
	blobIndexCond  = regexp.MustCompile(`Index Cond: \(sha = `)
	blobNeverRunRe = regexp.MustCompile(`never executed`)
)

// assertBlobsEachByKey is the check of the doc above on the plans of one
// call: no statement of it reads ledger_blob but by an Index Scan of its key
// with the row's reference as its condition, a row for a loop at most.
func assertBlobsEachByKey(t *testing.T, name string, plans []string) {
	t.Helper()
	for _, p := range plans {
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			m := blobAnyNodeRe.FindStringSubmatch(l)
			if m == nil || blobNeverRunRe.MatchString(l) {
				continue
			}
			node := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
			own := []string{l}
			for _, n := range lines[i+1 : min(i+8, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				own = append(own, n)
			}
			joined := strings.Join(own, "\n")
			assert.Equal(t, "Index Scan", m[1], "%s: ledger_blob is read by an index scan: %s\n%s", name, node, p)
			assert.Equal(t, "ledger_blob_pkey", m[3], "%s: by its key: %s", name, node)
			assert.Regexp(t, blobIndexCond, joined, "%s: the row's reference is the scan's own condition, not a join filter: %s\n%s", name, node, p)
			a := plantest.PlanRowsRe.FindStringSubmatch(l)
			if a == nil {
				continue
			}
			rows, _ := strconv.Atoi(a[1])
			removed := 0
			for _, n := range own[1:] {
				if r := blobRemovedRe.FindStringSubmatch(n); r != nil {
					v, _ := strconv.Atoi(r[1])
					removed += v
				}
			}
			assert.LessOrEqual(t, rows+removed, 1, "%s: a loop reads one blob at most: %s\n%s", name, node, p)
		}
	}
}

var (
	relationNodeRe = regexp.MustCompile(`^\s*(?:->\s+)?(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan)( Backward)? (?:using \S+ )?on (\S+)`)
	removedRe      = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck|Join Filter): ([0-9]+)`)
)

// What a read of one relation may cost in a plan that returns n rows: a few
// rows read for each row returned (the joins of a ledger entry read its row
// of message, of the step, of the origin, each by key), and, whatever n,
// a handful over, or the whole relation once (a read of every row of a table
// a single time is the planner's choice by cost, the survey's "a choice by
// cost with scans off", K-23: it is not a read once a row); and inside a
// loop, a handful of rows a loop.
const (
	perReturnedRow = 4
	flatSlack      = 50
	perLoopRows    = 8
)

// assertEveryRelationInProportion is the check of the doc above on the
// plans of one call: for every statement, no node that reads a table inside
// a loop is a sequential scan or reads more than perLoopRows a loop, and no
// table is read, summed over the statement's nodes, past perReturnedRow
// times the rows the statement returned and flatSlack, or the table's own
// rows and perReturnedRow times those returned (a table read once over and
// its rows probed by key, not a table read a row at a time).
func assertEveryRelationInProportion(t *testing.T, name string, plans []string, rowsOf func(relation string) float64) {
	t.Helper()
	var seen int
	for _, p := range plans {
		lines := strings.Split(p, "\n")
		returned := -1
		read := map[string]float64{}
		for i, l := range lines {
			if !plantest.PlanLineRe.MatchString(l) {
				continue
			}
			a := plantest.PlanRowsRe.FindStringSubmatch(l)
			if returned < 0 && a != nil {
				returned, _ = strconv.Atoi(a[1])
			}
			m := relationNodeRe.FindStringSubmatch(l)
			if m == nil || blobNeverRunRe.MatchString(l) || a == nil {
				continue
			}
			rows, _ := strconv.ParseFloat(a[1], 64)
			loops, _ := strconv.ParseFloat(a[2], 64)
			removed := 0.0
			for _, n := range lines[i+1 : min(i+8, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				if r := removedRe.FindStringSubmatch(n); r != nil {
					v, _ := strconv.ParseFloat(r[1], 64)
					removed += v
				}
			}
			node := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
			if loops > 1 {
				assert.NotEqual(t, "Seq Scan", m[1], "%s: a sequential scan of %s inside a loop (%v loops): %s\n%s", name, m[3], loops, node, p)
				assert.LessOrEqual(t, rows+removed, float64(perLoopRows), "%s: a loop of %s reads %v rows (%v loops): %s\n%s", name, m[3], rows+removed, loops, node, p)
			}
			read[m[3]] += (rows + removed) * max(loops, 1)
			seen++
		}
		for rel, n := range read {
			if n > float64(perReturnedRow*max(returned, 0)+flatSlack) {
				assert.LessOrEqual(t, n, rowsOf(rel)+float64(perReturnedRow*max(returned, 0)),
					"%s: %s read %v rows over the statement, more than the table holds and the rows read by key for those returned, which returned %d: %s\n%s", name, rel, n, returned, plantest.QueryText(p), p)
			}
		}
	}
	assert.Positive(t, seen, "%s: the plans of the call read a table somewhere", name)
}

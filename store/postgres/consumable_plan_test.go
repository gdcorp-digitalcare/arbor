//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// The reads of message a commit makes by the messages it names
// (docs/read-write.md §4.6, *A commit's reads of the messages it names*):
// commit_step's check of what it consumes (domain.NotConsumable), the
// update that consumes them, the check of what it withdraws
// (domain.CheckWithdrawal) and the update that withdraws them. Each reads
// message by the messages the step names, and must read no more: one
// probe of message_pkey per message consumed, one of message_id_idx per
// id withdrawn, and the updates by the key over their arrays (seq = ANY).
// Until 2026-11-14 each was a join of unnest(p_consumed) (or p_withdraw)
// with message: the check of what it consumes, on a connection that
// planned it while message was about four pages, a hash join over the
// whole of message_pkey (100,130 rows at 100,000 for one named; the
// survey's red cell), the other three the actor's inbox or the session's
// messages. CONSUME_DUMP logs every cell's shapes, CONSUME_RAW (a part of
// a statement's name) its raw plans.
//
// The probe: a database written through the store's own calls, as a node
// writes it (sessions opened, messages posted and consumed by commits, so
// the tables and their indexes carry consumed rows and dead entries;
// autovacuum off on every table), in three statistics states (never
// analyzed; analyzed young and grown with those statistics; analyzed at
// each size), with and without the test's own VACUUM of message partway
// to its first size (vacuumAt), grown through message sizes of a page,
// 10^3, 10^4 and 10^5 rows. At each size a subject root holds 50 due
// messages and 50 timers of its own, the newest rows of the table, and a
// commit of it consumes and withdraws 1, 3 or 50 of them (in a
// transaction rolled back). Its plans are read, as run, on the connection
// that planned while the database was young (the plans it keeps, and on
// a second one with plan_cache_mode forced to generic plans, the generic
// plans made young whether or not the plan cache would choose them), and
// on fresh connections at that size: a first call (planned for its
// arguments), the eleventh (the plan a connection keeps) and a generic
// plan. In every cell, of each statement: every read of message is an
// index scan of the key that serves it (message_pkey for a seq,
// message_id_idx for an id), each read reads no more rows than the
// messages named, and the plans' shapes (their nodes, without what one
// execution measures) are the same on every connection.

// consumeSizes are the message table's sizes the probe reads at, after
// the young database (a page or 4): rows of message at least. Per push the
// probe runs them up to 10,000, every size main's red showed at (4 pages
// 110 rows, 1,000 1,150, 10,000 10,105 for one named); 100,000 runs too
// with ARBOR_PLAN_SURVEY=full (surveyMode, the survey's switch:
// scripts/plan-survey.sh, the nightly and a pull request under
// store/postgres/), where it fails if a case did not read it.
func consumeSizes(full bool) []int {
	if full {
		return []int{1_000, 10_000, consumeFullSize}
	}
	return []int{1_000, 10_000}
}

// consumeFullSize is the size that runs in the full mode alone.
const consumeFullSize = 100_000

// consumeCounts are the messages a probed commit consumes and the timers
// it withdraws.
var consumeCounts = []int{1, 3, 50}

// consumeStatement is what the probe reads of commit_step: the
// statements that read or write message by what the step names, each its
// own when its text holds one of markers (the first in consumeStatements
// that matches), and indexes the indexes of message they may read by.
type consumeStatement struct {
	name    string
	markers []string
	indexes []string
}

var consumeStatements = []consumeStatement{
	{"the check of what it consumes", []string{"it is not in its inbox"}, []string{"message_pkey"}},
	{"the check of what it withdraws", []string{"it did not send it"}, []string{"message_id_idx"}},
	{"the update that consumes them", []string{"p_consumed", "v_consumed"}, []string{"message_pkey"}},
	{"the update that withdraws them", []string{"p_withdraw", "v_withdrawn"}, []string{"message_id_idx", "message_pkey"}},
}

// consumeStatementOf is the statement of consumeStatements a plan's text
// belongs to, "" for none.
func consumeStatementOf(text string) string {
	for _, st := range consumeStatements {
		for _, m := range st.markers {
			if strings.Contains(text, m) {
				return st.name
			}
		}
	}
	return ""
}

// consumeSubject is a root whose newest messages a probe names: due
// messages to it (seq order) and its timers to itself (their ids).
type consumeSubject struct {
	c      *chat
	due    []int64
	timers []string
	round  int
}

// consumeDB is one database of the probe and its seeder.
type consumeDB struct {
	pool  *pgxpool.Pool
	sd    *seeder
	next  int
	chats []*chat // the plain sessions growTo wrote
}

func newConsumeDB(t *testing.T) *consumeDB {
	t.Helper()
	pool := newPlanPool(t)
	return &consumeDB{pool: pool, sd: newSeeder(t, pool)}
}

// messages is the rows of message now.
func (db *consumeDB) messages(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, db.pool.QueryRow(context.Background(), `SELECT count(*) FROM message`).Scan(&n))
	return n
}

// burst is one turn of c: k user messages posted to its root, and the
// root's step consuming them and replying.
func (db *consumeDB) burst(ctx context.Context, c *chat, k int) error {
	at := seedTime()
	c.turns++
	for i := range k {
		if _, _, err := db.sd.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-u%d-%d", c.id, c.turns, i), SessionID: c.id, ToAgent: c.root,
			Kind: domain.KindUserMsg, Payload: []byte(fmt.Sprintf(`{"text":"%s"}`, filler(fmt.Sprintf("%s/q/%d/%d", c.id, c.turns, i)))),
			DeliverAt: at, CreatedAt: at}, at); err != nil {
			return err
		}
	}
	return db.sd.commit(ctx, c.root, c.turns, domain.Send{To: domain.ToOutside, Type: "reply", Body: replyBody(c, c.turns)})
}

// refresh gives sub n new due messages and n new timers, the newest rows
// of message: its root's step consumes the due messages it had, withdraws
// its timers and sets the new ones; then the messages are posted.
func (db *consumeDB) refresh(t *testing.T, sub *consumeSubject, n int) {
	t.Helper()
	ctx := context.Background()
	at := seedTime()
	sub.round++
	cl, ok, err := db.sd.s.ClaimAgent(ctx, sub.c.root, "n", time.Hour, at)
	require.NoError(t, err)
	require.True(t, ok)
	var timers []string
	var sends []domain.Send
	for i := range n {
		id := fmt.Sprintf("%s-timer-%d-%d", sub.c.id, sub.round, i)
		timers = append(timers, id)
		sends = append(sends, domain.Send{To: domain.Address(sub.c.root), Type: string(domain.KindWake), Body: []byte(`{"kind":"call_timeout"}`),
			At: at.Add(30 * 24 * time.Hour), ID: id})
	}
	st := domain.Step{Recorded: []byte(`[]`), State: []byte(`{}`), Consumed: sub.due, Withdraw: sub.timers, Send: sends, Done: true}
	if cl.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(t, db.sd.s.CommitStep(ctx, domain.StepCommit{AgentID: sub.c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(t, db.sd.s.ReleaseLease(ctx, sub.c.root, cl.Agent.Epoch))
	sub.timers, sub.due = timers, nil
	for i := range n {
		seq, _, err := db.sd.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-due-%d-%d", sub.c.id, sub.round, i), SessionID: sub.c.id, ToAgent: sub.c.root,
			Kind: domain.KindUserMsg, Payload: []byte(fmt.Sprintf(`{"text":"waiting %s"}`, filler(fmt.Sprintf("%s/due/%d/%d", sub.c.id, sub.round, i)))),
			DeliverAt: at, CreatedAt: at}, at)
		require.NoError(t, err)
		sub.due = append(sub.due, seq)
	}
	sort.Slice(sub.due, func(i, j int) bool { return sub.due[i] < sub.due[j] })
}

// young is the young database (the seeder's, every table a page) and its
// subject, y0, with 3 due messages and 3 timers.
func (db *consumeDB) young(t *testing.T) *consumeSubject {
	t.Helper()
	y0 := &consumeSubject{c: db.sd.young(t)}
	db.refresh(t, y0, 3)
	return y0
}

// growTo writes plain sessions (the seeder's open, then turns of 5
// messages consumed by one step) until message holds target rows; midway,
// if set, runs once the table holds midAt rows. Four writers, as a node's
// concurrent sessions write: the bound the probe asserts holds in any
// plan the indexes allow, so the pages need not be the same every run.
func (db *consumeDB) growTo(t *testing.T, target int, midAt int, midway func()) {
	t.Helper()
	ctx := context.Background()
	const perTurn, turns = 5, 10
	for have := db.messages(t); have < target; have = db.messages(t) {
		var batch []*chat
		for range min(200, max(1, (target-have)/(5+perTurn*turns)+1)) {
			c := newChat(fmt.Sprintf("m%06d", db.next), false)
			c.app = fmt.Sprintf("seed-%02d", db.next%20)
			db.next++
			batch = append(batch, c)
		}
		db.chats = append(db.chats, batch...)
		require.NoError(t, parallel(batch, 4, func(c *chat) error { return db.sd.open(ctx, c) }))
		for range turns {
			require.NoError(t, parallel(batch, 4, func(c *chat) error { return db.burst(ctx, c, perTurn) }))
			if midway != nil && db.messages(t) >= midAt {
				midway()
				midway = nil
			}
		}
	}
	if midway != nil {
		midway()
	}
	db.sd.markDelivered(t)
}

// probeConn is a store on a pool of one connection, as held is
// (newHeld), with sets run on it at its connect; unlike newHeld it makes
// no temporary table: a connection's first one creates its temporary
// schema, a change of pg_namespace that every connection of the database
// hears, which would replan the young connections' plans while the probe
// makes fresh ones (no commit makes a temporary table).
func probeConn(t *testing.T, base *pgxpool.Pool, sets ...string) *held {
	t.Helper()
	ctx := context.Background()
	h := &held{}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 24*time.Hour, 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.notices = append(h.notices, n)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range append([]string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_timing = off`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`}, sets...) {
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
	require.NoError(t, p.Ping(ctx))
	return h
}

// consumeHangGuard is how long one probed commit may run (a hang guard).
const consumeHangGuard = 60 * time.Second

// consumeCommit is a commit of sub's root as a node makes it, in a
// transaction rolled back: the claim, then one step consuming the first n
// of its due messages, withdrawing the first n of its timers and
// replying.
func consumeCommit(h *held, sub *consumeSubject, n int) error {
	ctx, cancel := context.WithTimeout(context.Background(), consumeHangGuard)
	defer cancel()
	now := surveyNow()
	return h.rollback(ctx, func(tx pgx.Tx) error {
		cl, ok, err := postgres.ClaimAgentIn(ctx, tx, sub.c.root, "n2", 30*time.Second, now)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("claim of %s refused", sub.c.root)
		}
		st := domain.Step{Recorded: []byte(`[{"probe":"consume"}]`), State: []byte(`{"probe":1}`), Done: true,
			Consumed: sub.due[:n], Withdraw: sub.timers[:n],
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"probe %s"}`, filler(sub.c.id+"/probe")))}}}
		sql, args, err := postgres.CommitCall(domain.StepCommit{AgentID: sub.c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n2", Out: st}, now)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, sql, args...)
		return err
	})
}

// consumeRead is one statement's reads of message in one probed call.
type consumeRead struct {
	reads  []scanRead
	plans  int
	shapes []string
}

func (r consumeRead) String() string {
	var b []string
	for _, x := range r.reads {
		b = append(b, x.String())
	}
	return fmt.Sprintf("%d plans: %s", r.plans, strings.Join(b, "; "))
}

// total is the rows the statement read of message, every read summed.
func (r consumeRead) total() float64 {
	var n float64
	for _, x := range r.reads {
		n += x.read
	}
	return n
}

// consumeReads is each statement's reads of message in one call of run on
// h, read off the plans as run (auto_explain, nested statements).
func consumeReads(t *testing.T, h *held, run func() error) map[string]consumeRead {
	t.Helper()
	plans, err := h.explain(t, run)
	require.NoError(t, err)
	out := map[string]consumeRead{}
	for _, st := range consumeStatements {
		var r consumeRead
		shapes := map[string]bool{}
		for _, e := range plans {
			if !strings.HasPrefix(e.fn, "commit_step") && !strings.HasPrefix(e.fn, "_commit_step") ||
				!strings.Contains(e.plan, " on message ") || consumeStatementOf(queryText(e.plan)) != st.name {
				continue
			}
			r.plans++
			shapes[planShape(byKey(e.plan))] = true
			if d := os.Getenv("CONSUME_RAW"); d != "" && strings.Contains(st.name, d) {
				t.Logf("RAW %s:\n%s", st.name, e.plan)
			}
			for _, x := range scanReads(byKey(e.plan)) {
				if x.table == "message" {
					r.reads = append(r.reads, x)
				}
			}
		}
		r.shapes = sortedKeys(shapes)
		out[st.name] = r
	}
	return out
}

var shapeCostRe = regexp.MustCompile(`\s+\(cost=[^)]*\)|\s+\((actual [^)]*|never executed)\)`)

// planShape is a plan's nodes as made, without what one execution
// measures or what its arguments' values put in it: each node's line (its
// kind, its index and its relation) and the SubPlan, InitPlan and CTE
// headings, in order.
func planShape(plan string) string {
	var out []string
	for _, l := range strings.Split(plan, "\n") {
		trim := strings.TrimSpace(l)
		switch {
		case planLineRe.MatchString(l):
			out = append(out, shapeCostRe.ReplaceAllString(strings.TrimRight(l, " "), ""))
		case strings.HasPrefix(trim, "SubPlan") || strings.HasPrefix(trim, "InitPlan") || strings.HasPrefix(trim, "CTE "):
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

var bitmapIndexRe = regexp.MustCompile(`Bitmap Index Scan on (\S+)`)

var bitmapHeapRe = regexp.MustCompile(`^(\s*(?:->\s+)?)Bitmap Heap Scan on (message \w+)(.*)$`)

// byKey is plan with each read of message by a bitmap of one index written
// as the index scan of that index it is the same read as: both read the
// index's entries for the key and the rows they point at, no more (a
// lookup by a key that is not unique, message_id_idx's (session_id,
// message_id), is either, by cost: with no statistics a bitmap, after
// ANALYZE an index scan). The bitmap's own line goes, and its rows removed
// by the recheck stay on the node.
func byKey(plan string) string {
	lines := strings.Split(plan, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		m := bitmapHeapRe.FindStringSubmatch(lines[i])
		if m == nil {
			out = append(out, lines[i])
			continue
		}
		idx := ""
		j := i + 1
		for ; j < len(lines) && j < i+8; j++ {
			if b := bitmapIndexRe.FindStringSubmatch(lines[j]); b != nil {
				idx = b[1]
				break
			}
		}
		combined := false
		for _, l := range lines[i+1 : min(j+1, len(lines))] {
			combined = combined || strings.Contains(l, "BitmapAnd") || strings.Contains(l, "BitmapOr")
		}
		if idx == "" || combined {
			out = append(out, lines[i]) // not a bitmap of one index
			continue
		}
		out = append(out, m[1]+"Index Scan using "+idx+" on "+m[2]+m[3])
		out = append(out, lines[i+1:j]...)
		i = j
	}
	return strings.Join(out, "\n")
}

// consumeColumns are the connections a cell is read on.
var consumeColumns = []string{"held (planned young)", "held, generic plans (planned young)", "fresh, first call", "fresh, kept plan", "fresh, generic plan"}

// consumeCell is one cell's reads by column and statement.
type consumeCell struct {
	name string
	n    int
	cols map[string]map[string]consumeRead
}

// checkConsumeCell asserts a cell (the doc above) and logs it.
func checkConsumeCell(t *testing.T, c consumeCell, table *strings.Builder) {
	t.Helper()
	for _, st := range consumeStatements {
		shapes := map[string][]string{}
		var row []string
		for _, col := range consumeColumns {
			got, ok := c.cols[col]
			if !ok {
				row = append(row, "")
				continue
			}
			r := got[st.name]
			name := fmt.Sprintf("%s, %d named, %s, %s", c.name, c.n, col, st.name)
			row = append(row, fmtN(r.total()))
			if assert.Positive(t, r.plans, "%s: the statement ran", name) {
				shapes[strings.Join(r.shapes, "\n--\n")] = append(shapes[strings.Join(r.shapes, "\n--\n")], col)
			}
			for _, x := range r.reads {
				ok := false
				for _, idx := range st.indexes {
					if x.node == "Index Scan using "+idx+" on message" {
						ok = true
					}
				}
				assert.True(t, ok, "%s: message read by the key that serves it (%v), not %s", name, st.indexes, x)
				assert.LessOrEqual(t, x.read, float64(c.n), "%s: a read of message bounded by the messages named: %s", name, x)
			}
			if st.name == consumeStatements[0].name {
				assert.LessOrEqual(t, r.total(), float64(c.n), "%s: the check reads each message named once: %s", name, r)
			}
			if t.Failed() || os.Getenv("CONSUME_DUMP") != "" {
				t.Logf("%s: %s\n%s", name, r, strings.Join(r.shapes, "\n--\n"))
			}
		}
		if !assert.Len(t, shapes, 1, "%s, %d named, %s: one plan on every connection", c.name, c.n, st.name) {
			for s, cols := range shapes {
				t.Logf("%s, %d named, %s, shape on %v:\n%s", c.name, c.n, st.name, cols, s)
			}
		}
		table.WriteString(fmt.Sprintf("| %s | %d | %s | %s |\n", c.name, c.n, st.name, strings.Join(row, " | ")))
	}
}

// consumeCase is one database of the probe: its statistics state
// (analyze: "never", "young" (once, in the young database) or "each" (at
// each size)), whether connections plan in the young database (planned)
// and at how many pages of message (pages), and whether the test's own
// VACUUM of message runs once it holds 500 rows, the young connections
// planning after it.
type consumeCase struct {
	name    string
	analyze string
	planned bool
	pages   int
	vacuum  bool
}

func consumeCases() []consumeCase {
	return []consumeCase{
		{"never analyzed, planned at a page", "never", true, 1, false},
		{"never analyzed, planned at 4 pages", "never", true, 4, false},
		{"analyzed at a page, planned there, grown with those statistics", "young", true, 1, false},
		{"analyzed at 4 pages, planned there, grown with those statistics", "young", true, 4, false},
		{"never analyzed, planned after the test's VACUUM of message at 500 rows", "never", true, 1, true},
		{"analyzed at a page, planned after the test's VACUUM of message at 500 rows", "young", true, 1, true},
		{"analyzed at each size", "each", false, 1, false},
		{"analyzed at each size, the test's VACUUM of message at 500 rows", "each", false, 1, true},
	}
}

// consumeVariant is what every connection of the probe runs: sets at its
// connect (a search path to a copy of commit_step, for a candidate), and
// install, run once on a database before its seed.
type consumeVariant struct {
	sets    []string
	install func(t *testing.T, pool *pgxpool.Pool)
}

// TestACommitReadsTheMessagesItNamesAndNoMore is the probe (the doc
// above): every case, every size and every count.
func TestACommitReadsTheMessagesItNamesAndNoMore(t *testing.T) {
	full := surveyMode()
	t.Logf("the probe's sizes: a page or 4, then %v rows of message; the %d size runs under ARBOR_PLAN_SURVEY=full (this run: full %v)",
		consumeSizes(full), consumeFullSize, full)
	ran := runConsumeProbe(t, consumeVariant{})
	if full && ran != len(consumeCases()) {
		t.Fatalf("ARBOR_PLAN_SURVEY=full: %d of %d cases read %d rows of message", ran, len(consumeCases()), consumeFullSize)
	}
}

// runConsumeProbe runs every case, and is how many cases read the full
// size (consumeFullSize).
func runConsumeProbe(t *testing.T, v consumeVariant) int {
	var table strings.Builder
	table.WriteString("| Case and size | Named | Statement | " + strings.Join(consumeColumns, " | ") + " |\n|---|---|---|" + strings.Repeat("---|", len(consumeColumns)) + "\n")
	ran := 0
	for _, c := range consumeCases() {
		t.Run(c.name, func(t *testing.T) {
			if runConsumeCase(t, c, v, &table) {
				ran++
			}
		})
	}
	t.Logf("CONSUME the rows of message each statement read:\n%s", table.String())
	return ran
}

// youngTo writes plain sessions into the young database until message
// takes pages pages, then gives the subject its newest messages again.
func (db *consumeDB) youngTo(t *testing.T, y0 *consumeSubject, pages int) {
	t.Helper()
	ctx := context.Background()
	for db.pages(t, "message") < pages {
		c := newChat(fmt.Sprintf("y%03d", db.next), false)
		db.next++
		require.NoError(t, db.sd.open(ctx, c))
		for range 2 {
			require.NoError(t, db.burst(ctx, c, 5))
		}
	}
	db.refresh(t, y0, 3)
}

// pages is the table's size in pages now.
func (db *consumeDB) pages(t *testing.T, table string) int {
	t.Helper()
	var n int
	require.NoError(t, db.pool.QueryRow(context.Background(), `SELECT pg_relation_size($1::regclass) / 8192`, table).Scan(&n))
	return n
}

// runConsumeCase runs one case, a subtest a size (its rows of message, or
// its young pages), and says whether it read the full size.
func runConsumeCase(t *testing.T, c consumeCase, v consumeVariant, table *strings.Builder) bool {
	db := newConsumeDB(t)
	ctx := context.Background()
	if v.install != nil {
		v.install(t, db.pool)
	}
	y0 := db.young(t)
	if c.pages > 1 {
		db.youngTo(t, y0, c.pages)
	}
	steady := func() {
		if c.analyze == "never" {
			neverAnalyzed(t, db.pool)
		} else {
			analyzedByTheTest(t, db.pool)
		}
	}
	if c.analyze != "never" {
		_, err := db.pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	steady()
	t.Logf("%s, the young database: %s", c.name, sizes(t, db.pool))
	// the young connections, made before any plan (no connection of the
	// probe makes a change of the catalog every connection hears:
	// probeConn)
	var young, youngGeneric *held
	var pids [2]int
	if c.planned {
		young, youngGeneric = probeConn(t, db.pool, v.sets...), probeConn(t, db.pool, append(slices.Clone(v.sets), `SET plan_cache_mode = force_generic_plan`)...)
		pids = [2]int{young.pid(t), youngGeneric.pid(t)}
	}
	warm := func() {
		for range keptCalls {
			require.NoError(t, consumeCommit(young, y0, 1), "warming")
			require.NoError(t, consumeCommit(youngGeneric, y0, 1), "warming, generic")
		}
	}
	read := func(t *testing.T, size string, sub *consumeSubject, counts []int) {
		steady()
		for _, n := range counts {
			cell := consumeCell{name: c.name + ", " + size, n: n, cols: map[string]map[string]consumeRead{}}
			run := func(h *held) func() error { return func() error { return consumeCommit(h, sub, n) } }
			if c.planned {
				cell.cols[consumeColumns[0]] = consumeReads(t, young, run(young))
				cell.cols[consumeColumns[1]] = consumeReads(t, youngGeneric, run(youngGeneric))
			}
			fresh := probeConn(t, db.pool, v.sets...)
			cell.cols[consumeColumns[2]] = consumeReads(t, fresh, run(fresh))
			for range keptCalls - 2 {
				require.NoError(t, run(fresh)())
			}
			cell.cols[consumeColumns[3]] = consumeReads(t, fresh, run(fresh))
			generic := probeConn(t, db.pool, append(slices.Clone(v.sets), `SET plan_cache_mode = force_generic_plan`)...)
			cell.cols[consumeColumns[4]] = consumeReads(t, generic, run(generic))
			checkConsumeCell(t, cell, table)
			fresh.pool.Close()
			generic.pool.Close()
		}
		steady()
	}
	var midway func()
	if c.vacuum {
		midway = func() {
			vacuumAt(t, db.pool, "500 rows of message", "message")
			if c.planned {
				warm()
			}
			t.Logf("%s, after the test's VACUUM: %s", c.name, sizes(t, db.pool))
		}
	} else {
		if c.planned {
			warm()
		}
		size := fmt.Sprintf("%d pages", db.pages(t, "message"))
		t.Run(size, func(t *testing.T) { read(t, size, y0, []int{1, 3}) })
	}
	gs := &consumeSubject{c: newChat("gs", false)}
	require.NoError(t, db.sd.open(ctx, gs.c))
	full := false
	for _, size := range consumeSizes(surveyMode()) {
		db.growTo(t, size, 500, midway)
		midway = nil
		db.refresh(t, gs, 50)
		if c.analyze == "each" {
			_, err := db.pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
		}
		if c.planned {
			require.Equal(t, pids, [2]int{young.pid(t), youngGeneric.pid(t)}, "the connections that planned young")
		}
		t.Logf("%s, grown to %d messages: %s", c.name, db.messages(t), sizes(t, db.pool))
		name := fmt.Sprintf("%d messages", size)
		t.Run(name, func(t *testing.T) {
			read(t, name, gs, consumeCounts)
			// read to its end, not skipped: a skipped subtest's t.Run is true too
			full = full || (size == consumeFullSize && !t.Failed())
		})
	}
	return full
}

//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	catpg "github.com/loaapp/arbor/catalog/store/postgres"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/directory/directorytest"
	dirpg "github.com/loaapp/arbor/directory/store/postgres"
	"github.com/loaapp/arbor/module/artifacts"
	artpg "github.com/loaapp/arbor/module/artifacts/store/postgres"
	artstest "github.com/loaapp/arbor/module/artifacts/storetest"
	"github.com/loaapp/arbor/module/coding"
	codpg "github.com/loaapp/arbor/module/coding/store/postgres"
	codstest "github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/module/connections"
	conpg "github.com/loaapp/arbor/module/connections/store/postgres"
	constest "github.com/loaapp/arbor/module/connections/storetest"
	mem "github.com/loaapp/arbor/module/memory"
	mempg "github.com/loaapp/arbor/module/memory/store/postgres"
	memstest "github.com/loaapp/arbor/module/memory/storetest"
	"github.com/loaapp/arbor/module/outbound"
	outpg "github.com/loaapp/arbor/module/outbound/store/postgres"
	outstest "github.com/loaapp/arbor/module/outbound/storetest"
	"github.com/loaapp/arbor/module/quality"
	quapg "github.com/loaapp/arbor/module/quality/store/postgres"
	quastest "github.com/loaapp/arbor/module/quality/storetest"
	"github.com/loaapp/arbor/module/schedules"
	schpg "github.com/loaapp/arbor/module/schedules/store/postgres"
	schstest "github.com/loaapp/arbor/module/schedules/storetest"
	"github.com/loaapp/arbor/secrets"
	secpg "github.com/loaapp/arbor/secrets/store/postgres"
	secstest "github.com/loaapp/arbor/secrets/storetest"
	"github.com/loaapp/arbor/store/integtest"
)

// TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh is K-23's
// condition (docs/2026-11-17-plan-k23-young-plans.md: "a plan test per
// statement, or a stated reason"): of the statements the planes and the
// modules send from Go on the node's pool, none that a connection planned
// while the tables were young runs slower than a fresh connection's, on the
// pool's own exec mode (ParsePoolConfig: cache_describe, each call planned
// for its values). It is long (minutes), so it runs where
// ARBOR_KEPT_PLANS=full is set (nightly), never per push.
//
// Phase 1 runs each store's own contract suite four times: with no
// statistics and with an ANALYZE kept up while young (every 50th release of
// the connection, so a plan is made after one), each with sequential scans
// on and off. Every subtest of the suite gets a fresh database and a pool of
// ONE connection, so one connection plans every statement; the connection
// runs plan_cache_mode = force_generic_plan (the plan a kept prepared
// statement settles on, the statement mode pgx had before K-23) with
// auto_explain at log_min_duration 0, nested statements and analyze on. A
// statement is marked when, with scans on, its plan reads a table by a
// sequential scan (or walks a whole index: an index scan with no index
// condition), and with scans off the same statement reads that table by an
// index bounded by a condition.
//
// Phase 2 takes each marked statement with the parameters it ran with: the
// tables it reads get the rows the suite left (a sample of each), a held
// connection on the pool's exec mode runs it twice ("kept": made young: no
// statistics, or after an ANALYZE), the tables grow to
// ARBOR_KEPT_PLANS_ROWS rows (default 100,000) by synthetic INSERT ... SELECT
// (the last column of each unique index varied, every other column a copy of
// the table's first row; foreign keys not checked: session_replication_role
// = replica; no ANALYZE after), then the held connection and a fresh one
// (the same mode) run it 20 times each (median). The rule: a statement fails
// when its held median is at least twice its fresh median and at least 0.5
// ms more.
//
// ARBOR_KEPT_PLANS_STORES (comma list of store names) narrows the run.
// ARBOR_KEPT_PLANS_VARY=all varies every supported column of each unique
// index in the growth (default: the last one of each, so rows share their
// leading key parts, an app, a partition).

// keptPlanStatisticsDriven names the statements that are slow on a fresh
// connection too (a fresh connection's plan on the young statistics against
// a fresh generic plan, by the same rule), each with its reason: not a plan
// kept, so not a failure of the rule, which compares kept with fresh. A
// custom plan believes the young statistics' most-common values (one app
// covers every row of a table) and chooses a scan; the cure is the node's
// statistics (K-24) or the statement's own (docs/2026-11-17-plan-k23-young-plans.md,
// "The planes' and modules' statements that stay slow even with a custom
// plan"). A key is "store | #hash" of the statement's text (kpHash); the
// test logs a statement it finds slow on a fresh connection that is not
// listed. (Statements marked and not measured, because their table could not
// be grown or the suite left no row of it to copy, are logged and counted,
// not asserted: on 2026-11-17, four of 180.)
var keptPlanStatisticsDriven = map[string]string{
	"quality | #da7edc":   "quality_grade read by (app, eval, matched_at range): a custom plan on the young statistics, where one app covers every row, takes a scan",
	"quality | #c08d9e":   "quality_counts read by (app, monitor, hour range): the same",
	"schedules | #88ddba": "schedules_run read by app: the same",
}

type kpStore struct {
	name   string
	ensure func(context.Context, *pgxpool.Pool) error
	// run is the store's contract suite, each subtest on a pool open hands.
	run func(t *testing.T, open func(t *testing.T) *pgxpool.Pool)
}

func kpStores() []kpStore {
	return []kpStore{
		{"catalog", func(c context.Context, p *pgxpool.Pool) error { _, err := catpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				catalogtest.Run(t, func(t *testing.T) catalog.Store {
					s, err := catpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"directory", func(c context.Context, p *pgxpool.Pool) error { _, err := dirpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				directorytest.Run(t, func(t *testing.T) directory.Store {
					s, err := dirpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"secrets", func(c context.Context, p *pgxpool.Pool) error { _, err := secpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				secstest.Run(t, func(t *testing.T) secrets.Store {
					s, err := secpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"artifacts", func(c context.Context, p *pgxpool.Pool) error { _, err := artpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				artstest.Run(t, func(t *testing.T) artifacts.Store {
					s, err := artpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"coding", func(c context.Context, p *pgxpool.Pool) error { _, err := codpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				codstest.Run(t, func(t *testing.T) coding.Store {
					s, err := codpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"connections", func(c context.Context, p *pgxpool.Pool) error { _, err := conpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				constest.Run(t, func(t *testing.T) connections.Store {
					s, err := conpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"memory", func(c context.Context, p *pgxpool.Pool) error { _, err := mempg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				memstest.Run(t, func(t *testing.T) mem.Store {
					s, err := mempg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"outbound", func(c context.Context, p *pgxpool.Pool) error { _, err := outpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				outstest.Run(t, func(t *testing.T) outbound.Store {
					s, err := outpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"quality", func(c context.Context, p *pgxpool.Pool) error { _, err := quapg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				quastest.Run(t, func(t *testing.T) quality.Store {
					s, err := quapg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
		{"schedules", func(c context.Context, p *pgxpool.Pool) error { _, err := schpg.New(c, p); return err },
			func(t *testing.T, open func(*testing.T) *pgxpool.Pool) {
				schstest.Run(t, func(t *testing.T) schedules.Store {
					s, err := schpg.New(context.Background(), open(t))
					require.NoError(t, err)
					return s
				})
			}},
	}
}

// ---- plan parsing ----

type kpAccess struct {
	table string
	kind  string // seq, whole (an index walked with no condition), bounded
	via   string // the node's text up to its table
	read  int64  // rows the node read: returned + removed, over its loops
}

type kpShape struct {
	plan     string
	accesses []kpAccess
}

type kpStmt struct {
	text   string
	params string
	shapes map[string]*kpShape
	n      int
}

type kpLog struct {
	mu    sync.Mutex
	stmts map[string]*kpStmt
}

func newKeptPlanLog() *kpLog { return &kpLog{stmts: map[string]*kpStmt{}} }

var (
	kpPlanStart = regexp.MustCompile(`(?m)^\S.*  \(cost=[0-9.]+\.\.[0-9.]+ rows=[0-9]+ width=[0-9]+\)`)
	kpActual    = regexp.MustCompile(`\(actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9.]+) loops=([0-9]+)\)`)
	kpScan      = regexp.MustCompile(`^(?:Parallel )?(Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan|Tid Scan|Tid Range Scan)(?: Backward)?(?: using (\S+))? on (\S+)`)
	kpRemoved   = regexp.MustCompile(`^Rows Removed by (?:Filter|Index Recheck): ([0-9]+)`)
	kpSystem    = regexp.MustCompile(`\bpg_(type|class|attribute|namespace|catalog|roles|settings)\b|\bset_config\b`)
	kpDropLine  = regexp.MustCompile(`^(Rows Removed|Heap Fetches|Buffers|Sort Method|Memory|Batches|Planning|Execution|Hits|Worker|Exact Heap|Lossy Heap|Disk)`)
)

type kpNode struct {
	indent int
	head   string
	props  []string
	rows   int64
	loops  int64
	never  bool
}

func kpParseNotice(msg string) (text, params, plan string, ok bool) {
	_, body, found := strings.Cut(msg, "plan:\n")
	if !found || !strings.HasPrefix(body, "Query Text: ") {
		return
	}
	loc := kpPlanStart.FindStringIndex(body)
	if loc == nil {
		return
	}
	head := body[len("Query Text: "):loc[0]]
	plan = body[loc[0]:]
	text, params, _ = strings.Cut(head, "\nQuery Parameters: ")
	return strings.TrimSpace(text), strings.TrimSpace(params), plan, true
}

func kpNodes(plan string) []kpNode {
	var nodes []kpNode
	for _, line := range strings.Split(plan, "\n") {
		trim := strings.TrimLeft(line, " ")
		if trim == "" {
			continue
		}
		col := len(line) - len(trim)
		if strings.Contains(trim, "(cost=") {
			text := trim
			if strings.HasPrefix(trim, "->") {
				text = strings.TrimLeft(trim[2:], " ")
				col = len(line) - len(text)
			}
			n := kpNode{indent: col}
			n.head, _, _ = strings.Cut(text, "  (cost=")
			if m := kpActual.FindStringSubmatch(text); m != nil {
				f, _ := strconv.ParseFloat(m[1], 64)
				n.rows = int64(f)
				n.loops, _ = strconv.ParseInt(m[2], 10, 64)
			} else if strings.Contains(text, "never executed") {
				n.never = true
			}
			nodes = append(nodes, n)
			continue
		}
		if strings.HasPrefix(trim, "Planning") || strings.HasPrefix(trim, "Execution Time") || strings.HasPrefix(trim, "Trigger") || strings.HasPrefix(trim, "JIT") {
			break
		}
		if len(nodes) > 0 {
			nodes[len(nodes)-1].props = append(nodes[len(nodes)-1].props, trim)
		}
	}
	return nodes
}

func kpHasCond(n kpNode) bool {
	for _, p := range n.props {
		if strings.HasPrefix(p, "Index Cond:") {
			return true
		}
	}
	return false
}

func kpAccesses(nodes []kpNode) []kpAccess {
	var out []kpAccess
	for i, n := range nodes {
		m := kpScan.FindStringSubmatch(n.head)
		if m == nil {
			continue
		}
		a := kpAccess{table: m[3], via: strings.TrimSpace(strings.SplitN(n.head, " on ", 2)[0])}
		switch m[1] {
		case "Seq Scan":
			a.kind = "seq"
		case "Index Scan", "Index Only Scan":
			a.kind = "whole"
			if kpHasCond(n) {
				a.kind = "bounded"
			}
		case "Bitmap Heap Scan":
			a.kind, a.via = "bounded", "Bitmap Heap Scan"
			saw := false
			for j := i + 1; j < len(nodes) && nodes[j].indent > n.indent; j++ {
				if strings.HasPrefix(nodes[j].head, "Bitmap Index Scan") {
					saw = true
					a.via = "Bitmap Heap Scan (" + nodes[j].head + ")"
					if !kpHasCond(nodes[j]) {
						a.kind = "whole"
					}
				}
			}
			if !saw {
				a.kind = "whole"
			}
		default:
			a.kind = "bounded"
		}
		read := n.rows
		for _, p := range n.props {
			if r := kpRemoved.FindStringSubmatch(p); r != nil {
				v, _ := strconv.ParseInt(r[1], 10, 64)
				read += v
			}
		}
		loops := n.loops
		if loops == 0 {
			loops = 1
		}
		if n.never {
			read, loops = 0, 1
		}
		a.read = read * loops
		out = append(out, a)
	}
	return out
}

func kpShape1(nodes []kpNode) string {
	var b strings.Builder
	for _, n := range nodes {
		fmt.Fprintf(&b, "%s%s\n", strings.Repeat(" ", n.indent), n.head)
		for _, p := range n.props {
			if kpDropLine.MatchString(p) {
				continue
			}
			fmt.Fprintf(&b, "%s  %s\n", strings.Repeat(" ", n.indent), p)
		}
	}
	return b.String()
}

func (l *kpLog) add(msg string) {
	text, params, plan, ok := kpParseNotice(msg)
	if !ok || kpSystem.MatchString(text) || strings.HasPrefix(text, "EXECUTE ") {
		return
	}
	nodes := kpNodes(plan)
	shape := kpShape1(nodes)
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.stmts[text]
	if s == nil {
		s = &kpStmt{text: text, shapes: map[string]*kpShape{}}
		l.stmts[text] = s
	}
	s.n++
	if params != "" {
		s.params = params
	}
	if s.shapes[shape] == nil {
		s.shapes[shape] = &kpShape{plan: plan, accesses: kpAccesses(nodes)}
	}
}

// ---- phase 1: the suites ----

// kpTemplates is a sample of the rows each store's suite left, per table.
// kpTemplate is a table's sample: its columns (the generated ones left
// out) and COPY text of up to 10 rows.
type kpTemplate struct {
	cols string
	data []byte
}

type kpTemplates struct {
	mu   sync.Mutex
	rows map[string]kpTemplate
}

type kpRun struct {
	url       string
	store     kpStore
	analyzed  bool
	seqOff    bool
	log       *kpLog
	templates *kpTemplates
	dbs       atomic.Int64
}

func (r *kpRun) open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	base := integtest.NewPool(t, r.url)
	require.NoError(t, r.store.ensure(ctx, base))
	autovacuumOffEverywhere(t, base)
	if r.analyzed {
		_, err := base.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	// phase 1 models a kept prepared statement (the mode pgx had before
	// K-23), whatever mode the pool is in
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 24*time.Hour, 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { r.log.add(n.Message) }
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		sets := []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`, `SET plan_cache_mode = force_generic_plan`}
		if r.seqOff {
			sets = append(sets, `SET enable_seqscan = off`)
		}
		for _, s := range sets {
			if _, err := c.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}
	if r.analyzed {
		var released atomic.Int64
		cfg.AfterRelease = func(*pgx.Conn) bool {
			if released.Add(1)%50 == 0 {
				_, _ = base.Exec(context.Background(), `ANALYZE`)
			}
			return true
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		r.capture(base)
		pool.Close()
	})
	return pool
}

// capture keeps up to 10 rows of each table, as JSON, for the growth.
func (r *kpRun) capture(base *pgxpool.Pool) {
	ctx := context.Background()
	rows, err := base.Query(ctx, `SELECT relname FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace`)
	if err != nil {
		return
	}
	var tables []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			tables = append(tables, n)
		}
	}
	rows.Close()
	r.templates.mu.Lock()
	defer r.templates.mu.Unlock()
	conn, err := pgx.ConnectConfig(ctx, base.Config().ConnConfig.Copy())
	if err != nil {
		return
	}
	defer conn.Close(ctx)
	for _, tb := range tables {
		if len(r.templates.rows[tb].data) > 0 {
			continue
		}
		var buf bytes.Buffer
		q := pgx.Identifier{tb}.Sanitize()
		var cols string
		if err := conn.QueryRow(ctx, `SELECT string_agg(quote_ident(attname), ', ' ORDER BY attnum) FROM pg_attribute
			WHERE attrelid = $1::regclass AND attnum > 0 AND NOT attisdropped AND attgenerated = ''`, q).Scan(&cols); err != nil {
			continue
		}
		if _, err := conn.PgConn().CopyTo(ctx, &buf, `COPY (SELECT `+cols+` FROM `+q+` ORDER BY ctid LIMIT 10) TO STDOUT`); err != nil {
			continue
		}
		if buf.Len() > 0 {
			r.templates.rows[tb] = kpTemplate{cols: cols, data: buf.Bytes()}
		}
	}
}

// kpMarked is a statement a pool-wide enable_seqscan = off would change.
type kpMarked struct {
	store    string
	state    string
	text     string
	params   string
	tables   []string
	youngVia map[string]string // table -> the young plan's access, as it reads
	offVia   map[string]string // table -> the scans-off plan's access
}

func kpStateName(analyzed bool) string {
	if analyzed {
		return "analyzed young"
	}
	return "no statistics"
}

// kpMark compares a state's scans-on and scans-off runs.
func kpMark(store, state string, on, off *kpLog) (marked []*kpMarked, seen, unmarked, tableless int) {
	var texts []string
	for t := range on.stmts {
		texts = append(texts, t)
	}
	sort.Strings(texts)
	for _, text := range texts {
		s := on.stmts[text]
		seen++
		youngBad := map[string]string{} // table -> via, for seq and whole
		var touched bool
		for _, sh := range s.shapes {
			for _, a := range sh.accesses {
				touched = true
				if a.kind == "seq" || a.kind == "whole" {
					youngBad[a.table] = a.via
				}
			}
		}
		if !touched {
			tableless++
		}
		o := off.stmts[text]
		m := &kpMarked{store: store, state: state, text: text, params: s.params, youngVia: map[string]string{}, offVia: map[string]string{}}
		if o != nil {
			for _, sh := range o.shapes {
				for _, a := range sh.accesses {
					if a.kind == "bounded" {
						if _, bad := youngBad[a.table]; bad {
							m.youngVia[a.table] = youngBad[a.table]
							m.offVia[a.table] = a.via
						}
					}
				}
			}
		}
		if len(m.offVia) == 0 {
			unmarked++
			continue
		}
		for tb := range m.offVia {
			m.tables = append(m.tables, tb)
		}
		sort.Strings(m.tables)
		marked = append(marked, m)
	}
	return
}

func kpHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:3])
}

// kpShow is a statement as a table cell: a long select list is cut, so
// the table and the condition read.
func kpShow(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		if i := strings.Index(s, " FROM "); i > 30 && strings.HasPrefix(s, "SELECT") {
			s = s[:24] + " ..." + s[i:]
		}
	}
	return kpShort(s, 140)
}

func kpShort(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n]
	}
	return strings.ReplaceAll(s, "|", "/")
}

// ---- phase 2: the growth ----

func kpParseParams(line string) ([]string, bool) {
	var out []string
	s := strings.TrimSpace(line)
	if s == "" {
		return nil, true
	}
	i := 0
	for i < len(s) {
		if s[i] != '$' {
			return nil, false
		}
		j := strings.Index(s[i:], " = ")
		if j < 0 {
			return nil, false
		}
		i += j + 3
		if strings.HasPrefix(s[i:], "NULL") {
			out = append(out, "NULL")
			i += 4
		} else {
			if i >= len(s) || s[i] != '\'' {
				return nil, false
			}
			k := i + 1
			for {
				if k >= len(s) {
					return nil, false
				}
				if s[k] == '\'' {
					if k+1 < len(s) && s[k+1] == '\'' {
						k += 2
						continue
					}
					break
				}
				k++
			}
			out = append(out, s[i:k+1])
			i = k + 1
		}
		if i < len(s) {
			if !strings.HasPrefix(s[i:], ", ") {
				return nil, false
			}
			i += 2
		}
	}
	return out, true
}

// kpGrow inserts rows into table until it holds target, varying the last
// supported column of every unique index; it returns the count.
func kpGrow(ctx context.Context, c *pgx.Conn, table string, target int, shape string) (int, error) {
	q := pgx.Identifier{table}.Sanitize()
	type col struct {
		name, typ      string
		generated, ide bool
	}
	rows, err := c.Query(ctx, `SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attgenerated <> '', a.attidentity <> ''
		FROM pg_attribute a WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, q)
	if err != nil {
		return 0, err
	}
	var cols []col
	for rows.Next() {
		var cc col
		if err := rows.Scan(&cc.name, &cc.typ, &cc.generated, &cc.ide); err != nil {
			return 0, err
		}
		cols = append(cols, cc)
	}
	rows.Close()
	supported := func(typ string) bool {
		switch {
		case strings.HasPrefix(typ, "text"), strings.HasPrefix(typ, "character"), strings.HasPrefix(typ, "citext"),
			typ == "bigint", typ == "integer", typ == "uuid", strings.HasPrefix(typ, "timestamp"):
			return true
		}
		return false
	}
	byName := map[string]col{}
	for _, cc := range cols {
		byName[cc.name] = cc
	}
	vary := map[string]bool{}
	ir, err := c.Query(ctx, `SELECT array_agg(a.attname ORDER BY k.ord) FROM pg_index i
		CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		WHERE i.indrelid = $1::regclass AND i.indisunique GROUP BY i.indexrelid`, q)
	if err != nil {
		return 0, err
	}
	for ir.Next() {
		var names []string
		if err := ir.Scan(&names); err != nil {
			return 0, err
		}
		for _, name := range kpVaried(names, shape) {
			if supported(byName[name].typ) {
				vary[name] = true
			}
		}
	}
	ir.Close()
	var have int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM `+q).Scan(&have); err != nil {
		return 0, err
	}
	if have == 0 {
		return 0, fmt.Errorf("no row of %s to copy", table)
	}
	var names, exprs []string
	for _, cc := range cols {
		if cc.generated {
			continue
		}
		id := pgx.Identifier{cc.name}.Sanitize()
		names = append(names, id)
		e := "tpl." + id
		if vary[cc.name] {
			switch {
			case strings.HasPrefix(cc.typ, "text"), strings.HasPrefix(cc.typ, "character"), strings.HasPrefix(cc.typ, "citext"):
				e = "(substr(tpl." + id + ", 1, 8) || '~' || g)::" + cc.typ
			case cc.typ == "bigint" || cc.typ == "integer":
				e = "(tpl." + id + " + 1000000 + g)::" + cc.typ
			case cc.typ == "uuid":
				e = "md5(g::text || 'kp')::uuid"
			case strings.HasPrefix(cc.typ, "timestamp"):
				e = "tpl." + id + " + g * interval '1 millisecond'"
			}
		}
		exprs = append(exprs, e)
	}
	// the template is the table's first row; ON CONFLICT DO NOTHING keeps
	// the insert going past a unique index the variation did not reach
	sql := fmt.Sprintf(`INSERT INTO %s (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM generate_series(1, $1) g,
		(SELECT * FROM %s ORDER BY ctid LIMIT 1) tpl ON CONFLICT DO NOTHING`, q, strings.Join(names, ", "), strings.Join(exprs, ", "), q)
	if target > have {
		if _, err := c.Exec(ctx, sql, target-have); err != nil {
			return have, err
		}
	}
	var now int
	if err := c.QueryRow(ctx, `SELECT count(*) FROM `+q).Scan(&now); err != nil {
		return 0, err
	}
	return now, nil
}

// kpHeldMode is the held connection's plan_cache_mode: the pool's own (""),
// or force_generic_plan when ARBOR_KEPT_PLANS_HELD=generic.
func kpHeldMode() string {
	if os.Getenv("ARBOR_KEPT_PLANS_HELD") == "generic" {
		return "force_generic_plan"
	}
	return ""
}

// kpShapes are the growths a run measures: ARBOR_KEPT_PLANS_VARY names one
// ("", all or last); unset, both the default and last, since each finds kept
// plans the other does not (the history run of 2026-12-18 in the pre-K-23
// mode: the default 164, last 149, 10 found by last alone, 25 by the default
// alone; last's keyed statements may match every copy, which the rule,
// judging rows on both connections alike, does not mind).
func kpShapes() []string {
	if v, ok := os.LookupEnv("ARBOR_KEPT_PLANS_VARY"); ok {
		return []string{v}
	}
	return []string{"", "last"}
}

// kpShapeName names a growth shape in the logs.
func kpShapeName(shape string) string {
	if shape == "" {
		return "past-leading"
	}
	return shape
}

// kpVaried names the columns of one unique index the growth varies. By
// default every column but the first: the copies share the index's leading
// part (an app, a partition), so the young statistics see one value cover the
// table, which is the skew a kept plan is made from, while every key past it
// is the copies' own, so a statement keyed beyond the first column (a delete
// of one eval by app and name) reaches the rows the suite left and no copy,
// whichever row the copies were made from. A one-column index varies its
// column. ARBOR_KEPT_PLANS_VARY=all varies every column; =last only the
// last (the growth before 2026-12-18, under which a keyed delete matched
// every copy when the logged parameters were the template row's).
func kpVaried(index []string, mode string) []string {
	switch {
	case len(index) == 0:
		return nil
	case mode == "all" || len(index) == 1:
		return index
	case mode == "last":
		return index[len(index)-1:]
	}
	return index[1:]
}

func kpConn(ctx context.Context, cfg *pgx.ConnConfig, notices func(string)) (*pgx.Conn, error) {
	return kpConnMode(ctx, cfg, notices, "")
}

// kpConnMode is kpConn with a plan_cache_mode named, or "" for the pool's
// own (the exec mode cfg carries and the server's default plan_cache_mode).
func kpConnMode(ctx context.Context, cfg *pgx.ConnConfig, notices func(string), mode string) (*pgx.Conn, error) {
	cc := cfg.Copy()
	cc.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if notices != nil {
			notices(n.Message)
		}
	}
	c, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return nil, err
	}
	for _, s := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`, `SET statement_timeout = '30s'`, `SET session_replication_role = replica`} {
		if _, err := c.Exec(ctx, s); err != nil {
			return nil, err
		}
	}
	if mode != "" {
		if _, err := c.Exec(ctx, `SET plan_cache_mode = `+mode); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// kpUnquote is a logged parameter literal ('text', ” for a quote, or NULL)
// as the value to send.
func kpUnquote(lit string) any {
	if lit == "NULL" {
		return nil
	}
	return strings.ReplaceAll(lit[1:len(lit)-1], "''", "'")
}

// kpExecArgs runs the statement with its parameters on c's default exec
// mode, in a transaction rolled back when it writes.
func kpExecArgs(ctx context.Context, c *pgx.Conn, dml bool, sql string, args []any) error {
	if dml {
		if _, err := c.Exec(ctx, "BEGIN"); err != nil {
			return err
		}
		defer func() { _, _ = c.Exec(ctx, "ROLLBACK") }()
	}
	rows, err := c.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	rows.Close()
	return rows.Err()
}

func kpExec(ctx context.Context, c *pgx.Conn, dml bool, sql string) error {
	if dml {
		if _, err := c.Exec(ctx, "BEGIN"); err != nil {
			return err
		}
		defer func() { _, _ = c.Exec(ctx, "ROLLBACK") }()
	}
	rows, err := c.Query(ctx, sql, pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	rows.Close()
	return rows.Err()
}

type kpResult struct {
	m                   *kpMarked
	heldMS, freshMS     float64
	genMS               float64 // a fresh connection's generic plan (force_generic_plan), the baseline of a statement slow on a fresh connection too
	genCut              string
	heldRead, freshRead int64
	heldVia, freshVia   string
	heldCut, freshCut   string
	tableRows           map[string]int
	note                string
}

func kpMeasure(t *testing.T, url string, store kpStore, analyzed bool, marked []*kpMarked, tpl *kpTemplates, target int, shape string) []*kpResult {
	ctx := context.Background()
	base := integtest.NewPool(t, url)
	require.NoError(t, store.ensure(ctx, base))
	autovacuumOffEverywhere(t, base)
	admin, err := pgx.ConnectConfig(ctx, base.Config().ConnConfig.Copy())
	require.NoError(t, err)
	t.Cleanup(func() { admin.Close(ctx) })
	_, err = admin.Exec(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)
	var results []*kpResult
	tableSet := map[string]bool{}
	for _, m := range marked {
		for _, tb := range m.tables {
			tableSet[tb] = true
		}
	}
	// the rows the suite left (COPY text, so a JSON null in a jsonb column
	// and an identity column come through as they are)
	tpl.mu.Lock()
	for tb := range tableSet {
		if tp := tpl.rows[tb]; len(tp.data) > 0 {
			if _, err := admin.PgConn().CopyFrom(ctx, bytes.NewReader(tp.data), `COPY `+pgx.Identifier{tb}.Sanitize()+` (`+tp.cols+`) FROM STDIN`); err != nil {
				t.Logf("KeptPlan template rows of %s: %v", tb, err)
			}
		}
	}
	tpl.mu.Unlock()
	if analyzed {
		_, err := admin.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	var mu sync.Mutex
	var notices []string
	collect := func(s string) { mu.Lock(); notices = append(notices, s); mu.Unlock() }
	// ARBOR_KEPT_PLANS_HELD=generic gives the held connection the plan
	// cache mode a connection had before K-23 (force_generic_plan: the plan
	// a kept prepared statement settled on), which is how the rule is shown
	// to catch the plans K-23 was written for (the history run)
	held, err := kpConnMode(ctx, base.Config().ConnConfig, collect, kpHeldMode())
	require.NoError(t, err)
	t.Cleanup(func() { held.Close(ctx) })
	type prep struct {
		r     *kpResult
		name  string
		call  string
		dml   bool
		ready bool
		args  []any
		text  string
	}
	// describe: the held and the fresh connections send the statement with
	// its parameters on the exec mode the pool's configuration gave them
	// (cache_describe); the generic connection's baseline is the prepared
	// statement by EXECUTE
	// ARBOR_KEPT_PLANS_PREPARE=1 is the harness as it was before K-23: the
	// held connection PREPAREs while the tables are young and EXECUTEs the
	// plan it kept, the fresh one PREPAREs after the growth (the history
	// run that accounts for K-23's count statement by statement)
	describe := os.Getenv("ARBOR_KEPT_PLANS_PREPARE") != "1"
	run := func(p *prep, c *pgx.Conn, gen bool) error {
		if describe && !gen {
			return kpExecArgs(ctx, c, p.dml, p.text, p.args)
		}
		return kpExec(ctx, c, p.dml, p.call)
	}
	var preps []*prep
	for i, m := range marked {
		r := &kpResult{m: m, tableRows: map[string]int{}}
		results = append(results, r)
		p := &prep{r: r, name: fmt.Sprintf("kp_%d", i)}
		preps = append(preps, p)
		lits, ok := kpParseParams(m.params)
		if !ok {
			r.note = "its logged parameters could not be read back"
			continue
		}
		if describe {
			p.text = m.text
			for _, l := range lits {
				p.args = append(p.args, kpUnquote(l))
			}
		} else if _, err := held.Exec(ctx, "PREPARE "+p.name+" AS "+m.text); err != nil {
			r.note = "could not be prepared by text: " + kpShort(err.Error(), 100)
			continue
		}
		p.call = "EXECUTE " + p.name
		if len(lits) > 0 {
			p.call += "(" + strings.Join(lits, ", ") + ")"
		}
		up := strings.ToUpper(strings.TrimSpace(m.text))
		p.dml = strings.HasPrefix(up, "INSERT") || strings.HasPrefix(up, "UPDATE") || strings.HasPrefix(up, "DELETE") || strings.HasPrefix(up, "WITH")
		if err := run(p, held, false); err != nil {
			r.note = "did not run with its logged parameters: " + kpShort(err.Error(), 100)
			continue
		}
		_ = run(p, held, false)
		p.ready = true
	}
	grown := map[string]int{}
	growErr := map[string]string{}
	var gtables []string
	for tb := range tableSet {
		gtables = append(gtables, tb)
	}
	sort.Strings(gtables)
	for _, tb := range gtables {
		n, err := kpGrow(ctx, admin, tb, target, shape)
		if err != nil {
			growErr[tb] = kpShort(err.Error(), 120)
			continue
		}
		grown[tb] = n
	}
	fresh, err := kpConn(ctx, base.Config().ConnConfig, collect)
	require.NoError(t, err)
	t.Cleanup(func() { fresh.Close(ctx) })
	var gen *pgx.Conn
	if describe {
		gen, err = kpConnMode(ctx, base.Config().ConnConfig, collect, "force_generic_plan")
		require.NoError(t, err)
		t.Cleanup(func() { gen.Close(ctx) })
	}
	for _, p := range preps {
		r := p.r
		for _, tb := range r.m.tables {
			if e, bad := growErr[tb]; bad && r.note == "" {
				r.note = "table " + tb + " could not be grown: " + e
			}
			r.tableRows[tb] = grown[tb]
		}
		if !p.ready || r.note != "" {
			continue
		}
		if describe {
			if _, err := gen.Exec(ctx, "PREPARE "+p.name+" AS "+r.m.text); err != nil {
				r.note = "fresh generic connection: " + kpShort(err.Error(), 100)
				continue
			}
		} else if _, err := fresh.Exec(ctx, "PREPARE "+p.name+" AS "+r.m.text); err != nil {
			r.note = "fresh connection: " + kpShort(err.Error(), 100)
			continue
		}
		// interleaved times the connections in turn, round by round (held,
		// fresh, generic, then again), so what one run leaves behind (the
		// hint bits of the rows a rolled-back write touched, a page brought
		// into the cache) and what the machine is doing fall on every
		// connection alike; a call past statement_timeout (30 s) is cancelled
		// and recorded as "cancelled at 30 s", not repeated. The times are
		// reported, not judged (kpWorse judges the plans' work).
		interleaved := func(cs []*pgx.Conn) ([]string, []float64, error) {
			names := []string{"held", "fresh", "fresh generic"}
			cuts := make([]string, len(cs))
			ds := make([][]time.Duration, len(cs))
			for k, c := range cs { // warm-up: the fresh connections plan here
				if err := run(p, c, c == gen); err != nil {
					if strings.Contains(err.Error(), "57014") || strings.Contains(err.Error(), "statement timeout") {
						cuts[k] = "cancelled at 30 s"
						continue
					}
					return nil, nil, fmt.Errorf("%s run: %s", names[k], kpShort(err.Error(), 100))
				}
			}
			for range 20 {
				for k, c := range cs {
					if cuts[k] != "" {
						continue
					}
					began := time.Now()
					if err := run(p, c, c == gen); err != nil {
						return nil, nil, fmt.Errorf("%s run: %s", names[k], kpShort(err.Error(), 100))
					}
					ds[k] = append(ds[k], time.Since(began))
				}
			}
			mss := make([]float64, len(cs))
			for k := range cs {
				if cuts[k] != "" {
					mss[k] = 30000
					continue
				}
				mss[k] = float64(median(ds[k]).Microseconds()) / 1000
			}
			return cuts, mss, nil
		}
		explained := func(c *pgx.Conn) (int64, string) {
			mu.Lock()
			notices = nil
			mu.Unlock()
			_, _ = c.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
			_ = run(p, c, c == gen)
			_, _ = c.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
			mu.Lock()
			defer mu.Unlock()
			var read int64
			var via []string
			for _, n := range notices {
				_, _, plan, ok := kpParseNotice(n)
				if !ok {
					continue
				}
				for _, a := range kpAccesses(kpNodes(plan)) {
					for _, tb := range r.m.tables {
						if a.table == tb {
							read += a.read
							via = append(via, fmt.Sprintf("%s: %s", tb, a.via))
						}
					}
				}
			}
			return read, strings.Join(via, "; ")
		}
		conns := []*pgx.Conn{held, fresh}
		if describe {
			conns = append(conns, gen)
		}
		cuts, mss, err := interleaved(conns)
		if err != nil {
			r.note = err.Error()
			continue
		}
		r.heldCut, r.freshCut = cuts[0], cuts[1]
		r.heldMS, r.freshMS = mss[0], mss[1]
		if describe {
			r.genCut, r.genMS = cuts[2], mss[2]
		}
		if r.heldCut == "" {
			r.heldRead, r.heldVia = explained(held)
		}
		if r.freshCut == "" {
			r.freshRead, r.freshVia = explained(fresh)
		}
	}
	return results
}

// kpUptime is the machine's load average line.

func autovacuumOffEverywhere(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `DO $$ DECLARE r record; BEGIN
		FOR r IN SELECT relname FROM pg_class WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace LOOP
			EXECUTE format('ALTER TABLE %I SET (autovacuum_enabled = false, toast.autovacuum_enabled = false)', r.relname);
		END LOOP; END $$`)
	require.NoError(t, err)
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

// kpSlow says a median is at least twice the base and at least 0.5 ms more.
// It is reported, never judged: one wall-clock median against another on a
// shared runner measures the runner as much as the plan (2026-12-18: a
// keyed delete held 162 ms against 70 ms fresh with the same plan reading
// the same rows, the held connection timed first after a rolled-back write).
func kpSlow(held, base float64) bool { return held >= 2*base && held-base >= 0.5 }

// kpMaxUnmeasurable is how many statements may time out on both the held
// and the fresh connection in one run (none did on 2026-12-18, in either
// shape or mode): a statement nobody can measure is not a pass, so more
// than this fails the run, naming them.
const kpMaxUnmeasurable = 2

// kpMinExtraRows is the floor under kpWorse's ratio: a plan that reads a
// few rows more is not a plan kept from the young tables.
const kpMinExtraRows = 1000

// kpWorse is the rule, on the work the plans do, which no load on the
// machine changes: the held connection's plan is worse than a fresh one's
// when it timed out and the fresh did not, or when it reads at least twice
// the rows and kpMinExtraRows more (rows returned and removed by a filter,
// over every table the statement reads, from EXPLAIN ANALYZE). The access
// kinds explain a failure; they do not make one: a held scan reading the
// rows a fresh bitmap scan reads is the same work (the history run,
// 2026-12-18: catalog's #396def, 100,000 rows against 99,999), and a held
// index bounded by the wrong key reads the table where a fresh one reads
// nothing (catalog's #f8c345: both bounded). It answers why, or "".
func kpWorse(r *kpResult) string {
	if r.heldCut != "" && r.freshCut == "" {
		return "the held run " + r.heldCut + ", the fresh did not"
	}
	if r.heldCut != "" || r.freshCut != "" {
		return ""
	}
	if r.heldRead >= 2*r.freshRead && r.heldRead-r.freshRead >= kpMinExtraRows {
		return fmt.Sprintf("held read %d rows, fresh %d", r.heldRead, r.freshRead)
	}
	return ""
}

func kpUptime() string {
	out, err := exec.Command("uptime").Output()
	if err != nil {
		return "uptime: " + err.Error()
	}
	return strings.TrimSpace(string(out))
}

func TestNoStatementOfThePlanesOrModulesIsSlowerKeptThanFresh(t *testing.T) {
	if os.Getenv("ARBOR_KEPT_PLANS") != "full" {
		t.Skip("set ARBOR_KEPT_PLANS=full to run it (minutes; the nightly job's)")
	}
	url := adminURL
	target := 100000
	if v := os.Getenv("ARBOR_KEPT_PLANS_ROWS"); v != "" {
		var err error
		target, err = strconv.Atoi(v)
		require.NoError(t, err)
	}
	only := map[string]bool{}
	for _, s := range strings.Split(os.Getenv("ARBOR_KEPT_PLANS_STORES"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			only[s] = true
		}
	}
	t.Logf("kept plans: load average at the start: %s", kpUptime())
	var measured, notMeasured, slowFresh, unlisted int
	var unmeasurable []string
	var failures []string
	for _, st := range kpStores() {
		if len(only) > 0 && !only[st.name] {
			continue
		}
		tpl := &kpTemplates{rows: map[string]kpTemplate{}}
		logs := map[string]*kpLog{}
		for _, analyzed := range []bool{false, true} {
			for _, off := range []bool{false, true} {
				key := fmt.Sprintf("%v/%v", analyzed, off)
				run := &kpRun{url: url, store: st, analyzed: analyzed, seqOff: off, log: newKeptPlanLog(), templates: tpl}
				logs[key] = run.log
				t.Run(fmt.Sprintf("%s/%s/seqscan_off=%v", st.name, kpStateName(analyzed), off), func(t *testing.T) { st.run(t, run.open) })
			}
		}
		for _, analyzed := range []bool{false, true} {
			state := kpStateName(analyzed)
			marked, seen, _, _ := kpMark(st.name, state, logs[fmt.Sprintf("%v/false", analyzed)], logs[fmt.Sprintf("%v/true", analyzed)])
			t.Logf("kept plans: %s, %s: %d statements seen, %d marked", st.name, state, seen, len(marked))
			if len(marked) == 0 {
				continue
			}
			for _, shape := range kpShapes() {
				var results []*kpResult
				t.Run(st.name+"/"+state+"/grown/"+kpShapeName(shape), func(t *testing.T) {
					results = kpMeasure(t, url, st, analyzed, marked, tpl, target, shape)
				})
				for _, r := range results {
					if r.note != "" {
						notMeasured++
						t.Logf("kept plans: %s, %s %s, #%s not measured: %s", st.name, state, kpShapeName(shape), kpHash(r.m.text), r.note)
						continue
					}
					measured++
					line := fmt.Sprintf("%s | %s | #%s | held %.3f ms | fresh %.3f ms | fresh generic %.3f ms | %s", st.name, state+" "+kpShapeName(shape), kpHash(r.m.text), r.heldMS, r.freshMS, r.genMS, kpShow(r.m.text))
					line += fmt.Sprintf(" | read: held %d rows (%s), fresh %d rows (%s)", r.heldRead, r.heldVia, r.freshRead, r.freshVia)
					t.Log("kept plans: " + line)
					if r.heldCut != "" && r.freshCut != "" {
						// timed out on both connections: no plan was measured,
						// which is not a pass (kpMaxUnmeasurable)
						unmeasurable = append(unmeasurable, line)
						t.Logf("kept plans unmeasurable: %s | held %s, fresh %s", line, r.heldCut, r.freshCut)
					}
					if why := kpWorse(r); why != "" {
						failures = append(failures, line+" | "+why)
					} else if kpSlow(r.heldMS, r.freshMS) {
						// one line a night's log can be grepped and trended by
						// (store, state, hash): a cost the plan does not show (a
						// cache, hint bits) that grows night over night is seen
						t.Logf("kept plans clock: %s | %s | #%s | held %.3f ms | fresh %.3f ms | ratio %.2f | rows held %d fresh %d | not judged: the same work",
							st.name, state+" "+kpShapeName(shape), kpHash(r.m.text), r.heldMS, r.freshMS, r.heldMS/r.freshMS, r.heldRead, r.freshRead)
					}
					if kpSlow(r.freshMS, r.genMS) {
						slowFresh++
						if _, ok := keptPlanStatisticsDriven[st.name+" | #"+kpHash(r.m.text)]; !ok {
							unlisted++
							t.Logf("kept plans: slow on a fresh connection too, not in keptPlanStatisticsDriven: %q", st.name+" | #"+kpHash(r.m.text))
						}
					}
				}
			}
		}
	}
	t.Logf("kept plans: %d statements measured, %d not measured, %d slower kept than fresh, %d slow on a fresh connection too (%d not listed); load average at the end: %s",
		measured, notMeasured, len(failures), slowFresh, unlisted, kpUptime())
	assert.Empty(t, failures, "statements whose kept plan does more work than a fresh one's (kpWorse)")
	t.Logf("kept plans: %d unmeasurable (timed out on both connections; at most %d allowed)", len(unmeasurable), kpMaxUnmeasurable)
	assert.LessOrEqual(t, len(unmeasurable), kpMaxUnmeasurable, "statements that timed out on both connections, so no plan of theirs was judged: %v", unmeasurable)
}

// The rule judges the plans' work, never the clock. The fixtures are real:
// the night's #8bc0c9 (2026-12-18), and the history run's (2026-12-18, the
// held connection on force_generic_plan, the plan a kept prepared statement
// settled on before K-23, every store grown to 100,000 rows): every kept
// plan K-23's harness would still find fails, at any load; the two the clock
// judged wrongly, one each way, do not.
func TestTheKeptPlanRuleJudgesWorkNotTime(t *testing.T) {
	type fixture struct {
		name                string
		heldMS, freshMS     float64
		heldRead, freshRead int64
		worse               bool
	}
	for _, f := range []fixture{
		// kept plans K-23 was written to catch (the history run)
		{"catalog #f8c345 EXISTS catalog_revision by (app, publish_key): held pkey index, fresh publish_key index", 6.938, 0.130, 100000, 0, true},
		{"artifacts #96d845, analyzed young", 10.80, 0.24, 100000, 0, true},
		{"artifacts #658ab7, analyzed young", 7.66, 0.19, 100000, 0, true},
		{"artifacts #7db05e, analyzed young", 7.77, 0.29, 100000, 0, true},
		{"coding #ec2bcd DELETE coding_wait by (actor, id): held actor bitmap, fresh id index", 5.233, 0.251, 99999, 1, true},
		{"quality #0116f3, analyzed young", 8.86, 0.25, 99999, 0, true},
		{"quality #f89361 quality_case by (app, experiment, benchmark): held origin index, fresh owner index", 19.236, 0.255, 99999, 0, true},
		// the pre-K-23 harness (PREPARE while young, force_generic_plan): a
		// kept plan reading twice the rows the clock did not see
		{"memory #c0f433, pre-K-23 harness: held 200,000 rows, fresh 100,000, held no slower by the clock", 143.379, 183.202, 200000, 100000, true},
		// the clock's mistakes: the same work held and fresh
		{"quality #8bc0c9 DELETE quality_eval by (app, name), the night's: the same pkey scan, held timed first", 162.141, 70.449, 100000, 100000, false},
		{"quality #b86edb quality_grade by (app, eval, session): held index 100,000 rows, fresh parallel scan 99,999", 13.332, 6.428, 100000, 99999, false},
		{"catalog #396def catalog_app_spend_hour: held seq scan, fresh bitmap, the same rows", 41.300, 40.269, 100000, 99999, false},
		// the floor and the ratio
		{"twice the rows and 1,000 more", 1, 1, 5000, 2000, true},
		{"under the floor", 1, 1, 900, 3, false},
		{"1.9 times the rows", 1, 1, 19000, 10000, false},
	} {
		r := &kpResult{heldMS: f.heldMS, freshMS: f.freshMS, heldRead: f.heldRead, freshRead: f.freshRead}
		assert.Equal(t, f.worse, kpWorse(r) != "", f.name)
	}
	assert.True(t, kpSlow(162.141, 70.449), "the clock's rule failed the night's #8bc0c9")

	// catalog #74c3dc in the pre-K-23 harness: the held plan ran past the
	// 30 s statement timeout, the fresh one took 123 ms
	cut := &kpResult{heldCut: "cancelled at 30 s", freshMS: 123.355}
	assert.NotEmpty(t, kpWorse(cut), "a held run that times out where the fresh does not fails")
	both := &kpResult{heldCut: "cancelled at 30 s", freshCut: "cancelled at 30 s"}
	assert.Empty(t, kpWorse(both), "both timed out: the same plan or no telling")
}

// The growth's varied columns: past the first by default, so the copies
// share the leading key and no key beyond it.
func TestTheGrowthVariesEveryKeyPastTheLeadingOne(t *testing.T) {
	assert.Equal(t, []string{"name", "version"}, kpVaried([]string{"app", "name", "version"}, ""))
	assert.Equal(t, []string{"id"}, kpVaried([]string{"id"}, ""))
	assert.Equal(t, []string{"app", "name", "version"}, kpVaried([]string{"app", "name", "version"}, "all"))
	assert.Equal(t, []string{"version"}, kpVaried([]string{"app", "name", "version"}, "last"))
	assert.Empty(t, kpVaried(nil, ""))
}

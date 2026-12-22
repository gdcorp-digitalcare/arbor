//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTheYoungPlansOfEveryProcedureUsedGrown is the survey of "planned
// young, used grown" (docs/read-write.md §4.6, *A plan made young and
// kept*): a connection plans every procedure of 002_procs.sql that reads a
// table, and the store's own Go statements, while the database is young
// (youngSeed: three sessions, every table a page or two), with no
// statistics or after an ANALYZE there, calling each probe keptCalls times
// so it keeps what it keeps; then the database grows a few hundred times
// through other connections (the seeder's sessions, every body distinct,
// autovacuum off on every table since before the first row, no ANALYZE),
// and the same connection runs each probe once more, auto_explain logging
// every statement's plan as run. For each statement, every read of a table
// is its rows out plus the rows its filters removed, times its loops,
// against the table's rows after the growth: a statement is red when one
// loop of one of its reads takes at least a tenth of a table (and at least
// 200 rows in all), or when it runs a sequential scan of a table holding
// 200 rows or more (one that stops at its first match reads as far as its
// row happens to lie): the share a sequential scan takes and an index probe
// of one session's rows does not (the subject's own rows are under 2% of
// every table but session, where it is one row of about 400). The rows a
// read of one session is bounded by are the subject's own rows of each
// table (ownRows) and what it returns; the statements that read past twice
// their own rows (and 100 more) are logged beside, not asserted. The same
// probes then run on a fresh connection in the grown database with the
// statistics still the young ones, and on another after an ANALYZE of the
// grown database, keptCalls times each: a cell red on the held connection
// alone is a plan made young and kept; red on the fresh one too, a plan the
// young statistics make whenever it is planned; red after the ANALYZE as
// well, a read no plan avoids at this size (no index serves it).
//
// The survey's own connection keeps its temporary schema from the start
// (newHeld): a probe that forks makes a temporary table, and a connection's
// first one creates its temporary schema, which invalidates every plan the
// connection holds; rolled back, the schema would go with it, and every
// fork would replan every statement (before it did, the survey found 81
// red cells, most of them plans made grown).
//
// The probes and their subject's shape are probes() and chat; the
// statements a probe ran are named by the function they ran in (the
// notice's context) and their text's first 90 characters. The test logs
// every cell, and asserts only that the red cells are youngPlanRed
// (youngplan_red_test.go), the family's extent: a cell that turns red or
// green either way fails it, and the list is updated with the reason.
//
// Two more states run the pump's read, the heals and the sweeper's read
// alone, which have the VACUUM-mid-seed probe already
// (TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize and its
// siblings): the young connection's plans are made again after the test's
// own VACUUM of every table they read at round 2 of the growth's 20, and
// used at its end.
//
// Two modes (surveyMode): by default, as on every push, the survey runs
// the probes of a commit's path and of the claims and the poll alone
// (perPushPaths), in the two states that run them, and asserts the
// verdicts youngPlanRed gives per push; with ARBOR_PLAN_SURVEY=full (the
// nightly, and a change under store/postgres) it runs every probe in
// every state and asserts the whole list.
//
// YOUNG_PLAN_SESSIONS (default surveySessions) is the grown database's
// sessions; the list is asserted at the default only.
func TestTheYoungPlansOfEveryProcedureUsedGrown(t *testing.T) {
	sessions := surveySessions
	if v := os.Getenv("YOUNG_PLAN_SESSIONS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		sessions = n
	}
	full := surveyMode()
	all := probes()
	if !full {
		var some []probe
		for _, p := range all {
			if perPushPaths[p.path] {
				some = append(some, p)
			}
		}
		all = some
		t.Logf("the survey's per-push subset: the probes of %s and %s (%d of %d), the states with no statistics and analyzed young; "+
			"set ARBOR_PLAN_SURVEY=full to run the whole grid", pathCommit[2:], pathClaims[2:], len(all), len(probes()))
	}
	var streamProbes []probe
	for _, p := range all {
		if p.path == pathStreams && !strings.Contains(p.name, "general") && !strings.Contains(p.name, "OutsideSince") {
			streamProbes = append(streamProbes, p)
		}
	}
	type state struct {
		name    string
		analyze bool
		vacuum  bool
	}
	states := []state{{"no statistics", false, false}, {"analyzed young", true, false},
		{"no statistics, VACUUM at round 2", false, true}, {"analyzed young, VACUUM at round 2", true, true}}
	got := map[string]string{}
	results := map[string]surveyResult{}
	var table, times strings.Builder
	table.WriteString("| Function | Statement | State | Held | Its worst read (share of the table one loop reads) | Past its own rows, held | Fresh | Its worst read | Analyzed grown | Its worst read | Probes |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	times.WriteString("| Probe | Path | State | Held (ms) | Fresh (ms) | Analyzed grown (ms) |\n|---|---|---|---|---|---|\n")
	for _, st := range states {
		ps := all
		if st.vacuum {
			ps = streamProbes
		}
		if len(ps) == 0 {
			continue
		}
		t.Run(st.name, func(t *testing.T) {
			r := surveyState(t, ps, sessions, st.analyze, st.vacuum)
			results[st.name] = r
			for _, k := range sortedKeys(mergeKeys(r.cells[:]...)) {
				h, f, g := r.cells[0][k], r.cells[1][k], r.cells[2][k]
				var where []string
				for i, c := range []*cellOf{h, f, g} {
					if c != nil && c.red {
						where = append(where, columns[i])
					}
				}
				if len(where) > 0 {
					got[st.name+" | "+k] = "red: " + strings.Join(where, ", ")
				}
				fn, stmt, _ := strings.Cut(k, " | ")
				table.WriteString(fmt.Sprintf("| %s | `%s` | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", fn, strings.ReplaceAll(stmt, "|", "\\|"), st.name,
					cellVerdict(h), cellWorst(h), cellPast(h), cellVerdict(f), cellWorst(f), cellVerdict(g), cellWorst(g), cellWho(h, f, g)))
			}
			for _, p := range ps {
				times.WriteString(fmt.Sprintf("| %s | %s | %s | %.2f | %.2f | %.2f |\n", p.name, p.path[2:], st.name, r.ms[0][p.name], r.ms[1][p.name], r.ms[2][p.name]))
			}
		})
	}
	t.Logf("SURVEY the statements:\n%s", table.String())
	t.Logf("SURVEY the probes' times (for information, never asserted):\n%s", times.String())
	var b strings.Builder
	for _, k := range sortedKeys(got) {
		b.WriteString(fmt.Sprintf("\t%q: %q,\n", k, got[k]))
	}
	t.Logf("SURVEY the red cells, as youngPlanRed holds them:\n%s", b.String())
	if sessions == surveySessions {
		want := expectedRed(t, full)
		if full {
			heightDecides(t, want, watchedState, results[watchedState])
		}
		assert.Equal(t, want, got, "the red cells of the survey are the family's extent (youngplan_red_test.go): a change either way is a finding")
	}
}

// surveyMode is whether the survey runs its whole grid: ARBOR_PLAN_SURVEY
// set to full; otherwise its per-push subset.
func surveyMode() bool { return os.Getenv("ARBOR_PLAN_SURVEY") == "full" }

// perPushPaths are the paths whose probes the per-push survey runs.
var perPushPaths = map[string]bool{pathCommit: true, pathClaims: true}

// expectedRed is youngPlanRed as the survey compares it: each cell's
// verdict on the whole grid (its value's first part; "green" for a cell
// red per push alone), or (full false) its verdict per push, for the cells
// that give one (a last part "per push: " and the verdict). Each value
// gives one of redReasons as its second part.
func expectedRed(t *testing.T, full bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, v := range youngPlanRed {
		parts := strings.Split(v, "; ")
		require.True(t, len(parts) == 2 || len(parts) == 3, "%s: the value is its verdict, its reason and, for a cell asserted per push, its verdict there", k)
		require.Contains(t, redReasons, parts[1], "%s: the reason is one of redReasons", k)
		perPush := ""
		if len(parts) == 3 {
			var ok bool
			perPush, ok = strings.CutPrefix(parts[2], perPushMark+": ")
			require.True(t, ok && strings.HasPrefix(perPush, "red: "), "%s: the third part is %q and a verdict", k, perPushMark+": ")
		}
		switch {
		case full && parts[0] != "green":
			out[k] = parts[0]
		case !full && perPush != "":
			out[k] = perPush
		}
	}
	return out
}

// surveySessions is the grown database's sessions by default: about 400
// sessions, 2,000 agents, 8,000 outbox rows, 10,000 messages and 18,000
// bodies, a few hundred times the young database.
const surveySessions = 400

// columns are the three connections a cell is read on: the one that
// planned young, a fresh one in the grown database with the young
// statistics, and a fresh one after an ANALYZE of the grown database.
var columns = [3]string{"held", "fresh", "analyzed grown"}

// surveyResult is one state's cells and times, by column.
type surveyResult struct {
	cells [3]map[string]*cellOf
	ms    [3]map[string]float64
	// pkeyStartup is the startup cost of the page read's index path on
	// session_pkey on the held and the fresh connection (sessionPkeyHeight),
	// each its own; -1 when not read (a state other than analyzed young, or
	// no such path found).
	pkeyStartup [2]float64
}

func mergeKeys(ms ...map[string]*cellOf) map[string]bool {
	out := map[string]bool{}
	for _, m := range ms {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

func cellVerdict(c *cellOf) string {
	switch {
	case c == nil:
		return "not run"
	case c.red:
		return "**RED**"
	}
	return "green"
}

func cellWorst(c *cellOf) string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%s (%.1f%%)", c.worst, 100*c.share)
}

func cellPast(c *cellOf) string {
	if c == nil || c.pastOwn < 0 {
		return ""
	}
	return fmt.Sprintf("%s, its own %s", c.past, fmtN(c.pastOwn))
}

func cellWho(cs ...*cellOf) string {
	who := map[string]bool{}
	for _, c := range cs {
		if c != nil {
			for k := range c.who {
				who[k] = true
			}
		}
	}
	return strings.Join(sortedKeys(who), "; ")
}

// surveyState is one state of the survey: the young database (statistics
// as analyze says), the held connection's plans kept there, the growth, and
// the cells and each probe's time on the held connection, on a fresh one
// with the young statistics, and on a fresh one after an ANALYZE of the
// grown database.
func surveyState(t *testing.T, ps []probe, sessions int, analyze, vacuum bool) surveyResult {
	ctx := context.Background()
	pool := newPlanPool(t)
	sd := newSeeder(t, pool)
	y0 := sd.young(t)
	steady := func() {
		if analyze {
			analyzedByTheTest(t, pool)
		} else {
			neverAnalyzed(t, pool)
		}
	}
	if analyze {
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	steady()
	t.Logf("the young database: %s", sizes(t, pool))
	// the connection that reads the height at the young moment, opened
	// before the held connection plans anything: a new connection makes its
	// temporary schema (newHeld), a change of pg_namespace whose
	// invalidation reaches every backend and would discard the held
	// connection's kept plans
	var youngC *held
	if analyze && !vacuum {
		youngC = newHeld(t, pool)
	}
	h := newHeld(t, pool)
	pid := h.pid(t)
	young := argsOf(t, sd.s, pool, y0)
	warm := func(a *probeArgs) {
		for range keptCalls {
			for _, p := range ps {
				require.NoError(t, p.run(ctx, h, a), "%s, warming", p.name)
			}
		}
	}
	if !vacuum {
		warm(young)
	}
	if analyze && !vacuum {
		// the height at the young moment, when the held connection made the
		// plans it may keep, logged for #12ff4e's report and never asserted
		// (heightExpected). Read on a connection of its own (youngC, opened
		// before the held one planned): the height is the index's, the same
		// on every connection, and a reading on the held one would plan its
		// statements there with sequential scans off, which could become the
		// plan it keeps.
		t.Logf("WATCHED CELL young (held and fresh alike) | session_pkey's startup cost for a lookup by id: %.4f (the page read itself takes session_app_created_idx while the table is young, so its own path names no height here)", pkeyLookupStartup(t, youngC))
	}
	gs := newChat("gs", true)
	var midway func()
	if vacuum {
		midway = func() {
			sd.markDelivered(t, gs)
			vacuumAt(t, pool, "round 2 of 20", sweepProbeTables...)
			warm(argsOf(t, sd.s, pool, gs))
			t.Logf("at round 2, after the test's VACUUM: %s", sizes(t, pool))
		}
	}
	began := time.Now()
	sd.grow(t, sessions, 20, 6, gs, midway)
	t.Logf("grown in %v: %s", time.Since(began).Round(time.Second), sizes(t, pool))
	steady()
	t.Logf("statistics as the held connection uses them: %s", statsOf(t, pool))
	rows := tableRowCounts(t, pool)
	own := ownRows(t, pool, gs.id)
	t.Logf("the subject's own rows: %v", own)
	ownOf := func(p probe) map[string]float64 {
		if wideProbes[p.name] {
			return nil
		}
		return own
	}
	grown := argsOf(t, sd.s, pool, gs)

	var r surveyResult
	read := func(col int, c *held, calls int) {
		r.cells[col], r.ms[col] = map[string]*cellOf{}, map[string]float64{}
		for _, p := range ps {
			for range calls - 1 {
				require.NoError(t, p.run(ctx, c, grown), "%s, %s", p.name, columns[col])
			}
			began := time.Now()
			require.NoError(t, p.run(ctx, c, grown), "%s, %s, timed", p.name, columns[col])
			r.ms[col][p.name] = float64(time.Since(began).Microseconds()) / 1000
			plans, err := c.explain(t, func() error { return p.run(ctx, c, grown) })
			require.NoError(t, err, "%s, %s, explained", p.name, columns[col])
			dumpPlans(t, columns[col], p.name, plans)
			tally(r.cells[col], p.name, plans, rows, ownOf(p))
		}
	}
	// the held connection's kept plans: one call timed, one explained
	read(0, h, 1)
	require.Equal(t, pid, h.pid(t), "the held connection is the one that planned young")
	diagnoseRed(t, columns[0], h, r.cells[0], rerunOn(ps, grown))
	r.pkeyStartup = [2]float64{-1, -1}
	if analyze && !vacuum {
		// the held connection's own, read the way the fresh one's is
		r.pkeyStartup[0] = pkeyStartupOf(t, h, rerunOn(ps, grown))
		t.Logf("WATCHED CELL held, end | session_pkey's index path for a page of sessions: startup cost %.4f", r.pkeyStartup[0])
	}
	steady()
	fresh := newHeld(t, pool)
	read(1, fresh, keptCalls-1)
	diagnoseRed(t, columns[1], fresh, r.cells[1], rerunOn(ps, grown))
	if analyze && !vacuum {
		r.pkeyStartup[1] = pkeyStartupOf(t, fresh, rerunOn(ps, grown))
		t.Logf("WATCHED CELL fresh, end | session_pkey's index path for a page of sessions: startup cost %.4f", r.pkeyStartup[1])
	}
	steady()
	_, err := pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	t.Logf("analyzed grown: %s", statsOf(t, pool))
	grownC := newHeld(t, pool)
	read(2, grownC, keptCalls-1)
	diagnoseRed(t, columns[2], grownC, r.cells[2], rerunOn(ps, grown))
	return r
}

// diagnoseRed logs, for every red cell of one column, what the planner had
// to go on when that column's connection planned it, read on the same
// connection just after: the worst read's table as pg_class holds it
// (reltuples, relpages, relallvisible), its size now in pages, its live and
// dead rows, when it was last analyzed or vacuumed and by whom (the
// cumulative statistics, which may lag a moment), and, for a statement the
// store sent, how often the connection planned it generic and custom
// (pg_prepared_statements). A cell that flips between runs (docs/flakes.md,
// 2026-12-14, #12ff4e) then names in the log what differed.
func diagnoseRed(t *testing.T, column string, c *held, cells map[string]*cellOf, rerun rerunFunc) {
	t.Helper()
	ctx := context.Background()
	var version string
	_ = c.pool.QueryRow(ctx, `SHOW server_version`).Scan(&version)
	settings := planSettings(c)
	for _, k := range sortedKeys(cells) {
		cell := cells[k]
		watched := strings.HasSuffix(k, watchedCell)
		if cell == nil || (!cell.red && !watched) || cell.worst.table == "" {
			continue
		}
		tb := cell.worst.table
		var reltuples float64
		var relpages, allVisible, pagesNow, live, dead, autoAnalyzed, autoVacuumed int64
		var lastAnalyze, lastAutoAnalyze, lastAutoVacuum *time.Time
		err := c.pool.QueryRow(ctx, `SELECT c.reltuples, c.relpages, c.relallvisible, pg_relation_size(c.oid) / 8192,
			coalesce(s.n_live_tup, 0), coalesce(s.n_dead_tup, 0), s.last_analyze, s.last_autoanalyze, s.last_autovacuum,
			coalesce(s.autoanalyze_count, 0), coalesce(s.autovacuum_count, 0)
			FROM pg_class c LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid WHERE c.oid = $1::regclass`, tb).
			Scan(&reltuples, &relpages, &allVisible, &pagesNow, &live, &dead, &lastAnalyze, &lastAutoAnalyze, &lastAutoVacuum, &autoAnalyzed, &autoVacuumed)
		if err != nil {
			t.Logf("RED CELL %s | %s | table %s: not read: %v", column, k, tb, err)
			continue
		}
		plans := "a procedure's statement (its plans are the function's, not listed)"
		if fn, stmt, _ := strings.Cut(k, " | "); fn == "(the store's statement)" {
			text, _, _ := strings.Cut(stmt, " #")
			text = text[:min(len(text), 40)]
			var n, generic, custom int64
			err := c.pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(generic_plans), 0), coalesce(sum(custom_plans), 0)
				FROM pg_prepared_statements WHERE regexp_replace(statement, '\s+', ' ', 'g') LIKE $1 || '%'`, text).Scan(&n, &generic, &custom)
			switch {
			case err != nil:
				plans = "prepared statements not read: " + err.Error()
			case n == 0:
				plans = "no prepared statement of this connection begins so"
			default:
				plans = fmt.Sprintf("%d prepared, planned %d generic and %d custom", n, generic, custom)
			}
		}
		at := func(p *time.Time) string {
			if p == nil {
				return "never"
			}
			return p.UTC().Format(time.RFC3339Nano)
		}
		verdict := "RED CELL"
		if !cell.red {
			verdict = "WATCHED CELL (green)"
		}
		t.Logf("%s %s | %s | %s (table %s): reltuples %v relpages %d relallvisible %d, %d pages now, %d live, %d dead; "+
			"last analyze %s, autoanalyze %s (%d), autovacuum %s (%d); %s; server %s",
			verdict, column, k, cell.worst.node, tb, reltuples, relpages, allVisible, pagesNow, live, dead,
			at(lastAnalyze), at(lastAutoAnalyze), autoAnalyzed, at(lastAutoVacuum), autoVacuumed, plans, version)
		t.Logf("%s %s | %s | the planner's arithmetic: %s; settings %s; %s", verdict, column, k,
			planArithmetic(t, c, k, cell, rerun), settings, columnStats(c, tb))
	}
}

// watchedCell is the statement whose cell flipped between two runs on
// store-fixes (docs/flakes.md, 2026-12-14): its arithmetic is logged in every
// column, green or red, so a run that does not flip still says how near the
// tie is. It was #12ff4e until F-6 (2026-12-16) added the session's origin
// columns to its select list: the same statement, keyed anew by its text.
const watchedCell = "#21475d"

// rerunFunc runs a probe again on c with the planner settings sets in force
// (each SET ... reset after) and returns the plans auto_explain logged.
type rerunFunc func(t *testing.T, c *held, probe string, sets []string) []explained

// rerunOn is the rerun of the probes ps with their arguments a.
func rerunOn(ps []probe, a *probeArgs) rerunFunc {
	return func(t *testing.T, c *held, name string, sets []string) []explained {
		t.Helper()
		ctx := context.Background()
		for _, p := range ps {
			if p.name != name {
				continue
			}
			for _, set := range sets {
				_, err := c.pool.Exec(ctx, set)
				require.NoError(t, err)
			}
			plans, err := c.explain(t, func() error { return p.run(ctx, c, a) })
			for _, set := range sets {
				name, _, _ := strings.Cut(strings.TrimPrefix(set, "SET "), " ")
				_, rerr := c.pool.Exec(ctx, `RESET `+name)
				require.NoError(t, rerr)
			}
			if err != nil {
				return nil
			}
			return plans
		}
		return nil
	}
}

var planCostRe = regexp.MustCompile(`\(cost=([0-9.]+)\.\.([0-9.]+) rows=([0-9]+)`)

// scanCost is the statement k's scan of table among plans: its node and its
// estimated cost and rows, or "" when k or its scan of table is not there.
func scanCost(k, table string, plans []explained) string {
	for _, e := range plans {
		fn := e.fn
		if fn == "" {
			fn = "(the store's statement)"
		}
		if statementKey(fn, e.plan) != k {
			continue
		}
		for _, line := range strings.Split(e.plan, "\n") {
			if !strings.Contains(line, " on "+table) {
				continue
			}
			m := planCostRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			node := strings.TrimSpace(strings.SplitN(strings.TrimLeft(line, " ->"), "  (", 2)[0])
			return fmt.Sprintf("%s cost %s..%s rows %s", node, m[1], m[2], m[3])
		}
	}
	return ""
}

// planArithmetic is, for every probe the cell names, the chosen scan of its
// worst read's table, its node, estimated cost and rows, beside the scan
// the planner picks with that kind of scan off (sequential scans off when it
// chose one, index and bitmap scans off when it chose those), both planned
// on c now. Two costs side by side say whether the choice is a near tie a
// small input tips; the rows say which estimate moved.
func planArithmetic(t *testing.T, c *held, k string, cell *cellOf, rerun rerunFunc) string {
	t.Helper()
	tb := cell.worst.table
	var out []string
	for _, probe := range sortedKeys(cell.who) {
		chosen := scanCost(k, tb, rerun(t, c, probe, nil))
		if chosen == "" {
			continue
		}
		off := []string{`SET enable_seqscan = off`}
		if !strings.HasPrefix(chosen, "Seq Scan") {
			off = []string{`SET enable_indexscan = off`, `SET enable_bitmapscan = off`}
		}
		other := scanCost(k, tb, rerun(t, c, probe, off))
		out = append(out, fmt.Sprintf("[%s] chosen %s; with it off %s", probe, chosen, orNone(other)))
	}
	if len(out) == 0 {
		return "no probe's plan read " + tb
	}
	return strings.Join(out, "; ")
}

func orNone(s string) string {
	if s == "" {
		return "(not found)"
	}
	return s
}

// planSettings is the planner settings c runs with.
func planSettings(c *held) string {
	ctx := context.Background()
	var out []string
	for _, name := range []string{"work_mem", "random_page_cost", "seq_page_cost", "effective_cache_size", "jit", "plan_cache_mode"} {
		var v string
		if err := c.pool.QueryRow(ctx, `SELECT current_setting($1)`, name).Scan(&v); err != nil {
			v = "?"
		}
		out = append(out, name+"="+v)
	}
	return strings.Join(out, " ")
}

// columnStats is pg_stats' n_distinct and correlation of the table's id
// column, the one a read by ids filters on, as c sees them.
func columnStats(c *held, table string) string {
	ctx := context.Background()
	var nd, corr *float64
	err := c.pool.QueryRow(ctx, `SELECT n_distinct, correlation FROM pg_stats WHERE schemaname = current_schema() AND tablename = $1 AND attname = 'id'`, table).Scan(&nd, &corr)
	if err != nil {
		return "pg_stats of " + table + ".id: none"
	}
	f := func(p *float64) string {
		if p == nil {
			return "null"
		}
		return strconv.FormatFloat(*p, 'g', 6, 64)
	}
	return fmt.Sprintf("pg_stats of %s.id: n_distinct %s, correlation %s", table, f(nd), f(corr))
}

// sizes is every table's rows and pages now.
func sizes(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	ctx := context.Background()
	var out []string
	for _, tb := range planTables(t, pool) {
		var n, pages int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), pg_relation_size($1::regclass) / 8192 FROM `+pgx.Identifier{tb.Name}.Sanitize(), tb.Name).Scan(&n, &pages))
		out = append(out, fmt.Sprintf("%s %d rows %d pages", tb.Name, n, pages))
	}
	return strings.Join(out, "; ")
}

// statsOf is every table's statistics as a plan made now reads them:
// reltuples and relpages, and whether pg_stats has rows for it.
func statsOf(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	ctx := context.Background()
	var out []string
	for _, tb := range planTables(t, pool) {
		var pages int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT relpages FROM pg_class WHERE oid = $1::regclass`, tb.Name).Scan(&pages))
		out = append(out, fmt.Sprintf("%s reltuples %v relpages %d pg_stats %d", tb.Name, tb.Reltuples, pages, tb.Stats))
	}
	return strings.Join(out, "; ")
}

// dumpPlans logs every plan of a probe whose function and statement hold
// YOUNG_PLAN_DUMP (a substring), with its context, for reading a cell.
func dumpPlans(t *testing.T, which, probe string, plans []explained) {
	want := os.Getenv("YOUNG_PLAN_DUMP")
	if want == "" {
		return
	}
	for _, e := range plans {
		if strings.Contains(e.fn+" | "+e.plan, want) || strings.Contains(probe, want) {
			t.Logf("DUMP %s | %s | %s\n%s\nWHERE %s", which, probe, e.fn, e.plan, e.where)
		}
	}
}

// The analyzed young cell of #12ff4e, the snapshot's session read over a
// page of sessions (docs/flakes.md, 2026-12-14; K-17's fourth statement in
// docs/bugs.md): with young statistics its fresh plan is a near tie between
// an index scan on session_pkey and a sequential scan of the session table,
// and the height of session_pkey when the connection plans decides it. A
// B-tree descent costs the planner 50 x cpu_operator_cost (0.0025) a level,
// 0.125: the index path's startup cost was 0.14 with the shorter tree and
// 0.27 with the taller one, which lifted the page read's index path from 9.21
// to 13.60, past the sequential scan's 11.49 or 12.54 (survey12ff4e-20261214T0219Z
// on a c7g: runs 4 and 9 red at 0.27, run 1 green at 0.14 with the same 12
// pages; the session table's pages, its statistics, the settings, the server
// 17.5, autovacuum and generic plans all the same). The height is physical
// and set by timing: the dead index entries the session rows' updates leave,
// and how many bottom-up deletion takes back before a leaf splits. A real
// young node lands either side the same way and pays a sequential scan of
// its session table on a page view, microseconds, until autoanalyze gives
// the table real statistics (past 50 rows plus 10% of it: about its first 50
// sessions), after which the index is chosen (analyzed grown: 9.84 against
// 18.61). The fresh connection plans at the reading, so its colour follows
// the height then; the held connection's follows the plan it kept, made at
// a moment Postgres's generic-or-custom choice decides (pull request 881:
// 0.2700 at the end, held green, fresh red). So the cell's colours are
// reported, never predicted (heightDecides, heightExpected; the conductor's
// ruling of 2026-12-15, an assertion narrowed): what stays asserted is a red
// for any reason but this near tie, a red in analyzed grown, and a startup
// cost in neither band, since then the planner's arithmetic changed. The
// height is logged at the young moment and at the end.
const (
	watchedState = "analyzed young"
	// pkeyLevelCost is one level of descent: 50 x cpu_operator_cost.
	pkeyLevelCost = 50 * 0.0025
	// pkeyShortStartup is the startup cost observed with the shorter tree.
	pkeyShortStartup = 0.14
)

// sessionPkeyHeight classifies an index path's startup cost: tall when it
// is about one level (pkeyLevelCost) above the shorter tree's, short when
// it is about the shorter tree's; ok false when it is in neither band (half
// a level either side of each).
func sessionPkeyHeight(startup float64) (tall, ok bool) {
	half := pkeyLevelCost / 2
	switch {
	case startup >= pkeyShortStartup-half && startup < pkeyShortStartup+half:
		return false, true
	case startup >= pkeyShortStartup+half && startup < pkeyShortStartup+pkeyLevelCost+half:
		return true, true
	}
	return false, false
}

// pkeyStartupOf is the startup cost of the page read's index path on
// session_pkey on c: from the plan chosen, or from the plan with sequential
// and bitmap scans off when the chosen one is not that index; -1 when
// neither has it.
func pkeyStartupOf(t *testing.T, c *held, rerun rerunFunc) float64 {
	t.Helper()
	const probe = "SessionSnapshot of a page of sessions"
	// with sequential and bitmap scans off the planner can only take the
	// index scan, whose startup cost carries the descent (a bitmap index
	// scan's line starts at 0 and does not show it)
	for _, sets := range [][]string{nil, {`SET enable_seqscan = off`, `SET enable_bitmapscan = off`}} {
		for _, e := range rerun(t, c, probe, sets) {
			for _, line := range strings.Split(e.plan, "\n") {
				if !strings.Contains(line, "Index Scan using session_pkey on session") {
					continue
				}
				if m := planCostRe.FindStringSubmatch(line); m != nil {
					v, err := strconv.ParseFloat(m[1], 64)
					if err == nil {
						return v
					}
				}
			}
		}
	}
	return -1
}

// pkeyLookupStartup is the startup cost of an index scan on session_pkey for
// a lookup by id, planned on c with sequential and bitmap scans off: the
// same descent as the page read's index path, read where that path is not
// the one the planner takes (the young table, where the page read takes
// session_app_created_idx); -1 when no such line is found.
func pkeyLookupStartup(t *testing.T, c *held) float64 {
	t.Helper()
	ctx := context.Background()
	conn, err := c.pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	for _, set := range []string{`SET LOCAL enable_seqscan = off`, `SET LOCAL enable_bitmapscan = off`} {
		_, err := tx.Exec(ctx, set)
		require.NoError(t, err)
	}
	rows, err := tx.Query(ctx, `EXPLAIN SELECT id FROM session WHERE id = ANY($1::text[])`, []string{"a", "b", "c", "d"})
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		if strings.Contains(line, "using session_pkey on session") {
			if m := planCostRe.FindStringSubmatch(line); m != nil {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil {
					return v
				}
			}
		}
	}
	require.NoError(t, rows.Err())
	return -1
}

// heightColumn is what the survey observed of one connection's reading of
// #12ff4e's cell: the startup cost of session_pkey's index path for a page of
// sessions on that connection, whether the cell was red there, and its worst
// read (node and table). listed is true when the list (youngPlanRed) already
// expects the column red for its own reason, which the height does not
// touch.
type heightColumn struct {
	startup     float64
	red         bool
	node, table string
	listed      bool
}

// heightExpected is the check of heightDecides, pure: the held and fresh
// columns' colours of #12ff4e's analyzed young cell as observed (index 0
// held, 1 fresh; a listed column is reported false and left to the list),
// once the cell's tripwires hold. It reports the colours and does not
// predict them. The held column's verdict comes from the plans its
// connection kept, which Postgres made either while the database was young
// (a generic plan, kept after the fifth execution) or again at the reading
// (custom plans, re-planned each call): which, Postgres's own cost
// comparison decides, so no height measured at one moment can say which
// tree that plan saw. Pull request 881 showed it: its integration run
// 49528487052 read the shorter tree (0.1400) and both columns green; its
// stress run 49528492767 read the taller (0.2700) on both connections at
// the end, the fresh column red and the held one green, its kept page plan
// the index scan. This narrows the assertion, the conductor's ruling of
// 2026-12-15: the colours are reported; what stays asserted is what would
// mean the cell changed. It is an error when the state is not watchedState,
// when the analyzed grown column is red (grownRed: the height has no part
// in that one), when a column's startup is in neither band (the planner's
// arithmetic changed), or when a column that is red is red for anything
// but the near tie, the sequential scan of session.
func heightExpected(state string, cols [2]heightColumn, grownRed bool) ([2]bool, error) {
	var want [2]bool
	if state != watchedState {
		return want, fmt.Errorf("the height of session_pkey decides only %q, not %q", watchedState, state)
	}
	if grownRed {
		return want, fmt.Errorf(watchedCell + " is red in analyzed grown: the height of session_pkey does not explain that")
	}
	for i, c := range cols {
		name := []string{"held", "fresh"}[i]
		if _, ok := sessionPkeyHeight(c.startup); !ok {
			return want, fmt.Errorf(watchedCell+": session_pkey's index path for a page of sessions started at %.4f on the %s connection, in neither band "+
				"(the shorter tree about %.2f, the taller about %.2f): the planner's arithmetic changed; read the WATCHED CELL lines",
				c.startup, name, pkeyShortStartup, pkeyShortStartup+pkeyLevelCost)
		}
		if c.listed {
			continue
		}
		if c.red && !(strings.HasPrefix(c.node, "Seq Scan") && c.table == "session") {
			return want, fmt.Errorf(watchedCell+" is red on the %s connection for %q on %s, not the sequential scan of session at the near tie with session_pkey", name, c.node, c.table)
		}
		want[i] = c.red
	}
	return want, nil
}

// heightDecides sets the expected verdict of #12ff4e's analyzed young cell
// to the colours observed, once heightExpected's tripwires hold (see there:
// the cell is a near tie between an index scan on session_pkey and a
// sequential scan of the three-row session table, tipped by the index's
// height, and the held column's plan was made at a moment the test cannot
// name). Where the list already expects a column red, the list stands for
// that column. The colours, and each moment's reading of the height, are
// logged on every run (WATCHED CELL lines).
func heightDecides(t *testing.T, want map[string]string, state string, r surveyResult) {
	t.Helper()
	lines, err := decideWatched(want, state, r)
	for _, l := range lines {
		t.Log(l)
	}
	if err != nil {
		t.Error(err)
	}
}

// watchedKey is the watched cell's key among a state's cells: surveyState
// keys them without the state, the verdicts with it (PR 880 looked the cell
// up by the verdict's key, found nothing, and so never saw a red there: its
// tripwires could not fire).
const watchedKey = "(the store's statement) | SELECT id, app, release_version, status, grants, labels, params, created_at, closed_at, me " + watchedCell

// decideWatched is heightDecides without the test: it reads the watched
// cell from each column's cells by watchedKey, refuses a column that does
// not hold it (the survey records every statement it explains, green ones
// too, so a missing cell is a lookup that went wrong, never "not red"),
// checks the tripwires (heightExpected) and puts the colours into want.
// It returns the WATCHED CELL reported lines to log.
func decideWatched(want map[string]string, state string, r surveyResult) ([]string, error) {
	k := state + " | " + watchedKey
	var cols [2]heightColumn
	for i, name := range columns[:2] {
		c := r.cells[i][watchedKey]
		if c == nil {
			return nil, fmt.Errorf(watchedCell+": the %s column holds no cell %q in %q: the lookup went wrong, not a green cell", name, watchedKey, state)
		}
		cols[i] = heightColumn{startup: r.pkeyStartup[i], red: c.red, node: c.worst.node, table: c.worst.table}
		if v, listed := want[k]; listed && slices.Contains(strings.Split(strings.TrimPrefix(v, "red: "), ", "), name) {
			cols[i].listed = true
		}
	}
	grown := r.cells[2][watchedKey]
	if grown == nil {
		return nil, fmt.Errorf(watchedCell+": the analyzed grown column holds no cell %q in %q: the lookup went wrong, not a green cell", watchedKey, state)
	}
	exp, err := heightExpected(state, cols, grown.red)
	if err != nil {
		return nil, err
	}
	var lines []string
	for i, name := range columns[:2] {
		tall, _ := sessionPkeyHeight(cols[i].startup)
		lines = append(lines, fmt.Sprintf("WATCHED CELL reported | %s | red %v (not asserted: the colour follows the plan the connection kept), startup at the end %.4f (taller tree %v), listed %v",
			name, cols[i].red, cols[i].startup, tall, cols[i].listed))
		if !cols[i].listed {
			setColumn(want, k, name, exp[i])
		}
	}
	return lines, nil
}

// setColumn puts column col ("held" or "fresh") into or out of key k's
// verdict, keeping its other columns in their order (held, fresh, analyzed
// grown); a verdict left with no column is green.
func setColumn(want map[string]string, k, col string, on bool) {
	var cols []string
	if v, ok := want[k]; ok {
		for _, c := range strings.Split(strings.TrimPrefix(v, "red: "), ", ") {
			if c != "" && c != col {
				cols = append(cols, c)
			}
		}
	}
	if on {
		var ordered []string
		for _, c := range columns {
			if c == col || slices.Contains(cols, c) {
				ordered = append(ordered, c)
			}
		}
		cols = ordered
	}
	if len(cols) == 0 {
		delete(want, k)
		return
	}
	want[k] = "red: " + strings.Join(cols, ", ")
}

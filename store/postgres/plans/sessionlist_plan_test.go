//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The session listing's statements (K-16: FindSessions' page and
// TallySessions' counts, buckets, revisions and facets) are plain statements
// sent from Go, planned per call on the pool's cache_describe mode
// (ParsePoolConfig), and each is built from the filters present, so none holds
// a `($n = '' OR col = $n)`. This reads their plans where an app's sessions
// are young (a few pages, no statistics, then analyzed) and grown (tens of
// thousands, the statistics stale, then analyzed), as a fresh call plans them
// for its values and as a kept connection plans them generically
// (plan_cache_mode = force_generic_plan, the plan a prepared statement keeps),
// and asserts:
//
//   - with sequential scans off, every statement's plan reads session and agent
//     by an index and by no Seq Scan, the page by session_app_created_idx
//     (the listing's order, one app's rows seeked), the counts, buckets and
//     revisions by an index whose condition is the app, and the chip's probes of
//     agent by a session-led index, agent_session_idx or agent_session_id_key
//     (the foreign keys' unique index since docs/bugs.md K-83), its Index Cond
//     leading with session_id (an index exists and serves the statement: the
//     K-23 rule's second half);
//   - with sequential scans on, the same holds where the tables are grown, the
//     statistics fresh or stale, kept or fresh;
//   - the facets' loose scans (a recursive CTE, one probe an index entry) read
//     session_app_partition_idx and session_app_placement_idx, and read no
//     more rows than the app has partitions and placements.
//
// Young tables with scans on are logged, not asserted: a table of a few pages
// is read whole by any planner, and that is the plan's right.

var (
	seqScanSession = regexp.MustCompile(`Seq Scan on session\b`)
	seqScanAgent   = regexp.MustCompile(`Seq Scan on agent\b`)
	appCond        = regexp.MustCompile(`(Index|Recheck) Cond: .*\bapp = `)
)

// seedListing adds n sessions of app "care" (and 3 of "other") with one root
// each: an eighth of them app care's, a tenth closed, a seventh in a partition, three revisions, a thirteenth
// holding a call, a seventeenth with a live lease, three placements. The ids
// continue from `from`.
func seedListing(t *testing.T, pool *pgxpool.Pool, from, n int) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at, partition, revision, labels, outcome)
		SELECT 'p' || (g % 3) || '.s' || g, CASE WHEN g % 8 = 0 THEN 'care' ELSE 'other' || (g % 7) END,
		       CASE WHEN g % 10 = 0 THEN 'closed' ELSE 'running' END,
		       timestamptz '2026-09-01 00:00:00+00' + g * interval '1 minute',
		       CASE WHEN g % 7 = 0 THEN 'part-' || (g % 5) ELSE '' END,
		       g % 3,
		       jsonb_build_object('name', 'session ' || g),
		       CASE WHEN g % 10 = 0 THEN '{"status":"succeeded","end_reason":"resolved"}'::jsonb END
		  FROM generate_series($1::int, $2::int) g`, from, from+n-1)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at, epoch, final_epoch, projection, lease_holder, lease_expires_at)
		SELECT 'p' || (g % 3) || '.a' || g, 'p' || (g % 3) || '.s' || g, '/p' || (g % 3) || '.a' || g, 'care:one:1',
		       CASE WHEN g % 10 = 0 THEN 'closed' ELSE 'running' END,
		       timestamptz '2026-12-01 00:00:00+00', timestamptz '2026-09-01 00:00:00+00', CASE WHEN g % 17 = 0 THEN 2 ELSE 1 END, 1,
		       CASE WHEN g % 13 = 0 THEN '{"held":[{"call_id":"c1","tool":"ask"}]}'::jsonb END,
		       CASE WHEN g % 17 = 0 THEN 'node' END,
		       CASE WHEN g % 17 = 0 THEN timestamptz '2026-10-01 00:00:00+00' END
		  FROM generate_series($1::int, $2::int) g`, from, from+n-1)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at) SELECT 'p0.o' || g || '-' || $1::int, 'other', 'running', timestamptz '2026-09-01 00:00:00+00' FROM generate_series(1, 3) g`, from)
	require.NoError(t, err)
}

func listingStatements() []postgres.SessionStatement {
	now := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	f := domain.SessionFilter{App: "care", States: []string{"idle", "waiting"}, Text: "ses", Revision: 1, Now: now, Limit: 50,
		After: &domain.SessionCursor{CreatedAt: now, ID: "p0.s99999"}}
	return postgres.SessionStatements(f, domain.TallyQuery{Counts: true, From: now.Add(-48 * time.Hour), Step: time.Hour, Facets: true, ByRevision: true})
}

// readListing explains every statement on a fresh connection of pool in mode
// and returns each one's plan text by name.
func readListing(t *testing.T, pool *pgxpool.Pool, mode string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, st := range append(listingStatements(), func() postgres.SessionStatement { l := lightPage(); l.Name = "pagelight"; return l }()) {
		plans := plantest.ExplainedCalls(t, pool, mode, 1, st.SQL, st.Args...)[0]
		require.NotEmpty(t, plans, "%s: a plan", st.Name)
		out[st.Name] = strings.Join(plans, "\n")
	}
	return out
}

// seqScansOff is pool's database on connections that run with sequential
// scans off: the plan a statement has when an index can serve it.
func seqScansOff(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["enable_seqscan"] = "off"
	off, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(off.Close)
	return off
}

// lightPage is the page of an unfiltered listing, one app's newest sessions:
// the statement the listing's order serves by itself.
func lightPage() postgres.SessionStatement {
	now := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	st := postgres.SessionStatements(domain.SessionFilter{App: "care", Limit: 50, After: &domain.SessionCursor{CreatedAt: now, ID: "p0.s99999"}}, domain.TallyQuery{})
	return st[0]
}

// checkSeeks asserts the statements' plans read session and agent by an
// index, by name. A page under a derived filter (states, text) is made of
// every row of the app, so it is read by an index bounded by the app and
// sorted; the unfiltered page is the listing's order and sorts nothing. The
// facets' loose scans are asserted where there are statistics: with none, a
// table grown before its first ANALYZE is believed to hold an app's rows in
// the index of (app, status, kind), which the planner prefers to the loose
// scan's, and that is logged.
func checkSeeks(t *testing.T, plans map[string]string, what string, grown, fresh, loose bool) {
	t.Helper()
	for name, p := range plans {
		assert.False(t, seqScanSession.MatchString(p), "%s, %s: a Seq Scan of session:\n%s", what, name, p)
		assert.False(t, seqScanAgent.MatchString(p), "%s, %s: a Seq Scan of agent:\n%s", what, name, p)
	}
	if grown && fresh { // a young table is read whole; the pool's plans are fresh (K-23): a generic plan is logged
		assert.Contains(t, plans["pagelight"], "session_app_created_idx", "%s: the unfiltered page reads the app's rows in the listing's order", what)
		assert.NotContains(t, plans["pagelight"], "Sort Key", "%s: the unfiltered page sorts nothing", what)
		for _, name := range []string{"page", "live", "ended", "older", "revisions"} {
			assert.Regexp(t, appCond, plans[name], "%s, %s: the app's rows seeked", what, name)
		}
	}
	for _, name := range []string{"page", "live"} {
		assertSessionLedAgentProbe(t, plans[name], "%s, %s: the chip probes the session's agents by their index", what, name)
	}
	// the ended pass (closed and archived: their chip is their status) reads
	// no agent table, and no plan sorts on disk (K-16: the shape of the
	// statement, never work_mem)
	assert.NotContains(t, plans["ended"], "agent", "%s: the ended sessions' count reads no agent", what)
	for name, p := range plans {
		assert.NotContains(t, p, "external merge", "%s, %s: a sort on disk", what, name)
		assert.NotContains(t, p, "Disk", "%s, %s: a sort on disk", what, name)
	}
	if !loose {
		return
	}
	assert.Contains(t, plans["partitions"], "session_app_partition_idx", "%s: the partitions are a loose scan of the app's index", what)
	assert.Contains(t, plans["placements"], "session_app_placement_idx", "%s: the placements are a loose scan of the app's index", what)
	assert.Regexp(t, `Index (Only )?Scan Backward using session_(app_created|listing)_idx`, plans["since"], "%s: the first creation is the end of an index", what)
}

func TestTheSessionListingSeeksTheAppAndProbesTheAgentsYoungAndGrown(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	off := seqScansOff(t, pool)
	seedListing(t, pool, 1, 150)

	both := func(t *testing.T, way string, grown bool) {
		for _, mode := range []string{"auto", "force_generic_plan"} { // fresh, kept
			kind := map[string]string{"auto": "fresh", "force_generic_plan": "kept"}[mode]
			what := fmt.Sprintf("%s, %s, scans off", way, kind)
			checkSeeks(t, readListing(t, off, mode), what, grown, mode == "auto", true)
			plans := readListing(t, pool, mode)
			for name, p := range plans {
				t.Logf("%s, %s, scans on: %s:\n%s", way, kind, name, p)
			}
			if grown {
				checkSeeks(t, plans, fmt.Sprintf("%s, %s, scans on", way, kind), grown, mode == "auto", true)
			}
		}
	}

	plantest.NeverAnalyzed(t, pool)
	both(t, "young, no statistics", false)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	plantest.AnalyzedByTheTest(t, pool)
	both(t, "young, analyzed", false)

	seedListing(t, pool, 151, 30000) // the statistics still say a young table
	both(t, "grown, statistics stale", true)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	both(t, "grown, analyzed", true)
}

func TestTheSessionListingSeeksTheAppOnATableGrownBeforeItsFirstStatistics(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	off := seqScansOff(t, pool)
	seedListing(t, pool, 1, 30000)
	plantest.NeverAnalyzed(t, pool)
	for _, mode := range []string{"auto", "force_generic_plan"} {
		checkSeeks(t, readListing(t, off, mode), "grown, no statistics, scans off, "+mode, true, mode == "auto", false)
		checkSeeks(t, readListing(t, pool, mode), "grown, no statistics, scans on, "+mode, true, mode == "auto", false)
	}
}

// The facets' loose scans read an index entry a partition and a placement,
// not a pass over the app's sessions: the rows their index nodes return are
// the partitions and the placements, not the sessions.
func TestTheSessionFacetsReadAnEntryAPartitionNotARowASession(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	seedListing(t, pool, 1, 30000)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	rowsRe := regexp.MustCompile(`rows=([0-9]+) loops=([0-9]+)`)
	for _, name := range []string{"partitions", "placements"} {
		var st postgres.SessionStatement
		for _, s := range listingStatements() {
			if s.Name == name {
				st = s
			}
		}
		require.NotEmpty(t, st.SQL)
		plan := strings.Join(plantest.ExplainedCalls(t, pool, "auto", 1, st.SQL, st.Args...)[0], "\n")
		t.Logf("%s:\n%s", name, plan)
		read := 0
		for _, line := range strings.Split(plan, "\n") {
			if !strings.Contains(line, "Index Only Scan") && !strings.Contains(line, "Index Scan") {
				continue
			}
			at := strings.Index(line, "actual")
			if at < 0 {
				continue
			}
			m := rowsRe.FindStringSubmatch(line[at:])
			if m == nil {
				continue
			}
			var rows, loops int
			fmt.Sscan(m[1], &rows)
			fmt.Sscan(m[2], &loops)
			read += rows * max(loops, 1)
		}
		assert.Less(t, read, 60, "%s: an index entry a value (5 partitions and 3 placements of 3,750 sessions), not a row a session", name)
	}
}

// The live pass loops its agent probe over the live rows only, the ended pass
// reads no agent table, and the partitions' loose scan starts by an index
// range on an app with no partitions at all, not a sequential scan of its
// sessions.
func TestTheSessionTallySplitsTheEndedFromTheLiveAndTheFacetStartsByTheIndex(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	seedListing(t, pool, 1, 30000)
	// an app of sessions with no partition, mostly ended, a few live
	_, err = pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at, outcome)
		SELECT 'z.s' || g, 'bare', CASE WHEN g % 20 = 0 THEN 'running' ELSE 'closed' END,
		       timestamptz '2026-09-01 00:00:00+00' + g * interval '1 second',
		       CASE WHEN g % 20 <> 0 THEN '{"status":"succeeded"}'::jsonb END FROM generate_series(1, 20000) g`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	now := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	f := domain.SessionFilter{App: "bare", Now: now}
	tq := domain.TallyQuery{Counts: true, From: now.Add(-48 * time.Hour), Step: time.Hour, Facets: true}
	byName := map[string]postgres.SessionStatement{}
	for _, s := range postgres.SessionStatements(f, tq) {
		byName[s.Name] = s
	}
	plan := func(name string) string {
		st := byName[name]
		require.NotEmpty(t, st.SQL, name)
		return strings.Join(plantest.ExplainedCalls(t, pool, "auto", 1, st.SQL, st.Args...)[0], "\n")
	}
	rowsRe := regexp.MustCompile(`rows=([0-9]+) loops=([0-9]+)`)

	ended := plan("ended")
	t.Logf("ended:\n%s", ended)
	assert.NotContains(t, ended, "agent", "the ended sessions are counted with no agents join")
	assert.NotContains(t, ended, "external merge")
	assert.NotContains(t, ended, "Disk")

	live := plan("live")
	t.Logf("live:\n%s", live)
	assert.Contains(t, live, "session_app_status_idx", "the live statuses are a positive set the status index seeks")
	assert.NotRegexp(t, seqScanSession, live)
	assert.Contains(t, ended, "session_app_status_idx", "the ended statuses are a positive set the status index seeks")
	assert.NotRegexp(t, seqScanSession, ended)
	assert.NotContains(t, live, "external merge")
	assert.NotContains(t, live, "Disk")
	assertSessionLedAgentProbe(t, live, "the live pass's chip probes the session's agents")
	for _, line := range strings.Split(live, "\n") {
		if sessionLedAgentIndex.MatchString(line) {
			if m := rowsRe.FindStringSubmatch(line[strings.Index(line, "actual"):]); m != nil {
				var loops int
				fmt.Sscan(m[2], &loops)
				assert.LessOrEqual(t, loops, 1000, "the agents' probe loops over the 1,000 live rows, not the 20,000 sessions: %s", line)
			}
		}
	}

	parts := plan("partitions")
	t.Logf("partitions:\n%s", parts)
	assert.Contains(t, parts, "session_app_partition_idx")
	assert.NotContains(t, parts, "Seq Scan on session", "the first probe of the loose scan is an index scan")
}

// The ended pass (closed and archived, grouped by status and the outcome's
// status, bucketed by creation) is an index-only count of session_app_ended_idx
// on a grown, analyzed and vacuumed table: it reads no heap page, whatever the
// app's size, with the statement unbucketed and bucketed.
func TestTheEndedCountsAreAnIndexOnlyScanOfTheEndedIndex(t *testing.T) {
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, adminURL)
	_, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	seedListing(t, pool, 1, 30000)
	// sessions as wide as a real one (its labels), so a heap read costs what it does
	_, err = pool.Exec(ctx, `INSERT INTO session (id, app, status, created_at, outcome, labels)
		SELECT 'z.s' || g, 'bare', CASE WHEN g % 20 = 0 THEN 'running' ELSE 'closed' END,
		       timestamptz '2026-09-01 00:00:00+00' + g * interval '1 second',
		       CASE WHEN g % 20 <> 0 THEN '{"status":"succeeded"}'::jsonb END,
		       jsonb_build_object('name', repeat('x', 300) || g) FROM generate_series(1, 90000) g`)
	require.NoError(t, err)
	plantest.VacuumAt(t, pool, "the seed's end", "session")
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	now := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	f := domain.SessionFilter{App: "bare", Now: now}
	for _, tq := range []domain.TallyQuery{
		{Counts: true},
		{Counts: true, From: now.Add(-48 * time.Hour), Step: time.Hour},
	} {
		for _, st := range postgres.SessionStatements(f, tq) {
			if st.Name != "ended" {
				continue
			}
			plan := strings.Join(plantest.ExplainedCalls(t, pool, "auto", 1, st.SQL, st.Args...)[0], "\n")
			t.Logf("ended (step %v):\n%s", tq.Step, plan)
			assert.Regexp(t, `Index Only Scan using session_app_ended_idx`, plan)
			assert.Regexp(t, `Heap Fetches: 0`, plan, "the visibility map lets the scan skip the heap")
			assert.NotRegexp(t, seqScanSession, plan)
			// the groups are hashed over the scan, never sorted: no Sort and no
			// Incremental Sort under the aggregate, bucketed or not
			assert.NotRegexp(t, `\bSort\b`, plan, "the ended pass sorts nothing")
			assert.NotContains(t, plan, "GroupAggregate", "the ended pass hashes its groups")
			assert.Contains(t, plan, "HashAggregate")
		}
	}
}

// sessionLedAgentIndex is a probe of agent by one of its session-led
// indexes: agent_session_idx (session_id, created_at, id) or
// agent_session_id_key (session_id, id), the unique index the steps' and
// outbox rows' foreign keys name (docs/bugs.md K-83), which the planner may
// take for the same probe; an index scan of agent, or a bitmap scan of the
// index under a heap scan of agent (with no statistics).
var sessionLedAgentIndex = regexp.MustCompile(`Index (Only )?Scan using agent_session_(idx|id_key) on agent\b|Bitmap Index Scan on agent_session_(idx|id_key)\b`)

// assertSessionLedAgentProbe asserts that plan probes agent by a session-led
// index, and that each such probe's Index Cond leads with session_id, so an
// index that only matches the name still has to be the session's.
func assertSessionLedAgentProbe(t *testing.T, plan string, msgAndArgs ...any) {
	t.Helper()
	lines := strings.Split(plan, "\n")
	found := 0
	for i, line := range lines {
		if !sessionLedAgentIndex.MatchString(line) {
			continue
		}
		found++
		cond := ""
		for _, next := range lines[i+1:] {
			if c := strings.TrimSpace(next); strings.HasPrefix(c, "Index Cond:") {
				cond = c
				break
			} else if strings.Contains(c, "->") {
				break
			}
		}
		assert.Regexp(t, `^Index Cond: \(+session_id = `, cond, "%s: the probe's condition leads with session_id (%v)", line, msgAndArgs)
	}
	if !assert.NotZero(t, found, msgAndArgs...) {
		t.Logf("the plan with no session-led probe of agent:\n%s", plan)
	}
}

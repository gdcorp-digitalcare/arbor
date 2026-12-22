package plantest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// The plans a node runs. A plpgsql function plans each of its statements
// on the first calls on a connection for the arguments given, then, after
// five such calls, may keep one generic plan for the connection's life,
// planned for no argument at all ($1 to $n); a statement the store sends
// with placeholders is prepared and kept the same way. A node's pool keeps
// its connections, so the plan a read costs on a node is the kept one,
// and a test that EXPLAINs a statement written out with literals reads
// neither: it reads a plan made for those values. In the kept plan a test
// such as "p_session is empty or a.session_id = p_session" seeks no
// session and "p_delivered or o.pumped_at IS NULL" proves no partial
// index's predicate, so a read can be a seek on its first calls and a scan
// of the whole table for the rest of the connection's life
// (docs/read-write.md §4.6).
//
// ProcedurePlans reads those plans the only way they can be read: on one
// fresh connection it calls a procedure as a node does, with auto_explain
// logging every nested statement's plan (ANALYZE, BUFFERS), and returns
// the plans of the first call (planned for its arguments) and of the
// eleventh (the plan the connection keeps), and the plans of a first call
// on a second connection with plan_cache_mode forced to the generic plan
// (the plan a connection keeps whenever the planner's comparison of costs
// chooses it, which on another database it may). WithAndWithoutStatistics
// runs a check twice on one database: first with no statistics on any
// table (autovacuum off on every table since before the seed, newPlanPool,
// and none analyzed: asserted), then after the test's own ANALYZE; and
// every call's plans are made in the state AssertPlanSteady asserts
// (store/plantest/planstate.go).
//
// The procedures of store/postgres/sql/002_procs.sql that take a "this or
// all" argument (an empty string for every session, stream or agent, a
// NULL for no bound or no binding, a flag for with or without, a limit of
// 0 for none), each kept plan read with this helper with no statistics and
// after ANALYZE, on 120 other sessions' delivered rows (docs/read-write.md
// §4.6 has the table with the figures; docs/tasks.md the rows for what
// scans):
//
//   - stream_backlog (p_session, p_stream, p_delivered, p_older_than,
//     p_limit): a dispatcher; each case's statement is one of the four
//     below.
//   - _stream_backlog_undelivered (p_stream, p_older_than, p_limit; every
//     session, not delivered: the sweeper's read): looked at by
//     TestTheSweepersReadSeeksOnlyTheUndeliveredRows and
//     TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize; its page
//     a loop over outbox_unpumped_pos_idx in chunks
//     (_stream_backlog_undelivered_chunk, sorting off: its one plan reads
//     that index in order), since 2026-11-13, when the one statement it
//     was kept a plan that read and sorted every row not yet delivered
//     after a VACUUM of agent partway through its growth.
//   - _stream_backlog_session (p_stream, p_older_than, p_limit; one
//     session, not delivered: the pump's read, the outbound module's, a
//     session's streams'): looked at by
//     TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows; seeks
//     outbox_unpumped_agent_pos_idx by each actor of the session.
//   - _stream_backlog_stream (p_stream, p_older_than, p_limit; one
//     session, delivered rows too: a tail's heal): looked at by
//     TestTheHealsReadSeeksOnlyTheStreamsActorsRows; seeks outbox_pos_idx
//     by each actor the named stream can carry, its cursor a row
//     comparison. Until 2026-11-13 the heal ran _stream_backlog_general,
//     whose kept plan after ANALYZE walked outbox_event_pkey from the
//     cursor through every session's rows.
//   - _stream_backlog_general (p_stream, p_older_than, p_limit; every
//     session, delivered rows too): no caller reads it; recorded by
//     TestKeptPlansOfTheThisOrAllProcedures (after ANALYZE it reads the
//     outbox's key from the cursor, every session's rows). The others step
//     of the statements is asserted by
//     TestTheOthersStepReadsTheActorsRowsInThePagesRange.
//   - _deliver (p_only: NULL for every actor-target binding of the
//     session): looked at by TestKeptPlansOfTheThisOrAllProcedures; p_only
//     tests the session's few bindings, sought by binding_session_idx (a
//     Seq Scan of the small binding table after ANALYZE, the planner's
//     choice by cost); for a session with an actor-target binding its read
//     of the outbox seeks each actor by outbox_pos_idx, both ways, asserted
//     by TestTheOutboxReadsOfASessionsActorsSeekByActor (a Seq Scan of the
//     whole outbox with no statistics until the id columns had their keys'
//     collation).
//   - outside_since (p_limit): looked at by
//     TestKeptPlansOfTheThisOrAllProcedures; seeks each actor by
//     outbox_pos_idx, both ways, asserted by
//     TestTheOutboxReadsOfASessionsActorsSeekByActor (it read every outbox
//     row past p_after until the id columns had their keys' collation).
//   - claim_due_agents (p_limit): looked at by
//     TestKeptPlansOfTheThisOrAllProcedures; a Seq Scan of every agent of
//     the database, both ways (no index serves its test of a live agent).
//   - owed_lifecycle_calls (p_session, empty for every session; p_limit):
//     one statement a shape (K-31, 2026-11-17: _owed_calls_of and
//     _owed_calls_all, chosen by IF, named so that only their statements
//     hold the marker lifecycle_call); looked at by
//     TestKeptPlansOfTheThisOrAllProcedures and asserted by
//     TestTheOwedCallsReadOfASessionSeeksItsRowsInAKeptPlan; written as one
//     statement its generic test of the session was a Seq Scan of
//     lifecycle_call.
//   - set_caps (p_agent, empty for the session itself): the argument
//     picks one of two statements by IF, each by key; looked at by
//     TestKeptPlansOfTheThisOrAllProcedures; seeks (a Seq Scan of the small
//     session table after ANALYZE is the planner's choice by cost: with
//     sequential scans off the same generic plan seeks session_pkey).
//   - _may_address (p_from, empty or NULL for the outside): a SQL function
//     of two lookups by key, short-circuited; read, not planned apart.
//
// _stream_prev takes no such argument but runs in the pump's read: looked
// at by TestKeptPlansOfTheThisOrAllProcedures and asserted by
// TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows; written plainly its
// kept plan walked outbox_event_pkey backward from the page with the
// actor as a filter (with no statistics 2,436 rows of other sessions
// removed to find 20), and with its bounds written as row comparisons it
// seeks outbox_pos_idx.
// Arguments that are values a row is built from, not bounds of a read
// (_fork_rekey's NULLs, _transition's p_pos, fork_session's p_as_of,
// commit_step's p_status and p_labels, _binding_depth's NULL source), are
// not on the list. The modules', the catalog's, the directory's and the
// secret plane's Postgres stores define no SQL functions: their statements
// are written in Go with placeholders.
//
// A lesson of the collation change (2026-11-13): making a comparison
// indexable can change which index a neighbouring condition uses. Once
// outbox_event.agent_id had agent.id's collation, the backlog read's
// others step stopped reading the page's range by position and sought the
// actor's whole outbox by outbox_pos_idx instead, the range a join filter
// (every row the actor ever wrote, on every commit), a regression no test
// of the statements the change was meant for saw. So a change of a
// collation or of an index is followed by the whole survey
// (TestKeptPlansOfTheThisOrAllProcedures and every plan test here), not
// only by the statements it was made for.
type ProcPlans struct {
	First, Kept, Generic []string
}

// Of is the plans, first, kept and forced generic, of the one nested
// statement whose text holds marker.
func (p ProcPlans) Of(t *testing.T, marker string) (first, kept, generic string) {
	t.Helper()
	pick := func(which string, plans []string) string {
		var found []string
		for _, s := range plans {
			if strings.Contains(s, marker) {
				found = append(found, s)
			}
		}
		require.Len(t, found, 1, "%s: one statement holding %q among %d plans", which, marker, len(plans))
		return found[0]
	}
	return pick("first", p.First), pick("kept", p.Kept), pick("generic", p.Generic)
}

// ProcedurePlans is the plans of every statement call runs, nested ones
// included (see the doc above).
func ProcedurePlans(t *testing.T, pool *pgxpool.Pool, call string, args ...any) ProcPlans {
	t.Helper()
	var p ProcPlans
	calls := ExplainedCalls(t, pool, "auto", KeptCalls, call, args...)
	p.First, p.Kept = calls[0], calls[KeptCalls-1]
	p.Generic = ExplainedCalls(t, pool, "force_generic_plan", 1, call, args...)[0]
	return p
}

// ExplainedCalls makes n calls of call on one fresh connection under
// plan_cache_mode mode, auto_explain on, and returns each call's plans.
func ExplainedCalls(t *testing.T, pool *pgxpool.Pool, mode string, n int, call string, args ...any) [][]string {
	t.Helper()
	return ExplainedCallsEach(t, pool, mode, n, func(int) (string, []any) { return call, args })
}

// ExplainedCallsEach is ExplainedCalls for a call that cannot be made twice
// with the same arguments (a fork or an import names the session it
// creates): call i's statement and arguments are each(i).
func ExplainedCallsEach(t *testing.T, pool *pgxpool.Pool, mode string, n int, each func(i int) (string, []any)) [][]string {
	t.Helper()
	ctx := ReadGuard(t) // the calls under the read's hang guard
	AssertPlanSteady(t, pool)
	defer AssertPlanSteady(t, pool)
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`,
		fmt.Sprintf(`SET plan_cache_mode = %s`, mode)} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	var out [][]string
	for i := range n {
		notices = nil
		call, args := each(i)
		r, err := conn.Query(ctx, call, args...)
		require.NoError(t, err)
		for r.Next() {
		}
		require.NoError(t, r.Err())
		r.Close()
		out = append(out, notices)
	}
	return out
}

// WithAndWithoutStatistics runs check on pool's database twice: first with
// no statistics on any table of the schema (autovacuum off on every table
// since before the seed, newPlanPool, none analyzed: asserted before and
// after check), then after the test's own ANALYZE (every table analyzed,
// none by autovacuum: asserted before and after check).
func WithAndWithoutStatistics(t *testing.T, pool *pgxpool.Pool, check func(t *testing.T, way string)) {
	t.Helper()
	for _, way := range []string{"no statistics", "analyzed"} {
		t.Run(way, func(t *testing.T) {
			state := NeverAnalyzed
			if way == "analyzed" {
				_, err := pool.Exec(context.Background(), `ANALYZE`)
				require.NoError(t, err)
				state = AnalyzedByTheTest
			}
			state(t, pool)
			check(t, way)
			state(t, pool)
		})
	}
}

// ReadHangGuard is how long a test lets one call of a backlog read run:
// a guard against a hang (a loop in a procedure that never ends, which a
// mutation of the sweeper's loop showed is a hang and not a failure),
// never a wait; the database cancels the statement when it passes.
const ReadHangGuard = 60 * time.Second

// ReadGuard is a context that ends ReadHangGuard from now, or when t ends.
func ReadGuard(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), ReadHangGuard)
	t.Cleanup(cancel)
	return ctx
}

// OutboxNodes is every node of plan that reads outbox_event, with the
// lines under it up to its first child: the node's own line, its index
// condition and filter, the rows its filter removed.
func OutboxNodes(plan string) []string {
	lines := strings.Split(plan, "\n")
	var out []string
	for i, l := range lines {
		if !strings.Contains(l, "on outbox_event") {
			continue
		}
		node := []string{strings.TrimSpace(l)}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			node = append(node, strings.TrimSpace(n))
		}
		out = append(out, strings.Join(node, "\n"))
	}
	return out
}

// FunctionCalls is how many times run's statements called _stream_prev
// and _stream_binding_of, read from the transaction's own function
// statistics (track_functions, pg_stat_get_xact_function_calls), run in
// the state AssertPlanSteady asserts.
func FunctionCalls(t *testing.T, pool *pgxpool.Pool, run func(pgx.Tx)) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	AssertPlanSteady(t, pool)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SET LOCAL track_functions = 'all'`)
	require.NoError(t, err)
	run(tx)
	rows, err := tx.Query(ctx, `SELECT p.proname, coalesce(pg_stat_get_xact_function_calls(p.oid), 0) FROM pg_proc p
		WHERE p.proname IN ('_stream_prev', '_stream_binding_of')`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		require.NoError(t, rows.Scan(&name, &n))
		out[name] += n
	}
	require.NoError(t, rows.Err())
	t.Logf("function calls: %v", out)
	return out
}

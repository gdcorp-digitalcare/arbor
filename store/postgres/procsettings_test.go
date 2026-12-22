//go:build integration

package postgres_test

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
)

// noSettingSQL is every SQL-language function of 002_procs.sql that reads
// or writes a table, and why it does not carry enable_seqscan = off: on
// PostgreSQL 17 a SQL function keeps no plan of its own (its statements are
// planned again in each transaction that runs it, or the function is
// inlined into the plan of the statement that calls it, and a SET in its
// header would forbid the inlining). Called from a procedure with the
// setting, it is planned under it; called from Go, it is the Go
// statement's, which no function's setting reaches.
var noSettingSQL = map[string]string{
	"session_head":         "one backward probe of write_end's key, the table's only index (no plan to choose); called by archive_session, and by the snapshot's Go statement (coordination.go), which no setting reaches",
	"_end_write":           "an INSERT of one row by VALUES: no read, no plan to choose",
	"_end_write_since":     "planned in each transaction that runs it; called only by procedures with the setting",
	"_unfinished":          "planned in each transaction that runs it; called only by procedures with the setting",
	"_may_address":         "planned in each transaction that runs it; called only by procedures with the setting",
	"_subtree":             "inlined into its caller's statement; called only by procedures with the setting",
	"_binding_depth":       "planned in each transaction that runs it; called only by procedures with the setting",
	"_stream_binding_of":   "planned in each transaction that runs it; called only by procedures with the setting",
	"defer_lifecycle_call": "an UPDATE by key of lifecycle_call from Go, planned in each transaction that runs it",
	"ack_lifecycle_call":   "a DELETE by key of lifecycle_call from Go, planned in each transaction that runs it",
}

// commitProcedures is every PROCEDURE of 002_procs.sql: one that COMMITs
// inside its body cannot carry a SET clause, so it asks for the index scan
// with set_config('enable_seqscan', 'off', true) before each statement
// (the test holds it to that, and holds the list exact).
var commitProcedures = map[string]string{
	"renew_leases": "COMMITs after each agent row (K-88): it holds no row while it waits for another",
}

// noTablePlpgsql is every plpgsql function of 002_procs.sql that reads no
// table, so has no plan of a table to keep.
var noTablePlpgsql = map[string]string{
	"_fork_rekey":          "rewrites a text by a map of ids; reads no table",
	"_fork_rekey_seq":      "rewrites a text by a map of ids, key by key (a fork whose ids do not overlap); reads no table",
	"_fork_rekey_pre":      "rewrites a text by a map of ids with a pattern built once per fork (_fork_rekey_pat); reads no table",
	"stream_backlog":       "a dispatcher: picks one of four statements by its arguments, each a procedure with the setting",
	"owed_lifecycle_calls": "a dispatcher: picks one of two statements by its session (K-31), each a procedure with the setting",
	"_agent_row":           "builds a row from its arguments; reads no table",
}

// TestEveryProcedureThatReadsATableRunsWithSequentialScansOff holds the
// rule of 002_procs.sql's conventions (docs/read-write.md §4.6, *A plan
// made young and kept*, and §10): every plpgsql function of the schema
// whose body reads or writes one of its tables or views carries SET
// enable_seqscan = off (pg_proc.proconfig), and every function that does
// not is named above with its reason. A table is read when the body names
// it after FROM, JOIN, INTO, UPDATE, ONLY or TABLE. The lists are exact: a
// function added to the schema, or one whose body changes, fails until it
// carries the setting or is named here.
func TestEveryProcedureThatReadsATableRunsWithSequentialScansOff(t *testing.T) {
	ctx := context.Background()
	pool := integtest.NewPool(t, adminURL)
	var rels []string
	rows, err := pool.Query(ctx, `SELECT c.relname FROM pg_class c
		 WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind IN ('r', 'v', 'm', 'p')`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		rels = append(rels, regexp.QuoteMeta(n))
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, rels)
	sort.Strings(rels)
	readsRe := regexp.MustCompile(`(?i)\b(?:from|join|into|update|only|table)\s+(` + strings.Join(rels, "|") + `)\b`)

	type fn struct {
		name, sig, lang, src, kind string
		config                     []string
	}
	var fns []fn
	rows, err = pool.Query(ctx, `SELECT p.proname, p.oid::regprocedure::text, l.lanname, p.prosrc, p.prokind::text, coalesce(p.proconfig, '{}')
		  FROM pg_proc p JOIN pg_language l ON l.oid = p.prolang
		 WHERE p.pronamespace = current_schema()::regnamespace ORDER BY 2`)
	require.NoError(t, err)
	for rows.Next() {
		var f fn
		require.NoError(t, rows.Scan(&f.name, &f.sig, &f.lang, &f.src, &f.kind, &f.config))
		fns = append(fns, f)
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, fns)

	seenSQL, seenNoTable, seenProc := map[string]bool{}, map[string]bool{}, map[string]bool{}
	set := 0
	for _, f := range fns {
		if f.kind == "p" {
			seenProc[f.name] = true
			_, named := commitProcedures[f.name]
			assert.True(t, named, "%s is a PROCEDURE: name it in commitProcedures with its reason", f.sig)
			assert.Empty(t, f.config, "%s is a procedure that commits and carries a SET clause (which forbids COMMIT)", f.sig)
			assert.Contains(t, f.src, "set_config('enable_seqscan', 'off', true)", "%s must ask for the index scan itself", f.sig)
			continue
		}
		reads := readsRe.FindStringSubmatch(f.src)
		hasSetting := false
		for _, c := range f.config {
			if c == "enable_seqscan=off" {
				hasSetting = true
			}
		}
		switch {
		case f.lang == "plpgsql" && reads != nil:
			assert.True(t, hasSetting, "%s reads %s and has no SET enable_seqscan = off (its settings %v)", f.sig, reads[1], f.config)
			if hasSetting {
				set++
			}
		case f.lang == "plpgsql":
			seenNoTable[f.name] = true
			_, named := noTablePlpgsql[f.name]
			assert.True(t, named, "%s is plpgsql and reads no table: name it in noTablePlpgsql with its reason, or the test's reading of its body is wrong", f.sig)
			assert.False(t, hasSetting, "%s reads no table and carries the setting", f.sig)
		case f.lang == "sql" && reads != nil:
			seenSQL[f.name] = true
			_, named := noSettingSQL[f.name]
			assert.True(t, named, "%s is a SQL function that reads %s: name it in noSettingSQL with its reason (or make it plpgsql with the setting)", f.sig, reads[1])
			assert.False(t, hasSetting, "%s is a SQL function and carries the setting, which forbids its inlining", f.sig)
		default:
			assert.False(t, hasSetting, "%s (%s) reads no table and carries the setting", f.sig, f.lang)
		}
	}
	for name := range commitProcedures {
		assert.True(t, seenProc[name], "commitProcedures names %s, which is no procedure of the schema", name)
	}
	for name := range noSettingSQL {
		assert.True(t, seenSQL[name], "noSettingSQL names %s, which is no SQL function reading a table of the schema", name)
	}
	for name := range noTablePlpgsql {
		assert.True(t, seenNoTable[name], "noTablePlpgsql names %s, which is no plpgsql function reading no table", name)
	}
	t.Logf("%d functions in the schema; %d plpgsql functions read a table and carry the setting; %d SQL functions read a table without it; %d plpgsql functions read none",
		len(fns), set, len(seenSQL), len(seenNoTable))
}

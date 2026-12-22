package sqlite_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// requireSessionColumnsAfter checks, on what a case left, that every step and
// outbox row carries its agent's session (docs/bugs.md K-82: the column is a
// copy of the agent's, which the ledger's reads seek by): no row whose
// session_id differs from its agent's, and none whose agent is gone.
func requireSessionColumnsAfter(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, table := range []string{"turn_step", "outbox_event"} {
		var n int
		var example sql.NullString
		err := db.QueryRow(`SELECT count(*), max(x.agent_id || ' in ' || x.session_id || ', its agent in ' || coalesce(a.session_id, 'no agent'))
			FROM `+table+` x LEFT JOIN agent a ON a.id = x.agent_id
			WHERE a.id IS NULL OR a.session_id <> x.session_id`).Scan(&n, &example)
		require.NoError(t, err)
		require.Zero(t, n, "%s: %d rows whose session_id is not their agent's (one: %s)", table, n, example.String)
	}
}

// insertInto finds a statement that writes a row of a table that carries its
// agent's session, the string literal from its INSERT to its closing quote.
var insertInto = regexp.MustCompile("(?is)INSERT\\s+(?:OR\\s+\\w+\\s+)?INTO\\s+(turn_step|outbox_event)\\b[^`]*")

// updateMoves finds a statement that changes a row's agent or session.
var updateMoves = regexp.MustCompile("(?is)UPDATE\\s+(turn_step|outbox_event)\\s+SET\\s[^`]*\\b(agent_id|session_id)\\s*=")

// Every insert of a step or an outbox row writes its session from its agent's
// row in the same statement, `(SELECT session_id FROM agent WHERE id = ?1)` with
// the agent as ?1, so the copy is the agent's by the statement's form; and no
// statement moves a row to another agent or session (docs/bugs.md K-82). The
// contract's check (requireSessionColumnsAfter) is the rows' side of it.
func TestEveryInsertOfAStepOrAnOutboxRowNamesItsSession(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, m := range insertInto.FindAllStringSubmatch(string(src), -1) {
			found++
			stmt := m[0]
			require.Regexp(t, `\(\s*agent_id\s*,\s*session_id\s*,`, stmt, "%s: an insert into %s names agent_id then session_id first:\n%s", f, m[1], stmt)
			require.Contains(t, stmt, "VALUES (?1, (SELECT session_id FROM agent WHERE id = ?1),", "%s: an insert into %s takes its session from its agent's row:\n%s", f, m[1], stmt)
		}
		for _, m := range updateMoves.FindAllStringSubmatch(string(src), -1) {
			t.Errorf("%s: a statement moves a %s row to another %s:\n%s", f, m[1], m[2], m[0])
		}
	}
	require.GreaterOrEqual(t, found, 3, "the store's inserts of steps and outbox rows (stepInsert, outboxInsert, the fork's shared step) are found")
}

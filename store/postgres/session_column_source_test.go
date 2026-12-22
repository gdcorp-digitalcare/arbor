package postgres_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	sessionCopyInsert = regexp.MustCompile(`(?is)INSERT\s+INTO\s+(turn_step|outbox_event)\s*\(([^)]*)\)`)
	sessionCopyMove   = regexp.MustCompile(`(?is)UPDATE\s+(turn_step|outbox_event)\b[^;]*?\bSET\b[^;]*?\b(agent_id|session_id)\s*=`)
)

// A step and an outbox row carry their agent's session (docs/bugs.md K-83),
// which the foreign key on (agent_id, session_id) holds to the agent's row;
// this reads the procedures' sources, so a new writer that leaves the column
// out fails here before a contract case runs it (the column is NOT NULL, so
// it would fail there too), and no statement moves a row to another agent
// or session. The contract's check (requireSessionColumnsAfter) is the rows'
// side of it.
func TestEveryInsertOfAStepOrAnOutboxRowNamesItsSession(t *testing.T) {
	found := 0
	for _, f := range procedureSources(t) {
		for _, m := range sessionCopyInsert.FindAllStringSubmatch(f.body, -1) {
			found++
			require.Regexp(t, `\bsession_id\b`, m[2], "%s: an insert into %s names session_id: (%s)", f.name, m[1], strings.TrimSpace(m[2]))
		}
		for _, m := range sessionCopyMove.FindAllStringSubmatch(f.body, -1) {
			t.Errorf("%s: a statement moves a %s row to another %s:\n%s", f.name, m[1], m[2], m[0])
		}
	}
	require.Equal(t, 7, found, "the procedures' inserts of steps and outbox rows: commit_step's two, the close's outcome, the fork's two and the import's two")

	// and the node's Go code writes neither table itself
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NotRegexp(t, `(?i)INSERT\s+INTO\s+(turn_step|outbox_event)\b`, string(src), "%s writes a step or an outbox row outside the procedures", f)
	}
}

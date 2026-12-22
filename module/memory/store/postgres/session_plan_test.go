//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/postgres"
)

// The consistency checker's reads of the sessions the notes name seek the
// indexes that lead with (app, session), once the tables have statistics
// (autovacuum analyzes a grown table at once; before that the planner's
// defaults read a table this small whole, which is logged and not held to
// the plan).
// The plans are of the statements with literals in place of the parameters:
// the custom plan, which is the plan a prepared statement runs until a
// generic one costs no more.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.New(ctx, pool)
	require.NoError(t, err)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3000; i++ {
		id := fmt.Sprintf("s%05d", i)
		_, err := s.Put(ctx, mem.Write{Ref: mem.Ref{App: "app", Session: id, Among: mem.AmongAll, Key: "k"}, Text: "x",
			Call: mem.Call{App: "app", Session: id, By: "a1", ID: "c1", At: at}})
		require.NoError(t, err)
	}
	cases := []struct {
		name, query  string
		args         []string
		index, table string
	}{
		{"sweep", postgres.SessionsAfterQuery, []string{"'app'", "'s00005'", "100"}, "memory_note_session", "memory_note"},
		{"notes", postgres.NoteRowsQuery, []string{"'app'", "'s00005'"}, "memory_note_session", "memory_note"},
		{"revisions", postgres.RevisionRowsQuery, []string{"'app'", "'s00005'"}, "memory_note_revision_pkey", "memory_note_revision"},
		{"calls", postgres.CallRowsQuery, []string{"'app'", "'s00005'"}, "memory_call_pkey", "memory_call"},
	}
	check := func(way string, hold bool) {
		for _, c := range cases {
			q := c.query
			for i := len(c.args); i >= 1; i-- {
				q = strings.ReplaceAll(q, fmt.Sprintf("$%d", i), c.args[i-1])
			}
			rows, err := pool.Query(ctx, `EXPLAIN (COSTS OFF) `+q)
			require.NoError(t, err)
			var plan []string
			for rows.Next() {
				var line string
				require.NoError(t, rows.Scan(&line))
				plan = append(plan, line)
			}
			rows.Close()
			p := strings.Join(plan, "\n")
			t.Logf("%s, %s:\n%s", way, c.name, p)
			if hold {
				assert.Contains(t, p, c.index, way+", "+c.name)
				assert.NotContains(t, p, "Seq Scan on "+c.table, way+", "+c.name)
				assert.NotContains(t, p, "Sort", way+", "+c.name)
			}
		}
	}
	check("grown, no statistics", false)
	for _, table := range []string{"memory_note", "memory_note_revision", "memory_call"} {
		_, err = pool.Exec(ctx, `ANALYZE `+table)
		require.NoError(t, err)
	}
	check("analyzed", true)
}

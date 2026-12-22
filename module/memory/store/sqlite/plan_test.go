package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/sqlite"
	"github.com/loaapp/arbor/module/moduletest"
)

// The consistency checker's reads of the sessions the notes name seek the
// indexes that lead with (app, session): no scan of the table and no sort,
// young, grown and after ANALYZE. The sweep reads memory_note_session in
// its order (a covering index), the counts of one session its index and the
// primary keys of the history and the calls.
func TestTheSessionReadsSeekTheirIndexes(t *testing.T) {
	ctx := context.Background()
	db := openKernel(t).DB()
	s, err := sqlite.New(db)
	require.NoError(t, err)
	cases := []struct {
		name, query string
		args        []any
		want        string
	}{
		{"sweep", sqlite.SessionsAfterQuery, []any{"app", "s5", 100}, `SEARCH memory_note USING (COVERING )?INDEX memory_note_session`},
		{"notes", sqlite.NoteRowsQuery, []any{"app", "s5"}, `SEARCH memory_note USING (COVERING )?INDEX memory_note_session`},
		{"revisions", sqlite.RevisionRowsQuery, []any{"app", "s5"}, `SEARCH memory_note_revision USING (COVERING )?INDEX sqlite_autoindex_memory_note_revision_1`},
		{"calls", sqlite.CallRowsQuery, []any{"app", "s5"}, `SEARCH memory_call USING (COVERING )?INDEX sqlite_autoindex_memory_call_1`},
	}
	check := func(way string) {
		for _, c := range cases {
			p := moduletest.SQLitePlan(t, db, c.query, c.args...)
			t.Logf("%s, %s:\n%s", way, c.name, p)
			assert.Regexp(t, c.want, p, way+", "+c.name)
			assert.NotContains(t, p, "TEMP B-TREE", way+", "+c.name)
			assert.NotContains(t, p, "SCAN memory", way+", "+c.name)
		}
	}
	check("young")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("s%05d", i)
		_, err := s.Put(ctx, mem.Write{Ref: mem.Ref{App: "app", Session: id, Among: mem.AmongAll, Key: "k"}, Text: "x",
			Call: mem.Call{App: "app", Session: id, By: "a1", ID: "c1", At: at}})
		require.NoError(t, err)
	}
	check("grown")
	_, err = db.Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}

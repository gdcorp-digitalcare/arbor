package sqlite_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The lifetime sweep (Sweep, every 10 s on every node: docs/tasks.md K-20,
// docs/read-write.md §4.6) is two statements, the actors past their
// lifetime and the actors idle past their limit, each handing the store's
// loop the ids it will close and no others. Until 2026-11-16 it was one
// read of every live actor, every column decoded, each read again; the
// statements still scan the table's rows in proportion to the live actors
// (no index serves either: none is added), and what the split changes is
// what they hand the loop. Pinned here: the rows each returns are the due
// ones, the actors due by both are in the first only, and the plan of each
// is one scan of agent with no other table read. SQLite has no plan
// counters per row, so the rows a statement hands the loop are counted by
// running it.
func TestTheLifetimeSweepsStatementsHandTheLoopOnlyTheDueActors(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	at := coordtest.T0()
	far := at.Add(30 * 24 * time.Hour)
	mk := func(sid string, i int, life time.Time, idle time.Duration) domain.Agent {
		return domain.Agent{ID: fmt.Sprintf("%s-a%d", sid, i), SessionID: sid, DefinitionURN: "seed:one:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: life, CreatedAt: at.Add(time.Duration(i) * time.Millisecond), Idle: domain.Duration(idle)}
	}
	session := func(id string, ags ...domain.Agent) {
		require.NoError(t, s.CreateSession(t.Context(), domain.Session{ID: id, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, ags, nil, nil))
	}
	for i := range 200 {
		sid := fmt.Sprintf("live-%03d", i)
		var ags []domain.Agent
		for j := range 5 {
			ags = append(ags, mk(sid, j, far, 0))
		}
		session(sid, ags...)
	}
	for i := range 50 { // closed: not live, never read as due
		sid := fmt.Sprintf("gone-%03d", i)
		a := mk(sid, 0, at.Add(time.Hour), time.Minute)
		session(sid, a)
		_, err := s.KillSubtree(t.Context(), a.ID, at)
		require.NoError(t, err)
	}
	soon := at.Add(time.Hour)
	session("due-life", mk("due-life", 0, soon, 0), mk("due-life", 1, soon, 0), mk("due-life", 2, soon, time.Minute)) // two, and one past both
	session("due-idle", mk("due-idle", 0, far, time.Minute), mk("due-idle", 1, far, time.Minute), mk("due-idle", 2, far, time.Minute), mk("due-idle", 3, far, time.Minute))
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)

	now := at.Add(2 * time.Hour)
	life, idle := sqlite.SweepQueries(now)
	for _, c := range []struct {
		name string
		q    sqlite.SweepQuery
		want []string
	}{
		{"past their lifetime", life, []string{"due-life-a0", "due-life-a1", "due-life-a2"}},
		{"idle past their limit, not past their lifetime", idle, []string{"due-idle-a0", "due-idle-a1", "due-idle-a2", "due-idle-a3"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows, err := s.DB().Query(c.q.SQL, c.q.Args...)
			require.NoError(t, err)
			defer rows.Close()
			var got []string
			for rows.Next() {
				var id string
				var created int64
				require.NoError(t, rows.Scan(&id, &created))
				got = append(got, id)
			}
			require.NoError(t, rows.Err())
			assert.Equal(t, c.want, got, "the rows handed to the loop: the due actors, oldest first, no live actor not due, no closed one")

			p := plan(t, s, c.q.SQL, c.q.Args...)
			t.Logf("plan:\n%s", strings.Join(p, "\n"))
			scans := 0
			for _, line := range p {
				if strings.HasPrefix(line, "SCAN agent") {
					scans++
				} else {
					assert.False(t, strings.HasPrefix(line, "SCAN") || strings.HasPrefix(line, "SEARCH"), "another table or an index read: %q", line)
				}
			}
			assert.Equal(t, 1, scans, "one pass over the agent table's rows (no index serves the test; none is added)")
		})
	}
}

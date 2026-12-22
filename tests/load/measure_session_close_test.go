//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// SQLite's commit that closes a session (docs/bugs.md, "Three costs that
// grow with the store"): a session of one actor, terminated, whose final
// step closes the actor and so the session, timed on a store seeded with
// coordtest.SeedConversations to about MEASURE_ROWS messages (1,000, 10,000
// and 100,000 by default: 200 messages a seeded session of 100 turns).
// MEASURE_CALLS closes a size (default 400), after 20 not timed; the CPU
// profile of the timed closes at each size is written to
// MEASURE_PROFILE_DIR (default the test's temp directory) as
// sqlite-close-<rows>.pprof, for `go tool pprof -top -cum`. It asserts
// nothing:
//
//	go test -tags measure -run '^TestMeasureSQLiteSessionClose$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureSQLiteSessionClose(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ROWS", []int{1000, 10000, 100000})
	calls := measureEnv(t, "MEASURE_CALLS", 400)
	dir := envOr("MEASURE_PROFILE_DIR", t.TempDir())
	t.Logf("load average before: %s", loadAverage())
	for _, rows := range sizes {
		t.Run(fmt.Sprintf("rows=%d", rows), func(t *testing.T) {
			ctx := context.Background()
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			coordtest.SeedConversations(t, s, "bulk", max(1, rows/200), 100)

			close1 := func(i int) time.Duration { return closeOneSession(t, s, fmt.Sprintf("close-%d-%d", rows, i)) }
			for i := range 20 {
				close1(-1 - i)
			}
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("sqlite-close-%d.pprof", rows)))
			require.NoError(t, err)
			defer f.Close()
			var ds []time.Duration
			require.NoError(t, pprof.StartCPUProfile(f))
			for i := range calls {
				ds = append(ds, close1(i))
			}
			pprof.StopCPUProfile()
			for _, q := range []string{
				`SELECT e.payload, e.rekey FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = 'x' AND e.kind = 'outcome' ORDER BY e.pos`,
				`SELECT count(*) FROM outbox_event e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = 'x' AND e.kind = 'outcome'`,
			} {
				rs, err := s.DB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+q)
				require.NoError(t, err)
				var plan []string
				for rs.Next() {
					var id, parent, notused int
					var detail string
					require.NoError(t, rs.Scan(&id, &parent, &notused, &detail))
					plan = append(plan, detail)
				}
				require.NoError(t, rs.Close())
				t.Logf("PLAN rows=%d %q: %q", rows, q[:60], plan)
			}
			sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
			t.Logf("MEASURE sqlite-close rows=%d calls=%d p50_ms=%s p95_ms=%s max_ms=%s profile=%s", rows, calls,
				ms(ds[len(ds)/2]), ms(ds[len(ds)*95/100]), ms(ds[len(ds)-1]), f.Name())
		})
	}
	t.Logf("load average after: %s", loadAverage())
}

func seqsOf(ms []domain.Message) []int64 {
	out := make([]int64, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}

// closeOneSession opens a session of one actor on s, boots it, terminates
// it and closes it, and returns how long the final step's commit took: the
// commit that closes the actor and so the session.
func closeOneSession(t *testing.T, s domain.CoordinationStore, sid string) time.Duration {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	root := sid + "-root"
	require.NoError(t, s.CreateSession(ctx,
		domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
		[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
		[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, s, c.Due, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: []byte(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentRunning, Done: true}}, at))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: sid + "-t", SessionID: sid, ToAgent: root, FromAgent: root, Kind: domain.KindTerminate,
		Payload: []byte(`{"reason":"resolved"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, root, "n", time.Hour, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, s, nil, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: []byte(`[]`), Status: domain.AgentClosing}}, at))
	final := domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 2, Node: "n",
		Out: domain.Step{Recorded: []byte(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentClosed, Done: true}}
	began := time.Now()
	require.NoError(t, coordtest.CommitStamped(ctx, s, c.Due, final, at))
	took := time.Since(began)
	ses, err := s.GetSession(ctx, sid)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, ses.Status, "the final step closes the session")
	return took
}

// The same close on Postgres, where close_session (store/postgres/sql/
// 002_procs.sql) reads the session's outcome rows through agent as SQLite
// does: on a store seeded to MEASURE_ROWS messages (default 100,000), after
// ANALYZE, MEASURE_CALLS closes timed (default 100, after 10 not), then the
// three statements' plans for the last session closed, EXPLAIN (ANALYZE,
// BUFFERS): the successor's read, the EXISTS and _keep_outcome's read. It
// asserts nothing:
//
//	go test -tags measure -run '^TestMeasurePostgresSessionClose$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresSessionClose(t *testing.T) {
	sizes := measureInts(t, "MEASURE_ROWS", []int{100000})
	calls := measureEnv(t, "MEASURE_CALLS", 100)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, rows := range sizes {
		t.Run(fmt.Sprintf("rows=%d", rows), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			coordtest.SeedConversations(t, s, fmt.Sprintf("bulk%d", rows), max(1, rows/200), 100)
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			for i := range 10 {
				closeOneSession(t, s, fmt.Sprintf("pgclose-%d-w%d", rows, i))
			}
			var ds []time.Duration
			last := ""
			for i := range calls {
				last = fmt.Sprintf("pgclose-%d-%d", rows, i)
				ds = append(ds, closeOneSession(t, s, last))
			}
			sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
			t.Logf("MEASURE pg-close rows=%d calls=%d p50_ms=%s p95_ms=%s max_ms=%s", rows, calls,
				ms(ds[len(ds)/2]), ms(ds[len(ds)*95/100]), ms(ds[len(ds)-1]))
			for _, q := range []string{
				`SELECT e.payload FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = $1 AND e.kind = 'outcome' AND jsonb_typeof(e.payload -> 'successor') = 'object' ORDER BY e.pos LIMIT 1`,
				`SELECT EXISTS (SELECT 1 FROM outbox_event e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = $1 AND e.kind = 'outcome')`,
				`SELECT e.payload FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = $1 AND e.kind = 'outcome' ORDER BY e.pos DESC LIMIT 1`,
			} {
				rs, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, last)
				require.NoError(t, err)
				var plan []string
				for rs.Next() {
					var line string
					require.NoError(t, rs.Scan(&line))
					plan = append(plan, line)
				}
				rs.Close()
				t.Logf("PLAN rows=%d %s\n%s", rows, q[:70], strings.Join(plan, "\n"))
			}
		})
	}
}

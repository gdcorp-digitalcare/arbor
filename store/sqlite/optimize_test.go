package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// seedUnanalyzed fills a database with the sessions of one big app in 5,000 partitions, and their agents, by SQL, so no statistics
// are made.
func seedUnanalyzed(t *testing.T, s *sqlite.Store, n int) {
	t.Helper()
	_, err := s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < %d)
		INSERT INTO session (id, app, status, created_at, partition, revision, labels)
		SELECT 's' || i, 'big', CASE WHEN i %% 10 = 0 THEN 'closed' ELSE 'running' END, i * 60000000000,
		       'part-' || (i %% 5000), 1, '{}' FROM g`, n))
	require.NoError(t, err)
	_, err = s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < %d)
		INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at, epoch, final_epoch, lease_holder)
		SELECT 'a' || i, 's' || i, '/a', 'x:y:1', 'running', 1, 1, 1, 1, '' FROM g`, n))
	require.NoError(t, err)
}

func statRows(t *testing.T, s *sqlite.Store) map[string]bool {
	t.Helper()
	var exists int
	require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_stat1'`).Scan(&exists))
	if exists == 0 {
		return map[string]bool{} // never analyzed: SQLite makes the table at the first ANALYZE
	}
	rows, err := s.DB().Query(`SELECT DISTINCT tbl FROM sqlite_stat1`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var tbl string
		require.NoError(t, rows.Scan(&tbl))
		out[tbl] = true
	}
	require.NoError(t, rows.Err())
	return out
}

func partitionPlan(t *testing.T, s *sqlite.Store) string {
	t.Helper()
	f := domain.SessionFilter{App: "big", Partition: "part-7", Status: domain.SessionStatus("running"), Limit: 50}
	for _, st := range sqlite.SessionStatements(f, domain.TallyQuery{}) {
		if st.Name == "page" {
			return strings.Join(plan(t, s, st.SQL, st.Args...), "\n")
		}
	}
	t.Fatal("no page statement")
	return ""
}

// oldPartitionIndex gives the test's database the partition index K-78
// replaced, (app, partition) without the listing's order, and none of the
// new one, which the migration makes again at every open: with no
// statistics the page walks the app's rows by session_app_created_idx, and
// only statistics turn it to the partition's index. It is the class of
// statement the statistics are for, held by the shape K-78 cured.
func oldPartitionIndex(t *testing.T, s *sqlite.Store) {
	t.Helper()
	_, err := s.DB().Exec(`DROP INDEX IF EXISTS session_app_partition_created_idx;
		CREATE INDEX IF NOT EXISTS session_app_partition_idx ON session (app, partition)`)
	require.NoError(t, err)
}

// A database never analyzed gets statistics at its first open (PRAGMA
// optimize at open): the sessions' page of a rare partition plans the
// partition's index with them, and the app's whole listing without.
func TestOpenGivesANeverAnalyzedDatabaseItsStatistics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	seedUnanalyzed(t, s, 20000)
	oldPartitionIndex(t, s)
	assert.False(t, statRows(t, s)["session"] || statRows(t, s)["agent"], "no statistics before the reopen")
	before := partitionPlan(t, s)
	assert.Contains(t, before, "session_app_created_idx", "with no statistics the page walks the app's rows")
	t.Logf("before the reopen:\n%s", before)
	require.NoError(t, s.Close())

	s, err = sqlite.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	stats := statRows(t, s)
	assert.True(t, stats["session"], "statistics for session: %v", stats)
	assert.True(t, stats["agent"], "statistics for agent: %v", stats)
	run := s.OpenOptimize()
	assert.True(t, run.Ran)
	assert.NoError(t, run.Err)
	var limit int
	require.NoError(t, s.DB().QueryRow(`PRAGMA analysis_limit`).Scan(&limit))
	assert.Zero(t, limit, "the run leaves no analysis_limit on the connection: a later ANALYZE reads every row")
	oldPartitionIndex(t, s) // the migration made K-78's index again
	after := partitionPlan(t, s)
	t.Logf("after the reopen:\n%s", after)
	assert.Contains(t, after, "session_app_partition_idx", "the partition's index with statistics")
	assert.NotEqual(t, before, after, "the plan is the one the statistics change")
}

// An in-process database opens empty and makes no run at open.
func TestOpenMakesNoRunForAnInProcessDatabase(t *testing.T) {
	s, err := sqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	assert.False(t, s.OpenOptimize().Ran)
	assert.Zero(t, s.OptimizeRuns())
}

// Calls through the store never run an optimize: the count stays where the
// open left it however many claims and commits are made; only Optimize adds
// to it, and it reads the store's clock for how long it held.
func TestOptimizeRunsOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	s, _ := timedStore(t)
	atOpen := s.OptimizeRuns()
	assert.Equal(t, int64(1), atOpen, "the open's run")

	const commits = 10
	for i := range commits {
		c, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, at0)
		require.NoError(t, err)
		require.True(t, ok, "claim %d", i)
		out := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), Status: domain.AgentRunning, Done: true}
		for _, d := range c.Due {
			out.Consumed = append(out.Consumed, d.Seq)
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Out: out}, at0), "commit %d", i)
		_, err = s.RenewLeases(ctx, "n1", []string{"a1"}, time.Minute, at0)
		require.NoError(t, err)
		_, err = s.ClaimDue(ctx, "n1", time.Minute, 10, at0)
		require.NoError(t, err)
		require.NoError(t, s.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	}
	assert.Equal(t, atOpen, s.OptimizeRuns(), "ten claims, final commits, renewals, polls and releases ran no optimize")

	_, err := s.Optimize(ctx)
	require.NoError(t, err)
	assert.Equal(t, atOpen+1, s.OptimizeRuns())
}

// A run against a closed database returns its error.
func TestOptimizeOnAClosedDatabaseFails(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	require.NoError(t, s.Close())
	_, err = s.Optimize(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "unavailable: %v", err)
}

// An admin command's open beside a live node (OpenBeside) runs no
// optimize: it writes nothing behind the node's back.
func TestOpenBesideRunsNoOptimize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	s, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	assert.Zero(t, s.OptimizeRuns())
	assert.False(t, s.OpenOptimize().Ran)
}

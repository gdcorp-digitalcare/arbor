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
	"github.com/loaapp/arbor/store/sqlite"
)

// The session listing's statements (FindSessions' page and TallySessions'
// counts, buckets, revisions and facets) each seek one app's sessions by an
// index and probe a session's agents by agent_session_idx (the derived chip's
// EXISTS), whatever the other apps hold: no SCAN of session or of agent. They
// are read on a database of two apps' sessions, young (a few rows) and grown,
// before and after ANALYZE (app care is an eighth of the rows: the statement
// that reads an app most of the table holds is rightly a scan); the page reads the app's rows in the listing's
// order by session_app_created_idx and sorts nothing. The placements and the
// partitions are read in the app's own index entries.
func TestTheSessionListingSeeksTheAppAndProbesTheAgents(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	seed := func(from, n int) {
		_, err := s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM g WHERE i < %d)
			INSERT INTO session (id, app, status, created_at, partition, revision, labels, outcome)
			SELECT 'p' || (i %% 2) || '.s' || i, CASE WHEN i %% 8 = 0 THEN 'care' ELSE 'other' || (i %% 7) END,
			       CASE WHEN i %% 10 = 0 THEN 'closed' ELSE 'running' END, i * 60000000000,
			       CASE WHEN i %% 7 = 0 THEN 'part-' || (i %% 5) ELSE '' END, i %% 3, '{"name":"s"}',
			       CASE WHEN i %% 10 = 0 THEN '{"status":"succeeded"}' END FROM g`, from, from+n-1))
		require.NoError(t, err)
		_, err = s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM g WHERE i < %d)
			INSERT INTO agent (id, session_id, path, definition_urn, status, max_lifetime_at, created_at, epoch, final_epoch, projection, lease_holder, lease_expires_at)
			SELECT 'p' || (i %% 2) || '.a' || i, 'p' || (i %% 2) || '.s' || i, '/a' || i, 'care:one:1', 'running', 1, 1,
			       CASE WHEN i %% 17 = 0 THEN 2 ELSE 1 END, 1,
			       CASE WHEN i %% 13 = 0 THEN '{"held":[{"call_id":"c1"}]}' END,
			       CASE WHEN i %% 17 = 0 THEN 'node' ELSE '' END, CASE WHEN i %% 17 = 0 THEN 99999999999999 END FROM g`, from, from+n-1))
		require.NoError(t, err)
	}
	now := time.Unix(0, 1000*60000000000).UTC()
	f := domain.SessionFilter{App: "care", States: []string{"idle", "waiting"}, Text: "s", Revision: 1, Now: now, Limit: 50,
		After: &domain.SessionCursor{CreatedAt: now, ID: "p0.s9999"}, Labels: map[string]string{"name": "s"}}
	tq := domain.TallyQuery{Counts: true, From: now.Add(-48 * time.Hour), Step: time.Hour, Facets: true, ByRevision: true}

	check := func(way string, grown bool) {
		for _, st := range sqlite.SessionStatements(f, tq) {
			p := plan(t, s, st.SQL, st.Args...)
			text := strings.Join(p, "\n")
			t.Logf("%s, %s:\n%s", way, st.Name, text)
			for _, line := range p {
				if !grown {
					break // a table of a few rows is read whole, and rightly
				}
				assert.False(t, strings.HasPrefix(line, "SCAN session"), "%s, %s: a scan of session: %q", way, st.Name, line)
				assert.False(t, strings.HasPrefix(line, "SCAN agent"), "%s, %s: a scan of agent: %q", way, st.Name, line)
				assert.False(t, strings.HasPrefix(line, "SCAN s"), "%s, %s: a scan of session: %q", way, st.Name, line)
				assert.False(t, strings.HasPrefix(line, "SCAN a"), "%s, %s: a scan of agent: %q", way, st.Name, line)
			}
			// the chip's probes of agent are by the index of their session whatever the table's size
			for _, line := range p {
				assert.False(t, strings.HasPrefix(line, "SCAN a") && !strings.Contains(line, "VIRTUAL"), "%s, %s: a scan of agent: %q", way, st.Name, line)
				assert.NotContains(t, line, "agent_parent_idx", "%s, %s: agents sought by their parent, every session's roots", way, st.Name)
			}
			if !grown {
				continue
			}
			switch st.Name {
			case "page":
				assert.Contains(t, text, "USING INDEX session_app_created_idx", way)
				assert.NotContains(t, text, "USE TEMP B-TREE FOR ORDER BY", "%s: the listing's order is the index's", way)
				assert.Contains(t, text, "agent_session_idx", way)
			case "live", "ended":
				if st.Name == "live" {
					assert.Contains(t, text, "agent_session_idx", "%s, %s: the chip probes the session's agents", way, st.Name)
				} else {
					assert.NotContains(t, text, "agent", "%s, %s: the ended sessions are counted with no agents join", way, st.Name)
				}
				assert.Regexp(t, `SEARCH s USING (COVERING )?INDEX session_app_\w+_idx \(app=\?`, text, "%s, %s: the app's rows seeked", way, st.Name)
				if st.Name == "live" {
					assert.Contains(t, text, "SEARCH s USING INDEX session_app_status_idx (app=? AND status=?", "%s, %s: the status class is a positive set the status index seeks", way, st.Name)
				} else {
					assert.Contains(t, text, "SEARCH s USING INDEX session_app_ended_idx (app=? AND kind=? AND status=?", "%s, %s: the ended statuses are a positive set the ended index seeks", way, st.Name)
				}
			case "older", "revisions":
				assert.Regexp(t, `SEARCH s USING (COVERING )?INDEX session_app_\w+_idx \(app=\?`, text, "%s, %s: the app's rows seeked", way, st.Name)
			case "partitions":
				assert.Contains(t, text, "session_app_partition_created_idx", way)
			case "since":
				assert.Contains(t, text, "session_app_created_idx", way)
			}
		}
	}
	seed(1, 60)
	check("young", false)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("young, analyzed", false)
	seed(61, 20000)
	check("grown", true)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("grown, analyzed", true)
}

// The ended pass of an app's plain counts (the app alone, with and without the
// strip) is read off session_app_ended_idx alone: a covering index, no row of
// session read, on a grown, analyzed table.
func TestTheEndedCountsAreACoveringScanOfTheEndedIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.DB().Exec(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < 30000)
		INSERT INTO session (id, app, status, created_at, labels, outcome)
		SELECT 's' || i, CASE WHEN i % 4 = 0 THEN 'care' ELSE 'other' || (i % 7) END,
		       CASE WHEN i % 10 = 0 THEN 'running' ELSE 'closed' END, i * 60000000000, '{"name":"s"}',
		       CASE WHEN i % 10 <> 0 THEN '{"status":"succeeded"}' END FROM g`)
	require.NoError(t, err)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	now := time.Unix(0, 1000*60000000000).UTC()
	f := domain.SessionFilter{App: "care", Now: now}
	for _, tq := range []domain.TallyQuery{{Counts: true}, {Counts: true, From: now.Add(-48 * time.Hour), Step: time.Hour}} {
		for _, st := range sqlite.SessionStatements(f, tq) {
			if st.Name != "ended" {
				continue
			}
			text := strings.Join(plan(t, s, st.SQL, st.Args...), "\n")
			t.Logf("ended (step %v):\n%s", tq.Step, text)
			assert.Contains(t, text, "SEARCH s USING COVERING INDEX session_app_ended_idx (app=? AND kind=? AND status=?")
		}
	}
}

// A partition's state (GetPartition, K-42) is read at the store for that
// partition alone: the tally by revision and status over every session of
// it, and the page of its running sessions, each seek the app's partition
// by session_app_partition_created_idx, whatever the app's other partitions
// hold; on a young table and a grown one, before and after ANALYZE. The
// page is asserted on a table never analyzed too (K-78): it read the app's
// rows by session_app_created_idx there until the partition's index carried
// the listing's order, and the planner had no reason left to take it.
func TestAPartitionsStateSeeksThePartition(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	seed := func(from, n int) {
		_, err := s.DB().Exec(fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM g WHERE i < %d)
			INSERT INTO session (id, app, status, created_at, partition, revision, labels)
			SELECT 's' || i, 'care', CASE WHEN i %% 10 = 0 THEN 'closed' ELSE 'running' END, i * 60000000000,
			       'part-' || (i %% 200), i %% 3, '{}' FROM g`, from, from+n-1))
		require.NoError(t, err)
	}
	tally := domain.SessionFilter{App: "care", Partition: "part-7", Status: domain.SessionStatusAll, Kind: domain.SessionKindAny}
	running := domain.SessionFilter{App: "care", Partition: "part-7", Status: domain.SessionRunning}
	check := func(way string) {
		for _, c := range []struct {
			f    domain.SessionFilter
			tq   domain.TallyQuery
			name string
		}{{tally, domain.TallyQuery{ByRevision: true}, "revisions"}, {running, domain.TallyQuery{}, "page"}} {
			for _, st := range sqlite.SessionStatements(c.f, c.tq) {
				if st.Name != c.name {
					continue
				}
				text := strings.Join(plan(t, s, st.SQL, st.Args...), "\n")
				t.Logf("%s, %s:\n%s", way, st.Name, text)
				assert.Regexp(t, `SEARCH s USING (COVERING )?INDEX session_app_partition_created_idx \(app=\? AND partition=\?`, text, "%s, %s: the partition seeked", way, st.Name)
				assert.NotRegexp(t, `(?m)^SCAN s\b`, text, "%s, %s", way, st.Name)
				if st.Name == "page" {
					assert.NotContains(t, text, "USE TEMP B-TREE FOR ORDER BY", "%s: the page reads the partition in the listing's order and sorts nothing", way)
				}
			}
		}
	}
	seed(1, 400)
	check("young, never analyzed")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("young, analyzed")
	seed(401, 40000)
	check("grown past the statistics")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("grown, analyzed")
}

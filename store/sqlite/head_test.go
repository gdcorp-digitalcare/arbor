package sqlite_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// the head read as it was before K-81: the max of the session's rows, read
// whole.
const oldHeadQuery = `SELECT max(
		(SELECT coalesce(max(max(seq, processed_pos)), 0) FROM message WHERE session_id = ?1),
		(SELECT coalesce(max(e.pos), 0) FROM outbox_event e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = ?1),
		(SELECT coalesce(max(pos), 0) FROM ledger_event WHERE session_id = ?1),
		(SELECT coalesce(max(t.pos), 0) FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = ?1),
		(SELECT coalesce(max(closed_pos), 0) FROM agent WHERE session_id = ?1))`

// A session's head, read by a seek of each source, is the head the whole read
// of its rows gave, for every session of a seeded database (a long one,
// short ones, one just opened) and for one that is not there; and the plan of
// every term is a SEARCH, with no scan and no sort.
func TestTheHeadReadSeeksEachSource(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "mine", 1, 60)
	coordtest.SeedConversations(t, s, "other", 4, 5)
	coordtest.SeedConversations(t, s, "fresh", 2, 0)
	ctx := context.Background()
	ids := []string{"mine-s0", "other-s0", "other-s3", "fresh-s0", "fresh-s1"}
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		for _, id := range ids {
			var want int64
			require.NoError(t, s.DB().QueryRow(oldHeadQuery, id).Scan(&want))
			snaps, err := s.SessionSnapshot(ctx, domain.SnapshotQuery{SessionIDs: []string{id}})
			require.NoError(t, err)
			assert.Positive(t, want, id)
			assert.Equal(t, want, snaps[0].Head, "%s (analyzed %v)", id, analyzed)
		}
		var got int64
		require.NoError(t, s.DB().QueryRow(sqlite.HeadQuery, "nope-s0").Scan(&got))
		assert.Zero(t, got, "a session that is not there")

		p := plan(t, s, sqlite.HeadQuery, "mine-s0")
		all := strings.Join(p, "\n")
		t.Logf("analyzed %v plan:\n%s", analyzed, all)
		assert.NotContains(t, all, "TEMP B-TREE")
		for _, line := range p {
			assert.False(t, strings.HasPrefix(line, "SCAN message") || strings.HasPrefix(line, "SCAN outbox") || strings.HasPrefix(line, "SCAN ledger") || strings.HasPrefix(line, "SCAN turn") || strings.HasPrefix(line, "SCAN t"), "a scan: %q", line)
		}
	}
}

// scannedTables is the tables and indexes a statement reads from the start
// of a range onward, row by row (a Next, or a Last or a Rewind that starts a
// scan of the whole), read off its bytecode. The seek of the max of an index
// (SeekLE then one Prev) takes none, and the plan cannot say it: a SEARCH of
// a session's rows reads one row or all of them.
func scannedTables(t *testing.T, s *sqlite.Store, q string, args ...any) map[string]bool {
	t.Helper()
	roots := map[int64]string{}
	rows, err := s.DB().Query(`SELECT rootpage, name FROM sqlite_master WHERE rootpage > 0`)
	require.NoError(t, err)
	for rows.Next() {
		var root int64
		var name string
		require.NoError(t, rows.Scan(&root, &name))
		roots[root] = name
	}
	require.NoError(t, rows.Err())
	rows.Close()
	rows, err = s.DB().Query(`EXPLAIN `+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	cursors := map[int64]string{}
	scanned := map[string]bool{}
	for rows.Next() {
		var addr, p1, p2, p3 int64
		var op string
		var p4, p5, comment any
		require.NoError(t, rows.Scan(&addr, &op, &p1, &p2, &p3, &p4, &p5, &comment))
		switch op {
		case "OpenRead":
			cursors[p1] = roots[p2]
		case "Next", "Last", "Rewind":
			scanned[cursors[p1]] = true
		}
	}
	require.NoError(t, rows.Err())
	return scanned
}

// The head read scans no table nor range of the ledger's, and the read it
// replaced scanned the session's messages and the outbox (K-81): this
// assertion fails on that one, as it is written above, and holds on the new.
func TestTheHeadReadScansNoRowsOfTheLedger(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "mine", 1, 20)
	ledger := func(scanned map[string]bool) []string {
		var out []string
		for name := range scanned {
			if strings.HasPrefix(name, "message") || strings.HasPrefix(name, "outbox") || strings.HasPrefix(name, "turn_step") ||
				strings.HasPrefix(name, "ledger_event") || strings.Contains(name, "autoindex_turn_step") {
				out = append(out, name)
			}
		}
		return out
	}
	assert.Empty(t, ledger(scannedTables(t, s, sqlite.HeadQuery, "mine-s0")), "the head read scans rows of the ledger")
	assert.NotEmpty(t, ledger(scannedTables(t, s, oldHeadQuery, "mine-s0")), "the old read scanned the session's rows")
}

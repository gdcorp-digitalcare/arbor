package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// plan is EXPLAIN QUERY PLAN of q: one line per step, its detail.
func plan(t *testing.T, s *sqlite.Store, q string, args ...any) []string {
	t.Helper()
	rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		out = append(out, detail)
	}
	require.NoError(t, rows.Err())
	return out
}

// One actor's own ledger is read by seeks on its own rows, however many
// other sessions the database holds (the load test, 2026-11-09: the read
// scanned every step and outbox row, 79% of the node's CPU at 50
// sessions). Every way the read is asked (forward, backward, from the
// head, a page) plans no scan of any table and materializes nothing: the
// views it reads through are flattened into seeks on the rows' keys.
func TestActorLedgerReadSeeksTheActorsOwnRows(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "other", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	sid, aid := "mine-s0", "mine-s0-root"
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)

	for _, c := range []struct {
		name     string
		from     int64
		limit    int
		backward bool
	}{
		{"forward", 1, 0, false}, {"a page", 1, 2, false}, {"back from the head", 0, 0, true}, {"back from an index", 3, 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, args := sqlite.ActorLedgerQuery(sid, aid, c.from, c.limit, c.backward)
			p := plan(t, s, q, args...)
			t.Logf("plan:\n%s", strings.Join(p, "\n"))
			assert.Contains(t, strings.Join(p, "\n"), "message_processed_pos_idx", "a consumption is one probe of the partial index")
			for _, line := range p {
				assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q in\n%s", line, strings.Join(p, "\n"))
				assert.NotContains(t, line, "MATERIALIZE", "a view materialized whole: %q in\n%s", line, strings.Join(p, "\n"))
			}
		})
	}

	es, err := domain.ReadAll(context.Background(), domain.NewLedgerReader(s, sid, aid).From(context.Background(), 1))
	require.NoError(t, err)
	var shapes []string
	for _, e := range es {
		shapes = append(shapes, fmt.Sprintf("%d:%s:%s", e.Index, e.Kind, e.Type))
	}
	assert.Len(t, es, 15, "three turns of processed, step, message, event and reply: %v", shapes)
}

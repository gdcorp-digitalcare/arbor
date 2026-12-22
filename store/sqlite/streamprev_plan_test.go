package sqlite

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
)

// The two statements a row's prev costs the pump's read without Delivered
// (streamPrev): the check that no delivered row lies above the read's
// previous row (one a binding and read: an upward seek of
// outbox_agent_pos_idx per actor that stops at the first delivered row,
// never a scan of the outbox) and the backward seek when one
// does (outbox_agent_pos_idx, bounded by position, never a scan).
func TestThePrevsStatementsSeekTheirIndexes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "other", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	explain := func(q string, args ...any) string {
		rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+q, args...)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			out = append(out, detail)
		}
		return strings.Join(out, "\n")
	}
	check := explain(noDeliveredBetweenSQL, `["mine-s0-root","mine-s0-peer"]`, 1, 1+prevCheckWindow)
	t.Logf("the check:\n%s", check)
	require.Contains(t, check, "SEARCH o USING INDEX outbox_agent_pos_idx (agent_id=? AND pos>? AND pos<?)")
	require.NotContains(t, check, "SCAN o")
	q, args := streamPrevQuery("mine-s0-root", 1<<40, 5)
	seek := explain(q, args...)
	t.Logf("the seek:\n%s", seek)
	require.Contains(t, seek, "outbox_agent_pos_idx (agent_id=? AND pos>? AND pos<?)")
	require.NotContains(t, seek, "SCAN o")
}

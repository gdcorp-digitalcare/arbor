package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// A snapshot's events of some kinds (SnapshotQuery.EventKinds) are read by a
// seek of ledger_event_kind_idx (session, kind) for each pair, never a scan
// of the session's events or of the table, on a database never analyzed and
// on one analyzed, whichever kinds are asked (docs/tasks.md K-81: the read
// was planned from the profile of a long session's page; its plan is this).
// The one sort is of the rows the read returns.
func TestTheEventKindsReadSeeksItsIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "mine", 2, 40)
	coordtest.SeedConversations(t, s, "other", 4, 5)
	ids := []string{"mine-s0", "mine-s1"}
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		for _, kinds := range [][]string{
			{domain.LedgerEventGuardrailWarn, domain.LedgerEventPark},
			{domain.LedgerEventReplayBranched},
		} {
			q, args := sqlite.EventsOfQuery(ids, kinds)
			p := plan(t, s, q, args...)
			all := strings.Join(p, "\n")
			t.Logf("analyzed %v, %v plan:\n%s", analyzed, kinds, all)
			assert.Contains(t, all, "SEARCH e USING INDEX ledger_event_kind_idx (session_id=? AND kind=?)")
			for _, line := range p {
				assert.False(t, strings.HasPrefix(line, "SCAN e") || strings.HasPrefix(line, "SCAN ledger_event"), "a scan: %q", line)
			}
		}
	}
}

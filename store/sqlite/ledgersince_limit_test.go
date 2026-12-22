package sqlite_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

func seedLong(t *testing.T) (*sqlite.Store, string) {
	t.Helper()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "mine", 1, 300)
	coordtest.SeedConversations(t, s, "other", 5, 20)
	return s, "mine-s0"
}

// A page of a long session costs its limit, not the session (docs/tasks.md
// K-81): read a page of 100 near the start of a session of some three
// thousand rows, the rows its four sources gave (before the merge cut them)
// are a few limits, where the read of every row past the head gave all of
// them.
func TestALedgerPageNearTheStartFetchesItsLimitNotTheSession(t *testing.T) {
	s, sid := seedLong(t)
	ctx := context.Background()
	all, err := s.LedgerSince(ctx, sid, 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 2500)
	const limit = 100
	before := s.LedgerFetched()
	page, err := s.LedgerSince(ctx, sid, all[20].Pos, limit)
	require.NoError(t, err)
	fetched := s.LedgerFetched() - before
	t.Logf("session of %d rows, a page of %d after row 20: %d rows fetched", len(all), limit, fetched)
	require.Len(t, page, limit)
	assert.Equal(t, all[21].Pos, page[0].Pos)
	assert.LessOrEqual(t, fetched, int64(8*limit), "a page's sources give a few limits, not the session")
}

// Each limited sub-read of the ledger read is a seek on an index of its
// (session, position), in that order: no sort, since a LIMIT over a sort
// reads every row (K-81), and one seek a session whatever its width (K-82).
// The plans, logged, are as the statements run.
func TestTheLimitedLedgerReadsUseTheirIndexes(t *testing.T) {
	s, sid := seedLong(t)
	const head, limit = 40, 100
	reads := []struct {
		name string
		q    string
		args []any
		uses []string
	}{
		{"messages", sqlite.LedgerMessagesLimitedQuery, []any{sid, head, limit, sid, head, limit}, []string{"message_session_idx (session_id=? AND seq>?)", "message_session_pos_idx (session_id=? AND processed_pos>?)"}},
		{"outbox", sqlite.LedgerOutboxLimitedQuery, []any{sid, head, limit}, []string{"outbox_session_pos_idx (session_id=? AND pos>?)"}},
		{"events", sqlite.LedgerEventsLimitedQuery, []any{sid, head, limit}, []string{"ledger_event_session_idx (session_id=? AND pos>?)"}},
		{"steps", sqlite.LedgerStepsLimitedQuery, []any{sid, head, limit}, []string{"turn_step_session_pos_idx (session_id=? AND pos>?)"}},
	}
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		for _, r := range reads {
			t.Run(map[bool]string{false: "never analyzed", true: "analyzed"}[analyzed]+"/"+r.name, func(t *testing.T) {
				p := plan(t, s, r.q, r.args...)
				all := strings.Join(p, "\n")
				t.Logf("plan:\n%s", all)
				assert.NotContains(t, all, "TEMP B-TREE FOR ORDER BY", "a sort under the LIMIT reads every row")
				for _, line := range p {
					assert.False(t, strings.HasPrefix(line, "SCAN message") || strings.HasPrefix(line, "SCAN outbox") || strings.HasPrefix(line, "SCAN ledger") || strings.HasPrefix(line, "SCAN t") || strings.HasPrefix(line, "SCAN turn"), "a scan: %q in\n%s", line, all)
				}
				for _, u := range r.uses {
					assert.Contains(t, all, u)
				}
			})
		}
	}
}

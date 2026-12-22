package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// OutsideSince reads a session's outbox rows by outbox_agent_pos_idx, a
// partial index (for_whom <> '@none'): its statement says the condition
// itself, a literal. The same condition as a bound argument was read by the
// index only while the bound value was the index's own constant (SQLite
// looks at it at prepare); the literal does not depend on that.
func TestOutsideSinceIsReadByTheAgentPositionIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	check := func(way string) {
		p := strings.Join(plan(t, s, sqlite.OutsideSinceQuery, "mine-s0", 0), "\n")
		t.Logf("%s:\n%s", way, p)
		assert.Contains(t, p, "outbox_agent_pos_idx (agent_id=? AND pos>?)", way)
		assert.NotContains(t, p, "SCAN o", way)
	}
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	check("young")
	coordtest.SeedConversations(t, s, "other", 300, 3)
	check("grown")
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	check("analyzed")
}

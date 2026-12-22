package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The poll reads its candidates and not every agent (docs/tasks.md K-30):
// the due messages by message_pending_idx, the open turns from
// agent_open_turn (the set itself, read whole), and each candidate's agent
// by its key; no scan of agent or message, with no statistics and after an
// ANALYZE, among 200 sessions written through the store.
func TestThePollSeeksItsCandidates(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "many", 200, 3)
	now := coordtest.T0().Add(time.Hour).UnixNano()
	for _, state := range []string{"no statistics", "analyzed"} {
		if state == "analyzed" {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		p := plan(t, s, sqlite.DueCandidatesQuery, now)
		t.Logf("%s:\n%s", state, strings.Join(p, "\n"))
		joined := strings.Join(p, "\n")
		assert.Contains(t, joined, "message_pending_idx", "%s: the due messages by their index", state)
		for _, l := range p {
			assert.False(t, strings.HasPrefix(l, "SCAN agent ") || l == "SCAN agent", "%s: a scan of agent: %q", state, l)
			assert.False(t, strings.HasPrefix(l, "SCAN message"), "%s: a scan of message: %q", state, l)
		}
	}
}

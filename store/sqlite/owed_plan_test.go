package sqlite_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/sqlite"
)

// The owed lifecycle calls of one session (OwedLifecycleCalls(session, n):
// a session's close waits on it, docs/tasks.md K-31) seek the session's
// rows by lifecycle_call_session_idx, whatever the other sessions owe; it
// was `(?1 = ” OR session_id = ?1)`, a SCAN of the table.
func TestOwedLifecycleCallsOfASessionSeekItsRows(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	for i := range 500 {
		_, err := s.DB().Exec(`INSERT INTO lifecycle_call (session_id, app, module_name, call_name) VALUES (?, 'seed', 'memory', 'session_closed')`, fmt.Sprintf("other-%d", i))
		require.NoError(t, err)
	}
	_, err = s.DB().Exec(`INSERT INTO lifecycle_call (session_id, app, module_name, call_name) VALUES ('mine', 'seed', 'memory', 'session_closed'), ('mine', 'seed', 'memory', 'session_deleted')`)
	require.NoError(t, err)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)

	for _, limit := range []int{256, 0} {
		q, args := sqlite.OwedLifecycleQuery("mine", limit)
		p := plan(t, s, q, args...)
		t.Logf("limit %d:\n%s", limit, strings.Join(p, "\n"))
		assert.Contains(t, strings.Join(p, "\n"), "SEARCH lifecycle_call USING INDEX lifecycle_call_session_idx")
		for _, line := range p {
			assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q", line)
		}
	}
	q, args := sqlite.OwedLifecycleQuery("", 256)
	t.Logf("every session:\n%s", strings.Join(plan(t, s, q, args...), "\n"))
}

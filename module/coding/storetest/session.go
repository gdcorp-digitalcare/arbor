package storetest

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
)

// The consistency checker's reads: the distinct sessions the workspaces,
// the approvals and the held waits name, in session order past a cursor, and
// the rows that name one session (a workspace's with its app and when it
// opened, an approval's with when it was given, a wait's with neither).
func testSessionSweep(t *testing.T, s coding.Store) {
	ctx := context.Background()
	create(t, s, Sample("s2.b", "s2"))
	create(t, s, Sample("s2.a", "s2"))
	create(t, s, Sample("s1.a", "s1"))
	require.NoError(t, s.RememberApproval(ctx, "s3", "shell:git push", "ops", T0))
	require.NoError(t, s.RememberApproval(ctx, "s2", "shell:make", "ops", T0))
	addWait(t, s, SampleWait("w1", "s4.ws", "s4"))
	addWait(t, s, SampleWait("w2", "s4.ws", "s4"))
	addWait(t, s, SampleWait("w3", "s2.a", "s2"))

	// page is the sessions a sweep returns, with how many rows each has: the
	// entries the sweep read for it
	page := func(source, after string, n int) []string {
		t.Helper()
		got, err := s.SessionsAfter(ctx, source, after, n)
		require.NoError(t, err)
		var out []string
		for _, c := range got {
			out = append(out, fmt.Sprintf("%s:%d", c.Session, c.Rows))
		}
		return out
	}
	assert.Equal(t, []string{"s1:1", "s2:2"}, page(coding.WorkspaceSessions, "", 10), "a session once, whatever its workspaces")
	assert.Equal(t, []string{"s2:2"}, page(coding.WorkspaceSessions, "s1", 10))
	assert.Equal(t, []string{"s1:1"}, page(coding.WorkspaceSessions, "", 1))
	assert.Equal(t, []string{"s2:1", "s3:1"}, page(coding.ApprovalSessions, "", 10))
	assert.Equal(t, []string{"s2:1", "s4:2"}, page(coding.WaitSessions, "", 10), "a session once, whatever its waits")
	assert.Equal(t, []string{"s4:2"}, page(coding.WaitSessions, "s2", 10))
	assert.Empty(t, page(coding.WaitSessions, "s4", 10))

	rows, err := s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	kinds := map[string]int{}
	for _, r := range rows {
		kinds[r.Kind]++
		if r.Kind == coding.WorkspaceSessions {
			assert.Equal(t, "fixer", r.App)
			assert.Equal(t, T0, r.At.UTC())
		}
		if r.Kind == coding.ApprovalSessions {
			assert.Equal(t, T0, r.At.UTC(), "when the approval was given")
		}
	}
	assert.Equal(t, map[string]int{coding.WorkspaceSessions: 2, coding.ApprovalSessions: 1, coding.WaitSessions: 1}, kinds)
	rows, err = s.SessionRows(ctx, "nobody")
	require.NoError(t, err)
	assert.Empty(t, rows)

	_, err = s.DeleteSession(ctx, "s2")
	require.NoError(t, err)
	assert.Equal(t, []string{"s1:1"}, page(coding.WorkspaceSessions, "", 10), "a purge clears the session from the sweep")
	assert.Equal(t, []string{"s3:1"}, page(coding.ApprovalSessions, "", 10))
	assert.Equal(t, []string{"s4:2"}, page(coding.WaitSessions, "", 10))
	rows, err = s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	assert.Empty(t, rows)
}

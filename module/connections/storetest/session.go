package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
)

// A purged session takes its flows in progress and its held calls, whoever
// the holder is; another session's stay; made again it removes nothing.
func testDeleteSession(t *testing.T, s connections.Store) {
	ctx := context.Background()
	mine, other := state("st-mine"), state("st-other")
	mine.Holder, mine.Session = bob, "s9"
	other.Session = "s1"
	require.NoError(t, s.PutState(ctx, mine))
	require.NoError(t, s.PutState(ctx, other))
	w1, w2, w3 := wait(alice, "jira", "c1", 0), wait(bob, "github", "c2", 0), wait(alice, "jira", "c3", 0)
	w1.Session, w2.Session, w3.Session = "s9", "s9", "s1"
	for _, w := range []connections.Wait{w1, w2, w3} {
		require.NoError(t, s.PutWait(ctx, w))
	}

	n, err := s.DeleteSession(ctx, "s9")
	require.NoError(t, err)
	assert.Equal(t, 3, n, "a state and two waits")
	_, err = s.TakeState(ctx, "st-mine", T0())
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "%v", err)
	_, err = s.TakeState(ctx, "st-other", T0())
	assert.NoError(t, err, "another session's flow stays")
	waits, err := s.TakeWaits(ctx, alice, "jira", T0())
	require.NoError(t, err)
	require.Len(t, waits, 1, "another session's wait stays")
	assert.Equal(t, "c3", waits[0].CallID)
	waits, err = s.TakeWaits(ctx, bob, "github", T0())
	require.NoError(t, err)
	assert.Empty(t, waits)

	n, err = s.DeleteSession(ctx, "s9")
	require.NoError(t, err)
	assert.Zero(t, n, "idempotent")
	n, err = s.DeleteSession(ctx, "")
	require.NoError(t, err)
	assert.Zero(t, n, "no session names none")
}

// The consistency checker's reads: the distinct sessions the flows and the
// held calls name, in session order past a cursor (a flow with no session
// names none), and the rows that name one session, each with its app and
// when it was made.
func testSessionSweep(t *testing.T, s connections.Store) {
	ctx := context.Background()
	noSession, a, b := state("st-none"), state("st-a"), state("st-b")
	noSession.Session, a.Session, b.Session = "", "s2", "s1"
	for _, st := range []connections.State{noSession, a, b} {
		require.NoError(t, s.PutState(ctx, st))
	}
	w1, w2, w3 := wait(alice, "jira", "c1", time.Minute), wait(bob, "github", "c2", 0), wait(alice, "jira", "c3", 0)
	w1.Session, w2.Session, w3.Session = "s3", "s3", "s2"
	for _, w := range []connections.Wait{w1, w2, w3} {
		require.NoError(t, s.PutWait(ctx, w))
	}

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
	assert.Equal(t, []string{"s1:1", "s2:1"}, page(connections.StateSessions, "", 10), "a session once, the flow with none not at all")
	assert.Equal(t, []string{"s2:1"}, page(connections.StateSessions, "s1", 10))
	assert.Equal(t, []string{"s1:1"}, page(connections.StateSessions, "", 1))
	assert.Equal(t, []string{"s2:1", "s3:2"}, page(connections.WaitSessions, "", 10), "a session once, whatever its calls")
	assert.Equal(t, []string{"s3:2"}, page(connections.WaitSessions, "s2", 10))
	assert.Empty(t, page(connections.WaitSessions, "s3", 10))

	rows, err := s.SessionRows(ctx, "s3")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		assert.Equal(t, connections.WaitSessions, r.Kind)
		assert.Equal(t, "support", r.App)
	}
	assert.Equal(t, T0().Add(time.Minute).UTC(), maxCreated(rows).UTC(), "when the newest was made")
	rows, err = s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	assert.Len(t, rows, 2, "a flow and a held call")
	rows, err = s.SessionRows(ctx, "nobody")
	require.NoError(t, err)
	assert.Empty(t, rows)

	_, err = s.DeleteSession(ctx, "s2")
	require.NoError(t, err)
	assert.Equal(t, []string{"s1:1"}, page(connections.StateSessions, "", 10), "a purge clears the session from the sweep")
	assert.Equal(t, []string{"s3:2"}, page(connections.WaitSessions, "", 10))
	rows, err = s.SessionRows(ctx, "s2")
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func maxCreated(rows []connections.SessionRow) time.Time {
	var out time.Time
	for _, r := range rows {
		if r.CreatedAt.After(out) {
			out = r.CreatedAt
		}
	}
	return out
}

//go:build integration

package ledger_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// sessionHeadBuffers is the shared buffers session_head's body touches when
// it runs for session (hit and read), its execution alone: the body is
// explained as a statement, so its planning, which a call does inside its
// execution, is counted apart and left out.
func sessionHeadBuffers(ctx context.Context, t *testing.T, pool *pgxpool.Pool, session string) int64 {
	t.Helper()
	var body string
	require.NoError(t, pool.QueryRow(ctx, `SELECT prosrc FROM pg_proc WHERE proname = 'session_head'`).Scan(&body))
	stmt := strings.ReplaceAll(strings.TrimSuffix(strings.TrimSpace(body), ";"), "p_session", "$1")
	var plan []struct {
		Plan struct {
			Hit  int64 `json:"Shared Hit Blocks"`
			Read int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
	}
	var raw []byte
	require.NoError(t, pool.QueryRow(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+stmt, session).Scan(&raw))
	require.NoError(t, json.Unmarshal(raw, &plan))
	require.Len(t, plan, 1)
	return plan[0].Plan.Hit + plan[0].Plan.Read
}

// A session's head costs the same few index probes however long the session
// is: every term is the newest row of an index (the session's messages and
// events by position, each actor's consumed messages, outbox rows and steps
// by position), never a scan of the session's rows. Two actors at 20 turns
// and at 2,000 (about 10,000 ledger rows): the long one's head touches no more
// than a few buffers beyond the short one's.
func TestASessionsHeadCostsNoMoreForALongerSession(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "short", 1, 20)
	coordtest.SeedConversations(t, s, "long", 1, 2000)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	wrong, sessions, err := sessionHeadsDiffer(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, 2, sessions)
	require.Empty(t, wrong)
	for range 2 { // warm, so both count hits alike
		sessionHeadBuffers(ctx, t, pool, "short-s0")
		sessionHeadBuffers(ctx, t, pool, "long-s0")
	}
	short, long := sessionHeadBuffers(ctx, t, pool, "short-s0"), sessionHeadBuffers(ctx, t, pool, "long-s0")
	t.Logf("session_head buffers: 20 turns %d, 2,000 turns %d", short, long)
	require.LessOrEqual(t, long, short+12, "the head of a session 100 times longer costs a few more index levels at most, not its rows (short %d, long %d)", short, long)
}

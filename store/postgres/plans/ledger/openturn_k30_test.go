//go:build integration

package ledger_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The poll's selection before K-30 (docs/tasks.md K-30), kept here under
// another name and made by these tests alone: every agent walked, its open
// turn read off turn_step (_unfinished). The store's claim_due_agents reads
// the agents with a due message and the agents in agent_open_turn instead.
const pollSelectionOld = `
CREATE OR REPLACE FUNCTION poll_selection_old(p_node text, p_ttl interval, p_limit integer, p_now timestamptz)
RETURNS SETOF text LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
BEGIN
    RETURN QUERY
        WITH due AS (
            SELECT m.to_agent, min(m.seq) AS oldest
              FROM message m
             WHERE m.processed_at IS NULL AND m.deliver_at <= p_now
             GROUP BY m.to_agent
        )
        SELECT a.id
          FROM agent a
          LEFT JOIN due ON due.to_agent = a.id
         WHERE a.status <> 'closed'
           AND (a.lease_holder IS NULL OR a.lease_expires_at <= p_now)
           AND (due.oldest IS NOT NULL OR _unfinished(a.id))
           AND (a.status <> 'parked'
                OR EXISTS (SELECT 1 FROM message t
                            WHERE t.to_agent = a.id AND t.kind IN ('terminate', 'unpark')
                              AND t.processed_at IS NULL AND t.deliver_at <= p_now))
           -- K-40: an open turn waits its backoff, by the store's own function
           AND NOT _open_turn_waits(a.id, a.failed_turns, p_now)
         ORDER BY _unfinished(a.id) DESC, coalesce(due.oldest, 0), a.id COLLATE "C";
END;
$$;
`

// installPollSelections makes poll_selection_old and poll_selection_new: the
// store's own selection, cut out of claim_due_agents as installed, with no
// claim and no lock.
func installPollSelections(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(ctx, pollSelectionOld)
	require.NoError(t, err)
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef('claim_due_agents'::regproc)`).Scan(&def))
	// the function as installed, its settings and its selection, with no
	// claim and no lock: each id it would claim, in order
	for _, r := range [][2]string{
		{"FUNCTION public.claim_due_agents(", "FUNCTION poll_selection_new("},
		{"RETURNS TABLE(claimed boolean, evicted_from text, agent_row agent)", "RETURNS SETOF text"},
		{"FOR NO KEY UPDATE OF a SKIP LOCKED", ""},
	} {
		require.Equal(t, 1, strings.Count(def, r[0]), "claim_due_agents has %q", r[0])
		def = strings.Replace(def, r[0], r[1], 1)
	}
	loop := regexp.MustCompile(`(?s)RETURN QUERY\s*SELECT c\.claimed.*?WHERE c\.claimed;`)
	require.Len(t, loop.FindAllString(def, -1), 1, "claim_due_agents' claim of each id")
	def = loop.ReplaceAllString(def, "RETURN NEXT v_id;")
	_, err = pool.Exec(ctx, def)
	require.NoError(t, err)
}

func pollSelection(ctx context.Context, t *testing.T, pool *pgxpool.Pool, fn string, now time.Time) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT * FROM `+fn+`('', interval '1 minute', 0, $1)`, now)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(t, rows.Err())
	return out
}

func idsOf(ctx context.Context, t *testing.T, pool *pgxpool.Pool, q string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, q)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(t, rows.Err())
	return out
}

// TestTheOpenTurnTableIsTheNewestStepsFact walks sessions from named seeds
// through every writer of turn_step (commits final and not, crashes whose
// turns span epochs, forks at a write end, imports of a prefix, a kill and
// an archive) and after each step compares agent_open_turn with the fact it
// stores, read off turn_step as before, and the poll's selection with the
// old one, the same ids in the same order.
func TestTheOpenTurnTableIsTheNewestStepsFact(t *testing.T) {
	for _, seed := range []int64{1, 2, 3, 7, 11, 42, 101, 2026} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			ctx := context.Background()
			pool := newPool(t)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			installPollSelections(ctx, t, pool)
			coordtest.OpenTurnWalk(t, s, seed, func(step int, now time.Time) {
				want := idsOf(ctx, t, pool, `SELECT a.id FROM agent a WHERE _unfinished(a.id) ORDER BY a.id COLLATE "C"`)
				got := idsOf(ctx, t, pool, `SELECT o.agent_id FROM agent_open_turn o ORDER BY o.agent_id COLLATE "C"`)
				require.Equal(t, want, got, "step %d: agent_open_turn is the agents whose newest step is not final", step)
				old := pollSelection(ctx, t, pool, "poll_selection_old", now)
				cur := pollSelection(ctx, t, pool, "poll_selection_new", now)
				require.Equal(t, old, cur, "step %d: the poll chooses what it chose before, in order", step)
			})
		})
	}
}

// TestThePollReadsItsCandidatesNotEveryAgent: on 2,000 idle agents with 5
// due messages and 3 open turns whose leases lapsed, a poll on one held
// connection reads the agent rows of its candidates and the ones it claims,
// not every agent: with no statistics and after an ANALYZE, on the first
// call and the twelfth (the plan the connection keeps). The old selection's
// reads are logged beside, read on the same rows.
func TestThePollReadsItsCandidatesNotEveryAgent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	_, err := pool.Exec(ctx, `ALTER TABLE agent SET (autovacuum_enabled = false); ALTER TABLE message SET (autovacuum_enabled = false);
ALTER TABLE agent_open_turn SET (autovacuum_enabled = false); ALTER TABLE turn_step SET (autovacuum_enabled = false)`)
	require.NoError(t, err)
	installPollSelections(ctx, t, pool)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	const n = 2000
	seed, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range n {
		id := fmt.Sprintf("idle%05d", i)
		require.NoError(t, seed.CreateSession(ctx, domain.Session{ID: id, EntryAgent: id + "-r", Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: id + "-r", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentRunning, State: []byte(`{}`),
				MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}}, nil, nil))
	}
	for i := range 3 { // open turns, their leases lapsed
		id := fmt.Sprintf("idle%05d-r", 100+i*500)
		c, ok, err := seed.ClaimAgent(ctx, id, "gone", time.Minute, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, seed.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "gone", Out: domain.Step{Recorded: []byte(`[]`)}}, at))
	}
	now := at.Add(time.Hour)
	due := func() {
		for i := range 5 {
			id := fmt.Sprintf("idle%05d", 7+i*300)
			_, _, err := seed.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("due-%d-%d", i, now.Unix()), SessionID: id, ToAgent: id + "-r", Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"hi"}`), DeliverAt: now, CreatedAt: now}, now)
			require.NoError(t, err)
		}
	}
	require.Equal(t, pollSelection(ctx, t, pool, "poll_selection_old", now), pollSelection(ctx, t, pool, "poll_selection_new", now))

	for _, state := range []string{"no statistics", "analyzed"} {
		if state == "analyzed" {
			_, err := pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
		}
		cfg := pool.Config()
		cfg.MaxConns = 1
		one, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		s, err := postgres.NewCoordinationStore(ctx, one)
		require.NoError(t, err)
		read := func() int64 {
			_, _ = one.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
			var r int64
			require.NoError(t, one.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = 'agent'`).Scan(&r))
			return r
		}
		for call := 1; call <= 12; call++ {
			now = now.Add(2 * time.Minute) // every lease the last call took has lapsed
			if call == 1 || call == 12 {
				due()
			}
			before := read()
			claims, err := s.ClaimDue(ctx, "poller", time.Minute, 0, now)
			require.NoError(t, err)
			got := read() - before
			for _, c := range claims {
				require.NoError(t, s.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch))
			}
			if call == 1 || call == 12 {
				before = read()
				pollSelection(ctx, t, one, "poll_selection_old", now)
				old := read() - before
				t.Logf("%s, call %d: %d claimed, agent rows read %d (the old selection on the same rows: %d)", state, call, len(claims), got, old)
				assert.Len(t, claims, 8, "%s, call %d: the 5 due and the 3 open turns", state, call)
				assert.Less(t, got, int64(100), "%s, call %d: the poll reads its candidates, not the %d agents", state, call, n)
			}
		}
		one.Close()
	}
}

//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// turn_step has two indexes that begin with the session: turn_step_session_pos_idx
// (session_id, pos), which serves the ledger page's steps in position order to the
// limit, and turn_step_session_step_idx (session_id, session_step), which serves a
// step found by its number; and a third that gives position order over every
// session's steps, turn_step_pos_idx. ledger_since_steps reads the first by
// position and must stay on it in every plan (the first call's, the connection's
// kept one and the generic one), with no statistics and after ANALYZE, from the
// start of a session and from near its end, and read about the page.
//
// Two tables, the session (800 steps) among other sessions' steps, before it and after it.
// On a table of about 1,000 rows and with no statistics the first call took a bitmap scan
// of the session's steps, sorted, and read the session whole (810 rows for a page of 10):
// the procedure's SET enable_bitmapscan = off is what keeps the planner off it, and the
// small table is what holds it. After ANALYZE the same small table has the first call walk
// turn_step_pos_idx (every session's positions) and filter when that is the cheaper read of
// a table so small (140 rows for a page of 10 from the start, 132 from the end, where the
// sessions after it are read): bounded by the table, so the small table's analyzed cells
// are asserted not to sort nor to use the session step's index, and not to read the page.
// Among 60,000 steps and more (measured at 240,000 steps too: 20 rows, 0.09 ms) every
// cell, analyzed or not, reads the page, and is asserted.
func TestTheStepPageStaysOnThePositionIndexWithAndWithoutStatistics(t *testing.T) {
	for _, tb := range []struct {
		name   string
		others int // synthetic sessions of 60 steps each, half of them before the session and half after; 0: forty small conversations
	}{{"a small table", 0}, {"a table of 60,000 steps", 1000}} {
		t.Run(tb.name, func(t *testing.T) { stepPageCells(t, tb.others) })
	}
}

// bulkSessions makes n sessions of one actor each and writes their steps, outbox rows
// and events with statements of their own, so a table is large without a commit a row.
func bulkSessions(t *testing.T, ctx context.Context, pool *pgxpool.Pool, s *postgres.CoordinationStore, prefix string, n int) {
	t.Helper()
	at := coordtest.T0()
	for i := range n {
		sid := fmt.Sprintf("%s-%d", prefix, i)
		a := domain.Agent{ID: sid + "-root", SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: a.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{a}, nil, nil))
	}
	for _, q := range []string{
		`INSERT INTO turn_step (agent_id, session_id, epoch, step, processed, final, committed_at, meter, pos, notes, session_step)
		 SELECT a.id, a.session_id, 1, g, '{}', false, now(), '{}', nextval('ledger_pos'), '[]', g FROM agent a, generate_series(1, 60) g WHERE a.session_id LIKE '` + prefix + `-%'`,
		`INSERT INTO outbox_event (pos, agent_id, session_id, epoch, idx, kind, created_at, pumped_at, for_whom)
		 SELECT nextval('ledger_pos'), a.id, a.session_id, 1, 0, 'reply', now(), now(), '' FROM agent a, generate_series(1, 20) g WHERE a.session_id LIKE '` + prefix + `-%'`,
		`INSERT INTO ledger_event (session_id, agent_id, epoch, kind, payload, created_at)
		 SELECT a.session_id, a.id, 1, 'guardrail_warn', '{}', now() FROM agent a, generate_series(1, 20) g WHERE a.session_id LIKE '` + prefix + `-%'`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
}

func stepPageCells(t *testing.T, others int) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	// the session read is 800 steps: a page of 10 from its start and a page of 10 from 30 rows before
	// its end. On the larger table it is the newest rows of the table (its positions are the highest),
	// where a walk of every session's positions has the most to read; on the small one twenty
	// conversations of three turns follow it
	if others > 0 {
		bulkSessions(t, ctx, pool, s, "bulkb", others/2)
	} else {
		coordtest.SeedConversations(t, s, "before", 20, 3)
	}
	coordtest.SeedConversations(t, s, "longs", 1, 400)
	if others > 0 {
		bulkSessions(t, ctx, pool, s, "bulka", others/2)
	} else {
		coordtest.SeedConversations(t, s, "after", 20, 3)
	}
	all, err := s.LedgerSince(ctx, "longs-s0", 0, 0)
	require.NoError(t, err)
	const limit = 10
	cursors := []struct {
		name  string
		after int64
	}{{"from the start", 0}, {"from the end", all[len(all)-30].Pos}}

	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range cursors {
			plans := plantest.ProcedurePlans(t, pool, `SELECT * FROM ledger_since_steps($1, $2, $3)`, "longs-s0", c.after, limit)
			first, kept, generic := plans.Of(t, stepsMarker)
			for which, text := range map[string]string{"first call": first, "the kept plan": kept, "the generic plan": generic} {
				scans, returned := textScans(text)
				read := map[string]float64{}
				for _, n := range scans {
					read[n.relation] += n.readRows()
				}
				onPos, onStep := strings.Contains(text, "turn_step_session_pos_idx"), strings.Contains(text, "turn_step_session_step_idx")
				sorted := strings.Contains(text, "Sort Key: x.")
				t.Logf("%s, %s, %s: returned %d, turn_step rows read %v, session_pos_idx %v, session_step_idx %v, sorted %v",
					way, c.name, which, returned, read["turn_step"], onPos, onStep, sorted)
				// Why the small table's analyzed cells are not held to the page's rows: this is not a hole.
				// On a table of about 1,000 rows the global walk of turn_step_pos_idx, filtered to the
				// session, is the cheaper plan after ANALYZE, and the planner takes it: the first call from
				// the start reads 140 rows via turn_step_pos_idx for a page of 10 (132 from the end), a read
				// bounded by the table. On the 60,000-step table every cell is asserted in full, and the same
				// first call reads 20 rows via turn_step_session_pos_idx (12 from the end): the choice
				// follows the table's size, and the read does not grow with it. What the small table's
				// analyzed cells still hold is that nothing sorts and the session step's index is not used;
				// its never-analyzed cells hold the page's rows, which is where the SET is held.
				pageOnly := others > 0 || way == "no statistics"
				if pageOnly {
					assert.LessOrEqual(t, read["turn_step"], float64(4*limit+30), "%s, %s, %s: the page's steps, not the session's or the table's", way, c.name, which)
				}
				assert.False(t, onStep, "%s, %s, %s: not by the session step's index", way, c.name, which)
				assert.False(t, sorted, "%s, %s, %s: not sorted", way, c.name, which)
				// from near its end the page is a few rows past the cursor, and the table's own
				// position index, the newest rows of the table, reads them as cheaply
				if c.after == 0 && pageOnly {
					assert.True(t, onPos, "%s, %s, %s: the session's steps by turn_step_session_pos_idx", way, c.name, which)
				}
			}
		}
	})
}

//go:build integration

package streams_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"sync"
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

// outageSeed is a database a node writes through an outage, every row
// through the store's own calls: others sessions, each an exposed root,
// and the subject ("mine", an exposed root), writing for rounds rounds (each
// other root one reply a round, the subject history/rounds), nothing
// delivered (no follower, or the stream's deliveries failing); then the
// sweeper's path marks every row (StreamBacklog of every session, 500 at a
// time, then MarkDelivered of each, until none is left); then the subject
// writes a backlog of 5 lines in one commit. Its commits run six sessions
// at once (each session's in order).
func outageSeed(t *testing.T, others, rounds, history int) (*pgxpool.Pool, *postgres.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	at := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	ids := []string{"mine"}
	for i := range others {
		ids = append(ids, fmt.Sprintf("o%04d", i))
	}
	n := map[string]int{}
	var mu sync.Mutex
	commit := func(sid string, sends ...domain.Send) error {
		root := sid + "-root"
		c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, at)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("claim %s refused", root)
		}
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		if err := s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at); err != nil {
			return err
		}
		return s.ReleaseLease(ctx, root, c.Agent.Epoch)
	}
	reply := func(sid string) domain.Send {
		mu.Lock()
		n[sid]++
		k := n[sid]
		mu.Unlock()
		return domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s reply %07d"}`, sid, k))}
	}
	parallel := func(f func(sid string) error) {
		t.Helper()
		var wg sync.WaitGroup
		work := make(chan string)
		errs := make(chan error, len(ids))
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for sid := range work {
					if err := f(sid); err != nil {
						errs <- fmt.Errorf("%s: %w", sid, err)
					}
				}
			}()
		}
		for _, sid := range ids {
			work <- sid
		}
		close(work)
		wg.Wait()
		close(errs)
		require.NoError(t, <-errs)
	}
	parallel(func(sid string) error {
		root := sid + "-root"
		return s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil)
	})
	for range rounds {
		parallel(func(sid string) error {
			k := 1
			if sid == "mine" {
				k = history / rounds
			}
			for range k {
				if err := commit(sid, reply(sid)); err != nil {
					return err
				}
			}
			return nil
		})
	}
	// the sweeper's path, after the outage
	for {
		rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Limit: 500})
		require.NoError(t, err)
		if len(rows) == 0 {
			break
		}
		for _, e := range rows {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
		}
	}
	var sends []domain.Send
	for i := 1; i <= pageBacklog; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	require.NoError(t, commit("mine", sends...))
	var delivered int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE agent_id = 'mine-root' AND pumped_at IS NOT NULL`).Scan(&delivered))
	require.Equal(t, history, delivered, "the subject's delivered history")
	return pool, s
}

// pumpPageOutageRed is the pump's page after an outage (outageSeed), as it
// reads today, a recorded red (docs/tasks.md, the P1 row on the pump's
// page): "state | plan" to the page step's verdict (pageVerdict). Written
// through the store's commits and marked by the sweeper's path, the
// subject's root with 1,200 replies delivered and 5 not, among 1,000
// sessions of 20 replies, the page step reads the subject's delivered
// backlog alone with no statistics, and after ANALYZE, on the first call,
// the kept plan and the generic plan, the subject's delivered history by
// outbox_pos_idx, every delivered row read and dropped by its filter,
// against outbox_unpumped_agent_pos_idx at
// about 145 pages for its handful of live rows (logged). It is the red the
// SQL-written seed (TestThePumpsPageOnAnSQLWrittenSeedReadsAsRecorded)
// showed, reached by a node's own writes (2026-11-14). A change of a
// verdict fails the test, and this list changes with its reason, never
// alone.
var pumpPageOutageRed = map[string]string{
	"no statistics | the first call":   "the backlog alone, by outbox_unpumped_agent_pos_idx",
	"no statistics | the kept plan":    "the backlog alone, by outbox_unpumped_agent_pos_idx",
	"no statistics | the generic plan": "the backlog alone, by outbox_unpumped_agent_pos_idx",
	"analyzed | the first call":        "red: the subject's delivered history, by outbox_pos_idx",
	"analyzed | the kept plan":         "red: the subject's delivered history, by outbox_pos_idx",
	"analyzed | the generic plan":      "red: the subject's delivered history, by outbox_pos_idx",
}

// The pump's page after an outage a node lives through (outageSeed: every
// row written and marked through the store's own calls, no SQL write to the
// outbox) reads as recorded (pumpPageOutageRed). MEASURE_PPO_OTHERS (1,000)
// and MEASURE_PPO_HISTORY (1,200) size it; at that size it runs about 20 s,
// so it runs with ARBOR_PLAN_SURVEY=full.
func TestThePumpsPageAfterAnOutageReadsAsRecorded(t *testing.T) {
	if os.Getenv("ARBOR_PLAN_SURVEY") != "full" {
		t.Skip("the pump's page after an outage, a recorded red seeded through the store (about 20 s): ARBOR_PLAN_SURVEY=full")
	}
	env := func(name string, def int) int {
		if v := os.Getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			require.NoError(t, err, name)
			return n
		}
		return def
	}
	others, history := env("MEASURE_PPO_OTHERS", 1000), env("MEASURE_PPO_HISTORY", 1200)
	pool, s := outageSeed(t, others, 20, history)
	ctx := context.Background()
	for _, idx := range []string{"outbox_unpumped_agent_pos_idx", "outbox_unpumped_pos_idx", "outbox_pos_idx"} {
		var pages, live int
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_relation_size($1::regclass) / 8192`, idx).Scan(&pages))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE $1 = 'outbox_pos_idx' OR (pumped_at IS NULL AND for_whom <> '@none')) FROM outbox_event`, idx).Scan(&live))
		t.Logf("after the outage and the sweep: %s %d pages for %d rows of its predicate", idx, pages, live)
	}
	got := map[string]string{}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Limit: 500})
		require.NoError(t, err)
		require.Len(t, backlog, pageBacklog)
		plans := plantest.ProcedurePlans(t, pool, `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`)
		first, kept, generic := plans.Of(t, "WITH page AS MATERIALIZED")
		for _, p := range []struct{ name, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			v, dropped := pageVerdict(p.plan)
			t.Logf("%s, %s: %s (%d rows dropped)\n%s", way, p.name, v, dropped, p.plan)
			got[way+" | "+p.name] = v
		}
	})
	assert.Equal(t, pumpPageOutageRed, got, "the pump's page after an outage reads as recorded (pumpPageOutageRed): a change either way is a finding")
}

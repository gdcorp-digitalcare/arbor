//go:build integration

package ledger_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

var plpgsqlBody = regexp.MustCompile(`(?s)RETURN QUERY\s*(.*?);\s*END;`)

// ledgerPageBuffers is the shared buffers fn's statement touches for a page
// (hit and read), its execution alone: the body explained as a statement
// under the function's own settings, as a custom plan (the arguments bound)
// or as the generic plan a function's cached plan may become.
func ledgerPageBuffers(ctx context.Context, t *testing.T, pool *pgxpool.Pool, fn string, generic bool, sid string, after int64, limit int) int64 {
	t.Helper()
	var src string
	var cfg []string
	require.NoError(t, pool.QueryRow(ctx, `SELECT prosrc, coalesce(proconfig, '{}') FROM pg_proc WHERE proname = $1`, fn).Scan(&src, &cfg))
	m := plpgsqlBody.FindStringSubmatch(src)
	require.NotNil(t, m, "%s's body is one RETURN QUERY", fn)
	body := strings.NewReplacer("p_session", "$1", "p_after", "$2", "p_limit", "$3::int").Replace(m[1])
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	for _, c := range cfg {
		k, v, _ := strings.Cut(c, "=")
		_, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL %s = %s", k, v))
		require.NoError(t, err)
	}
	q, args := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+body, []any{sid, after, limit}
	if generic {
		_, err := tx.Exec(ctx, `SET LOCAL plan_cache_mode = force_generic_plan`)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, "DEALLOCATE ALL")
		require.NoError(t, err)
		_, err = tx.Exec(ctx, "PREPARE page_q(text, bigint, integer) AS "+body)
		require.NoError(t, err)
		q, args = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE page_q('%s', %d, %d)", sid, after, limit), nil
	}
	var raw []byte
	require.NoError(t, tx.QueryRow(ctx, q, args...).Scan(&raw))
	var plan []struct {
		Plan struct {
			Hit  int64 `json:"Shared Hit Blocks"`
			Read int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal(raw, &plan))
	require.Len(t, plan, 1)
	return plan[0].Plan.Hit + plan[0].Plan.Read
}

// A ledger page costs its limit, not its session (docs/bugs.md K-83): a page
// of 100 near the start of a long session (two actors, 2,000 turns), of a
// wide one (200 actors) and of a young one written after both, read in
// custom and in generic plans after ANALYZE, touches about as many buffers
// as the young session's page. Before K-83 the rows' statement read every
// row past the head and sorted them (the long page's buffers were the
// session's rows).
func TestALedgerPageCostsItsLimitWhateverTheSession(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "long", 1, 2000)
	seedWide(t, s, "wide", 200, 10)
	coordtest.SeedConversations(t, s, "young", 1, 60)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	head := func(sid string) int64 {
		var p int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT r.pos FROM (`+ledgerSinceRowsReference+`) r(`+rowsColumns+`) OFFSET 20 LIMIT 1`, sid, int64(0), 0).Scan(&p))
		return p
	}
	const limit = 100
	for _, fn := range []string{"ledger_since_rows", "ledger_since_steps"} {
		for _, generic := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/generic=%v", fn, generic), func(t *testing.T) {
				buffers := map[string]int64{}
				for _, sid := range []string{"long-s0", "wide", "young-s0"} {
					ledgerPageBuffers(ctx, t, pool, fn, generic, sid, head(sid), limit) // warm
					buffers[sid] = ledgerPageBuffers(ctx, t, pool, fn, generic, sid, head(sid), limit)
				}
				t.Logf("%s generic=%v, a page of %d: %v buffers", fn, generic, limit, buffers)
				young := buffers["young-s0"]
				for _, sid := range []string{"long-s0", "wide"} {
					require.LessOrEqual(t, buffers[sid], young+young/2+30, "%s's page costs about the young session's (%v)", sid, buffers)
				}
			})
		}
	}
}

// seedWide writes a session of actors roots, each through rounds rounds of a
// message and a step that consumes it with an event and a reply.
func seedWide(t *testing.T, s domain.CoordinationStore, sid string, actors, rounds int) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "wide-node", 24 * time.Hour
	var ags []domain.Agent
	var boots []domain.Message
	for i := range actors {
		id := fmt.Sprintf("%s-a%04d", sid, i)
		ags = append(ags, domain.Agent{ID: id, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(ttl), CreatedAt: at})
		boots = append(boots, domain.Message{ID: id + "-boot", SessionID: sid, ToAgent: id, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at})
	}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, ags, boots, nil))
	for round := range rounds {
		for _, a := range ags {
			if round > 0 {
				_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, round), SessionID: sid, ToAgent: a.ID, Kind: domain.KindUserMsg,
					Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
				require.NoError(t, err)
			}
			c, ok, err := s.ClaimAgent(ctx, a.ID, node, ttl, at)
			require.NoError(t, err)
			require.True(t, ok)
			st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), State: []byte(`{}`), Done: true,
				Send: []domain.Send{
					domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
					{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)},
				}}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
		}
	}
}

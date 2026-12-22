//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-81 on Postgres: a ledger page's time by the session's width and its
// count of rows. Postgres reads a page in one statement over the session's
// rows by position (ledger_since_rows, ledger_since_steps) with no seek per
// actor, so there is no switch to place; a page that costs its limit reads
// in the same time whatever the rows behind it.
//
//	K81X_WIDTHS=2,64,1000 K81X_ROWS=15000,100000 go test -tags measure -run '^TestMeasurePostgresLedgerWidth$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresLedgerWidth(t *testing.T) {
	widths := pgEnvInts("K81X_WIDTHS", []int{2, 64, 1000})
	totals := pgEnvInts("K81X_ROWS", []int{15000, 100000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	fmt.Printf("MEASURE pg width | rows | width | limit | from | median | best |\n")
	for _, total := range totals {
		for _, width := range widths {
			pool := integtest.NewPool(t, url)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			coordtest.SeedConversations(t, s, fmt.Sprintf("o%d%d", total, width), 3, 20)
			sid := fmt.Sprintf("pgx-%d-%d", total, width)
			seedPGWidth(t, s, sid, width, max(1, total/(width*5)))
			all, err := s.LedgerSince(ctx, sid, 0, 0)
			require.NoError(t, err)
			for _, limit := range []int{100, 1000} {
				for _, from := range []int{50, len(all) / 2} {
					if from+limit > len(all) {
						continue
					}
					var ds []time.Duration
					for range 5 {
						t0 := time.Now()
						page, err := s.LedgerSince(ctx, sid, all[from].Pos, limit)
						ds = append(ds, time.Since(t0))
						require.NoError(t, err)
						require.Len(t, page, limit)
					}
					slices.Sort(ds)
					fmt.Printf("MEASURE pg width | %d | %d | %d | %d | %s | %s |\n", len(all), width, limit, from, ds[2], ds[0])
				}
			}
		}
	}
}

func pgEnvInts(k string, def []int) []int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	var out []int
	for _, f := range strings.Split(v, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// seedPGWidth writes one session of actors roots, each through rounds rounds of a
// message, a step that consumes it (with an event and an outbox row), about
// 5 ledger rows a round and 2 for the boot.
func seedPGWidth(tb testing.TB, s domain.CoordinationStore, sid string, actors, rounds int) {
	tb.Helper()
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
	ses := domain.Session{ID: sid, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}
	require.NoError(tb, s.CreateSession(ctx, ses, ags, boots, nil))
	for round := 0; round < rounds; round++ {
		for i, a := range ags {
			if round > 0 {
				_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, round), SessionID: sid, ToAgent: a.ID, Kind: domain.KindUserMsg,
					Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
				require.NoError(tb, err)
			}
			c, ok, err := s.ClaimAgent(ctx, a.ID, node, ttl, at)
			require.NoError(tb, err)
			require.True(tb, ok, "claim %d", i)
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
			require.NoError(tb, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
		}
	}
}

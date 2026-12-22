//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/telemetry"
)

// What tracing a Postgres store's statements costs a turn's writes: the
// load test's turn (InsertMessage, a claim, CommitStep with an event and a
// reply) under a turn's span that the node's telemetry records (in memory,
// as a node keeps it), with the pool's statements traced (arbor.StoreTracer)
// and not, on two databases of the same seed: MEASURE_SESSIONS sessions of
// MEASURE_ACTORS actors, MEASURE_ROUNDS turns an actor, the two arms
// alternated MEASURE_REPS times. Every call timed; the median and the 95th
// percentile of each arm's every call.
//
//	go test -tags measure -run '^TestMeasureStoreTraceOverhead$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureStoreTraceOverhead(t *testing.T) {
	sessions := measureEnv(t, "MEASURE_SESSIONS", 20)
	actors := measureEnv(t, "MEASURE_ACTORS", 4)
	rounds := measureEnv(t, "MEASURE_ROUNDS", 20)
	reps := measureEnv(t, "MEASURE_REPS", 3)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "measure", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	turns := tel.Tracer("arbor.turn")

	var on, off struct{ ins, com []time.Duration }
	for rep := range reps {
		for _, traced := range []bool{false, true} {
			plain := ledgerDB(t, url, fmt.Sprintf("trace_%d_%d_%v", os.Getpid(), rep, traced), "")
			cfg := plain.Config().Copy()
			if traced {
				cfg.ConnConfig.Tracer = arbor.StoreTracer(tel.Tracer("arbor.store"))
			}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			require.NoError(t, err)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			ins, com := timeTracedTurns(t, s, turns, fmt.Sprintf("r%d", rep), sessions, actors, rounds)
			pool.Close()
			if traced {
				on.ins, on.com = append(on.ins, ins...), append(on.com, com...)
			} else {
				off.ins, off.com = append(off.ins, ins...), append(off.com, com...)
			}
		}
	}
	fmt.Printf("MEASURE store trace | arm | calls | InsertMessage p50 | p95 | CommitStep p50 | p95 |\n")
	fmt.Printf("MEASURE store trace | off | %d | %s | %s | %s | %s |\n", len(off.com), tracePct(off.ins, 50), tracePct(off.ins, 95), tracePct(off.com, 50), tracePct(off.com, 95))
	fmt.Printf("MEASURE store trace | on | %d | %s | %s | %s | %s |\n", len(on.com), tracePct(on.ins, 50), tracePct(on.ins, 95), tracePct(on.com, 50), tracePct(on.com, 95))
}

// timeTracedTurns opens sessions of actors and runs rounds turns an actor,
// each turn (its InsertMessage, claim and CommitStep) under a span of turns,
// timing each InsertMessage and each CommitStep.
func timeTracedTurns(t *testing.T, s domain.CoordinationStore, turns trace.Tracer, prefix string, sessions, actors, rounds int) (ins, com []time.Duration) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "trace-node", 24 * time.Hour
	var all []domain.Agent
	for si := range sessions {
		sid := fmt.Sprintf("%s-%03d", prefix, si)
		var ags []domain.Agent
		var boots []domain.Message
		for i := range actors {
			id := fmt.Sprintf("%s-a%02d", sid, i)
			ags = append(ags, domain.Agent{ID: id, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(ttl), CreatedAt: at})
			boots = append(boots, domain.Message{ID: id + "-boot", SessionID: sid, ToAgent: id, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: ags[0].ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, ags, boots, nil))
		all = append(all, ags...)
	}
	for round := range rounds {
		for _, a := range all {
			tctx, span := turns.Start(ctx, "arbor.turn.step")
			if round > 0 {
				m := domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, round), SessionID: a.SessionID, ToAgent: a.ID, Kind: domain.KindUserMsg,
					Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}
				t0 := time.Now()
				_, _, err := s.InsertMessage(tctx, m, at)
				ins = append(ins, time.Since(t0))
				require.NoError(t, err)
			}
			c, ok, err := s.ClaimAgent(tctx, a.ID, node, ttl, at)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", a.ID)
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
			t0 := time.Now()
			err = s.CommitStep(tctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at)
			com = append(com, time.Since(t0))
			require.NoError(t, err)
			span.End()
		}
	}
	return ins, com
}

// tracePct is the p-th percentile of ds.
func tracePct(ds []time.Duration, p int) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[min(len(s)-1, len(s)*p/100)]
}

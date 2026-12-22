//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The write side of K-82 and K-83's session columns: what a turn's two
// writes cost, InsertMessage and CommitStep (a step that consumes the
// message, with a ledger event and a reply, the load test's turn), on each
// SQL store, on a database already holding MEASURE_ROWS ledger rows (default
// 100,000) in other sessions, so the indexes the writes keep are not empty.
// MEASURE_SESSIONS sessions (default 50) of MEASURE_ACTORS actors (default 4)
// each take MEASURE_ROUNDS turns an actor (default 20): every call timed, the
// median and the 95th percentile; and what the phase wrote, SQLite's pages
// added (page_count after a checkpoint) and Postgres's WAL bytes and the
// ledger tables' growth (their heaps and indexes). The same file runs before
// and after a change, on the base and on the branch.
//
//	go test -tags measure -run '^TestMeasureTurnWriteCost$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureTurnWriteCost(t *testing.T) {
	rows := measureEnv(t, "MEASURE_ROWS", 100000)
	sessions := measureEnv(t, "MEASURE_SESSIONS", 50)
	actors := measureEnv(t, "MEASURE_ACTORS", 4)
	rounds := measureEnv(t, "MEASURE_ROUNDS", 20)
	ctx := context.Background()
	fmt.Printf("MEASURE write cost | store | calls | InsertMessage p50 | p95 | CommitStep p50 | p95 | written |\n")

	t.Run("sqlite", func(t *testing.T) {
		s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
		db := s.DB()
		seedPGWidth(t, s, "bg", 4, max(1, rows/(4*5)))
		pages := func() int64 {
			_, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
			require.NoError(t, err)
			var n int64
			require.NoError(t, db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&n))
			return n
		}
		before := pages()
		ins, com := timeTurns(t, s, sessions, actors, rounds)
		fmt.Printf("MEASURE write cost | sqlite | %d | %s | %s | %s | %s | %d pages |\n", len(ins), pct(ins, 50), pct(ins, 95), pct(com, 50), pct(com, 95), pages()-before)
	})

	t.Run("postgres", func(t *testing.T) {
		url, stop, err := integtest.StartPostgres()
		require.NoError(t, err)
		t.Cleanup(stop)
		pool := ledgerDB(t, url, fmt.Sprintf("wcost_%d", os.Getpid()), "")
		s, err := postgres.NewCoordinationStore(ctx, pool)
		require.NoError(t, err)
		seedPGWidth(t, s, "bg", 4, max(1, rows/(4*5)))
		_, err = pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		const sizes = `SELECT sum(pg_total_relation_size(c))::bigint FROM unnest(ARRAY['message', 'turn_step', 'outbox_event', 'ledger_event', 'actor_ledger', 'write_end']::regclass[]) c`
		var lsn string
		var size0, size1, wal int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&lsn))
		require.NoError(t, pool.QueryRow(ctx, sizes).Scan(&size0))
		ins, com := timeTurns(t, s, sessions, actors, rounds)
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::bigint`, lsn).Scan(&wal))
		require.NoError(t, pool.QueryRow(ctx, sizes).Scan(&size1))
		fmt.Printf("MEASURE write cost | postgres | %d | %s | %s | %s | %s | %d WAL bytes, %d bytes of ledger tables |\n", len(ins), pct(ins, 50), pct(ins, 95), pct(com, 50), pct(com, 95), wal, size1-size0)
	})
}

// timeTurns opens sessions of actors and runs rounds turns an actor, the
// sessions' actors taking turns in order, timing each InsertMessage and each
// CommitStep (the claim between them untimed).
func timeTurns(t *testing.T, s domain.CoordinationStore, sessions, actors, rounds int) (ins, com []time.Duration) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "cost-node", 24 * time.Hour
	var all []domain.Agent
	for si := range sessions {
		sid := fmt.Sprintf("cost-%03d", si)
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
			if round > 0 {
				m := domain.Message{ID: fmt.Sprintf("%s-m%d", a.ID, round), SessionID: a.SessionID, ToAgent: a.ID, Kind: domain.KindUserMsg,
					Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}
				t0 := time.Now()
				_, _, err := s.InsertMessage(ctx, m, at)
				ins = append(ins, time.Since(t0))
				require.NoError(t, err)
			}
			c, ok, err := s.ClaimAgent(ctx, a.ID, node, ttl, at)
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
			err = s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at)
			com = append(com, time.Since(t0))
			require.NoError(t, err)
		}
	}
	return ins, com
}

// pct is the p-th percentile of ds.
func pct(ds []time.Duration, p int) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[min(len(s)-1, len(s)*p/100)]
}

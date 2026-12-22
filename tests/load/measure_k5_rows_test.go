//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// Which call of an ordinary Postgres turn of an actor with D live children
// reads the agent rows (finding of the K-5 measure: about D x session-size
// rows per commit at a session of 1,000 and 100 children): the claim, the
// commit and the release of one turn, each with the rows of the agent
// table the database reads for it (seq_tup_read + idx_tup_fetch of
// pg_stat_user_tables over the call; a pool of one connection, the
// statistics flushed before each reading). It asserts nothing:
//
//	go test -tags measure -run '^TestMeasureRowsByCall$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureRowsByCall(t *testing.T) {
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Session | Children | claim | commit | release | a child's commit | an unrelated actor's commit |\n|---|---|---|---|---|---|---|\n")
	for _, c := range []struct{ size, kids int }{{101, 0}, {101, 100}, {1000, 0}, {1000, 100}, {2000, 100}, {1000, 10}} {
		pool := integtest.NewPool(t, url)
		cfg := pool.Config()
		cfg.MaxConns = 1
		one, err := pgxpool.NewWithConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(one.Close)
		s, err := postgres.NewCoordinationStore(ctx, one)
		require.NoError(t, err)
		raw := func(v string) json.RawMessage { return json.RawMessage(v) }
		now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
		const ses = "k5rows"
		mk := func(id, parent string) domain.Agent {
			return domain.Agent{ID: id, SessionID: ses, ParentID: parent, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(24 * time.Hour), CreatedAt: now}
		}
		roots := []domain.Agent{mk(ses+"-t", "")}
		for f := 0; f < c.size-1-c.kids; f++ {
			roots = append(roots, mk(fmt.Sprintf("%s-f%d", ses, f), ""))
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: ses, EntryAgent: ses + "-t", Status: domain.SessionRunning, CreatedAt: now,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots,
			[]domain.Message{{ID: ses + "-boot", SessionID: ses, ToAgent: ses + "-t", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}}, nil))
		var sends []domain.Send
		for k := 0; k < c.kids; k++ {
			cid := fmt.Sprintf("%s-d%d", ses, k)
			sends = append(sends, domain.SpawnSend(mk(cid, ses+"-t"), domain.Message{ID: "boot-" + cid, SessionID: ses, ToAgent: cid, FromAgent: ses + "-t", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}))
		}
		seqsOf := func(ms []domain.Message) []int64 {
			out := make([]int64, 0, len(ms))
			for _, m := range ms {
				out = append(out, m.Seq)
			}
			return out
		}
		read := func() int {
			_, _ = one.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
			_, _ = one.Exec(ctx, `SELECT 1`)
			var n int64
			require.NoError(t, one.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = 'agent'`).Scan(&n))
			return int(n)
		}
		turnOf := func(id string, out domain.Step) (claim, commit, release int) {
			r0 := read()
			cl, ok, err := s.ClaimAgent(ctx, id, "n", time.Hour, now)
			require.NoError(t, err)
			require.True(t, ok)
			r1 := read()
			out.Recorded, out.Consumed = raw(`[]`), seqsOf(cl.Due)
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: out}, now))
			r2 := read()
			require.NoError(t, s.ReleaseLease(ctx, id, cl.Agent.Epoch))
			r3 := read()
			return r1 - r0, r2 - r1, r3 - r2
		}
		turn := func(out domain.Step) (claim, commit, release int) { return turnOf(ses+"-t", out) }
		turn(domain.Step{Status: domain.AgentRunning, Done: true, Send: sends})
		a, bb, cc := turn(domain.Step{Status: domain.AgentRunning, Done: true})
		// who else pays: a child's own ordinary commit, and that of an actor
		// of the session that is neither the parent nor a child (K-61)
		kid, other := "n/a", "n/a"
		if c.kids > 0 {
			turnOf(ses+"-d0", domain.Step{Status: domain.AgentRunning, Done: true}) // its boot
			_, n, _ := turnOf(ses+"-d0", domain.Step{Status: domain.AgentRunning, Done: true})
			kid = fmt.Sprint(n)
		}
		if c.size-1-c.kids > 0 {
			turnOf(ses+"-f0", domain.Step{Status: domain.AgentRunning, Done: true})
			_, n, _ := turnOf(ses+"-f0", domain.Step{Status: domain.AgentRunning, Done: true})
			other = fmt.Sprint(n)
		}
		fmt.Fprintf(&b, "| %d | %d | %d | %d | %d | %s | %s |\n", c.size, c.kids, a, bb, cc, kid, other)
	}
	t.Logf("agent rows read by each call of an ordinary turn:\n%s", b.String())
}

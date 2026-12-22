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

// The time of one ordinary commit (K-61) on a session of 1,000 actors with
// 100 children of one parent and with none: the mean of 200 commits of an
// unrelated actor and of 200 of the parent, as the clock of this machine
// reads them (a fresh database each, no statistics, as the rows measure runs). It asserts nothing:
//
//	go test -tags measure -run '^TestMeasureCommitTime$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureCommitTime(t *testing.T) {
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Session | Children | an unrelated actor's commit | the parent's commit |\n|---|---|---|---|\n")
	for _, c := range []struct{ size, kids int }{{1000, 0}, {1000, 100}} {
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
		const ses = "k61time"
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
		turn := func(id string, out domain.Step) time.Duration {
			cl, ok, err := s.ClaimAgent(ctx, id, "n", time.Hour, now)
			require.NoError(t, err)
			require.True(t, ok)
			for _, m := range cl.Due {
				out.Consumed = append(out.Consumed, m.Seq)
			}
			out.Recorded = raw(`[]`)
			t0 := time.Now()
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: out}, now))
			d := time.Since(t0)
			require.NoError(t, s.ReleaseLease(ctx, id, cl.Agent.Epoch))
			return d
		}
		turn(ses+"-t", domain.Step{Status: domain.AgentRunning, Done: true, Send: sends})
		mean := func(id string) string {
			// each commit is an ordinary one: its own claim (an inbox message to consume
			// is not needed: a claim of an idle actor with nothing due is refused,
			// so each is given one)
			var sum time.Duration
			const n = 200
			for i := 0; i < n; i++ {
				_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("p-%s-%d", id, i), SessionID: ses, ToAgent: id, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}, now)
				require.NoError(t, err)
				sum += turn(id, domain.Step{Status: domain.AgentRunning, Done: true})
			}
			return fmt.Sprintf("%.2f ms", float64(sum.Microseconds())/n/1000)
		}
		other := "n/a"
		if c.size-1-c.kids > 0 {
			turn(ses+"-f0", domain.Step{Status: domain.AgentRunning, Done: true})
			other = mean(ses + "-f0")
		}
		fmt.Fprintf(&b, "| %d | %d | %s | %s |\n", c.size, c.kids, other, mean(ses+"-t"))
	}
	t.Logf("mean time of one commit (this machine):\n%s", b.String())
}

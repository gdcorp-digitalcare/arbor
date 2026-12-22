//go:build integration

package races_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// An actor's own close ends its subtree inside commit_step (K-5): the
// commit locks the session's row, then its own, then each descendant's,
// parents first. Every other writer of those rows takes the session's row
// first (a commit, terminate_subtree, terminate_session, kill_subtree,
// sweep, insert_message) except the claim, which takes one actor's row
// alone. The test shows it with real connections: round after round, the
// parent's closing commit races each child's own commit, a TerminateSubtree
// of the parent, of a child, an end_session by the root and a KillSubtree
// of the parent (a subset of them each round, every subset many times),
// each on a connection of its own, released together by a channel. The
// store's retry is off (one attempt), so a deadlock the database found
// would surface. Asserted: no call fails with a deadlock or any error
// that is not a refusal of the actor's state (conflict, not found), every
// call returns, and each descendant holds at most one terminate, exactly
// one unless the round killed it.
func TestAnOwnCloseRacesEveryOtherWriterOfItsSubtree(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	cfg := pool.Config()
	cfg.MaxConns = 24
	second, err := pgxpool.NewWithConfig(ctx, cfg) // a second pool: connections of another node
	require.NoError(t, err)
	t.Cleanup(second.Close)
	stores := make([]*postgres.CoordinationStore, 2)
	for i, p := range []*pgxpool.Pool{pool, second} {
		stores[i], err = postgres.NewCoordinationStore(ctx, p, postgres.WithAttempts(1))
		require.NoError(t, err)
	}
	const rounds = 1000
	t0 := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	seqsOf := func(ms []domain.Message) []int64 {
		out := make([]int64, 0, len(ms))
		for _, m := range ms {
			out = append(out, m.Seq)
		}
		return out
	}
	const node = "node-race"
	s := stores[0]
	agent := func(session, id, parent string, at time.Time) domain.Agent {
		return domain.Agent{ID: id, SessionID: session, ParentID: parent, DefinitionURN: "care:front:1", Status: domain.AgentInitializing,
			State: raw(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	}
	boot := func(session, to string, at time.Time) domain.Message {
		return domain.Message{ID: "boot-" + to, SessionID: session, ToAgent: to, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}
	}
	// claimAndCommit is a turn of id, its one step committing step's status
	claimOn := func(st *postgres.CoordinationStore, id string, now time.Time) (domain.Claim, bool, error) {
		return st.ClaimAgent(ctx, id, node, time.Minute, now)
	}

	var kills, ends, raced int
	for i := 1; i <= rounds; i++ {
		now := t0.Add(time.Duration(i) * time.Second)
		ses := fmt.Sprintf("ses-own-%d", i)
		root := agent(ses, ses+"-r", "", now)
		root.Granted = domain.RootGrants(root, domain.AgentDef{EndsSession: true})
		sess := domain.Session{ID: ses, EntryAgent: root.ID, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: now}
		require.NoError(t, s.CreateSession(ctx, sess, []domain.Agent{root}, []domain.Message{boot(ses, root.ID, now)}, nil))
		// root boots and spawns p; p boots and spawns c1, c2; c1 boots and
		// spawns g (never booted); c2 boots
		spawnOf := func(parent, child string) domain.Send {
			return domain.SpawnSend(agent(ses, child, parent, now), domain.Message{ID: "boot-" + child, SessionID: ses, ToAgent: child, FromAgent: parent, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now})
		}
		turn := func(id string, send ...domain.Send) {
			c, ok, err := claimOn(s, id, now)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", id)
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: node,
				Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentRunning, Done: true, Send: send}}, now))
			require.NoError(t, s.ReleaseLease(ctx, id, c.Agent.Epoch))
		}
		p, c1, c2, g := ses+"-p", ses+"-c1", ses+"-c2", ses+"-g"
		turn(root.ID, spawnOf(root.ID, p))
		turn(p, spawnOf(p, c1), spawnOf(p, c2))
		turn(c1, spawnOf(c1, g))
		turn(c2)

		// the racers: the parent's closing commit always; the others by the
		// round's mask, every subset of them many times over the rounds
		mask := i % 32
		killed := mask&16 != 0
		var calls []func(st *postgres.CoordinationStore) error
		calls = append(calls, func(st *postgres.CoordinationStore) error { // the parent's own close
			c, ok, err := claimOn(st, p, now)
			if err != nil || !ok {
				return err
			}
			return st.CommitStep(ctx, domain.StepCommit{AgentID: p, Epoch: c.Agent.Epoch, Step: 1, Node: node,
				Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentClosing, Done: true}}, now)
		})
		if mask&1 != 0 { // each child's own commit
			for _, ch := range []string{c1, c2} {
				calls = append(calls, func(st *postgres.CoordinationStore) error {
					c, ok, err := claimOn(st, ch, now)
					if err != nil || !ok {
						return err
					}
					return st.CommitStep(ctx, domain.StepCommit{AgentID: ch, Epoch: c.Agent.Epoch, Step: 1, Node: node,
						Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentRunning, Done: true}}, now)
				})
			}
		}
		if mask&2 != 0 { // a terminate of the parent
			calls = append(calls, func(st *postgres.CoordinationStore) error { _, err := st.TerminateSubtree(ctx, p, now); return err })
		}
		if mask&4 != 0 { // a terminate of a child
			calls = append(calls, func(st *postgres.CoordinationStore) error { _, err := st.TerminateSubtree(ctx, c1, now); return err })
		}
		if mask&8 != 0 { // the root ends the session
			ends++
			calls = append(calls, func(st *postgres.CoordinationStore) error {
				c, ok, err := claimOn(st, root.ID, now)
				if err != nil || !ok {
					return err
				}
				return st.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: node,
					Out: domain.Step{Recorded: raw(`[]`), Consumed: seqsOf(c.Due), Status: domain.AgentClosing, Done: true,
						Send: []domain.Send{{To: domain.AddressEndSession, Type: string(domain.KindTerminate), Body: raw(`{"reason":"resolved"}`)}}}}, now)
			})
		}
		if killed { // a kill of the parent
			kills++
			calls = append(calls, func(st *postgres.CoordinationStore) error { _, err := st.KillSubtree(ctx, p, now); return err })
		}
		raced += len(calls)
		errs := make([]error, len(calls))
		start, done := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		for k, call := range calls {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[k] = call(stores[k%2])
			}()
		}
		close(start)
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(60 * time.Second): // a hang guard, never a wait
			require.FailNow(t, "a call did not return", "round %d (mask %d)", i, mask)
		}
		for k, err := range errs {
			if err == nil {
				continue
			}
			text := strings.ToLower(err.Error())
			require.NotContains(t, text, "deadlock", "round %d call %d: %v", i, k, err)
			require.NotContains(t, text, "40p01", "round %d call %d: %v", i, k, err)
			require.False(t, domain.HasCode(err, domain.CodeStoreRetry), "round %d call %d: the server aborted a transaction to break a conflict: %v", i, k, err)
			assert.True(t, domain.HasCode(err, "conflict") || domain.HasCode(err, "not_found"),
				"round %d call %d: a refusal of the actor's state, not %v", i, k, err)
		}
		for _, d := range []string{c1, c2, g} {
			ledger, err := s.LedgerSince(ctx, ses, 0, 0)
			require.NoError(t, err)
			n := 0
			for _, e := range ledger {
				if e.Entry == "message" && e.Kind == string(domain.KindTerminate) && e.ToAgent == d {
					n++
				}
			}
			if killed {
				assert.LessOrEqual(t, n, 1, "round %d (mask %d): %s's terminates", i, mask, d)
			} else {
				assert.Equal(t, 1, n, "round %d (mask %d): %s holds exactly one terminate", i, mask, d)
			}
		}
	}
	t.Logf("%d rounds, %d calls raced on connections of two pools, %d with a kill, %d with an end_session", rounds, raced, kills, ends)
}

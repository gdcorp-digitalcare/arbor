//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// CommitCeilingEnv turns the commit-ceiling measurement on; it is not run
// by default. CommitCeilingSecondsEnv sets each case's length (default 20).
const (
	CommitCeilingEnv        = "ARBOR_COMMIT_CEILING"
	CommitCeilingSecondsEnv = "ARBOR_COMMIT_CEILING_SECONDS"
)

// The per-session commit ceiling on Postgres (docs/model.md §2.4 "Commit
// serialization"): a session's commits serialize on its row, so actors of
// one session commit one at a time however many there are. This measures
// commits per second for one session with 1, 4 and 16 committing actors,
// and for 16 sessions with one actor each, through the store's CommitStep
// (the path the stress harness drives). Each step is of realistic size: a
// recorded entry of about 2 kB (each its own bytes), one outbox send, one message to a sibling.
// An actor runs turns of four steps: step 1 consumes what its claim handed
// it, step 4 is final, and it then claims itself again (its own lease, a
// new epoch). A measurement, not a test: it asserts only that every commit
// was accepted.
//
//	ARBOR_COMMIT_CEILING=1 go test -tags integration -run TestCommitCeiling -v -timeout 15m ./store/postgres/
func TestCommitCeiling(t *testing.T) {
	if os.Getenv(CommitCeilingEnv) == "" {
		t.Skipf("a measurement: set %s=1 to run it", CommitCeilingEnv)
	}
	secs := 20
	if v := os.Getenv(CommitCeilingSecondsEnv); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		secs = n
	}
	dur := time.Duration(secs) * time.Second
	var rows []string
	for _, c := range []struct {
		name               string
		sessions, perActor int
	}{
		{"1 session, 1 actor", 1, 1},
		{"1 session, 4 actors", 1, 4},
		{"1 session, 16 actors", 1, 16},
		{"16 sessions, 1 actor each", 16, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := measureCommits(t, c.sessions, c.perActor, dur)
			row := fmt.Sprintf("%-26s %8d commits %6.1fs %8.0f commits/s   p50 %6.2fms  p99 %6.2fms  retries %d",
				c.name, r.commits, r.elapsed.Seconds(), float64(r.commits)/r.elapsed.Seconds(), ms(r.p50), ms(r.p99), r.retries)
			t.Log(row)
			rows = append(rows, row)
		})
	}
	var version string
	pool := newPool(t)
	require.NoError(t, pool.QueryRow(context.Background(), `SHOW server_version`).Scan(&version))
	t.Logf("Postgres %s, %s, GOMAXPROCS %d\n%s", version, runtime.Version(), runtime.GOMAXPROCS(0), strings.Join(rows, "\n"))
}

type ceilingResult struct {
	commits, retries int
	elapsed          time.Duration
	p50, p99         time.Duration
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// measureCommits runs sessions sessions of actors committing actors each
// (plus, with one actor, a sibling that never runs, to send to) for dur.
func measureCommits(t *testing.T, sessions, actors int, dur time.Duration) ceilingResult {
	ctx := context.Background()
	base := newPool(t)
	// a connection per committing actor: the pool's default (the CPU
	// count) would make the pool, not the session row, the ceiling
	cfg := base.Config()
	cfg.MaxConns = int32(sessions*actors + 4)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)

	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	// every step's entry is its own bytes (a counter in it), as a model's
	// responses are: content-addressed storage dedupes identical entries,
	// and a measurement of one entry written over and over would flatter it
	filler := strings.Repeat("x", 2000)
	recorded := func(id string, epoch int64, step int) []byte {
		return []byte(fmt.Sprintf(`[{"type":"model_response","at":"%s e%d s%d","text":"%s"}]`, id, epoch, step, filler))
	}
	type actor struct{ id, sibling string }
	var all []actor
	for si := 0; si < sessions; si++ {
		sid := fmt.Sprintf("s%d", si)
		n := actors
		if n == 1 {
			n = 2 // a sibling to send to, never claimed
		}
		ids := make([]string, n)
		for i := range ids {
			ids[i] = fmt.Sprintf("%s-a%d", sid, i)
		}
		var roots []domain.Agent
		var boots []domain.Message
		for i, id := range ids {
			sib := ids[(i+1)%n]
			roots = append(roots, domain.Agent{ID: id, SessionID: sid, DefinitionURN: "bench:worker:1", Status: domain.AgentInitializing,
				State: []byte(`{}`), Granted: []domain.Address{domain.Address(sib)}, MaxLifetimeAt: now.Add(24 * time.Hour), CreatedAt: now})
			boots = append(boots, domain.Message{ID: id + "-boot", SessionID: sid, ToAgent: id, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: now, CreatedAt: now})
			if i < actors {
				all = append(all, actor{id: id, sibling: sib})
			}
		}
		ses := domain.Session{ID: sid, EntryAgent: ids[0], Status: domain.SessionRunning, CreatedAt: now,
			Definition: domain.Definition{App: "bench", Release: "1.0.0", Build: "b1"}}
		require.NoError(t, s.CreateSession(ctx, ses, roots, boots, nil))
	}

	const node, ttl = "bench-node", 24 * time.Hour
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		lat      []time.Duration
		commits  int
		retries  int
		failures []error
	)
	start := time.Now()
	deadline := start.Add(dur)
	for _, a := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mine []time.Duration
			var tries int
			defer func() {
				mu.Lock()
				lat = append(lat, mine...)
				commits += len(mine)
				retries += tries
				mu.Unlock()
			}()
			fail := func(err error) { mu.Lock(); failures = append(failures, err); mu.Unlock() }
			for time.Now().Before(deadline) {
				c, ok, err := s.ClaimAgent(ctx, a.id, node, ttl, now)
				if err != nil || !ok {
					fail(fmt.Errorf("claim %s: ok=%v %v", a.id, ok, err))
					return
				}
				for step := 1; step <= 4; step++ {
					st := domain.Step{
						Recorded: recorded(a.id, c.Agent.Epoch, step),
						Send: []domain.Send{
							{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply to the participants"}`)},
							{To: domain.Address(a.sibling), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note to a sibling"}`)},
						},
						State: []byte(fmt.Sprintf(`{"step":%d}`, step)),
						Done:  step == 4,
					}
					if step == 1 {
						for _, m := range c.Due {
							st.Consumed = append(st.Consumed, m.Seq)
						}
						if c.Agent.Status == domain.AgentInitializing {
							st.Status = domain.AgentRunning
						}
					}
					commit := domain.StepCommit{AgentID: a.id, Epoch: c.Agent.Epoch, Step: step, Node: node, Out: st}
					for {
						t0 := time.Now()
						err := s.CommitStep(ctx, commit, now)
						if domain.HasCode(err, domain.CodeStoreRetry) {
							tries++
							continue
						}
						if err != nil {
							fail(fmt.Errorf("commit %s e%d s%d: %w", a.id, c.Agent.Epoch, step, err))
							return
						}
						mine = append(mine, time.Since(t0))
						break
					}
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	require.Empty(t, failures, "every commit is accepted")
	require.NotEmpty(t, lat)
	slices.Sort(lat)
	return ceilingResult{commits: commits, retries: retries, elapsed: elapsed,
		p50: lat[len(lat)/2], p99: lat[len(lat)*99/100]}
}

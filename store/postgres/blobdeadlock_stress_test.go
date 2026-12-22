//go:build integration

package postgres_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/loaapp/arbor/domain"
)

// The broad repro of the soak's deadlocks (see blobdeadlock_test.go): many
// sessions committing at once with the scripted model's repeated bodies, a
// front agent and an observer each (the observer's steps often name no
// blob but the recorded entries), their agents' leases released and their
// subtrees killed at the end, with and without archives of closed sessions
// that name the same bodies and a lease renewer beside them.
//
// The store here makes one attempt, so no deadlock is hidden by a retry: a
// deadlock the server breaks is counted, logged and a failure (before the
// K-88 cure the combined run counted 597 of them: 212 on the blobs, 385 on
// the agent rows), and so is any other error. Run it with the server's log
// kept and its lock waits logged, and the rounds at 12 for the full size
// (ARBOR_BLOB_STRESS_ROUNDS; the suite runs 5, about 6 s):
//
//	ARBOR_TEST_POSTGRES_LOG=/path/pg.log \
//	ARBOR_TEST_POSTGRES_PARAMS="log_lock_waits=on;deadlock_timeout=50ms;log_line_prefix=%m [%p] %x %v " \
//	go test -tags integration -run TestBlobStress ./store/postgres/
//
// Every bound is a count (rounds, sessions, steps), never a time.

type blobStress struct {
	rounds, sessions, steps int
	archivers, perArchiver  int // 0: no archive
	renew                   bool
}

type blobTally struct {
	mu        sync.Mutex
	deadlocks map[string]int
	other     map[string]int
	calls     map[string]int
}

func (b *blobTally) note(op string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls[op]++
	switch {
	case err == nil:
	case strings.Contains(err.Error(), "40P01"):
		b.deadlocks[op]++
	default:
		b.other[op+": "+err.Error()]++
	}
}

func (b *blobTally) report(t *testing.T) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	ops := make([]string, 0, len(b.calls))
	for op := range b.calls {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	for _, op := range ops {
		t.Logf("%-14s calls %6d  deadlocks (40P01) %4d", op, b.calls[op], b.deadlocks[op])
		if b.deadlocks[op] > 0 {
			t.Errorf("%s: %d deadlocks (40P01)", op, b.deadlocks[op])
		}
	}
	for e, n := range b.other {
		t.Errorf("%d x %s", n, e)
	}
}

type liveSession struct {
	sid, front, obs string
	fe, oe          int64
}

// commitRetried commits c, again after a deadlock as the store's retry would
// (up to 5 attempts, each counted); false when the step did not commit.
func commitRetried(k *blobKit, tally *blobTally, op string, c domain.StepCommit) bool {
	for attempt := 0; attempt < 5; attempt++ {
		err := k.s.CommitStep(k.ctx, c, k.t0)
		tally.note(op, err)
		if err == nil {
			return true
		}
		if !strings.Contains(err.Error(), "40P01") {
			return false
		}
	}
	return false
}

func runBlobStress(t *testing.T, cfg blobStress) {
	k := newBlobKit(t, 90)
	tally := &blobTally{deadlocks: map[string]int{}, other: map[string]int{}, calls: map[string]int{}}

	for r := 0; r < cfg.rounds; r++ {
		// fresh bodies each round: the round's first commits insert them
		// all at once (an insert another open transaction has made and not
		// committed is waited on through the unique index)
		bodies := make([]json.RawMessage, 4)
		for i := range bodies {
			bodies[i] = blobBody(fmt.Sprintf("round-%d-body-%d", r, i))
		}

		var live []liveSession
		for i := 0; i < cfg.sessions; i++ {
			ls := liveSession{sid: fmt.Sprintf("s-%d-%d", r, i), front: fmt.Sprintf("front-%d-%d", r, i), obs: fmt.Sprintf("obs-%d-%d", r, i)}
			k.createSession(ls.sid, ls.front)
			c := k.claim(ls.front)
			ls.fe = c.Agent.Epoch
			child := k.agent(ls.obs, ls.sid, ls.front)
			err := k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: ls.front, Epoch: ls.fe, Step: 1, Node: blobNode,
				Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: blobSeqs(c), Status: domain.AgentRunning,
					Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot-" + ls.obs, SessionID: ls.sid, ToAgent: ls.obs, FromAgent: ls.front,
						Kind: domain.KindBoot, Payload: blobRaw(`{}`), DeliverAt: k.t0, CreatedAt: k.t0})}}}, k.t0)
			if err != nil {
				t.Fatalf("setup: %v", err)
			}
			ls.oe = k.claim(ls.obs).Agent.Epoch
			live = append(live, ls)
		}

		type closed struct {
			sid string
			rec domain.SessionArchive
		}
		var toArchive [][]closed
		if cfg.archivers > 0 {
			rng := rand.New(rand.NewPCG(uint64(r), 7))
			for w := 0; w < cfg.archivers; w++ {
				var mine []closed
				for j := 0; j < cfg.perArchiver; j++ {
					sid := fmt.Sprintf("arch-%d-%d-%d", r, w, j)
					a := rng.IntN(len(bodies))
					b := (a + 1 + rng.IntN(len(bodies)-1)) % len(bodies)
					mine = append(mine, closed{sid, k.closedSession(sid, "root-"+sid, bodies[a], bodies[b])})
				}
				toArchive = append(toArchive, mine)
			}
		}

		start := make(chan struct{})
		var wg, liveWG sync.WaitGroup
		for i, ls := range live {
			i, ls := i, ls
			var sessWG sync.WaitGroup
			rngF := rand.New(rand.NewPCG(uint64(r), uint64(2*i)))
			rngO := rand.New(rand.NewPCG(uint64(r), uint64(2*i+1)))
			sessWG.Add(2)
			go func() { // the front: steps 2..N
				defer sessWG.Done()
				<-start
				for step := 2; step <= cfg.steps; step++ {
					out := domain.Step{Recorded: bodies[rngF.IntN(len(bodies))], Done: step == cfg.steps}
					for n := rngF.IntN(3); n > 0; n-- {
						out.Send = append(out.Send, k.outbox(ls.front, ls.fe, bodies[rngF.IntN(len(bodies))]))
					}
					if rngF.IntN(3) == 0 {
						out.Send = append(out.Send, domain.MessageSend(domain.Message{ID: fmt.Sprintf("to-obs-%d", step), SessionID: ls.sid, ToAgent: ls.obs, FromAgent: ls.front,
							Kind: domain.KindUserMsg, Payload: blobRaw(`{"text": "note"}`), DeliverAt: k.t0, CreatedAt: k.t0}))
					}
					if !commitRetried(k, tally, "commit front", domain.StepCommit{AgentID: ls.front, Epoch: ls.fe, Step: step, Node: blobNode, Out: out}) {
						return
					}
				}
			}()
			go func() { // the observer: steps 1..N, mostly one blob
				defer sessWG.Done()
				<-start
				for step := 1; step <= cfg.steps; step++ {
					out := domain.Step{Recorded: bodies[rngO.IntN(len(bodies))], Done: step == cfg.steps}
					if step == 1 {
						out.Status = domain.AgentRunning
					}
					if rngO.IntN(4) == 0 {
						out.Send = append(out.Send, domain.ReportSend(bodies[rngO.IntN(len(bodies))]))
					}
					if !commitRetried(k, tally, "commit observer", domain.StepCommit{AgentID: ls.obs, Epoch: ls.oe, Step: step, Node: blobNode, Out: out}) {
						return
					}
				}
			}()
			liveWG.Add(1)
			go func() { // the end: leases released, the subtree killed
				defer liveWG.Done()
				sessWG.Wait()
				tally.note("release lease", k.s.ReleaseLease(k.ctx, ls.obs, ls.oe))
				tally.note("release lease", k.s.ReleaseLease(k.ctx, ls.front, ls.fe))
				_, err := k.s.KillSubtree(k.ctx, ls.front, k.t0)
				tally.note("kill subtree", err)
			}()
		}
		for _, mine := range toArchive {
			mine := mine
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for _, c := range mine {
					for attempt := 0; attempt < 3; attempt++ { // as the retry would
						err := k.s.ArchiveSession(k.ctx, c.sid, c.rec)
						tally.note("archive", err)
						if err == nil || !strings.Contains(err.Error(), "40P01") {
							break
						}
					}
				}
			}()
		}
		stop := make(chan struct{})
		if cfg.renew {
			var ids []string
			for _, ls := range live {
				ids = append(ids, ls.front, ls.obs)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for {
					select {
					case <-stop:
						return
					default:
					}
					_, err := k.s.RenewLeases(k.ctx, blobNode, ids, blobTTL, k.t0)
					tally.note("renew leases", err)
				}
			}()
		}
		close(start)
		liveWG.Wait()
		close(stop)
		wg.Wait()
	}
	tally.report(t)
	got, err := danglingBlobs(k.ctx, k.pool, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Errorf("%d blobs that rows name are not stored: %v", len(got), got)
	}
}

// Commits alone: no archive, no renewer. Do the commits of many sessions
// deadlock among themselves?
func TestBlobStress_CommitsOnly(t *testing.T) {
	runBlobStress(t, blobStress{rounds: stressRounds(), sessions: 16, steps: 25})
}

// Commits beside archives of closed sessions that name the same bodies, and
// a renewer of the live agents' leases.
func TestBlobStress_CommitsArchivesAndRenewals(t *testing.T) {
	runBlobStress(t, blobStress{rounds: stressRounds(), sessions: 16, steps: 25, archivers: 4, perArchiver: 3, renew: true})
}

// stressRounds is 5, or the rounds ARBOR_BLOB_STRESS_ROUNDS names.
func stressRounds() int {
	if n, err := strconv.Atoi(os.Getenv("ARBOR_BLOB_STRESS_ROUNDS")); err == nil && n > 0 {
		return n
	}
	return 5
}

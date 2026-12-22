//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The wake side of an actor's own close on ONE node (docs/tasks.md K-5): a
// parent with 100 live children closes itself; the node, a real one on the
// wall clock with its real wake policy (the notices the closing commit
// raised, each hinted at the child's lease holder: none, so the claim
// delay of ClaimDelayBase per resident applies; the claims, the close turns
// of 100 actors), runs the 100 close turns and the parent's own. Measured
// from the return of the parent's closing commit to the return of the commit
// that closed the last of the 100 children, beside the closing commit's own
// duration, by a decorator of the kernel's store (no polling, no kick of the
// node while it runs). Three runs on each store; the load average before
// and after. It asserts nothing:
//
//	go test -tags measure -run '^TestMeasureOwnCloseOnANode$' -count=1 -v -timeout 30m ./tests/load/
const k5NodeApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const kid = actor('kid', { state: {} }).receive(() => {});
const parent = actor('parent', { state: {} }).subagents(kid).receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    const text = m.body.text;
    if (text === 'spawn') for (let i = 0; i < 100; i++) ctx.spawn(kid, {});
    if (text === 'leave') ctx.send(ctx.self, 'terminate', { reason: 'resolved' });
  }
});

export default bundle({ app: 'k5wake', roots: [parent], session: { exposed: [parent] } });
`

// k5Hook is the kernel's store with the closing commit of one actor timed
// and the closes that follow it counted.
type k5Hook struct {
	domain.CoordinationStore
	mu       sync.Mutex
	parent   string
	armed    bool
	want     int
	closes   int
	commitAt time.Time     // the closing commit's start
	commit   time.Duration // its duration
	doneAt   time.Time     // its return
	lastAt   time.Time     // the return of the commit that closed the want-th other actor
	done     chan struct{}
}

func (h *k5Hook) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	h.mu.Lock()
	armed, parent := h.armed, h.parent
	h.mu.Unlock()
	if !armed {
		return h.CoordinationStore.CommitStep(ctx, cm, now)
	}
	if cm.AgentID == parent && cm.Out.Status == domain.AgentClosing {
		start := time.Now()
		err := h.CoordinationStore.CommitStep(ctx, cm, now)
		end := time.Now()
		h.mu.Lock()
		h.commitAt, h.commit, h.doneAt = start, end.Sub(start), end
		h.mu.Unlock()
		return err
	}
	err := h.CoordinationStore.CommitStep(ctx, cm, now)
	if err == nil && cm.AgentID != parent && cm.Out.Status == domain.AgentClosed {
		h.mu.Lock()
		h.closes++
		if h.closes == h.want {
			h.lastAt = time.Now()
			close(h.done)
		}
		h.mu.Unlock()
	}
	return err
}

func TestMeasureOwnCloseOnANode(t *testing.T) {
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	kids := measureEnv(t, "MEASURE_KIDS", 100)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	t.Logf("load average before: %s", loadAverage())
	stores := []struct {
		name string
		make func(t *testing.T) domain.CoordinationStore
	}{
		{"memory", func(t *testing.T) domain.CoordinationStore { return memory.NewCoordinationStore() }},
		{"SQLite", func(t *testing.T) domain.CoordinationStore { return arbortest.OpenSQLite(t, "") }},
		{"Postgres", func(t *testing.T) domain.CoordinationStore { return integtest.NewCoordinationStore(t, url) }},
	}
	var b strings.Builder
	fmt.Fprintf(&b, "| Store | Run | Closing commit, ms | Closing commit's return to the last of %d children closed, ms | per child, ms |\n|---|---|---|---|---|\n", kids)
	for _, st := range stores {
		for run := 1; run <= runs; run++ {
			t.Run(fmt.Sprintf("%s/run=%d", st.name, run), func(t *testing.T) {
				hook := &k5Hook{CoordinationStore: st.make(t), want: kids, done: make(chan struct{})}
				n := node(t, "node-k5", 0, arbor.WithStores(hook, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))
				app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.ReplaceAll(k5NodeApp, "i < 100", fmt.Sprintf("i < %d", kids)))}})
				n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
				ses := n.Open(app, nil)
				sid, parent := ses.Session.ID, ses.Roots["parent"]
				n.Say(sid, "parent", "spawn", arbortest.ServiceCaller)
				r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
					live := 0
					for _, a := range r.Agents {
						if a.ParentID == parent && a.Status == domain.AgentRunning {
							live++
						}
					}
					return live == kids
				})
				require.Len(t, r.Agents, kids+1)
				n.WaitQuiet(sid)
				hook.mu.Lock()
				hook.parent, hook.armed = parent, true
				hook.mu.Unlock()
				n.Say(sid, "parent", "leave", arbortest.ServiceCaller)
				select {
				case <-hook.done:
				case <-time.After(2 * time.Minute): // a hang guard
					require.FailNow(t, "the children did not all close", "closed %d of %d", hook.closes, kids)
				}
				n.WaitQuiet(sid)
				hook.mu.Lock()
				wake := hook.lastAt.Sub(hook.doneAt)
				fmt.Fprintf(&b, "| %s | %d | %.2f | %.1f | %.2f |\n", st.name, run, float64(hook.commit.Microseconds())/1000, float64(wake.Microseconds())/1000, float64(wake.Microseconds())/1000/float64(kids))
				hook.mu.Unlock()
			})
		}
	}
	t.Logf("%s", b.String())
	t.Logf("load average after: %s", loadAverage())
}

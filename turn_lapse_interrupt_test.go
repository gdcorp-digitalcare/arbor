package arbor_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// spinAppTS spins forever on "spin until <ms>" delivered before that
// instant by the node's clock (code that never yields, which no cancellation
// inside the app reaches), and answers anything else, a spin delivered later
// among them.
const spinAppTS = `import { actor, bundle, isMessage } from '@arbor/sdk';
const front = actor('front', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      const spin = /^spin until (\d+)$/.exec(m.body.text);
      if (spin && Date.now() < Number(spin[1])) { ctx.log('info', 'spinning'); for (;;) {} }
      ctx.emit('reply', { text: 'heard ' + m.body.text });
    }
  },
}).wake('chat');
export default bundle({ app: 'spin', roots: [front], session: { exposed: [front] } });
`

// refusingRenewals refuses every lease renewal while refuse is set, and
// counts the claims.
type refusingRenewals struct {
	domain.CoordinationStore
	refuse atomic.Bool
	claims atomic.Int32
}

func (s *refusingRenewals) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	c, ok, err := s.CoordinationStore.ClaimAgent(ctx, agentID, node, ttl, now)
	if ok && err == nil {
		s.claims.Add(1)
	}
	return c, ok, err
}

func (s *refusingRenewals) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	cs, err := s.CoordinationStore.ClaimDue(ctx, node, ttl, limit, now)
	s.claims.Add(int32(len(cs)))
	return cs, err
}

func (s *refusingRenewals) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	if s.refuse.Load() {
		return nil, domain.Unavailable("renewals refused", nil)
	}
	return s.CoordinationStore.RenewLeases(ctx, node, ids, ttl, now)
}

// A node that gives up an actor whose lease lapsed (its renewals refused)
// interrupts the actor's TypeScript where it stands, however it spins: the
// next message's turn runs (a re-host here waits for the previous host to
// leave the behavior, so a VM the give-up did not interrupt would hold the
// actor for good).
func TestALapsedLeaseInterruptsTheActorsTypeScript(t *testing.T) {
	coord := &refusingRenewals{CoordinationStore: memory.NewCoordinationStore()}
	n := arbortest.New(t, arbortest.WithFakeRuntimeTimers(),
		arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(spinAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		n.RuntimeTimers.Fire()
		for _, e := range r.Entries {
			if e.Entry == domain.EntryStep {
				return true // the boot's turn is done: the next message is a turn of its own
			}
		}
		return false
	})
	// spin on its first delivery; its redelivery after the give-up, past
	// the instant, is answered
	n.Say(ses.Session.ID, "front", fmt.Sprintf("spin until %d", n.Clock.Now().Add(20*time.Second).UnixMilli()), cust)
	spinning := func() bool {
		require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
		for _, l := range n.App.Telemetry.Store().QueryLogs(telemetry.LogQuery{SessionID: ses.Session.ID}) {
			if strings.Contains(l.Body, "spinning") {
				return true
			}
		}
		return false
	}
	deadline := time.After(10 * time.Second) // a hang guard
	for !spinning() {
		select {
		case <-deadline:
			t.Fatal("the spin turn never entered its TypeScript")
		default:
			n.RuntimeTimers.Fire()
			runtime.Gosched()
		}
	}

	// the lease lapses under the spinning turn: past its end by the node's
	// clock, the node gives the actor up (well inside the stall watchdog's
	// two minutes, so the give-up is what ends it)
	coord.refuse.Store(true)
	claimed := coord.claims.Load()
	guard := time.After(10 * time.Second) // a hang guard
	for moved := time.Duration(0); coord.claims.Load() == claimed; {
		// until the node gave the actor up and claimed it again (its lease
		// lapsed in the store); within a minute and a half by the node's
		// clock, inside the stall watchdog's two minutes
		select {
		case <-guard:
			t.Fatal("the actor was never claimed again")
		default:
		}
		if moved < 90*time.Second {
			n.Clock.Advance(5 * time.Second)
			moved += 5 * time.Second
		}
		n.RuntimeTimers.Fire()
		runtime.Gosched()
	}
	coord.refuse.Store(false)

	hi := n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		n.RuntimeTimers.Fire() // the poll and the renewals, at the clock as it stands
		return len(arbortest.Replies(r, hi)) > 0
	})
}

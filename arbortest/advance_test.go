package arbortest

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

const advanceApp = `import { agent, bundle } from '@arbor/sdk';

const narrator = agent('narrator', { instructions: 'You narrate.' }).wake('chat');

export default bundle({ app: 'advance', roots: [narrator], session: { exposed: [narrator] } });
`

// The advancing waits move the clock to an open turn's not-before only
// while the turn waits its backoff, never under a live lease: a turn in
// flight has an open turn too (its newest step not final), and a jump past
// its lease's margin lapses the lease at the next renewal. The stress run
// 46346557335 (shuffled, integration; docs/flakes.md 2026-11-30) did that
// to AnAlwaysCutModelParks: each step of the epoch after a retry wake set a
// later not-before, the wait jumped to each, the lease lapsed, and every
// epoch after resumed as lease_lost, which counts as no failure, so the
// actor never parked. Here the second epoch's second model call holds,
// its first committed (FailedTurns 1: a not-before 5 s past that step).
func TestAdvanceLeavesALiveLeaseAlone(t *testing.T) {
	cut := scripted.Reply{Thinking: "thinking", Finish: model.FinishLength}
	var calls atomic.Int64
	inFlight, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	n := New(t, WithResponder(func(model.Request) scripted.Reply {
		if k := calls.Add(1); k <= 4 {
			return cut // three: the loop's bound, the first epoch crashes model_empty; the fourth a step of the second
		}
		once.Do(func() { close(inFlight) })
		<-release
		return scripted.Text("the door is open")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(advanceApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "narrator", "I open the door", ops)

	guard := time.After(30 * time.Second)
	n.WhileAdvancing(func() {
		select {
		case <-inFlight:
		case <-guard:
			t.Fatal("the second epoch never called the model")
		}
	})
	a, err := n.App.Stores.Coord.GetAgent(n.Ctx, root)
	require.NoError(t, err)
	now := n.Clock.Now()
	require.Equal(t, 1, a.FailedTurns, "the first epoch's crash is counted")
	require.True(t, a.LeaseLive(now), "the second epoch holds the lease while its model call is in flight")
	require.True(t, domain.OpenTurnNotBefore(now, a.FailedTurns).After(now), "an open turn with a not-before ahead: what the wait would jump to")

	n.advanceToNotBefore(func() (usecase.ReadLedgerResult, bool) {
		r, err := n.ledgerOf(n.Ctx, sid)
		return r, err == nil
	}, root)
	require.Equal(t, 5, int(calls.Load()))
	assert.Equal(t, now, n.Clock.Now(), "the clock stays put under a live lease")

	close(release)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(Replies(r, root)) == 1 })
	assert.Equal(t, []string{"the door is open"}, Replies(r, root))
}

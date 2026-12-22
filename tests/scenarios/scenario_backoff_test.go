package scenarios_test

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// alwaysCrashes is one actor that makes a recorded call and then throws, on
// every claim.
const alwaysCrashes = `import { actor, bundle } from '@arbor/sdk';

const crashy = actor('crashy', { state: {} }).wake('chat').receive(async (ctx) => {
  await ctx.call('one', async () => 'a', { meter: { one: 1 } });
  throw new Error('always');
});

export default bundle({ app: 'crashy', roots: [crashy], session: { exposed: [crashy] } });
`

// A crashed turn's retry waits a backoff (docs/2026-11-17-plan-k40-crash-backoff.md):
// the first retry is at once, the next after 5 s and the park claim after 10
// s, on the node's own clock, each retry resuming the one turn, so the
// recorded call runs once (docs/model.md §2.3). Nothing moves before its
// not-before, a poll or a kick included.
func scnCrashBackoff(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(alwaysCrashes)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "crashy", "go", ops)
	crashed := func(r usecase.ReadLedgerResult) int {
		k := 0
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == root {
				k++
			}
		}
		return k
	}
	holds := func(want int, why string) usecase.ReadLedgerResult {
		t.Helper()
		var r usecase.ReadLedgerResult
		for i := 0; i < 5; i++ {
			n.Kick()
			r = n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool { return true })
		}
		assert.Equal(t, want, crashed(r), why)
		assert.NotEqual(t, domain.AgentParked, arbortest.AgentOf(t, r, root).Status, why)
		return r
	}

	// the first crash is retried at once: the second run crashes too
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return crashed(r) == 2 })
	holds(2, "the third run waits 5 s")
	n.Clock.Advance(5*time.Second - time.Millisecond)
	holds(2, "a millisecond short of the not-before")
	n.Clock.Advance(time.Millisecond)
	n.Kick()
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return crashed(r) == 3 })
	holds(3, "the park claim waits 10 s")
	n.Clock.Advance(10*time.Second - time.Millisecond)
	holds(3, "a millisecond short of the not-before")
	n.Clock.Advance(time.Millisecond)
	n.Kick()
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, root).Status == domain.AgentParked
	})
	assert.Equal(t, 3, crashed(r), "three runs, then the park")
	assert.Equal(t, "max_retries", r.Parks[root].Reason)
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, root).Meter["one"], "the recorded call ran once: %s", arbortest.Dump(r))
}

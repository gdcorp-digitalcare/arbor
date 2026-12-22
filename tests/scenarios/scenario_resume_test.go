package scenarios_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// twiceApp is one actor whose turn makes three recorded calls, each
// counting its own counter on the meter, and crashes after the first and
// again after the second: it counts the crashes its own ledger records, so
// the first claim crashes after "one", the resumed claim after "two", and
// the third finishes. It replies with what the calls returned and the batch
// it was handed.
const twiceApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const thrice = actor('thrice', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  let crashes = 0;
  for await (const e of ctx.ledger.back()) if (e.type === 'turn_crashed') crashes++;
  const one = await ctx.call('one', async () => 'a', { meter: { one: 1 } });
  if (crashes === 0) throw new Error('crash after one');
  const two = await ctx.call('two', async () => 'b', { meter: { two: 1 } });
  if (crashes === 1) throw new Error('crash after two');
  const three = await ctx.call('three', async () => 'c', { meter: { three: 1 } });
  const said = batch.filter((m) => isMessage(m, 'user_msg')).map((m) => m.body.text);
  ctx.emit('reply', { text: one + two + three + '|' + said.join(',') });
});

export default bundle({ app: 'thrice', roots: [thrice], session: { exposed: [thrice] } });
`

// A turn is every step since the actor's last final step, however many
// claims it took (docs/model.md §2.3): a turn that crashes after its first
// recorded call, is resumed, and crashes again after its second, is resumed
// a second time with the whole turn: each call's function ran once (its
// counter is 1), the third claim answers the first two from the ledger, and
// the batch it is handed is the one the turn began with.
func scnResumeAcrossTwoCrashes(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(twiceApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "thrice", "go", ops)
	// this waited with the clock still, the second retry at once: a repeated crash waits its backoff (K-40)
	r := n.WaitLedgerAdvancing(sid, root, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })

	assert.Equal(t, []string{"abc|go"}, arbortest.Replies(r, root), "the batch of the turn's first claim, every call answered: %s", arbortest.Dump(r))
	a := arbortest.AgentOf(t, r, root)
	for _, c := range []string{"one", "two", "three"} {
		assert.Equal(t, int64(1), a.Meter[c], "call %s ran once", c)
	}
	var crashes []domain.TurnCrashedPayload
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == root {
			var p domain.TurnCrashedPayload
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			crashes = append(crashes, p)
		}
	}
	require.Len(t, crashes, 2, "two crashes, each recorded once")
	assert.Less(t, crashes[0].Epoch, crashes[1].Epoch, "in two claims")
	assert.Equal(t, domain.AgentRunning, a.Status)
	assert.Empty(t, r.Parks)
}

// A node that dies right after a stop's crossing commit leaves what the cut
// leaves (docs/model.md §2.7): the crossing call committed and counted, the
// turn open, the actor parked. Past every lease, with work posted to it and
// the node polling, nothing claims it (no new epoch, no crash recorded);
// raising the cap resumes the turn, which finishes without running or
// counting the crossing call again.
func scnCapStopHoldsPastADeadLease(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(capsApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	boss := n.Say(sid, "boss", "spawn", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, boss)) == 1 })
	worker := childOf(t, r, boss)
	done := func(r usecase.ReadLedgerResult) int {
		var st struct {
			Done int `json:"done"`
		}
		_ = json.Unmarshal(arbortest.AgentOf(t, r, worker).State, &st)
		return st.Done
	}
	setStop := func(at int64) usecase.SetCapsResult {
		t.Helper()
		res, err := arbortest.SetCapsAs(ops.Context(n.Ctx), n.App, sid, usecase.SetCapsCmd{AgentID: worker,
			Caps: []domain.Cap{{Counter: "units", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}}})
		require.NoError(t, err)
		return res
	}
	crashed := func(r usecase.ReadLedgerResult) int {
		k := 0
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == worker {
				k++
			}
		}
		return k
	}

	setStop(1)
	n.Say(sid, "boss", "work 1", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, worker).Status == domain.AgentParked
	})
	held := arbortest.AgentOf(t, r, worker)
	var newest domain.TurnStep
	for _, st := range r.Steps {
		if st.AgentID == worker && st.Pos > newest.Pos {
			newest = st
		}
	}
	assert.False(t, newest.Final, "the crossing commit is the turn's last: nothing else is written: %s", arbortest.Dump(r))
	assert.Equal(t, held.Epoch, newest.Epoch)
	assert.Equal(t, int64(1), held.Meter["units"])

	// past every lease (a dead node's included), with more work for it
	n.Clock.Advance(3 * time.Minute)
	n.Say(sid, "boss", "work 1", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return pendingTo(r, worker) >= 1 })
	for i := 0; i < 5; i++ {
		n.Kick()
		r = n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool { return true })
	}
	still := arbortest.AgentOf(t, r, worker)
	assert.Equal(t, held.Epoch, still.Epoch, "nothing claimed the parked actor: %s", arbortest.Dump(r))
	assert.Equal(t, domain.AgentParked, still.Status)
	assert.Zero(t, crashed(r), "and nothing ran it")

	assert.Equal(t, []string{worker}, setStop(100).Released)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return done(r) == 2 })
	back := arbortest.AgentOf(t, r, worker)
	assert.Equal(t, domain.AgentRunning, back.Status)
	assert.Equal(t, int64(2), back.Meter["units"], "the crossing call is not run or counted again: %s", arbortest.Dump(r))
	assert.Zero(t, back.FailedTurns)
	assert.Zero(t, crashed(r), "a cut is no crash")
}

// pendingTo is how many messages to agent the read shows not yet consumed.
func pendingTo(r usecase.ReadLedgerResult, agent string) int {
	consumed := map[int64]bool{}
	for _, st := range r.Steps {
		if st.AgentID == agent {
			for _, s := range st.Processed {
				consumed[s] = true
			}
		}
	}
	k := 0
	for _, e := range r.Entries {
		if e.Entry == "message" && e.ToAgent == agent && !consumed[e.Seq] {
			k++
		}
	}
	return k
}

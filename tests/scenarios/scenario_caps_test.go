package scenarios_test

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// capsApp is a boss and a worker: each "work" the boss sends is one
// recorded call on the worker that counts one unit on the meter; the worker
// tells the boss when a call is refused, and the boss says aloud whatever
// it hears from its child that is not a user's message.
const capsApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const worker = actor('worker', { state: { done: 0 } }).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (m.type !== 'work') continue;
    try {
      await ctx.call('unit', async () => ({ ok: true }), { meter: { units: 1 } });
      ctx.state.done += 1;
    } catch (e) {
      ctx.send(ctx.parent ?? '', 'refused', { error: String(e) });
    }
  }
});

const boss = actor('boss', { state: { child: '' } })
  .subagents(worker)
  .wake('chat')
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) {
        ctx.emit('heard', { type: m.type, body: m.body });
        continue;
      }
      const [verb, count] = m.body.text.split(' ');
      if (verb === 'spawn') {
        ctx.state.child = ctx.spawn(worker, {}, { name: 'w' }).id;
        ctx.emit('reply', { text: 'spawned' });
      } else if (verb === 'work') {
        for (let i = 0; i < Number(count); i++) ctx.send(ctx.state.child, 'work', {});
      }
    }
  });

export default bundle({ app: 'capped', roots: [boss], session: { exposed: [boss] } });
`

// Caps (§2.7) on a child, set and raised by an operator: notify tells the
// parent and refuses nothing; refuse refuses the next call that would add
// to the counter, and the actor can still say so; stop parks the actor
// after the crossing step, the parent hears it, a post is held behind the
// park; raising the cap releases the actor and the next work runs.
func scnCaps(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(capsApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	boss := n.Say(sid, "boss", "spawn", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, boss)) == 1 })
	worker := childOf(t, r, boss)

	setCaps := func(thresholds ...domain.Threshold) usecase.SetCapsResult {
		t.Helper()
		res, err := arbortest.SetCapsAs(ops.Context(n.Ctx), n.App, sid, usecase.SetCapsCmd{AgentID: worker,
			Caps: []domain.Cap{{Counter: "units", Scope: domain.CapActor, Thresholds: thresholds}}})
		require.NoError(t, err)
		return res
	}
	done := func(r usecase.ReadLedgerResult) int {
		var st struct {
			Done int `json:"done"`
		}
		_ = json.Unmarshal(arbortest.AgentOf(t, r, worker).State, &st)
		return st.Done
	}

	// notify at 2, refuse at 3: four units of work, three run, the fourth is refused
	setCaps(domain.Threshold{At: 2, Action: domain.CapNotify}, domain.Threshold{At: 3, Action: domain.CapRefuse})
	n.Say(sid, "boss", "work 4", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, boss, "refused")) == 1 })
	assert.Equal(t, 3, done(r), "three calls ran: %s", arbortest.Dump(r))
	assert.Equal(t, int64(3), arbortest.AgentOf(t, r, worker).Meter["units"], "the meter counts exactly what ran")
	assert.Contains(t, heard(r, boss, "refused")[0], domain.CodeCapRefused)
	// every crossing is a cap_reached the parent hears, once, in threshold
	// order (domain.Crossings; docs/model.md §2.7: a refuse writes the fact
	// too, so the parent hears every crossing)
	notices := heard(r, boss, domain.TypeCapReached)
	require.Len(t, notices, 2, "the notify and the refuse crossings: %s", arbortest.Dump(r))
	assert.Contains(t, notices[0], `"notify"`)
	assert.Contains(t, notices[1], `"refuse"`)
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, worker).Status, "neither notify nor refuse parks")

	// a refuse keeps refusing while the counter stays past it
	n.Say(sid, "boss", "work 1", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, boss, "refused")) == 2 })
	assert.Equal(t, 3, done(r))

	// raised to a stop at 5: two more units run and the crossing parks the worker
	setCaps(domain.Threshold{At: 5, Action: domain.CapStop})
	n.Say(sid, "boss", "work 2", ops)
	// parked at the crossing step, which cuts the turn: the handler hears
	// nothing of it (no "refused"), and the cut call is not in the state yet
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, worker).Status == domain.AgentParked && len(heard(r, boss, domain.TypeCapReached)) == 3
	})
	assert.Equal(t, int64(5), arbortest.AgentOf(t, r, worker).Meter["units"], "the crossing call ran and is counted: %s", arbortest.Dump(r))
	assert.Len(t, heard(r, boss, "refused"), 2, "the stop is not an error the handler catches")
	// (3 or 4: the two works may arrive in one batch or two turns)
	assert.Less(t, done(r), 5, "the cut call is not in the state until the turn resumes")
	park, ok := r.Parks[worker]
	require.True(t, ok)
	assert.Equal(t, domain.ParkReasonCapReached, park.Reason)
	assert.Contains(t, heard(r, boss, domain.TypeCapReached)[2], `"stop"`, "the parent hears the stop")

	// work sent while parked waits; raising the cap releases the worker, the
	// cut turn resumes (its call answered from the ledger) and the work runs
	n.Say(sid, "boss", "work 1", ops)
	res := setCaps(domain.Threshold{At: 100, Action: domain.CapStop})
	assert.Equal(t, []string{worker}, res.Released, "the raise releases what the stop held")
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return done(r) == 6 })
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, worker).Status, "%s", arbortest.Dump(r))
	assert.Equal(t, int64(6), arbortest.AgentOf(t, r, worker).Meter["units"], "the state agrees with the meter: the resumed call is not counted again")
	assert.Len(t, heard(r, boss, "refused"), 2, "nothing refused after the raise")
	assert.Len(t, heard(r, boss, domain.TypeCapReached), 3, "no crossing of the raised cap")
}

// A stop is a cut (docs/model.md §2.7): the crossing call's result is
// committed and counted, the handler ends there without a catchable error,
// and nothing it would have done after the call commits (no "refused", no
// state). Raising the cap releases the actor and the cut turn resumes like a
// crashed one: the handler runs again over the same batch, the recorded call
// is answered from the ledger (not run, not counted again), and the handler
// finishes, so its state agrees with its meter.
func scnCapStopCuts(t *testing.T, boot booter) {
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

	setStop(1)
	n.Say(sid, "boss", "work 1", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, worker).Status == domain.AgentParked && len(heard(r, boss, domain.TypeCapReached)) == 1
	})
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, worker).Meter["units"], "the crossing call ran and is counted: %s", arbortest.Dump(r))
	assert.Empty(t, heard(r, boss, "refused"), "the handler never hears the stop as an error")
	assert.Equal(t, 0, done(r), "nothing after the crossing call commits")

	res := setStop(100)
	assert.Equal(t, []string{worker}, res.Released)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, worker).Status == domain.AgentRunning && done(r) == 1
	})
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, worker).Meter["units"], "the resumed call is answered from the ledger, not run again: %s", arbortest.Dump(r))
	assert.Equal(t, int64(done(r)), arbortest.AgentOf(t, r, worker).Meter["units"], "the state agrees with the meter")
	assert.Empty(t, heard(r, boss, "refused"))
	assert.Len(t, heard(r, boss, domain.TypeCapReached), 1, "no crossing of the raised cap")
}

// childOf is the one child of parent in the read.
func childOf(t *testing.T, r usecase.ReadLedgerResult, parent string) string {
	t.Helper()
	var out []string
	for _, a := range r.Agents {
		if a.ParentID == parent {
			out = append(out, a.ID)
		}
	}
	require.Len(t, out, 1, "one child of %s:\n%s", parent, arbortest.Dump(r))
	return out[0]
}

// heard is the bodies of what boss said it heard of type typ, in order.
func heard(r usecase.ReadLedgerResult, boss, typ string) []string {
	var out []string
	for _, e := range r.Entries {
		if e.Entry != "outbox" || e.Kind != "heard" || e.FromAgent != boss {
			continue
		}
		var p struct {
			Type string          `json:"type"`
			Body json.RawMessage `json:"body"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		if p.Type == typ {
			out = append(out, strings.TrimSpace(string(p.Body)))
		}
	}
	return out
}

// capsAgentApp is one agent whose every turn is one model call.
const capsAgentApp = `import { agent, bundle } from '@arbor/sdk';

const teller = agent('teller', { instructions: 'You answer in one line.' }).wake('chat');

export default bundle({ app: 'capped-agent', roots: [teller], session: { exposed: [teller] } });
`

// The agent loop at a stop obeys the same cut: the model call that crosses
// it is committed and counted, the turn ends there with no reply and no
// error on the outbox, and the release resumes it from the journal: the
// reply the model gave is delivered without calling the model again.
func scnCapStopCutsAModelCall(t *testing.T, boot booter) {
	var calls atomic.Int64
	n := boot(t, arbortest.WithResponder(func(model.Request) scripted.Reply {
		calls.Add(1)
		return scripted.Text("the ice holds")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(capsAgentApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	setStop := func(root string, at int64) usecase.SetCapsResult {
		t.Helper()
		res, err := arbortest.SetCapsAs(ops.Context(n.Ctx), n.App, sid, usecase.SetCapsCmd{AgentID: root,
			Caps: []domain.Cap{{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}}})
		require.NoError(t, err)
		return res
	}
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(r.Agents) == 1 })
	root := r.Agents[0].ID
	setStop(root, 1)
	n.Say(sid, "teller", "is the ice safe?", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, root).Status == domain.AgentParked
	})
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, root).Meter[domain.CounterModelCalls], "the crossing call is counted: %s", arbortest.Dump(r))
	assert.Empty(t, arbortest.Replies(r, root), "nothing after the crossing call commits")
	assert.False(t, arbortest.HasOutboxKind(r, root, "error"), "the cut is not an error: %s", arbortest.Dump(r))
	assert.Equal(t, int64(1), calls.Load())

	assert.Equal(t, []string{root}, setStop(root, 100).Released)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	assert.Equal(t, []string{"the ice holds"}, arbortest.Replies(r, root))
	assert.Equal(t, int64(1), calls.Load(), "the resumed turn answers from its journal, the model is not called again")
	assert.Equal(t, int64(1), arbortest.AgentOf(t, r, root).Meter[domain.CounterModelCalls])
	assert.Equal(t, domain.AgentRunning, arbortest.AgentOf(t, r, root).Status)
}

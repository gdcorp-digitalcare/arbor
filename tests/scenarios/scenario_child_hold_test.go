package scenarios_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A child's held approval, answered by its parent (docs/2026-12-19-design-child-holds.md):
// the foreman spawns a worker whose `wipe` needs approval from its parent; it is told
// (child_event held), asks the task's caller (input-required), and passes the caller's
// decision to the worker. Nobody else answers it at the door: the caller neither sees
// nor answers the worker's call, and answering twice leaves one answer.
const childHoldApp = `import { relay } from 'arbor:relay';
import { a2a, actor, agent, bundle, relayHolds } from '@arbor/sdk';

const worker = agent('worker', { instructions: 'You wipe the disk you are told to.' })
  .tool({ name: 'wipe', description: 'Wipes a disk.', params: { type: 'object' }, needsApproval: true, handler: () => ({ wiped: true }) });

const holds = relayHolds({ answer: (a) => relay.answer(a), hold: (a) => relay.hold(a) });

const foreman = actor('foreman', { state: { worker: '', outcome: '' } })
  .subagents(worker)
  .a2aTask()
  .receive(async (ctx, batch) => {
    const s = ctx.state as { worker: string; outcome: string };
    for (const m of batch) {
      if (await holds.told(ctx, m)) continue;
      if (await holds.answered(ctx, m)) continue;
      if (m.type === 'user_msg' && s.worker === '') {
        s.worker = ctx.spawn(worker, {}, { name: 'worker' }).id;
        ctx.send(s.worker, 'user_msg', { text: 'wipe d1' });
      } else if (m.type === 'child_report') {
        await ctx.task.complete([{ text: (m.body as { text?: string }).text ?? '', name: 'outcome' }]);
        return;
      }
    }
  });

const concierge = actor('concierge', { state: {} }).participants(['customer']).describe({ summary: 'Wipes disks' }).receive(() => {});
const desk = a2a({ context: concierge, task: foreman });

export default bundle({
  app: 'childhold',
  roots: [...desk.roots],
  models: {},
  session: { roles: { customer: { max: 1, principal: true } }, exposed: [...desk.exposed] },
});
`

// childHoldModel wipes the disk, then says what the call came to.
func childHoldModel(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, "wipe") {
		return scripted.Text("wipe: " + scripted.LastOutput(req))
	}
	return scripted.Calls(scripted.Call{Name: "wipe", Args: map[string]any{"disk": "d1"}})
}

type childHoldRig struct {
	t    *testing.T
	n    *arbortest.Node
	app  string
	sid  string
	cust arbortest.Caller
	ops  arbortest.Caller
	task string
}

func newChildHoldRig(t *testing.T, shared sharedStores) *childHoldRig {
	t.Helper()
	n := answerTwiceNode(t, shared(t), 1, childHoldModel, arbortest.Start)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(childHoldApp)}})
	n.PutSettings(domain.AppSettings{
		App:        app,
		Roles:      map[string][]domain.Admit{"customer": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "wipe", Action: domain.GuardApprove, To: &domain.CallAddressee{Parent: true}}}},
	})
	r := &childHoldRig{t: t, n: n, app: app, cust: n.Identity("client", domain.AudienceCustomer), ops: n.Identity("ops", domain.AudienceEmployee)}
	r.sid = n.OpenAs(r.cust, app, nil).Session.ID
	ctx := r.cust.Context(n.Ctx)
	c, err := n.App.Callers.Session(ctx, r.sid)
	require.NoError(t, err)
	tgt, err := n.App.Roots.OpenInstance(ctx, c, "foreman", "")
	require.NoError(t, err)
	r.task = tgt.Agent.ID
	r.say(map[string]any{"text": "wipe d1"})
	return r
}

func (r *childHoldRig) say(body map[string]any) {
	r.t.Helper()
	ctx := r.cust.Context(r.n.Ctx)
	c, err := r.n.App.Callers.Session(ctx, r.sid)
	require.NoError(r.t, err)
	b, _ := json.Marshal(body)
	_, err = r.n.App.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: r.task, Payload: b})
	require.NoError(r.t, err)
	r.n.Kick()
}

func (r *childHoldRig) state() (string, usecase.ReadLedgerResult) {
	var s string
	res := r.n.Ledger(r.sid)
	s, _ = a2aTaskOf(r.t, res, r.task)
	return s, res
}

func (r *childHoldRig) waitState(states ...string) usecase.ReadLedgerResult {
	r.t.Helper()
	return r.n.WaitLedger(r.sid, func(l usecase.ReadLedgerResult) bool {
		s, _ := a2aTaskOf(r.t, l, r.task)
		for _, w := range states {
			if s == w {
				return true
			}
		}
		return false
	})
}

func (r *childHoldRig) worker(l usecase.ReadLedgerResult) string {
	for _, a := range l.Agents {
		if a.ParentID == r.task {
			return a.ID
		}
	}
	r.t.Fatalf("the foreman has spawned no worker:\n%s", arbortest.Dump(l))
	return ""
}

func runChildHold(t *testing.T, shared sharedStores) {
	t.Run("TheCallerApproves", func(t *testing.T) {
		r := newChildHoldRig(t, shared)
		l := r.waitState("input-required")
		worker := r.worker(l)
		held, ok := domain.HeldOf(arbortest.AgentOf(t, l, worker).State)
		require.True(t, ok)
		require.Len(t, held.Calls, 1)
		assert.Equal(t, &domain.CallAddressee{Parent: true}, held.Calls[0].To, "the worker's wipe waits on its parent")
		assert.Equal(t, "wipe", held.Calls[0].Tool)

		r.say(map[string]any{"text": "approve go ahead"})
		l = r.waitState("completed")
		out := arbortest.AgentOf(t, l, worker)
		_ = out
		var answered bool
		for _, e := range l.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindClientEvent) && e.ToAgent == worker {
				var a domain.CallAnswer
				if json.Unmarshal(e.Payload, &a) == nil && a.Kind == domain.AnswerApprove {
					assert.Equal(t, "go ahead", a.Note)
					assert.Equal(t, "client", a.By, "the answer says who decided: the client the foreman answered for")
					assert.Equal(t, usecase.RelaySubject, a.PostedBy, "and who passed it on")
					answered = true
				}
			}
		}
		assert.True(t, answered, "the worker was answered once, as an approval\n%s", arbortest.Dump(l))
	})

	t.Run("TheCallerRefuses", func(t *testing.T) {
		r := newChildHoldRig(t, shared)
		r.waitState("input-required")
		r.say(map[string]any{"data": map[string]any{"approve": false, "note": "not that disk"}})
		l := r.waitState("completed")
		var denied bool
		for _, e := range l.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindClientEvent) {
				var a domain.CallAnswer
				if json.Unmarshal(e.Payload, &a) == nil && a.Kind == domain.AnswerDeny {
					denied = true
				}
			}
		}
		assert.True(t, denied, "the worker's wipe was refused\n%s", arbortest.Dump(l))
	})

	t.Run("OnlyAnOperatorAnswersItAtTheDoor", func(t *testing.T) {
		r := newChildHoldRig(t, shared)
		l := r.waitState("input-required")
		worker := r.worker(l)
		held, _ := domain.HeldOf(arbortest.AgentOf(t, l, worker).State)
		callID := held.Calls[0].CallID
		path := "/v1/apps/" + r.app + "/sessions/" + r.sid + "/agents/" + worker + "/calls/" + callID

		code, body := arbortest.HTTPGet(t, r.n, "/v1/apps/"+r.app+"/sessions/"+r.sid+"/calls", r.cust.Token)
		require.Equal(t, http.StatusOK, code, body)
		assert.NotContains(t, body, callID, "the caller is not shown the worker's hold")
		denied := arbortest.HTTPPost(t, r.n, path, `{"approved":true}`, r.cust.Token)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, denied.Code, "the caller may not answer it: %s", denied.Body)

		code, body = arbortest.HTTPGet(t, r.n, "/v1/apps/"+r.app+"/sessions/"+r.sid+"/calls", r.ops.Token)
		require.Equal(t, http.StatusOK, code, body)
		assert.Contains(t, body, callID, "an operator reaches every hold")
		ok := arbortest.HTTPPost(t, r.n, path, `{"approved":true}`, r.ops.Token)
		require.Equal(t, http.StatusAccepted, ok.Code, ok.Body)
		r.waitState("completed")
	})

	t.Run("ASecondAnswerLeavesTheFirst", func(t *testing.T) {
		r := newChildHoldRig(t, shared)
		l := r.waitState("input-required")
		worker := r.worker(l)
		held, _ := domain.HeldOf(arbortest.AgentOf(t, l, worker).State)
		path := "/v1/apps/" + r.app + "/sessions/" + r.sid + "/agents/" + worker + "/calls/" + held.Calls[0].CallID
		// the operator answers first; the caller's approval then finds the hold decided and is dropped by the relay
		first := arbortest.HTTPPost(t, r.n, path, `{"approved":false,"note":"operator says no"}`, r.ops.Token)
		require.Equal(t, http.StatusAccepted, first.Code, first.Body)
		r.say(map[string]any{"text": "approve"})
		l = r.waitState("completed")
		var kinds []string
		for _, e := range l.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindClientEvent) && e.ToAgent == worker {
				var a domain.CallAnswer
				if json.Unmarshal(e.Payload, &a) == nil && a.Subtype == domain.ClientEventCallAnswer {
					kinds = append(kinds, string(a.Kind))
				}
			}
		}
		assert.Equal(t, []string{string(domain.AnswerDeny)}, kinds, "one answer landed: the first\n%s", arbortest.Dump(l))
	})
}

func TestAChildHoldIsAnsweredByItsParentInMemory(t *testing.T) { runChildHold(t, memoryShared) }

func TestAChildHoldIsAnsweredByItsParentOnSQLite(t *testing.T) { runChildHold(t, sqliteShared) }

// The holding step's commit fails once and is taken again: the parent is told once, since the
// child_event is part of the step that holds the call (nothing of a failed commit stands), and the
// hold is answered as usual.
func TestAHoldingCommitThatFailsOnceTellsTheParentOnce(t *testing.T) {
	coord := memory.NewCoordinationStore()
	var failed bool
	coord.FailCommitWhen(func(c domain.StepCommit) bool {
		for _, s := range c.Out.Send {
			if s.Type == string(domain.KindChildEvent) && !failed {
				var ev domain.ChildEvent
				if json.Unmarshal(s.Body, &ev) == nil && ev.Event == domain.ChildEventHeld {
					failed = true
					return true
				}
			}
		}
		return false
	}, domain.Unavailable("the store dropped the connection", nil))
	shared := func(*testing.T) []arbor.Option {
		return []arbor.Option{arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil), arbor.WithCatalog(catmem.New())}
	}
	r := newChildHoldRig(t, shared)
	r.waitState("input-required")
	r.say(map[string]any{"text": "approve"})
	l := r.waitState("completed")
	assert.True(t, failed, "the holding commit was failed once")
	var told int
	for _, e := range l.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindChildEvent) && e.ToAgent == r.task {
			var ev domain.ChildEvent
			if json.Unmarshal(e.Payload, &ev) == nil && ev.Event == domain.ChildEventHeld {
				told++
			}
		}
	}
	assert.Equal(t, 1, told, "the parent is told once\n%s", arbortest.Dump(l))
}

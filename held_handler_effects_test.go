package arbor_test

import (
	"encoding/json"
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

// A script tool whose handler sends to a peer and spawns a child, then holds
// the call for approval (ctx.needsApproval). The SDK says nothing the handler
// staged before returning the hold lands: while the call waits, no note and
// no child; on the yes the handler runs again and what it stages then is the
// call's, once. The export tool holds for external work (ctx.pending), whose
// staging lands with the hold (the second test).
const heldEffectsApp = `import { actor, agent, bundle } from '@arbor/sdk';

const helper = actor('helper', { receive() {} });

const log = actor('log', { state: { notes: 0 } }).receive((ctx, batch) => {
  for (const m of batch) if (m.type === 'note') ctx.state.notes += 1;
});

let runs = 0;

const desk = agent('desk', { instructions: 'You refund things.' }).wake('chat').subagents(helper).tool({
  name: 'refund',
  description: 'Refunds a thing.',
  params: { type: 'object' },
  handler: (_args, ctx) => {
    runs += 1;
    ctx.send('log', 'note', { run: runs, approved: ctx.approved !== null });
    ctx.spawn(helper, { run: runs });
    if (!ctx.approved) return ctx.needsApproval('refund over $100');
    return { run: runs };
  },
}).tool({
  name: 'export',
  description: 'Exports things.',
  params: { type: 'object' },
  handler: (_args, ctx) => {
    ctx.send('log', 'note', { export: true });
    ctx.spawn(helper, { export: true });
    return ctx.pending({ correlation: 'export-1', timeout: '1h' });
  },
});

export default bundle({ app: 'heldfx', roots: [desk, log], session: { exposed: [desk] }, peers: [{ from: desk, to: log }] });
`

func TestAHeldHandlersStagedEffectsDoNotLand(t *testing.T) {
	n := heldEffectsNode(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldEffectsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "refund", arbortest.ServiceCaller)

	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	r := n.WaitQuiet(sid)
	notes := func(r usecase.ReadLedgerResult) []string {
		var out []string
		for _, e := range r.Entries {
			if e.Entry == "message" && e.FromAgent == desk && e.Kind == "note" {
				out = append(out, string(e.Payload))
			}
		}
		return out
	}
	children := func(r usecase.ReadLedgerResult) int {
		c := 0
		for _, a := range r.Agents {
			if a.ParentID == desk {
				c++
			}
		}
		return c
	}
	assert.Empty(t, notes(r), "nothing the held handler sent lands while the call waits:\n%s", arbortest.Dump(r))
	assert.Zero(t, children(r), "nothing the held handler spawned lands while the call waits:\n%s", arbortest.Dump(r))

	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	raw, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": calls[0].Call.CallID, "approved": true})
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)

	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	r = n.WaitQuiet(sid)
	assert.Equal(t, []string{`{"run":1,"approved":true}`}, notes(r), "one note, the approved run's:\n%s", arbortest.Dump(r))
	assert.Equal(t, 1, children(r), "one child, the approved run's:\n%s", arbortest.Dump(r))
}

// heldEffectsNode runs heldEffectsApp under a model that calls the tool the
// user names, then answers with its output.
func heldEffectsNode(t *testing.T) *arbortest.Node {
	return arbortest.New(t, arbortest.WithResponder(heldEffectsModel))
}

// heldEffectsModel is that model. The desk has a child by the time the tool's
// result is read, so the request ends with the children block, a system
// message: the output is the newest result, not the newest item.
func heldEffectsModel(req model.Request) scripted.Reply {
	tool := scripted.LastUserText(req)
	if scripted.CalledSinceUser(req, tool) {
		return scripted.Text("done: " + scripted.LastOutput(req))
	}
	return scripted.Calls(scripted.Call{Name: tool, Args: map[string]any{}})
}

func TestHeldEffectsModelReadsTheResultBehindTheChildrenBlock(t *testing.T) {
	reply := heldEffectsModel(model.Request{Items: []domain.Item{
		domain.UserText("refund"),
		domain.FunctionCall("c1", "refund", `{}`),
		domain.FunctionResult("c1", "refund", `{"run":1}`),
		domain.SystemText("Your children:\n- helper-1 · helper — idle, awaiting report"),
	}})
	assert.Equal(t, `done: {"run":1}`, reply.Text)
}

// A handler that starts external work and returns ctx.pending is never run
// again (the completion is the call's result), so what it staged lands with
// the step that holds the call: the send that hands the work (and the
// completion token) to another actor is how a handler delegates.
func TestAPendingHandlersStagedEffectsLandWithTheHold(t *testing.T) {
	n := heldEffectsNode(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldEffectsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "export", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	r := n.WaitQuiet(sid)
	var notes []string
	for _, e := range r.Entries {
		if e.Entry == "message" && e.FromAgent == desk && e.Kind == "note" {
			notes = append(notes, string(e.Payload))
		}
	}
	assert.Equal(t, []string{`{"export":true}`}, notes, "the pending handler's note is sent while the call waits:\n%s", arbortest.Dump(r))
	children := 0
	for _, a := range r.Agents {
		if a.ParentID == desk {
			children++
		}
	}
	assert.Equal(t, 1, children, "and its child is spawned:\n%s", arbortest.Dump(r))
}

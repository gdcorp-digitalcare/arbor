package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// A root may end its own session (docs/model.md §7.5): declared on the
// root's definition (endsSession), off by default. The desk ends the
// session from its receive; the front is a root that did not declare it.
// Both spawn a helper first, so the end has live siblings and children to
// close. The app uses the counter module, which the close must tell.
const endingApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const helper = actor('helper').receive(() => {});

const front = actor('front').wake('chat').subagents(helper).receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    if (m.body.text === 'spawn') { ctx.spawn('helper', {}); ctx.emit('reply', { text: 'spawned' }); }
    if (m.body.text === 'end') {
      try { ctx.endSession(); ctx.emit('reply', { text: 'ended' }); } catch (e) { ctx.emit('reply', { text: 'refused: ' + String((e as Error).message) }); }
    }
  }
});

const desk = actor('desk', { endsSession: true }).wake('chat').subagents(helper).receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    if (m.body.text === 'spawn') { ctx.spawn('helper', {}); ctx.emit('reply', { text: 'spawned' }); }
    if (m.body.text === 'end') { ctx.emit('reply', { text: 'goodbye' }); ctx.endSession({ summary: 'ticket filed' }); }
  }
});

export default bundle({ app: 'desk', roots: [desk, front], session: { exposed: [desk, front] }, uses: { counter: { start: 1 } } });
`

func endingNode(t *testing.T, counter *moduletest.Counter, respond scripted.Responder) *arbortest.Node {
	t.Helper()
	return arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }),
		arbortest.WithArborOptions(arbor.WithModule(counter)),
		arbortest.WithResponder(respond))
}

// putEndingSettings admits the service and employees to the role every
// root's gate takes (the bundle exposes the roots).
func putEndingSettings(n *arbortest.Node, app string, _ ...string) {
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)}})
}

// outcomesOf is the outcome entries of a ledger read.
func outcomesOf(r usecase.ReadLedgerResult) []json.RawMessage {
	var out []json.RawMessage
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == domain.KindOutcome {
			out = append(out, e.Payload)
		}
	}
	return out
}

// A declared root ends its session from one turn while another root and
// both roots' children are live: every actor closes, the session closes
// with the root's outcome alone, and the module is told of the close.
func TestARootThatEndsItsSessionClosesEveryActor(t *testing.T) {
	counter := moduletest.NewCounter()
	n := endingNode(t, counter, nil)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(endingApp)}})
	putEndingSettings(n, app, "desk", "front")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.WaitQuiet(sid)

	desk := n.Say(sid, "desk", "spawn", ops)
	front := n.Say(sid, "front", "spawn", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) > 0 && len(arbortest.Replies(r, front)) > 0 && len(r.Agents) == 4
	})
	n.WaitQuiet(sid)
	for _, a := range r.Agents {
		require.NotEqual(t, domain.AgentClosed, a.Status, "%s is live before the end", a.Name)
	}

	n.Say(sid, "desk", "end", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	for _, a := range r.Agents {
		assert.Equal(t, domain.AgentClosed, a.Status, "%s closed with the session", a.Name)
	}
	outcomes := outcomesOf(r)
	require.Len(t, outcomes, 1, "the root's outcome stands alone:\n%s", arbortest.Dump(r))
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved","summary":"ticket filed"}`, string(outcomes[0]))
	assert.Contains(t, arbortest.Replies(r, desk), "goodbye", "the turn that ended the session still spoke")

	n.WaitAtRest(sid)
	assert.Contains(t, counter.Calls(sid), "closed", "the close owes the module its call, as any close does")
}

// A root that did not declare it is refused where it calls (req.invalid,
// thrown in its sandbox), and the session goes on.
func TestARootThatDidNotDeclareItMayNotEndTheSession(t *testing.T) {
	n := endingNode(t, moduletest.NewCounter(), nil)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(endingApp)}})
	putEndingSettings(n, app, "desk", "front")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.WaitQuiet(sid)

	front := n.Say(sid, "front", "end", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	replies := arbortest.Replies(r, front)
	require.Len(t, replies, 1)
	assert.True(t, strings.HasPrefix(replies[0], "refused: "), "%q", replies[0])
	assert.Contains(t, replies[0], "req.invalid")
	assert.Contains(t, replies[0], "endsSession")
	r = n.WaitQuiet(sid)
	assert.Equal(t, domain.SessionRunning, r.Session.Status)
	for _, a := range r.Agents {
		assert.NotEqual(t, domain.AgentClosed, a.Status, "%s goes on", a.Name)
	}
	assert.Empty(t, outcomesOf(r))
}

// An agent root declared to end its session is offered end_session, and
// the model's call ends it; an agent that did not declare it never sees the
// tool.
const endingAgentApp = `import { agent, bundle } from '@arbor/sdk';

const host = agent('host', { instructions: 'Run the evening; end it when the party leaves.', endsSession: true }).wake('chat');
const guest = agent('guest', { instructions: 'Play a guest.' }).wake('chat');

export default bundle({ app: 'evening', roots: [host, guest], session: { exposed: [host, guest] }, uses: { counter: { start: 1 } } });
`

func TestTheEndSessionToolIsOfferedToADeclaredRootAlone(t *testing.T) {
	counter := moduletest.NewCounter()
	n := endingNode(t, counter, func(req model.Request) scripted.Reply {
		if scripted.LastUserText(req) == "we are done" && scripted.Offers(req, "end_session") {
			if scripted.CalledSinceUser(req, "end_session") {
				return scripted.Text("good night")
			}
			return scripted.Calls(scripted.Call{Name: "end_session", Args: map[string]any{"summary": "the party went home"}})
		}
		return scripted.Text("hello")
	})
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(endingAgentApp)}})
	putEndingSettings(n, app, "host", "guest")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.WaitQuiet(sid)

	guest := n.Say(sid, "guest", "hi", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, guest)) > 0 })
	host := n.Say(sid, "host", "we are done", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	assert.Contains(t, arbortest.Replies(r, host), "good night")
	outcomes := outcomesOf(r)
	require.Len(t, outcomes, 1, "\n%s", arbortest.Dump(r))
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved","summary":"the party went home"}`, string(outcomes[0]))
	for _, a := range r.Agents {
		assert.Equal(t, domain.AgentClosed, a.Status, "%s closed with the session", a.Name)
	}

	var hostAsked, guestAsked bool
	for _, req := range n.Model.Requests() {
		offers := scripted.Offers(req, "end_session")
		switch scripted.LastUserText(req) {
		case "we are done":
			hostAsked = true
			assert.True(t, offers, "the declared root is offered end_session")
		case "hi":
			guestAsked = true
			assert.False(t, offers, "a root that did not declare it never sees the tool")
		}
	}
	assert.True(t, hostAsked && guestAsked)
	n.WaitAtRest(sid)
	assert.Contains(t, counter.Calls(sid), "closed")
}

// A fork reproduces the end from the record: taken before the end it is a
// running session whose root still may end it, and does; taken after the
// root's ending step but before the others' final turns, every actor the
// end reached is closing and the fork closes on its own.
func TestAForkReproducesTheEnd(t *testing.T) {
	n := endingNode(t, moduletest.NewCounter(), nil)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(endingApp)}})
	putEndingSettings(n, app, "desk", "front")
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid := n.OpenAs(svc, app, nil).Session.ID
	n.WaitQuiet(sid)
	desk := n.Say(sid, "desk", "spawn", svc)
	n.Say(sid, "front", "spawn", svc)
	before := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(r.Agents) == 4 && arbortest.Quiet(r) })
	beforeEnd := before.Entries[len(before.Entries)-1].Pos

	n.Say(sid, "desk", "end", svc)
	ended := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })

	fork := func(at int64) usecase.ForkSessionResult {
		t.Helper()
		res, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
		require.NoError(t, err, "fork at %d", at)
		return res
	}

	// before the end: running, the root keeps its declaration, and ends it
	early := fork(beforeEnd)
	require.Equal(t, domain.SessionRunning, early.Session.Status)
	er := n.WaitQuiet(early.Session.ID)
	for _, a := range er.Agents {
		assert.NotEqual(t, domain.AgentClosed, a.Status, "%s is live in a fork taken before the end", a.Name)
	}
	forkedDesk, err := n.App.Stores.Coord.GetAgent(n.Ctx, early.Agents[desk])
	require.NoError(t, err)
	assert.True(t, forkedDesk.EndsSession(), "the forked root holds what its definition granted")
	n.Say(early.Session.ID, "desk", "end", svc)
	er = n.WaitLedger(early.Session.ID, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	require.Len(t, outcomesOf(er), 1)

	// just after the root's ending step: the first write end at or after
	// the terminate it sent the front root, before the session closed
	var front string
	for _, a := range ended.Agents {
		if a.Name == "front" {
			front = a.ID
		}
	}
	var sent int64
	for _, e := range ended.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindTerminate) && e.ToAgent == front && e.FromAgent == desk {
			sent = e.Pos
			break
		}
	}
	require.NotZero(t, sent, "the end is a terminate the root sent:\n%s", arbortest.Dump(ended))
	var mid int64
	for _, e := range ended.Entries {
		if e.Pos >= sent && e.ForkPoint {
			mid = e.Pos
			break
		}
	}
	require.NotZero(t, mid)
	late := fork(mid)
	require.Equal(t, domain.SessionRunning, late.Session.Status, "the end's step committed, the others' final turns not yet")
	for _, a := range n.Ledger(late.Session.ID).Agents {
		if a.ParentID == "" {
			// closing as forked; closed once the node ran its final turn
			assert.Contains(t, []domain.AgentStatus{domain.AgentClosing, domain.AgentClosed}, a.Status, "%s: the end reached it in the fork too", a.Name)
		}
	}
	lr := n.WaitLedger(late.Session.ID, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	for _, a := range lr.Agents {
		assert.Equal(t, domain.AgentClosed, a.Status, "%s", a.Name)
	}
	outcomes := outcomesOf(lr)
	require.Len(t, outcomes, 1, "the copied outcome stands alone:\n%s", arbortest.Dump(lr))
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved","summary":"ticket filed"}`, string(outcomes[0]))
}

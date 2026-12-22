package scenarios_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/usecase"
)

// A terminate is the actor's last message (docs/model.md §2.3): a turn
// that is running when the session is terminated never takes it. The turn
// ends as it would have; the terminate is the next claim's, which runs the
// terminate hook once and closes the actor; the session closes with its
// last actor. Seen live twice (the care app, a real model): the loop's
// drain before its next model call took the terminate, the loop let it go
// ("the host handles termination"), and the front agent and its session
// stayed closing for good.

const terminateApp = `import { actor, agent, bundle } from '@arbor/sdk';

const scout = agent('scout', { instructions: 'You scout one road.' })
  .tools('lookup')
  .hooks({ terminate: (ctx) => ctx.emit('reply', { text: 'bye from scout' }) });

const front = agent('front', { instructions: 'You answer at the front.' })
  .wake('chat')
  .tools('lookup')
  .subagents({ template: scout, when: 'a road to scout' })
  .hooks({ terminate: (ctx) => ctx.emit('reply', { text: 'bye from front' }) });

const desk = actor('desk').wake('chat').receive(async (ctx, batch) => {
  if (batch.some((m) => m.type === 'terminate')) {
    ctx.emit('reply', { text: 'bye from desk' });
    return;
  }
  for (const m of batch) {
    if (m.type !== 'user_msg') continue;
    const one = await ctx.use('counter').call('add', { by: 1 });
    const two = await ctx.use('counter').call('add', { by: 1 });
    ctx.emit('reply', { text: 'desk ' + JSON.stringify(one) + ' ' + JSON.stringify(two) });
  }
});

export default bundle({ app: 'ends', roots: [front, desk], session: { exposed: [front, desk] }, uses: { counter: { start: 0 } } });
`

// terminator terminates a session once, from inside a running turn (a
// model call, a tool, a module method): the session's terminate lands
// between that turn's steps.
type terminator struct {
	mu   sync.Mutex
	n    *arbortest.Node
	ops  arbortest.Caller
	sid  string
	done bool
}

func (x *terminator) arm(n *arbortest.Node, ops arbortest.Caller, sid string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.n, x.ops, x.sid = n, ops, sid
}

// now terminates the armed session, the first time only.
func (x *terminator) now() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.done || x.n == nil {
		return
	}
	x.done = true
	_, err := arbortest.Call0(x.ops.Context(x.n.Ctx), x.n.App.TerminateSession.Coord, x.sid, x.n.App.TerminateSession.Do)
	if err != nil {
		x.n.T.Errorf("terminate %s: %v", x.sid, err)
	}
}

// hookedCounter is the reference counter module whose add runs a hook
// first (a module method a script actor's turn awaits).
type hookedCounter struct {
	*moduletest.Counter
	onAdd func()
}

func (h hookedCounter) For(a module.ActorScope, d module.Declared) module.Capability {
	return hookedCap{Capability: h.Counter.For(a, d), onAdd: h.onAdd}
}

type hookedCap struct {
	module.Capability
	onAdd func()
}

func (k hookedCap) Methods() map[string]module.Method {
	ms := k.Capability.Methods()
	add := ms["add"]
	ms["add"] = func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
		k.onAdd()
		return add(ctx, call, args)
	}
	return ms
}

// terminateNode boots a node for the ends app: the responder answers the
// front and the scout, and when terminates the session from inside the
// turn the story picks ("front", "scout" or "desk").
func terminateNode(t *testing.T, boot booter, x *terminator, when string) (*arbortest.Node, string) {
	lookup := domain.LoopTool{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"found":"the road is clear"}`), nil
		}}
	counter := hookedCounter{Counter: moduletest.NewCounter(), onAdd: func() {
		if when == "desk" {
			x.now()
		}
	}}
	n := boot(t, arbortest.WithArborOptions(arbor.WithToolSource(tools.Static{lookup}), arbor.WithModule(counter)),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if strings.HasPrefix(req.Instructions, "You scout") {
				if scripted.CalledSinceUser(req, "lookup") {
					return scripted.Text("the road is clear")
				}
				if when == "scout" {
					x.now() // the terminate lands between the scout's steps
				}
				return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
			}
			// the scout's report is a user message too, and it may land
			// before the front's next call: what was asked is read off the
			// whole request, never off the newest user message
			scout := false
			for _, it := range req.Items {
				scout = scout || (it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && strings.Contains(it.Text(), "scout"))
			}
			switch {
			case scout && scnCalls(req, "spawn") == 0:
				return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}})
			case scout:
				return scripted.Text("a scout is out")
			case scripted.CalledSinceUser(req, "lookup"):
				return scripted.Text("found it")
			}
			if when == "front" {
				x.now() // the terminate lands between the front's steps
			}
			return scripted.Calls(scripted.Call{Name: "lookup", Args: map[string]any{}})
		}))
	src := terminateApp
	if when == "desk" { // the caller posts to the entry root
		src = strings.Replace(src, "session: { exposed: [front] }", "session: { exposed: [desk] }", 1)
	}
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	return n, app
}

// closedOnce waits for the session to close and checks every actor
// closed, each terminate consumed by a turn of its own (never merged into
// a running one: no step that consumed a terminate also consumed a
// message the turn's claim did not hand it after the first step), and
// each actor's terminate handling ran once.
func closedOnce(t *testing.T, n *arbortest.Node, sid string, byes map[string]string) usecase.ReadLedgerResult {
	t.Helper()
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	for _, a := range r.Agents {
		assert.Equal(t, domain.AgentClosed, a.Status, "%s closed: %s", a.ID, arbortest.Dump(r))
		assert.NotZero(t, a.ClosedPos, "%s's close has a position", a.ID)
		assert.Zero(t, a.FailedTurns, "%s: a terminate crashes no turn", a.ID)
	}
	for _, e := range r.Entries {
		assert.NotEqual(t, domain.LedgerEventTurnCrashed, e.Kind, "no turn crashed: %s", arbortest.Dump(r))
	}
	kinds := map[int64]string{}
	for _, e := range r.Entries {
		if e.Entry == "message" {
			kinds[e.Seq] = e.Kind
		}
	}
	for _, st := range r.Steps {
		for _, seq := range st.Processed {
			if kinds[seq] == string(domain.KindTerminate) {
				assert.Equal(t, 1, st.Step, "%s consumed its terminate in step %d of epoch %d: merged into a running turn\n%s", st.AgentID, st.Step, st.Epoch, arbortest.Dump(r))
			}
		}
	}
	for agent, bye := range byes {
		got := 0 // a child's reply goes to its parent as a report
		for _, e := range r.Entries {
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			if e.Entry == "outbox" && e.FromAgent == agent && p.Text == bye {
				got++
			}
		}
		assert.Equal(t, 1, got, "%s's terminate handling ran once: %s", agent, arbortest.Dump(r))
	}
	return r
}

// The front agent's loop is between its tool call and its answer when the
// session is terminated; the desk is idle. The front answers, then
// closes; the desk closes; the session closes.
func scnTerminateMidTurn(t *testing.T, boot booter) {
	x := &terminator{}
	n, app := terminateNode(t, boot, x, "front")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	x.arm(n, ops, sid)
	front := n.Say(sid, "front", "where is the key?", ops)

	r := closedOnce(t, n, sid, map[string]string{front: "bye from front"})
	assert.Contains(t, arbortest.Replies(r, front), "found it", "the running turn finished: %s", arbortest.Dump(r))
	desk := ""
	for _, a := range r.Agents {
		if a.ID != front {
			desk = a.ID
		}
	}
	require.NotEmpty(t, desk)
	assert.Equal(t, []string{"bye from desk"}, arbortest.Replies(r, desk), "the idle root closed on its own claim")
}

// The child's loop is between its steps when the session is terminated:
// the child answers, then closes, and so does its parent.
func scnTerminateMidTurnInAChild(t *testing.T, boot booter) {
	x := &terminator{}
	n, app := terminateNode(t, boot, x, "scout")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	x.arm(n, ops, sid)
	front := n.Say(sid, "front", "scout the north road", ops)

	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(childrenOf(r, front)) == 1 })
	scout := childrenOf(r, front)[0]
	r = closedOnce(t, n, sid, map[string]string{front: "bye from front", scout: "bye from scout"})
	var reported bool
	for _, e := range r.Entries {
		if e.FromAgent == scout && strings.Contains(string(e.Payload), "the road is clear") {
			reported = true
		}
	}
	assert.True(t, reported, "the child's running turn finished: %s", arbortest.Dump(r))
}

// A script actor's turn awaits a module method when the session is
// terminated: it finishes, then closes.
func scnTerminateMidTurnInAnActor(t *testing.T, boot booter) {
	x := &terminator{}
	n, app := terminateNode(t, boot, x, "desk")
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	x.arm(n, ops, sid)
	desk := n.Say(sid, "desk", "count", ops)

	r := closedOnce(t, n, sid, nil)
	replies := arbortest.Replies(r, desk)
	require.Len(t, replies, 2, "the running turn's reply, then the close's: %s", arbortest.Dump(r))
	assert.True(t, strings.HasPrefix(replies[0], "desk "), "the running turn finished: %v", replies)
	assert.Equal(t, "bye from desk", replies[1])
}

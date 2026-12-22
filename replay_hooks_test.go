package arbor_test

import (
	"encoding/json"
	"strings"
	"sync"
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

// A tool's after hook on the real node (docs/2026-10-21-design-eval.md §5.6): the
// handler is the unit an intercept stands in for, and after derives the
// actor's state from whatever answered, so a replay whose stub answers the
// tool keeps the stub's value in its state exactly as a live session keeps
// the handler's.

const hookedApp = `import { agent, bundle } from '@arbor/sdk';

const order = { type: 'object', properties: { id: { type: 'string' }, status: { enum: ['open', 'shipped'] } }, required: ['id', 'status'] };

const desk = agent('desk', { instructions: 'Help with orders.', state: { seen: [] } }).wake('chat').tool({
  name: 'lookup_order', description: 'Looks an order up by id.', params: { type: 'object', properties: { id: { type: 'string' } } }, output: order,
  handler: (args) => ({ id: String(args.id), status: 'open' }),
  after: (result, _args, ctx) => {
    const o = result as { id: string; status: string };
    const seen = (ctx.agent.state as { seen?: string[] }).seen ?? [];
    ctx.setState({ ...ctx.agent.state, seen: [...seen, o.id + ':' + o.status] });
    return result;
  },
});

export default bundle({ app: 'hooked', roots: [desk], session: { exposed: [desk] } });
`

func TestAfterDerivesAReplaysStateFromTheStubAsFromTheHandler(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, "lookup_order") {
			return scripted.Calls(scripted.Call{Name: "lookup_order", Args: `{"id":"o-7"}`})
		}
		return scripted.Text("Looked.")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(hookedApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}

	seenIn := func(sid, desk string) []string {
		t.Helper()
		reply := n.Say(sid, "desk", "where is o-7?", svc)
		r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, reply)) > 0 })
		require.Equal(t, []string{"Looked."}, arbortest.Replies(r, reply), arbortest.Dump(r))
		a, err := n.App.Stores.Coord.GetAgent(n.Ctx, desk)
		require.NoError(t, err)
		var state struct {
			Seen []string `json:"seen"`
		}
		require.NoError(t, json.Unmarshal(a.State, &state))
		return state.Seen
	}

	live, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.NoError(t, err)
	assert.Equal(t, []string{"o-7:open"}, seenIn(live.Session.ID, live.Roots["desk"]), "the handler's result, through after")

	replay, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay,
		Intercepts: []domain.Intercept{{Cutpoint: "tool:lookup_order", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"id":"o-7","status":"shipped"}`)}}}})
	require.NoError(t, err)
	assert.Equal(t, []string{"o-7:shipped"}, seenIn(replay.Session.ID, replay.Roots["desk"]), "the stub's value, through the same after")

	// a stub that breaks the output schema never reaches after
	bad, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay,
		Intercepts: []domain.Intercept{{Cutpoint: "tool:lookup_order", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"id":"o-7","status":"lost"}`)}}}})
	require.NoError(t, err)
	assert.Empty(t, seenIn(bad.Session.ID, bad.Roots["desk"]), "tool.invalid_output: no state from a result that breaks the schema")
}

// A replay onto an overlaid prompt (docs/2026-10-21-design-eval.md §2's first gap,
// §5.3 recorded's tolerate): without tolerate the changed instructions
// differ at call one and every turn is live; tolerating the instructions
// through the first turn answers that turn from the record and goes live
// at the first call past it, which runs the overlaid prompt.

const overlaidApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const table = agent('table', { instructions: fromPrompt('style') }).wake('chat');

export default bundle({ app: 'overlaid', roots: [table], session: { exposed: [table] } });
`

func TestAReplayOntoAnOverlaidPromptToleratesItThroughThePoint(t *testing.T) {
	var mu sync.Mutex
	var asked []model.Request
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		mu.Lock()
		asked = append(asked, req)
		mu.Unlock()
		last := ""
		for _, it := range req.Items {
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
				last = it.Text()
			}
		}
		return scripted.Text("noted: " + last)
	}))
	requests := func() []model.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]model.Request(nil), asked...)
	}
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(overlaidApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	ops := arbortest.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee,
		Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead}}}

	origin := n.Open(app, nil)
	sid := origin.Session.ID
	table := origin.Roots["table"]
	n.Say(sid, "table", "the first?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == 1 })
	n.Say(sid, "table", "and the second?", svc)
	n.WaitAtRest(sid)
	require.Len(t, requests(), 2)
	var through int64
	for _, e := range n.Ledger(sid).Entries {
		if e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == table && len(domain.CallsOf(e.Step.Entries)) > 0 {
			through = e.Pos // the step that journals the first turn's model call
			break
		}
	}
	require.NotZero(t, through)

	overlay := domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`)}
	replay := func(rows []domain.Intercept) (string, usecase.FeedReplayResult) {
		t.Helper()
		fork, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Stores.Coord, sid, "", n.App.ForkSession.Do,
			usecase.ForkSessionCmd{Replay: true, Intercepts: rows, Overlay: overlay})
		require.NoError(t, err)
		fid := fork.Session.ID
		var last usecase.FeedReplayResult
		for i := 0; i < 10; i++ {
			n.WaitAtRest(fid)
			last, err = arbortest.Call0(ops.Context(n.Ctx), n.App.Stores.Coord, fid, n.App.FeedReplay.Do)
			require.NoError(t, err)
			if last.Done {
				break
			}
			n.Kick()
		}
		require.True(t, last.Done, "the replay fed every input and came to rest: %+v", last)
		return fid, last
	}

	before := len(requests())
	_, last := replay([]domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded}})
	require.NotNil(t, last.Branch, "untolerated: the overlaid prompt differs at call one")
	assert.Contains(t, last.Branch.Diff, domain.ReplayPartInstructions)
	assert.Len(t, requests(), before+2, "both turns live")

	before = len(requests())
	fid, last := replay([]domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded, Tolerate: []string{domain.ReplayPartInstructions}, Through: through}})
	require.NotNil(t, last.Branch, "the second turn is past the point: it branches")
	got := requests()
	require.Len(t, got, before+1, "the first turn from the record, the second live")
	assert.Contains(t, got[before].Instructions, "Be terse.", "the live call runs the overlay")
	assert.NotContains(t, got[before].Instructions, "Be warm.")
	var forkTable string
	fl := n.Ledger(fid)
	for _, a := range fl.Agents {
		if a.Template() == "table" {
			forkTable = a.ID
		}
	}
	replies := arbortest.Replies(fl, forkTable)
	require.Len(t, replies, 2)
	assert.Equal(t, "noted: the first?", replies[0], "the record's answer")
	assert.True(t, strings.HasPrefix(replies[1], "noted: and the second?"), "the model's, live")
}

package scenarios_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A replay over a session whose agent held calls of two kinds (a client
// tool's, an approval's), each answered (docs/tasks.md, the P2 defect found
// building the withdrawal): the quality probe's replay feeds the origin's
// answers to the fork's own held calls and ends as the origin did. The
// client tool's call is answered from the fork's record (a fork's default
// for a tool, intercept recorded), so the fork never holds it: the origin's
// answer to it was spent by the record and is not an answer to feed to any
// other call; the approval's goes to the fork's approval.

// mixedHeldApp's desk has a client tool (pick_slot, the customer answers)
// and a tool that needs approval (refund).
const mixedHeldApp = `import { agent, bundle, clientTool } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You help.' })
  .wake('chat')
  .tool(clientTool({ name: 'pick_slot', description: 'Ask the customer for a slot.', params: { type: 'object' } }))
  .tool({ name: 'refund', description: 'Refunds an order.', params: { type: 'object' }, needsApproval: true, handler: () => ({ refunded: true }) });

export default bundle({ app: 'mixedheld', roots: [desk], session: { exposed: [desk] } });
`

// mixedHeldModel is desk's model: the calls of each response in turn (a
// response's tools called together), then its answer. Each call's
// arguments are its number, so no two calls are the same call (a fork
// answers a call it made before, by name and arguments, from its own
// journal: docs/tasks.md).
func mixedHeldModel(responses ...[]string) func(model.Request) scripted.Reply {
	return func(req model.Request) scripted.Reply {
		asked := 0
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall {
				asked++
			}
		}
		n := 0
		for _, r := range responses {
			if asked < len(r) {
				var calls []scripted.Call
				for i, name := range r {
					calls = append(calls, scripted.Call{Name: name, Args: map[string]any{"n": n + i}})
				}
				return scripted.Calls(calls...)
			}
			asked -= len(r)
			n += len(r)
		}
		return scripted.Text("slot booked and refunded")
	}
}

// answerHeld answers the waiting call of tool in session sid as the
// service: an approval approved, a client tool's call with a slot.
func answerHeld(t *testing.T, n *arbortest.Node, sid, agent, tool string) {
	t.Helper()
	var call domain.HeldCall
	n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool {
		calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
		require.NoError(t, err)
		for _, c := range calls {
			if c.Call.Tool == tool {
				call = c.Call
				return true
			}
		}
		return false
	})
	body := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": call.CallID}
	if call.Reason == domain.HoldApproval {
		body["approved"] = true
	} else {
		body["result"] = map[string]any{"slot": "tuesday"}
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: agent, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
}

// mixedHeldStory runs the origin (desk's responses, the waiting calls
// answered in the order answers names their tools; "" lets the clock run
// two hours, past a held call's timeout), then the probe's replay under
// intercepts, and answers the replay.
func mixedHeldStory(t *testing.T, boot booter, responses [][]string, answers []string, intercepts []any) map[string]any {
	t.Helper()
	n := boot(t, arbortest.WithResponder(mixedHeldModel(responses...)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(mixedHeldApp)}})
	everyoneUses(n, app)
	sid := n.Open(app, nil).Session.ID
	desk := n.Say(sid, "desk", "book me a slot and refund my order", arbortest.ServiceCaller)
	for _, tool := range answers {
		if tool == "" {
			n.WaitQuiet(sid)
			n.Clock.Advance(2 * time.Hour)
			continue
		}
		answerHeld(t, n, sid, desk, tool)
	}
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	result := probeWith(t, n, app, "desk", "slot booked and refunded", 0, sid, intercepts)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay reached desk's answer: %v", result)
	return result
}

// rows is a probe's intercepts: the model's mode, and the cutpoints live
// named live.
func rows(model string, live ...string) []any {
	out := []any{map[string]any{"cutpoint": "model", "mode": model}}
	for _, c := range live {
		out = append(out, map[string]any{"cutpoint": c, "mode": "live"})
	}
	return out
}

// A client tool's call, then an approval: the defect's own story. The
// fork's client call, which its record does not hold (the model is live:
// nothing past the fork point is served), is held, not refused.
func scnReplayAClientCallThenAnApproval(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot"}, {"refund"}}, []string{"pick_slot", "refund"}, rows("live", "tool:refund"))
}

// An approval, then a client tool's call.
func scnReplayAnApprovalThenAClientCall(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"refund"}, {"pick_slot"}}, []string{"refund", "pick_slot"}, rows("live", "tool:refund"))
}

// Both asked in one response and held together, answered in the opposite
// order from how they were asked.
func scnReplayAClientCallAndAnApprovalHeldTogether(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot", "refund"}}, []string{"refund", "pick_slot"}, rows("live", "tool:refund"))
}

// Three holds of two kinds: a client call, an approval, a client call.
func scnReplayThreeHeldCallsOfTwoKinds(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot"}, {"refund"}, {"pick_slot"}}, []string{"pick_slot", "refund", "pick_slot"}, rows("live", "tool:refund"))
}

// The client tool live too: the fork holds both calls, and each origin
// answer goes to the fork's call at its place.
func scnReplayAClientCallLiveThenAnApproval(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot"}, {"refund"}}, []string{"pick_slot", "refund"}, rows("live", "tool:refund", "tool:pick_slot"))
}

// The model recorded: the fork's client call is answered from what the
// origin recorded past the fork point, never held, so the origin's answer
// to it was spent by the record and is fed to no call; the approval's
// answer goes to the fork's approval.
func scnReplayAClientCallTheRecordAnswersThenAnApproval(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot"}, {"refund"}}, []string{"pick_slot", "refund"}, rows("recorded", "tool:refund"))
}

// A client call the origin's client never answered (it timed out), then an
// approval answered: the fork's client call times out on its clock, and
// the approval's answer goes to the fork's approval, the second call held.
func scnReplayAClientCallTimedOutThenAnApproval(t *testing.T, boot booter) {
	mixedHeldStory(t, boot, [][]string{{"pick_slot"}, {"refund"}}, []string{"", "refund"}, rows("live", "tool:refund"))
}

// A workspace's calls (the fixer's ws_ tools, each held for the workspace
// actor's answer) and an approval (the push waits for a person) in one
// origin, seed 22's first conversation: the probe's replay re-runs the
// workspace in the fork, whose own workspace answers its calls (the
// origin's workspace's answers are the origin's own, never fed); the
// approval's answer is fed to the fork's push, and the fork pushes too.
// A fork answers the ws_ tools from the origin's record by default (their
// effects are outside the session) and refuses ws_push live (destructive):
// this probe means to re-run the workspace, so its table puts every tool
// live and names ws_push.
// The candidate asks its workspace one thing more than the origin did (a
// ws_status before the push), and the approval still reaches the push.
func scnReplayWorkspaceCallsAndAnApproval(t *testing.T, boot booter) {
	remote := seedCodingRemote(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var candidate atomic.Bool
	responder := func(req model.Request) scripted.Reply {
		if candidate.Load() && scripted.CalledSinceUser(req, "ws_commit") && !scripted.CalledSinceUser(req, "ws_status") {
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return seedCodingModel(req)
	}
	n := boot(t, arbortest.WithResponder(responder),
		arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }))
	app := n.PublishDir("../../examples/seed/22-coding")
	settings, err := arbor.ReadSettingsFile("../../examples/seed/22-coding/settings.yaml")
	require.NoError(t, err)
	c, err := codingmod.ConfigOf(&settings, "")
	require.NoError(t, err)
	settings.App = app
	c.Repos["app"] = codingmod.Repo{URL: remote, Push: codingmod.PushBranch}
	c.Sandbox, c.Browser = codingmod.SandboxNone, "off"
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	settings = settings.WithSection(codingmod.Name, raw)
	settings.Budget = nil // the seed's ten cents: the fork spends the origin's again, and more
	n.PutSettings(settings)

	cust := n.Identity("cust", domain.AudienceCustomer)
	sid := n.OpenAs(cust, app, nil).Session.ID
	root := n.Say(sid, "fixer", "TestAdd fails: Add(2, 3) gives -1", cust)
	var push domain.HeldCall
	n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool {
		calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
		require.NoError(t, err)
		for _, c := range calls {
			if c.Call.Tool == "ws_push" && c.Call.Reason == domain.HoldApproval {
				push = c.Call
				return true
			}
		}
		return false
	})
	posted := arbortest.HTTPPost(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+root+"/calls/"+push.CallID, `{"approved":true}`, cust.Token)
	require.Equal(t, http.StatusAccepted, posted.Code, posted.Body)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	branches := seedCodingGit(t, remote, "branch", "--list", "arbor/*")
	require.Len(t, strings.Fields(branches), 1, branches)

	candidate.Store(true)
	result := probeWith(t, n, app, "fixer", "pushed", 0, sid, rows("live", "tool", "tool:ws_push"))
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay reached the fixer's answer: %v", result)
	assert.Len(t, strings.Fields(seedCodingGit(t, remote, "branch", "--list", "arbor/*")), 2, "the fork pushed a branch of its own")
}

package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The wakes the loop sets for itself are withdrawn once they can only arrive
// stale (Step.Withdraw): a held call's timeout when its answer is taken, an
// approval's when it is answered, a join's deadline when the join is met.
// Each wake's row stays in the ledger and a withdrawn row follows the step
// that took it back; nothing of the agent's is left in its inbox at the
// wake's time, so no step is taken there. A wake that is not withdrawn
// still fires: the call times out, the approval lapses, the join gives up.

const withdrawApp = `import { actor, agent, bundle, clientTool } from '@arbor/sdk';

const silent = actor('silent', { receive() {} });
const reporter = agent('reporter', { instructions: 'REPORTER: you report one line.' });

const desk = agent('desk', { instructions: 'DESK: you help.' }).wake('chat').subagents(reporter, silent)
  .tool(clientTool({ name: 'pick_slot', description: 'Ask the customer for a slot.', params: { type: 'object' }, timeout: '10m' }))
  .tool({ name: 'refund', description: 'Refunds an order.', params: { type: 'object' }, needsApproval: true, handler: () => ({ refunded: true }) });

export default bundle({ app: 'withdraw', roots: [desk], session: { exposed: [desk] } });
`

// withdrawResponder is desk's model and the reporter's: desk calls the tool
// the user's message names (pick_slot, refund, or a spawn and a join of the
// reporter or of the silent actor), then says what the call's result was;
// the reporter reports.
func withdrawResponder(req model.Request) scripted.Reply {
	if strings.HasPrefix(req.Instructions, "REPORTER") {
		return scripted.Text("report: done")
	}
	user := scripted.LastUserText(req)
	for _, tool := range []string{"pick_slot", "refund"} {
		if strings.Contains(user, tool) {
			if scripted.CalledSinceUser(req, tool) {
				return scripted.Text("result: " + scripted.LastOutput(req))
			}
			return scripted.Calls(scripted.Call{Name: tool, Args: map[string]any{}})
		}
	}
	asked, joined := "", false // every user text of the request, and whether it joined: the turn after a join reads a report or its deadline
	for _, it := range req.Items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
			asked += it.Text() + "\n"
		}
		joined = joined || (it.Kind() == domain.ItemFunctionCall && it.Name == "join")
	}
	for _, tmpl := range []string{"reporter", "silent"} {
		if strings.Contains(asked, "join "+tmpl) {
			if joined {
				return scripted.Text("result: joined")
			}
			// the spawn and its join in one response: a report that lands
			// between two calls would meet the join before it was made, and
			// no deadline would be set
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": tmpl, "name": "kid", "task": "go"}},
				scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"kid"}, "timeout_seconds": 600}})
		}
	}
	if strings.Contains(user, "ping") {
		return scripted.Text("pong")
	}
	return scripted.Text("result: " + scripted.LastOutput(req))
}

// The reporter answers in one model call, so a report can reach desk between
// two of desk's. The responder joins in the response that spawns; it once
// spawned first and read the report, the newest user message, as a reason
// to spawn again.
func TestWithdrawResponderJoinsInTheResponseThatSpawns(t *testing.T) {
	reply := withdrawResponder(model.Request{Instructions: "DESK: you help.", Items: []domain.Item{domain.UserText("join reporter")}})
	require.Len(t, reply.Calls, 2, "%+v", reply)
	assert.Equal(t, "spawn", reply.Calls[0].Name)
	assert.Equal(t, "join", reply.Calls[1].Name)
}

type withdrawFixture struct {
	n    *arbortest.Node
	sid  string
	desk string
}

func newWithdrawFixture(t *testing.T, opts ...arbortest.Option) withdrawFixture {
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(withdrawResponder)}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(withdrawApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ses := n.Open(app, nil)
	return withdrawFixture{n: n, sid: ses.Session.ID, desk: ses.Roots["desk"]}
}

// say posts text to desk and waits for its replies to number want.
func (f withdrawFixture) say(t *testing.T, text string, want int) usecase.ReadLedgerResult {
	t.Helper()
	f.n.Say(f.sid, "desk", text, arbortest.ServiceCaller)
	return f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) >= want })
}

// answer answers desk's one waiting call with payload's fields.
func (f withdrawFixture) answer(t *testing.T, fields map[string]any) {
	t.Helper()
	n := f.n
	n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, f.sid, n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	body := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": calls[0].Call.CallID}
	for k, v := range fields {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, f.sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: f.desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
}

// wakes is desk's wakes to itself in the ledger, by seq, and the seqs of
// those withdrawn.
func (f withdrawFixture) wakes(t *testing.T) (set []int64, withdrawn map[int64]bool) {
	t.Helper()
	r := f.n.WaitQuiet(f.sid)
	withdrawn = map[int64]bool{}
	for _, e := range r.Entries {
		switch {
		case e.Entry == "message" && e.Kind == string(domain.KindWake) && e.FromAgent == f.desk && e.ToAgent == f.desk:
			set = append(set, e.Seq)
		case e.Entry == domain.EntryWithdrawn:
			assert.Equal(t, f.desk, e.FromAgent)
			withdrawn[e.Seq] = true
		}
	}
	return set, withdrawn
}

// nothingDue says desk's inbox holds nothing at at: no wake comes due, so
// no step is taken then.
func (f withdrawFixture) nothingDue(t *testing.T, at time.Time) {
	t.Helper()
	due, err := f.n.App.Stores.Coord.PeekDue(f.n.Ctx, f.desk, at)
	require.NoError(t, err)
	assert.Empty(t, due, "nothing of desk's is left to come due")
}

func TestAnAnsweredClientCallTakesNoStepAtItsTimeout(t *testing.T) {
	f := newWithdrawFixture(t)
	f.n.Say(f.sid, "desk", "pick_slot please", arbortest.ServiceCaller)
	f.answer(t, map[string]any{"kind": "result", "result": map[string]any{"slot": "fri"}})
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	assert.Contains(t, arbortest.Replies(r, f.desk)[0], "fri")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1, "the call's timeout wake was set")
	assert.True(t, withdrawn[set[0]], "and withdrawn with the answer")
	f.nothingDue(t, f.n.Clock.Now().Add(time.Hour))
}

func TestAnUnansweredClientCallStillTimesOut(t *testing.T) {
	f := newWithdrawFixture(t)
	f.n.Say(f.sid, "desk", "pick_slot please", arbortest.ServiceCaller)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	f.n.Clock.Advance(11 * time.Minute)
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	assert.Contains(t, arbortest.Replies(r, f.desk)[0], "timed out")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1)
	assert.False(t, withdrawn[set[0]], "the timeout fired: consumed, not withdrawn")
}

func TestAnAnsweredApprovalTakesNoStepAtItsTimeout(t *testing.T) {
	f := newWithdrawFixture(t)
	f.n.Say(f.sid, "desk", "refund please", arbortest.ServiceCaller)
	f.answer(t, map[string]any{"approved": true})
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	assert.Contains(t, arbortest.Replies(r, f.desk)[0], "refunded")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1)
	assert.True(t, withdrawn[set[0]], "the approval's timeout is withdrawn with the answer")
	f.nothingDue(t, f.n.Clock.Now().Add(2*domain.DefaultApprovalTimeout))
}

func TestAnUnansweredApprovalStillLapses(t *testing.T) {
	f := newWithdrawFixture(t)
	f.n.Say(f.sid, "desk", "refund please", arbortest.ServiceCaller)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, f.desk, domain.OutboxCallWaiting)
	})
	f.n.Clock.Advance(domain.DefaultApprovalTimeout + time.Minute)
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	assert.NotContains(t, arbortest.Replies(r, f.desk)[0], "refunded", "the lapsed approval is a denial")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1)
	assert.False(t, withdrawn[set[0]])
}

func TestAMetJoinTakesNoStepAtItsDeadline(t *testing.T) {
	f := newWithdrawFixture(t)
	r := f.say(t, "join reporter", 1)
	assert.Contains(t, arbortest.Replies(r, f.desk)[0], "joined")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1, "the join's deadline wake was set")
	assert.True(t, withdrawn[set[0]], "and withdrawn when the report met the join")
	f.nothingDue(t, f.n.Clock.Now().Add(time.Hour))
}

func TestAnUnmetJoinStillTimesOut(t *testing.T) {
	f := newWithdrawFixture(t)
	f.n.Say(f.sid, "desk", "join silent", arbortest.ServiceCaller)
	f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindWake) && e.FromAgent == f.desk {
				return true
			}
		}
		return false
	})
	f.n.WaitQuiet(f.sid)
	f.n.Clock.Advance(11 * time.Minute)
	r := f.n.WaitLedger(f.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, f.desk)) == 1 })
	assert.Contains(t, arbortest.Replies(r, f.desk)[0], "joined", "the join gave up at its deadline and desk answered")
	set, withdrawn := f.wakes(t)
	require.Len(t, set, 1)
	assert.False(t, withdrawn[set[0]], "the deadline fired: consumed, not withdrawn")
}

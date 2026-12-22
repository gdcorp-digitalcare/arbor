package scenarios_test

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
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A replay over a session whose agent made held calls that were answered,
// then took a real timer (a join's deadline on a scout that never reports):
// the answered calls' timeouts were withdrawn with their answers
// (Step.Withdraw), in the origin and in the replay alike, so the replay's
// clock advances to the join's deadline alone and fires it alone (timers:
// 1), never a timeout of a call already answered.

// heldThenTimerApp's lead asks twice for approval of a refund (each an
// hour to answer), then spawns a scout that never reports and joins it for
// half an hour. (Held calls of two kinds, a client tool's then an
// approval, do not replay today: the replay finds no call at the second's
// place, on the base as well; one kind, twice, does.)
const heldThenTimerApp = `import { actor, agent, bundle } from '@arbor/sdk';

const scout = actor('scout', { receive() {} });
const lead = agent('lead', { instructions: 'You lead.' })
  .wake('chat')
  .subagents({ template: scout, when: 'a road to scout' })
  .tool({ name: 'refund', description: 'Refunds an order.', params: { type: 'object' }, needsApproval: true, handler: () => ({ refunded: true }) });

export default bundle({ app: 'heldthentimer', roots: [lead], session: { exposed: [lead] } });
`

// heldThenTimerModel is lead's model: two refunds, the spawn and the join,
// one after the other, then its answer.
func heldThenTimerModel(req model.Request) scripted.Reply {
	switch {
	case scnCalls(req, "refund") < 2:
		return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{}})
	case scnCalls(req, "spawn") == 0:
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}})
	case scnCalls(req, "join") == 0:
		return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"north"}, "timeout_seconds": 1800}})
	}
	return scripted.Text("the scout is late")
}

func scnReplayFiresTheRealTimerAlone(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(heldThenTimerModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldThenTimerApp)}})
	everyoneUses(n, app)
	sid := n.Open(app, nil).Session.ID
	lead := n.Say(sid, "lead", "refund my last two orders and scout the north road", arbortest.ServiceCaller)
	answered := map[string]bool{}
	answer := func(fields map[string]any) {
		t.Helper()
		var call string
		n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
			calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
			require.NoError(t, err)
			for _, c := range calls {
				if !answered[c.Call.CallID] {
					call = c.Call.CallID
					return true
				}
			}
			return false
		})
		answered[call] = true
		body := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": call}
		for k, v := range fields {
			body[k] = v
		}
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
			usecase.PostMessageCmd{AgentID: lead, Kind: domain.KindClientEvent, Payload: raw})
		require.NoError(t, err)
	}
	answer(map[string]any{"approved": true})
	answer(map[string]any{"approved": true})
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindWake) && e.ToAgent == lead && strings.Contains(string(e.Payload), "join-timeout") {
				return true
			}
		}
		return false
	})
	r = n.WaitQuiet(sid)
	withdrawn := 0
	for _, e := range r.Entries {
		if e.Entry == domain.EntryWithdrawn {
			withdrawn++
		}
	}
	require.Equal(t, 2, withdrawn, "the origin withdrew both answered calls' timeouts")
	n.Clock.Advance(2 * time.Hour)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, lead)) == 1 })

	result := probeTimers(t, n, app, "lead", "the scout is late", 0, sid, "tool:refund")
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, result["timers"], "the join's deadline fired alone, no answered call's timeout: %v", result)
	assert.Equal(t, float64((30 * time.Minute).Milliseconds()), result["advanced_ms"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay reached the scout's lateness: %v", result)
}

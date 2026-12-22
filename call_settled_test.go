package arbor_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A held call's close on the outbox (docs/2026-10-04-design-access.md §5 4b): the
// call_waiting signal a client got has its counterpart, call_settled
// {call_id, tool, reason, agent_id, settled}, when the call is answered,
// so a participant learns it is settled from a fact, on the outbox read
// and on the root's tail alike, never from the answer posted.
func TestAHeldCallsSettlementIsAnOutboxFact(t *testing.T) {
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
	n.WaitQuiet(sid)

	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	callID := calls[0].Call.CallID
	raw, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": callID, "approved": true})
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	n.WaitQuiet(sid)

	var settled []map[string]any
	for _, e := range n.Outbox(sid, arbortest.ServiceCaller) {
		if e.Entry == domain.OutsideEmitted && e.Kind == domain.OutboxCallSettled {
			var p map[string]any
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			settled = append(settled, p)
		}
	}
	require.Len(t, settled, 1, "one settlement for the one call")
	assert.Equal(t, map[string]any{"call_id": callID, "tool": "refund", "reason": string(domain.HoldApproval), "agent_id": desk, "settled": "approved", "by": "arbortest"}, settled[0])

	tailed := 0
	for _, f := range n.Tail(sid, "desk", arbortest.ServiceCaller) {
		if f.Event == domain.OutboxCallSettled {
			tailed++
		}
	}
	assert.Equal(t, 1, tailed, "the root's tail carries it")
}

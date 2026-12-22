package arbor_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The outbound webhook (the target the app's operator configured on its
// ingress, the app's own service) carries who answered a held call: its
// call_settled is the outbox entry as committed, by and all
// (docs/model.md §"Held calls").
func TestTheOutboundWebhookCarriesWhoAnswered(t *testing.T) {
	recv := newReceiver(t)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback), arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "pick_slot") {
			return scripted.Text("booked")
		}
		return scripted.Calls(scripted.Call{Name: "pick_slot", Args: map[string]any{}})
	}))
	t.Setenv("TEST_OUTBOUND_HOOK_KEY", hookKey)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(`import { agent, bundle, clientTool } from '@arbor/sdk';
const front = agent('front', { instructions: 'You book.' }).wake('chat')
  .tool(clientTool({ name: 'pick_slot', description: 'Ask for a slot.', params: { type: 'object' } }));
export default bundle({ app: 'deskby', roots: [front], session: { exposed: [front] } });
`)}})
	auds := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(auds)}})
	n.PutIngress(app, catalog.Ingress{Name: "sms", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest},
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: recv.srv.URL + "/hook", Credential: "${TEST_OUTBOUND_HOOK_KEY}", Types: []string{domain.OutboxCallSettled}}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	sid := n.OpenThrough(svc, app, "sms", "front", nil).Session.ID
	front := n.Say(sid, "front", "book me", svc)

	var callID string
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		h, ok := domain.HeldOf(arbortest.AgentOf(t, r, front).State)
		if ok {
			callID = h.Calls[0].CallID
		}
		return ok && arbortest.Quiet(r)
	})
	payload, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": callID, "result": map[string]string{"slot": "tuesday"}})
	require.NoError(t, err)
	_, err = arbortest.CallAs(svc.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: payload})
	require.NoError(t, err)
	n.Kick()

	got := recv.wait(t, 1)
	b := bodyOf(t, got[0])
	assert.Equal(t, domain.OutboxCallSettled, b.Entry.Kind)
	var settled map[string]any
	require.NoError(t, json.Unmarshal(b.Entry.Payload, &settled))
	assert.Equal(t, arbortest.Service.Subject, settled["by"], "the webhook is told who answered: %s", b.Entry.Payload)
}

package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/usecase"
)

// A quality replay over a recorded session that used a held call
// (usecase.FeedReplay): the origin asked for approval and an operator
// approved; the replay, forked before the ask, holds its own call under its
// own id, and the replay answers that call with the origin's answer, so
// the replay goes on to the reply the origin gave and its eval grades the
// same conversation.
const heldReplayApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You refund things.' }).wake('chat').tool({
  name: 'refund',
  description: 'Refunds an order.',
  params: { type: 'object' },
  needsApproval: true,
  handler: () => ({ refunded: true }),
});

export default bundle({ app: 'heldreplay', roots: [desk], session: { exposed: [desk] } });
`

func TestAQualityCellReplaysAHeldCallsAnswer(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "refund") {
			return scripted.Text("refunded: " + scripted.Last(req).OutputText())
		}
		return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{}})
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldReplayApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.Open(app, nil).Session.ID
	desk := n.Say(sid, "desk", "refund my order", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	calls, err := arbortest.Call0(arbortest.ServiceCaller.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	raw, err := json.Marshal(map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": calls[0].Call.CallID, "approved": true})
	require.NoError(t, err)
	_, err = arbortest.CallAs(arbortest.ServiceCaller.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: desk, Kind: domain.KindClientEvent, Payload: raw})
	require.NoError(t, err)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	n.WaitQuiet(sid)
	var at int64
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			at = e.Pos
		}
	}
	require.NotZero(t, at)

	// the probe: a replay forked from the live session at the position,
	// its recorded feed the origin's later inputs (the answer among them),
	// graded by the app's eval of desk's reply (its window widened to the
	// close: the reply is the turn after the answer)
	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/refunded", ops.Token, map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "desk"}}, "window": map[string]any{"extend": "close"}},
		"checks":  []any{map[string]any{"slot": "sent", "kind": "reply", "match": "refunded"}}})
	require.Equal(t, http.StatusOK, code, "%v", e)
	code, probe := qualityCall(t, n, app, http.MethodPost, "/probes", ops.Token, map[string]any{"session": sid, "at": at,
		"until":      map[string]any{"kind": "reply"},
		"intercepts": []any{map[string]any{"cutpoint": "model", "mode": "live"}, map[string]any{"cutpoint": "tool:refund", "mode": "live"}}})
	require.Equal(t, http.StatusOK, code, "%v", probe)
	result := probe["replay"].(map[string]any)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	grade := result["grades"].([]any)[0].(map[string]any)
	assert.Equal(t, 1.0, grade["value"], "the replay reached the origin's reply: %v", result)
	assert.Equal(t, string(check.Pass), grade["checks"].([]any)[0].(map[string]any)["status"])
}

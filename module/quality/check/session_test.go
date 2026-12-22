package check_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/usecase"
)

// supportApp's front looks the order up and apologises; the tool's after
// hook keeps the order it looked up in the agent's state.
const supportApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Help with orders.', state: { escalated: false } })
  .wake('chat')
  .tool({
    name: 'lookup_order',
    description: 'Look an order up',
    params: { type: 'object', properties: { order_id: { type: 'string' } }, required: ['order_id'] },
    handler: (args) => ({ status: 'shipped', order_id: String(args.order_id) }),
    after: (result, args, ctx) => { ctx.setState({ escalated: true, order: String(args.order_id) }); return result; },
  });

export default bundle({ app: 'support', roots: [front], session: { exposed: [front] } });
`

// the model calls lookup_order with the order the user named, then
// apologises about it
func supportModel(req model.Request) scripted.Reply {
	if scripted.CalledSinceUser(req, "lookup_order") {
		return scripted.Text("We apologise: order shipped")
	}
	order := strings.TrimPrefix(scripted.LastUserText(req), "where is ")
	return scripted.Calls(scripted.Call{Name: "lookup_order", Args: map[string]any{"order_id": order}})
}

// a session of the support app that asked about order, read whole for its
// checks from the point (0: every step)
func supportSide(t *testing.T, n *arbortest.Node, app, order string) (check.Side, domain.SessionSnapshot) {
	t.Helper()
	sid := n.Open(app, nil).Session.ID
	front := n.Say(sid, "front", "where is "+order, arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	n.WaitQuiet(sid)
	snap, err := domain.SessionSnapshotOf(n.Ctx, n.App.Stores.Coord, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true, Outside: true})
	require.NoError(t, err)
	return check.SideOf(snap, 0), snap
}

// A real session read through SideOf: a check of every slot, a not, an na,
// a regex, and a baseline's state hash equal (the same order asked) and
// unequal (another order).
func TestChecksReadARealSession(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(supportModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(supportApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}}})
	replay, snap := supportSide(t, n, app, "A-1")
	same, _ := supportSide(t, n, app, "A-1")
	other, _ := supportSide(t, n, app, "B-2")
	require.NotEmpty(t, replay.Steps)
	assert.Equal(t, "/front:front:", replay.Entry)

	checks, err := check.ParseList(json.RawMessage(`[
		{"slot":"consumed","kind":"user_msg","from":"client","name":"asked"},
		{"slot":"recorded","call":"lookup_order","args":{"order_id":"A-1"}},
		{"slot":"recorded","text":"/apologi[sz]e/"},
		{"slot":"recorded","call":"refund","not":true},
		{"slot":"sent","kind":"reply","to":"all","match":"order shipped"},
		{"slot":"state","path":"$.order","equals":"A-1"},
		{"slot":"state","path":"$.escalated","equals":true},
		{"slot":"state","hash":"baseline"},
		{"slot":"meter","counter":"steps","max":10},
		{"slot":"meter","counter":"calls","max":0},
		{"slot":"sent","kind":"reply","actor":"/back:back:"}
	]`))
	require.NoError(t, err)
	got := check.Evaluate(checks, replay, &same)
	status := map[string]check.Status{}
	for _, v := range got {
		status[v.Name] = v.Status
		if v.Status != check.NA && v.Slot != check.SlotMeter {
			assert.Positive(t, v.Step, v.Name)
			assert.Positive(t, v.Pos, v.Name)
		}
	}
	assert.Equal(t, map[string]check.Status{
		"asked":                                    check.Pass,
		"recorded lookup_order":                    check.Pass,
		"recorded text /apologi[sz]e/":             check.Pass,
		"not recorded refund":                      check.Pass,
		"sent reply to all matching order shipped": check.Pass,
		"state $.order":                            check.Pass,
		"state $.escalated":                        check.Pass,
		"state hash baseline":                      check.Pass,
		"meter steps <= 10":                        check.Pass,
		"meter calls <= 0":                         check.Fail,
		"sent reply of /back:back:":                check.NA,
	}, status, "%+v", got)
	assert.Equal(t, check.Summary{Pass: 9, Fail: 1, NA: 1}, check.Summarize(got))

	// another order: the state's hash is not the baseline's, and the call's
	// arguments are not A-1's
	hash := []check.Check{checks[1], checks[7]}
	v := check.Evaluate(hash, other, &replay)
	assert.Equal(t, check.Fail, v[0].Status, v[0].Reason)
	assert.Equal(t, check.Fail, v[1].Status, v[1].Reason)
	v = check.Evaluate(hash, replay, &other)
	assert.Equal(t, check.Fail, v[1].Status, "unequal either way")

	// past the point: nothing the session did is judged
	late := check.SideOf(snap, snap.Head)
	assert.Empty(t, late.Steps)
	assert.Equal(t, check.NA, check.Evaluate(checks[:1], late, nil)[0].Status)
}

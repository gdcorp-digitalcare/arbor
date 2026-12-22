package arbor_test

import (
	"bytes"
	"encoding/json"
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

// B6, docs/2026-10-23-design-overlay.md §4 and §3.1 ("tool.{name}.name changes what
// the model is shown and calls, and the loop maps the call back to the
// declared handler"): new tests (V0 had no mechanism to test). The
// brief's example name, search, is a platform tool's (reserved), so the
// tests rename lookup to find_order.

// toolNameNode is a node of the variants app on a model that calls
// whatever tool the first request offers under the name find_order (once
// per user message) and then answers "done", recording every request.
func toolNameNode(t *testing.T) (n *arbortest.Node, app string, asked func() []model.Request) {
	t.Helper()
	var mu sync.Mutex
	var reqs []model.Request
	n = arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		if scripted.Offers(req, "find_order") && !scripted.CalledSinceUser(req, "find_order") {
			return scripted.Calls(scripted.Call{Name: "find_order", Args: map[string]string{"order": "o-1"}})
		}
		return scripted.Text("done")
	}))
	app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	n.PutSettings(overlayBaseSettings(app))
	return n, app, func() []model.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]model.Request(nil), reqs...)
	}
}

// runsLookupAs says hi to the session's front, waits for its reply, and
// checks the model was offered lookup by name only, its call to name
// reached lookup's handler (its result, {"ok": true}, read back by the
// model), and the steps record the call under the declared name.
func runsLookupAs(t *testing.T, n *arbortest.Node, sid, name string, asked func() []model.Request) {
	t.Helper()
	before := len(asked())
	svc := arbortest.Caller{Identity: arbortest.Service}
	front := n.Say(sid, "front", "where is o-1?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	reqs := asked()[before:]
	require.GreaterOrEqual(t, len(reqs), 2, "a call, then the answer")
	assert.True(t, scripted.Offers(reqs[0], name), "offered as %s", name)
	assert.False(t, scripted.Offers(reqs[0], "lookup"), "never under its declared name")
	var result string
	for _, it := range reqs[1].Items {
		if it.Kind() == domain.ItemFunctionCall {
			assert.Equal(t, name, it.Name, "the model reads its own call back under the name it called")
		}
		if it.Kind() == domain.ItemFunctionCallResult {
			require.NoError(t, json.Unmarshal(it.Output, &result), "a result is the handler's JSON as a string")
			assert.Equal(t, name, it.Name)
		}
	}
	assert.JSONEq(t, `{"ok": true}`, result, "the call reached lookup's handler")

	a, err := n.App.Stores.Coord.GetAgent(n.Ctx, front)
	require.NoError(t, err)
	var recorded []byte
	for e := int64(1); e <= a.Epoch; e++ {
		steps, err := n.App.Stores.Coord.LoadSteps(n.Ctx, front, e)
		require.NoError(t, err)
		for _, st := range steps {
			recorded = append(recorded, st.Entries...)
		}
	}
	assert.True(t, bytes.Contains(recorded, []byte(`"name":"lookup"`)), "the ledger records the call under the declared name: %s", recorded)
	assert.False(t, bytes.Contains(recorded, []byte(`"`+name+`"`)), "and never the model-facing one")
}

// A revision whose configuration renames lookup (tool.lookup.name:
// find_order) shows it to the model as find_order, a call to find_order
// runs lookup's handler, and the ledger records the call as lookup's: the
// declared name is the tool's identity (guardrails, approvals, intercepts
// and a compare all read it), so a rename changes what the model reads,
// never what the record says.
func TestAToolsModelFacingNameReachesItsHandler(t *testing.T) {
	n, app, asked := toolNameNode(t)
	s := overlayBaseSettings(app)
	s.Tools = map[string]domain.ToolTuning{"lookup": {Name: "find_order"}}
	n.PutSettings(s)
	sess := n.Open(app, nil).Session
	assert.Equal(t, "find_order", domain.ParamsOf(sess).ToolDefs["lookup"].Name)
	runsLookupAs(t, n, sess.ID, "find_order", asked)
}

// The same key in a replay's overlay does the same: one resolution path.
func TestAToolsModelFacingNameInAnOverlayReachesItsHandler(t *testing.T) {
	n, app, asked := toolNameNode(t)
	replay := openReplayAt(t, n, app, arbortest.LatestOf(t, n, app), domain.Overlay{"tool.lookup.name": json.RawMessage(`"find_order"`)})
	runsLookupAs(t, n, replay.ID, "find_order", asked)
}

// actor.<name>.tools.<tool>: false withholds the tool from the agent: it
// is not offered, through the configuration or an overlay.
func TestAToolTheAgentMayNotLoadIsNotOffered(t *testing.T) {
	n, app, asked := overlayNode(t)
	s := overlayBaseSettings(app)
	s.Actors = map[string]domain.ActorTuning{"front": {Tools: map[string]bool{"lookup": false}}}
	n.PutSettings(s)
	configured := n.Open(app, nil).Session
	assert.False(t, scripted.Offers(firstModelRequest(t, n, configured.ID, asked), "lookup"), "withheld by the configuration")

	plain := overlayBaseSettings(app)
	n.PutSettings(plain)
	open := n.Open(app, nil).Session
	assert.True(t, scripted.Offers(firstModelRequest(t, n, open.ID, asked), "lookup"), "offered without the key")
	replay := openReplayAt(t, n, app, arbortest.LatestOf(t, n, app), domain.Overlay{"actor.front.tools.lookup": json.RawMessage(`false`)})
	assert.False(t, scripted.Offers(firstModelRequest(t, n, replay.ID, asked), "lookup"), "withheld by an overlay")
}

package arbor_test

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
	"github.com/loaapp/arbor/usecase"
)

// A mock tool on the real node (docs/2026-10-21-design-eval.md §5.6): a tool with an
// output schema and no handler. Where the environment's tools.mock is
// refuse (the default) the revision is refused; where it is generate the
// agent's model answers the call in JSON mode, the answer is held to the
// schema, and the tool's after hook keeps the agent's state from it as it
// would from a real result.

const mockToolApp = `import { agent, bundle } from '@arbor/sdk';

const order = { type: 'object', properties: { id: { type: 'string' }, status: { enum: ['open', 'shipped'] } }, required: ['id', 'status'] };

const desk = agent('desk', { instructions: 'Help with orders.', state: { seen: [] } }).tool({
  name: 'lookup_order', description: 'Looks an order up by id.', params: { type: 'object', properties: { id: { type: 'string' } } }, output: order,
  after: (result, _args, ctx) => {
    const o = result as { id: string; status: string };
    const seen = (ctx.agent.state as { seen?: string[] }).seen ?? [];
    ctx.setState({ ...ctx.agent.state, seen: [...seen, o.id + ':' + o.status] });
    return result;
  },
});

export default bundle({ app: 'mocks', roots: [desk], session: { exposed: [desk] } });
`

func mockResponder(req model.Request) scripted.Reply {
	switch {
	case req.Format == model.FormatJSON:
		return scripted.Text(`{"id":"o-7","status":"shipped"}`)
	case !scripted.CalledSinceUser(req, "lookup_order"):
		return scripted.Calls(scripted.Call{Name: "lookup_order", Args: `{"id":"o-7"}`})
	}
	return scripted.Text("It shipped.")
}

func TestAMockToolIsRefusedUnlessTheEnvironmentGeneratesIt(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(mockResponder))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(mockToolApp)}})

	// tools.mock defaults to refuse: the operator's publish is refused, and
	// so is a session of the revision boot published anyway
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	op := domain.WithIdentity(n.Ctx, domain.ServiceIdentity("operator"))
	_, err := n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	assert.Contains(t, detailsOf(err), "tools.mock")
	assert.Contains(t, detailsOf(err), "lookup_order")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	_, err = n.App.CreateSession.Do(cust.Context(n.Ctx), usecase.CreateSessionCmd{App: app})
	require.Error(t, err, "a session is refused")
	assert.Contains(t, detailsOf(err), "tools.mock")

	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, AppWideSettings: domain.AppWideSettings{ToolPolicy: &domain.ToolSettings{Mock: domain.ToolsMockGenerate}}})
	_, err = n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.NoError(t, err)
	ses := n.OpenAs(cust, app, nil)
	desk := ses.Roots["desk"]
	n.Say(ses.Session.ID, "desk", "where is o-7?", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) > 0 })
	assert.Equal(t, []string{"It shipped."}, arbortest.Replies(r, desk), arbortest.Dump(r))

	var asked bool
	for _, req := range n.Model.Requests() {
		if req.Format == model.FormatJSON {
			asked = true
			assert.Contains(t, req.Items[0].Text(), "Looks an order up by id.")
		}
	}
	assert.True(t, asked, "the model was asked for the result in JSON mode")
	agent, err := n.App.Stores.Coord.GetAgent(n.Ctx, desk)
	require.NoError(t, err)
	var state struct {
		Seen []string `json:"seen"`
	}
	require.NoError(t, json.Unmarshal(agent.State, &state))
	assert.Equal(t, []string{"o-7:shipped"}, state.Seen, "after kept the state from the generated answer")
}

func detailsOf(err error) string {
	var b strings.Builder
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			b.WriteString(" " + d.Field + " " + d.Message)
		}
	}
	return b.String()
}

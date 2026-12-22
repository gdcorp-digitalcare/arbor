package arbor_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// A typed reply on the turn's two wrap-up calls (the closing call, the
// exhausted budget's one call), through a node: each is held to the
// schema, and its reply may be asked again within the retries.

// wrapUpModel answers the desk: a tool call first when asked to look
// something up (and tools are on), then a reply that breaks the schema
// until the note arrives.
func wrapUpModel(req model.Request) scripted.Reply {
	if !strings.HasPrefix(req.Instructions, "Desk:") {
		return scripted.Text("ok")
	}
	if scripted.LastUserText(req) == "look it up" && !scripted.CalledSinceUser(req, "get_time") && req.ToolChoice != model.ToolChoiceNone {
		return scripted.Calls(scripted.Call{Name: "get_time"})
	}
	if noted(req) {
		return scripted.Text(typedGood)
	}
	return scripted.Text("I looked; it is a bug.")
}

func hasSystemText(req model.Request, s string) bool {
	for _, it := range req.Items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem && strings.Contains(it.Text(), s) {
			return true
		}
	}
	return false
}

// The closing call (the turn's model calls spent) is held to the schema:
// its reply is asked again, tools still off, and the value leaves.
func TestTheClosingCallOfATypedTurnIsHeldToTheSchema(t *testing.T) {
	n, app := typedNode(t, arbortest.WithResponder(wrapUpModel))
	_, err := n.App.SetConfig.Do(arbortest.ServiceCaller.Context(n.Ctx), domain.TunableMaxCalls, "1")
	require.NoError(t, err)
	n.ReflectNow() // the node reads the fleet's settings on its reflect pass
	require.Equal(t, "1", n.App.Node.Tunable(domain.TunableMaxCalls))
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "look it up", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 1 })
	assert.JSONEq(t, typedGood, valueOf(t, replyPayloads(r, desk)[0]))
	reqs := requestsOf(n, "Desk:")
	require.Len(t, reqs, 3, "the call, the closing call, its retry")
	assert.True(t, hasSystemText(reqs[1], loop.MaxStepsDirective))
	assert.Equal(t, model.ToolChoiceNone, reqs[2].ToolChoice, "the retry is a closing call still")
	assert.True(t, hasSystemText(reqs[2], loop.MaxStepsDirective))
	assert.True(t, noted(reqs[2]))
}

// The exhausted budget's one call is held to the schema, and its reply may
// still be asked again within the retries.
func TestTheExhaustedCallOfATypedTurnIsHeldToTheSchema(t *testing.T) {
	n, app := typedNode(t, arbortest.WithResponder(wrapUpModel))
	dear := 1e6 // a dollar a token
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 1000},
			Model: &domain.ModelConfig{Price: &domain.ModelPrice{Input: &dear, Output: &dear}}}})
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "the site is down", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) >= 1 })
	n.WaitQuiet(sid)
	before := len(requestsOf(n, "Desk:"))

	n.Say(sid, "desk", "again", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replyPayloads(r, desk)) == 2 })
	reqs := requestsOf(n, "Desk:")[before:]
	require.Len(t, reqs, 2, "the exhausted turn's one call and its retry")
	assert.True(t, hasSystemText(reqs[0], loop.ExhaustedDirective), "exhausted")
	assert.True(t, noted(reqs[1]))
	assert.JSONEq(t, typedGood, valueOf(t, replyPayloads(r, desk)[1]))
}

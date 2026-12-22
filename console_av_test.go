package arbor_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The console's open session asks that sit on the activity's reads
// (docs/console-asks.md "Session", answered in docs/console-handoff.md
// "The Activity view, AV"), through a whole node.

// avWorkspace is a session whose agent asks its workspace for its status.
func avWorkspace(t *testing.T) (*arbortest.Node, string, string, string) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_status"):
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return scripted.Text("clean")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	fixer := n.Say(ses.Session.ID, "fixer", "status?", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, fixer)) > 0 })
	n.WaitQuiet(ses.Session.ID)
	return n, app, ses.Session.ID, fixer
}

func avLedger(t *testing.T, n *arbortest.Node, app, sid string) usecase.SessionLedgerView {
	t.Helper()
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger", activityOps(n).Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var v usecase.SessionLedgerView
	require.NoError(t, json.Unmarshal(body, &v))
	return v
}

// S5: a call answered in a later step reads done with its result_step; a
// spawn's and a ws_ call's alike. S13: the message that carried an answer
// names its call; a serving actor's turn names the hold it serves. S11:
// the page's turns, from the activity's turn summaries. S2: acted_for is
// always a list.
func TestTheLedgersCallsAnswersAndTurns(t *testing.T) {
	n, app, sid, fixer := avWorkspace(t)
	v := avLedger(t, n, app, sid)
	var ws usecase.LedgerCall
	var wsRow int64
	for _, r := range v.Rows {
		assert.NotNil(t, r.ActedFor, "S2: acted_for is a list")
		for _, c := range r.Calls {
			if c.Tool == "ws_status" {
				ws, wsRow = c, r.SessionStep
			}
			if c.Tool == "spawn" {
				assert.NotEqual(t, "held", c.State, "S5: the spawn answered: %+v", c)
			}
		}
	}
	require.NotZero(t, wsRow)
	assert.Contains(t, []string{"done", "answered"}, ws.State, "S5: answered in a later step")
	assert.Greater(t, ws.ResultStep, wsRow)
	assert.False(t, ws.Open)

	answered, served := false, false
	for _, r := range v.Rows {
		for _, c := range r.Consumed {
			if c.Answers == ws.CallID && r.Agent == fixer {
				answered = true
			}
		}
		if r.Woke != nil && r.Woke.Serves != nil && r.Woke.Serves.CallID == ws.CallID {
			served = true
			assert.NotEqual(t, fixer, r.Agent, "the workspace serves it")
			assert.Positive(t, r.Woke.Serves.Step)
		}
	}
	assert.True(t, answered, "S13: the answer's message names its call")
	assert.True(t, served, "S13: the serving turn names the hold it serves")

	require.NotEmpty(t, v.Turns, "S11")
	seen := map[string]bool{}
	for _, tu := range v.Turns {
		seen[tu.Agent+fmt.Sprint(tu.Epoch)] = true
		assert.NotEmpty(t, tu.Outcome)
		assert.Positive(t, tu.Steps)
		assert.LessOrEqual(t, tu.FirstStep, tu.LastStep)
		assert.NotEmpty(t, tu.Activity, "every turn's activity: %+v", tu)
	}
	for _, r := range v.Rows {
		assert.True(t, seen[r.Agent+fmt.Sprint(r.Epoch)], "the turn of step %d", r.SessionStep)
	}
}

// S3 and S4: the step read names every actor and lists them in tree order
// with their kinds; the actor's page has the roster too. S1: the topology
// and the actor's page carry the participants.
func TestTheStepAndActorReadsNameTheActors(t *testing.T) {
	n, app, sid, fixer := avWorkspace(t)
	ops := activityOps(n)
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger/2", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var step usecase.SessionStepView
	require.NoError(t, json.Unmarshal(body, &step))
	assert.Equal(t, "fixer", step.Names[fixer])
	require.Len(t, step.Roster, 2)
	assert.Equal(t, usecase.RosterActor{ID: fixer, Name: "fixer", Kind: "agent"}, step.Roster[0])
	assert.Equal(t, fixer, step.Roster[1].ParentID)
	assert.Equal(t, "repo", step.Roster[1].Name)

	code, body = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/topology/actors/fixer", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var actor usecase.SessionActorView
	require.NoError(t, json.Unmarshal(body, &actor))
	assert.Equal(t, step.Roster, actor.Roster)
	require.Len(t, actor.Participants, 1)
	assert.Equal(t, "cust", actor.Participants[0].Subject)

	code, body = arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid+"/view/topology", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var topo usecase.SessionTopology
	require.NoError(t, json.Unmarshal(body, &topo))
	assert.Equal(t, actor.Participants, topo.Participants)
}

// S13: a person's message names them by their name, where they gave one.
func TestTheLedgersSpeakerHasAName(t *testing.T) {
	s := relayNode(t)
	s.say(t, "text", "hello lobby", s.ana)
	v := avLedger(t, s.n, s.app, s.sid)
	found := false
	for _, r := range v.Rows {
		for _, c := range r.Consumed {
			if c.Speaker != nil && c.Speaker.Participant == s.seat["ana"] {
				found = true
				assert.Equal(t, "ana", c.Speaker.Name)
			}
		}
	}
	assert.True(t, found)
}

// S6: an exchange row's outcome and address: an HTTP call's method,
// endpoint, path, status and latency.
func TestTheDiagnosticsExchangesSayTheirOutcome(t *testing.T) {
	coord := memory.NewCoordinationStore()
	n := arbortest.New(t, arbortest.WithArborOptions(
		arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithHTTPTransport(&echoTransport{}),
		arbor.WithHTTPResolver(publicDNS{}),
		arbor.WithSecretResolver(staticSecrets{"billing": billingToken}),
	))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(echoApp)}})
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)},
		HTTP: map[string]domain.HTTPEndpointSettings{"billing": {Credential: "secret:billing"}}})
	ses := n.Open(app, nil)
	caller := ses.Roots["caller"]
	n.Say(ses.Session.ID, "caller", "who am I", arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 0 })
	code, body := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/diagnostics", activityOps(n).Token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var d usecase.SessionDiagnostics
	require.NoError(t, json.Unmarshal(body, &d))
	var x *usecase.DiagExchange
	for i := range d.Exchanges {
		if d.Exchanges[i].Kind == "http" {
			x = &d.Exchanges[i]
		}
	}
	require.NotNil(t, x, string(body))
	assert.Equal(t, "ok", x.Status)
	assert.Equal(t, "200", x.Code)
	assert.Equal(t, "GET", x.Method)
	assert.Equal(t, "billing", x.Endpoint)
	assert.Equal(t, "/whoami", x.Path)
	assert.NotNil(t, x.LatencyMS)
}

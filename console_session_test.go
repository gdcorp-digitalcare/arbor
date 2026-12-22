package arbor_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/usecase"
)

// The session read's facts the console's views need (docs/2026-11-08-design-console-views.md
// §5, the handoff of 2026-11-09 item 2), through a whole node: a fork's
// fork point as a step of its origin beside its position, and a closed
// session's outcome.
func TestTheSessionReadCarriesTheForkStepAndTheOutcome(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.say(t, s.desk, "again", s.ops)
	led := s.n.WaitAtRest(s.sid)
	at := led.Entries[len(led.Entries)-1].Pos
	steps := 0
	for _, e := range led.Entries {
		if e.Entry == domain.EntryStep && e.Pos <= at {
			steps++
		}
	}
	require.Positive(t, steps)
	fork, err := arbortest.CallAs(s.ops.Context(s.n.Ctx), s.n.App.ForkSession.Coord, s.sid, "", s.n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	read, err := arbortest.Call0(s.ops.Context(s.n.Ctx), s.n.App.GetSession.Coord, fork.Session.ID, s.n.App.GetSession.Do)
	require.NoError(t, err)
	require.NotNil(t, read.Session.ForkedFrom)
	assert.Equal(t, at, read.Session.ForkedFrom.At)
	assert.Equal(t, steps, read.ForkStep, "the origin's steps at the fork point")
	assert.Nil(t, read.Outcome, "an open session has no outcome")

	origin, err := arbortest.Call0(s.ops.Context(s.n.Ctx), s.n.App.GetSession.Coord, s.sid, s.n.App.GetSession.Do)
	require.NoError(t, err)
	assert.Zero(t, origin.ForkStep, "no fork: no fork step")

	_, err = arbortest.Call0(s.ops.Context(s.n.Ctx), s.n.App.TerminateSession.Coord, s.sid, s.n.App.TerminateSession.Do)
	require.NoError(t, err)
	s.n.Kick()
	s.n.WaitLedger(s.sid, func(r usecase.ReadLedgerResult) bool { return r.Session.Status == domain.SessionClosed })
	closed, err := arbortest.Call0(s.ops.Context(s.n.Ctx), s.n.App.GetSession.Coord, s.sid, s.n.App.GetSession.Do)
	require.NoError(t, err)
	require.NotNil(t, closed.Outcome, "a closed session's outcome")
	assert.Equal(t, domain.OutcomeCancelled, closed.Outcome.Status)
	assert.Equal(t, domain.EndReasonClosedByClient, closed.Outcome.EndReason)
}

// getView reads a console view as the token's holder: its status and body.
func getView(t *testing.T, n *arbortest.Node, path, token string) (int, map[string]json.RawMessage) {
	t.Helper()
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var body map[string]json.RawMessage
	b, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(b, &body)
	return res.StatusCode, body
}

// The console's views through a whole node (docs/2026-11-08-design-console-views.md §3, §4,
// §5): the session's overview and topology, the environment's home and
// attention, the app's overview, each one call, wired over the node's
// reads; a participant reads the session's without the ledger reader's
// parts, and the environment's and the app's are operators'.
func TestTheConsoleViewsThroughANode(t *testing.T) {
	s := inboxNode(t, arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
		return domain.Priced(700, "test", ""), nil
	}))))
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	app := "inbox"

	code, ov := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/overview", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var head usecase.SessionHead
	require.NoError(t, json.Unmarshal(ov["head"], &head))
	assert.Equal(t, s.sid, head.ID)
	assert.Equal(t, app, head.App)
	assert.Contains(t, []string{"idle", "running"}, head.State)
	var steps usecase.SessionSteps
	require.NoError(t, json.Unmarshal(ov["steps"], &steps))
	assert.Positive(t, steps.Count)
	var activity []usecase.SessionActivity
	require.NoError(t, json.Unmarshal(ov["activity"], &activity))
	assert.NotEmpty(t, activity)
	var actors []usecase.SessionActor
	require.NoError(t, json.Unmarshal(ov["actors"], &actors))
	require.Len(t, actors, 2)
	assert.NotNil(t, actors[0].Spend, "an operator reads the spend")

	code, mine := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/overview", s.ana.Token)
	require.Equal(t, http.StatusOK, code, "a participant reads the session's view")
	assert.NotContains(t, mine, "spend")
	assert.NotContains(t, mine, "steps")

	code, topo := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/topology", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, topo, "edges")
	assert.Contains(t, topo, "flows")

	code, home := getView(t, s.n, "/v1/admin/views/home?tz=America/Los_Angeles", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var apps []usecase.EnvApp
	require.NoError(t, json.Unmarshal(home["apps"], &apps))
	found := false
	for _, a := range apps {
		if a.Name == app {
			found = true
			assert.Equal(t, "serving", a.State)
			assert.Equal(t, 1, a.Live)
		}
	}
	assert.True(t, found, "the app is listed")
	var head2 usecase.EnvHead
	require.NoError(t, json.Unmarshal(home["head"], &head2))
	assert.Equal(t, "healthy", head2.Health)
	assert.Len(t, head2.Stores, 3, "the node probes its three stores")
	code, _ = getView(t, s.n, "/v1/admin/views/home?tz=Mars/Olympus", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/admin/views/home", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code, "an operator's view")

	// The node's reflect loop samples the instruments only when told
	// (Node.ReflectNow), so every run reads the same; what it must find is no
	// unpriced call, since the model has a price.
	s.n.ReflectNow()
	code, att := getView(t, s.n, "/v1/admin/views/attention", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[]`, string(att["items"]))

	code, aov := getView(t, s.n, "/v1/admin/apps/"+app+"/view/overview", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var ah usecase.AppHead
	require.NoError(t, json.Unmarshal(aov["head"], &ah))
	require.NotNil(t, ah.Live)
	assert.Equal(t, "latest", ah.Live.Ingress)
	assert.Positive(t, ah.Revisions)
	assert.Equal(t, ah.Revisions, ah.Live.Revision, "latest names the newest")
	var sess usecase.AppSessions
	require.NoError(t, json.Unmarshal(aov["sessions"], &sess))
	assert.Equal(t, 1, sess.Count)
	require.Len(t, sess.Rows, 1)
	assert.Equal(t, s.sid, sess.Rows[0].ID)
	assert.JSONEq(t, `["desk","counter"]`, string(aov["roots"]))
	code, _ = getView(t, s.n, "/v1/admin/apps/nope/view/overview", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)

	// the catalog views answer on a real node (they were not wired)
	code, _ = getView(t, s.n, "/v1/admin/apps/"+app+"/view/drift", s.ops.Token)
	assert.Equal(t, http.StatusOK, code)
	code, _ = getView(t, s.n, "/v1/admin/apps/"+app+"/view/releases", s.ops.Token)
	assert.Equal(t, http.StatusOK, code)
}

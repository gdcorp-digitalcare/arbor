package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
)

// simulatedModel is qualityModel for the app under test, and the quality
// app's user: told its persona, its goal and the conversation so
// far, it asks where order A1 is; once the agent tells it when it ships it
// calls done (met) and says goodbye.
func simulatedModel(req model.Request) scripted.Reply {
	if !strings.Contains(req.Instructions, "You are playing a person") {
		return qualityModel(req)
	}
	if scripted.CalledSinceUser(req, quality.UserTool) {
		return scripted.Text("Thanks, bye.")
	}
	if last := scripted.LastUserText(req); !strings.HasPrefix(last, "Persona:") && strings.Contains(last, "ships Monday") {
		return scripted.Calls(scripted.Call{Name: quality.UserTool, Args: map[string]any{"outcome": "met", "reason": "it ships Monday"}})
	}
	return scripted.Text("where is my order A1?")
}

// A simulated user on a node end to end (docs/2026-11-08-design-eval-v2.md §4): the
// quality app published at boot with its user, a fresh case fed one given
// item and then a simulated user until rest, a benchmark's; its run opens the user's
// replay, the scripted model plays both the agent under test and the user,
// the user's message reaches the cell's replay, the user is done once the
// agent says when the order ships, and the result keeps the conversation
// (its turns, its outcome, its reason, the user's replay while kept, listed
// as a replay of the quality app labelled quality.role user); purged otherwise.
func TestASimulatedUserEndToEnd(t *testing.T) {
	n, app, _, _, ops := qualityNode(t, arbortest.WithResponder(simulatedModel), arbortest.WithArborOptions(arbor.WithAppSource(apps.Quality())))
	require.NoError(t, n.App.Boot(n.Ctx), "the test asks for the quality app at boot")
	c := qualityCase(t, n, app, ops, map[string]any{
		"name": "ann asks", "origin": map[string]any{}, "until": map[string]any{"kind": "rest"}, "scenario": "the parcel is a gift",
		"feed": map[string]any{"kind": "simulated", "items": []any{"hi, it is about my order"}, "persona": "Ann, a busy nurse", "goal": "learn when order A1 ships"}})
	caseID := c["id"].(string)

	simulated := func(keep bool) (string, quality.Replay) {
		t.Helper()
		done, replays := benchRun(t, n, app, ops, map[string]any{"keep": keep})
		require.Equal(t, "done", done["status"], "%v", done)
		require.Len(t, replays, 1)
		require.Equal(t, caseID, replays[0].Case)
		return done["id"].(string), replays[0]
	}

	runID, res := simulated(false)
	require.NotNil(t, res.Simulated, "%+v", res)
	assert.Equal(t, quality.OutcomeMet, res.Simulated.Outcome, "%+v", res.Simulated)
	assert.Equal(t, "it ships Monday", res.Simulated.Reason)
	assert.Equal(t, 1, res.Simulated.Turns, "one message, then done")
	assert.Empty(t, res.Simulated.Session, "purged")
	assert.Equal(t, 2, res.Fed, "the given item and the user's message")
	assert.Equal(t, quality.UntilMet, res.Until, "rest, the feed spent")
	assert.False(t, res.Failed, "%+v", res)
	assert.Empty(t, arbortest.ReplaysOf(t, n, runID), "the cell's and the user's replays are purged")

	// kept: the user's replay is listed as a replay of the quality app,
	// labelled with its role, and the cell's replay holds the user's
	// message as one it consumed
	runID, res = simulated(true)
	require.NotNil(t, res.Simulated)
	require.NotEmpty(t, res.Simulated.Session, "kept")
	var user, cell *domain.Session
	for _, s := range arbortest.ReplaysOf(t, n, runID) {
		switch s.ID {
		case res.Simulated.Session:
			user = &s
		case res.Session:
			cell = &s
		}
	}
	require.NotNil(t, user, "the user's replay is the run's")
	assert.Equal(t, apps.QualityApp, user.App)
	assert.Equal(t, domain.SessionReplay, user.Kind)
	assert.Equal(t, quality.RoleUser, user.Labels["quality.role"])
	require.NotNil(t, cell)
	svc := domain.WithIdentity(n.Ctx, arbor.QualityIdentity())
	caller, err := n.App.Callers.Session(svc, cell.ID)
	require.NoError(t, err)
	snap, err := n.App.ReadSnapshot.Do(svc, caller, domain.SnapshotQuery{Ledger: true})
	require.NoError(t, err, "read from its archive file")
	var said []string
	for _, e := range snap.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			var p struct{ Text string }
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			said = append(said, p.Text)
		}
	}
	assert.Equal(t, []string{"hi, it is about my order", "where is my order A1?"}, said, "the item, then the user's message")
}

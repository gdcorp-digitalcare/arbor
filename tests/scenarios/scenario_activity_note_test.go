package scenarios_test

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// scoutsInFlight opens a session whose lead has sent two scouts and answered,
// the scouts' models held until the node stops: the lead's activity is open
// on the two children that owe it a report. It answers the node, the
// session, the lead, and the last fork point of the ledger.
func scoutsInFlight(t *testing.T, boot booter) (*arbortest.Node, string, string, string, int64) {
	t.Helper()
	g := &gate{roads: map[string]chan struct{}{}, done: make(chan struct{})}
	var once sync.Once
	n := boot(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }), arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.HasPrefix(req.Instructions, "You scout") {
			<-g.done
			return scripted.Text("the road is clear")
		}
		if scnCalls(req, "spawn") == 0 {
			return scripted.Calls(
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}},
				scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "east", "task": "scout the east road"}})
		}
		return scripted.Text("the scouts are out")
	}))
	t.Cleanup(func() { once.Do(func() { close(g.done) }) }) // runs before the node stops
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(joinApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	lead := n.Say(sid, "lead", "send the scouts", ops)
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(childrenOf(r, lead)) == 2 && len(arbortest.Replies(r, lead)) == 1
	})
	var at int64
	for _, e := range led.Entries {
		if e.ForkPoint && e.Pos > at {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	return n, app, sid, lead, at
}

// leadNote is the newest activity note of agent in sessionID.
func leadNote(t *testing.T, n *arbortest.Node, sessionID, agent string) domain.ActivityNote {
	t.Helper()
	es, err := n.App.Stores.Coord.ActorLedger(n.Ctx, sessionID, agent, 0, 0, true)
	require.NoError(t, err)
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			note, err := domain.ActivityNoteIn(e.Recorded.Notes)
			require.NoError(t, err)
			return note
		}
	}
	t.Fatalf("%s has no step in %s", agent, sessionID)
	return domain.ActivityNote{}
}

// owedBy is the ids of the agents sessionID holds under parent, sorted.
func owedBy(t *testing.T, n *arbortest.Node, sessionID, parent string) []string {
	t.Helper()
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sessionID)
	require.NoError(t, err)
	var out []string
	for _, a := range agents {
		if a.ParentID == parent {
			out = append(out, a.ID)
		}
	}
	slices.Sort(out)
	return out
}

// A fork taken while the lead's activity is open on its scouts carries the
// note with the fork's scouts in owed, and the fork of that fork its own: the
// notes the node's end checks against the Activity view's walk
// (arbortest.requireActivityNotes), whose open lead expects exactly them.
func scnAForkOfAnOpenActivityOwesItsOwnChildren(t *testing.T, boot booter) {
	n, _, sid, lead, at := scoutsInFlight(t, boot)
	origin := leadNote(t, n, sid, lead)
	require.True(t, origin.Open)
	require.Equal(t, owedBy(t, n, sid, lead), origin.Owed, "the origin's lead owes its two scouts")
	require.Len(t, origin.Owed, 2)

	svc := arbortest.Caller{Identity: arbortest.Service}
	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	fid := fork.Session.ID
	flead := n.Roots(fid)["lead"]
	note := leadNote(t, n, fid, flead)
	assert.Equal(t, owedBy(t, n, fid, flead), note.Owed, "the fork's lead owes the fork's scouts")
	assert.Len(t, note.Owed, 2)
	assert.NotEqual(t, origin.Owed, note.Owed)

	// the fork of the fork
	fork2, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, fid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: lastForkPoint(t, n, fid)})
	require.NoError(t, err)
	gid := fork2.Session.ID
	glead := n.Roots(gid)["lead"]
	note2 := leadNote(t, n, gid, glead)
	assert.Equal(t, owedBy(t, n, gid, glead), note2.Owed, "the fork of the fork owes its own scouts")
	assert.Len(t, note2.Owed, 2)
	assert.Empty(t, intersect(note2.Owed, note.Owed), "none of the first fork's")
	assert.Equal(t, origin.Owed, leadNote(t, n, sid, lead).Owed, "the origin's note is as it was")
}

// An archive imported with renamed actors carries the lead's note with the
// imported scouts in owed.
func scnAnImportOfAnOpenActivityOwesItsOwnChildren(t *testing.T, boot booter) {
	n, app, sid, lead, at := scoutsInFlight(t, boot)
	origin := leadNote(t, n, sid, lead)
	require.Len(t, origin.Owed, 2)
	svc := arbortest.Caller{Identity: arbortest.Service}
	_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, at)
	require.NoError(t, err)
	imp, err := n.App.ImportSession.Do(svc.Context(n.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file)})
	require.NoError(t, err)
	iid := imp.Session.ID
	ilead := n.Roots(iid)["lead"]
	note := leadNote(t, n, iid, ilead)
	assert.Equal(t, owedBy(t, n, iid, ilead), note.Owed, "the imported lead owes the imported scouts")
	assert.Len(t, note.Owed, 2)
	assert.Empty(t, intersect(note.Owed, origin.Owed))
}

func lastForkPoint(t *testing.T, n *arbortest.Node, sessionID string) int64 {
	t.Helper()
	r := n.Ledger(sessionID)
	var at int64
	for _, e := range r.Entries {
		if e.ForkPoint && e.Pos > at {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	return at
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

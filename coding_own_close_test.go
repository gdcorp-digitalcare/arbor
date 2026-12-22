package arbor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	statefiles "github.com/loaapp/workspace/engine/state/files"

	"github.com/loaapp/arbor/usecase"
)

// A parent that closes itself ends its workspace in the same commit (an
// actor's own close ends its subtree, docs/model.md §2.8): the workspace
// actor gets its terminate in the parent's closing commit, runs its close
// turn, the module makes the final checkpoint of its dirty tree, and its
// engine is let go (the state directory opens again: no engine holds it).
// The parent closes itself by ctx.terminate() in afterTurn: the road of a
// terminate the step sends itself.
const codingSelfClosingApp = `
import { agent, bundle, workspace } from '@arbor/sdk';

const fixer = agent('fixer', { instructions: 'You fix failing tests in the repository app.' })
  .subagents(workspace)
  .hooks({ afterTurn: (ctx, result) => { if ((result.reply || '').includes('LEAVE')) ctx.terminate(); } });

export default bundle({ app: 'coding-own-close', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {} } });
`

func TestCodingAParentThatClosesItselfEndsItsWorkspaceWithItsFinalCheckpoint(t *testing.T) {
	codingGitBin(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if strings.Contains(scripted.LastUserText(req), "leave") {
			return scripted.Text("LEAVE")
		}
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_write"):
			// a dirty tree: a file the final checkpoint must commit
			return scripted.Calls(scripted.Call{Name: "ws_write", Args: map[string]any{"path": "wip.txt", "content": "half\n"}})
		}
		return scripted.Text("working")
	}), arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }))
	remote := codingRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingSelfClosingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":"none","repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid, parent := ses.Session.ID, ses.Roots["fixer"]
	n.Say(sid, "fixer", "start", cust)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		ws, err := n.App.Coding.Store().List(t.Context(), sid)
		require.NoError(t, err)
		if len(ws) != 1 {
			return false
		}
		_, err = os.Stat(filepath.Join(ws[0].Clone, "wip.txt"))
		return err == nil && len(arbortest.Replies(r, parent)) > 0
	})
	rows, err := n.App.Coding.Store().List(t.Context(), sid)
	require.NoError(t, err)
	w := rows[0]
	require.Equal(t, codingmod.StateOpen, w.State, arbortest.Dump(r))
	wsActor, _ := workspaceShown(r)
	require.NotEmpty(t, wsActor.ID, arbortest.Dump(r))
	require.Equal(t, w.Actor, wsActor.ID)
	require.True(t, wsActor.Status.Live(), "the workspace lives while its parent does")

	// the parent closes itself
	n.Say(sid, "fixer", "leave now", cust)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.AgentOf(t, r, parent).Status == domain.AgentClosed && arbortest.AgentOf(t, r, w.Actor).Status == domain.AgentClosed
	})
	r = n.WaitQuiet(sid)

	// the workspace's terminate is the kernel's, written in the parent's closing commit: after the parent's
	// own, in the same write
	var wsTerm, parentTerm []domain.LedgerEntry
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindTerminate) {
			switch e.ToAgent {
			case w.Actor:
				wsTerm = append(wsTerm, e)
			case parent:
				parentTerm = append(parentTerm, e)
			}
		}
	}
	require.Len(t, wsTerm, 1, "one terminate for the workspace:\n%s", arbortest.Dump(r))
	require.Len(t, parentTerm, 1, "its parent's own:\n%s", arbortest.Dump(r))
	assert.Greater(t, wsTerm[0].Pos, parentTerm[0].Pos, "the workspace's after its parent's")
	for _, e := range r.Entries {
		if e.Pos > parentTerm[0].Pos && e.Pos < wsTerm[0].Pos {
			assert.False(t, e.ForkPoint, "no write ends between the two: one commit (%s %s at %d)", e.Entry, e.Kind, e.Pos)
		}
	}

	// the close turn's work: the row is closed, the dirty tree is checkpointed, the engine is let go
	got, err := n.App.Coding.Store().Get(t.Context(), w.Actor)
	require.NoError(t, err)
	assert.Equal(t, codingmod.StateClosed, got.State)
	assert.NotEqual(t, w.Head, got.Head, "the final checkpoint is the head")
	assert.Contains(t, codingGit(t, w.Clone, "log", "-1", "--format=%s"), "checkpoint")
	assert.Contains(t, codingGit(t, w.Clone, "show", "--stat", "--format=", "HEAD"), "wip.txt")
	st, err := statefiles.Open(w.StateDir)
	require.NoError(t, err, "no engine holds the workspace's state any more")
	require.NoError(t, st.Close())
}

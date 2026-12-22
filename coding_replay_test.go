package arbor_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/engine"
)

// fixerScript is the origin's model: spawn a workspace on the alias, read
// calc.go, fix Add, commit, and report; asked for the status afterwards,
// it reads ws_status.
func fixerScript(req model.Request) scripted.Reply {
	if strings.Contains(scripted.LastUserText(req), "status?") {
		if !scripted.CalledSinceUser(req, "ws_status") {
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{}})
		}
		return scripted.Text("status: " + scripted.LastOutput(req))
	}
	switch {
	case !scripted.CalledSinceUser(req, "spawn"):
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
	case !scripted.CalledSinceUser(req, "ws_read"):
		return scripted.Calls(scripted.Call{Name: "ws_read", Args: map[string]any{"path": "calc.go"}})
	case !scripted.CalledSinceUser(req, "ws_edit"):
		return scripted.Calls(scripted.Call{Name: "ws_edit", Args: map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b"}})
	case !scripted.CalledSinceUser(req, "ws_commit"):
		return scripted.Calls(scripted.Call{Name: "ws_commit", Args: map[string]any{"message": "fix Add"}})
	}
	return scripted.Text("fixed and committed")
}

// codingWorkspaceOf is the session's workspace actor.
func codingWorkspaceOf(t *testing.T, r usecase.ReadLedgerResult) domain.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			return a
		}
	}
	t.Fatalf("no workspace: %s", arbortest.Dump(r))
	return domain.Agent{}
}

func lastForkPoint(r usecase.ReadLedgerResult) int64 {
	at := r.Entries[len(r.Entries)-1].Pos
	for i := len(r.Entries) - 1; i >= 0; i-- {
		if r.Entries[i].ForkPoint {
			return r.Entries[i].Pos
		}
	}
	return at
}

func runFixer(t *testing.T, n *arbortest.Node, app string) (string, string, usecase.ReadLedgerResult) {
	t.Helper()
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "the test of Add fails", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	return ses.Session.ID, root, n.WaitAtRest(ses.Session.ID)
}

// The record: every operation a step of the workspace with its fact (the
// hashes, the diff, the commit), and the agent's calls answered from it.
func TestCodingRecordsEveryOperation(t *testing.T) {
	n, app, _ := codingNode(t, fixerScript)
	_, root, r := runFixer(t, n, app)
	assert.Equal(t, []string{"fixed and committed"}, arbortest.Replies(r, root))
	ws := codingWorkspaceOf(t, r)
	for _, kind := range []string{engine.FactOpen, engine.FactRead, engine.FactEdit, engine.FactCommit} {
		assert.True(t, arbortest.HasOutboxKind(r, ws.ID, kind), "%s: %s", kind, arbortest.Dump(r))
	}
	var edit, commit map[string]any
	for _, e := range r.Entries {
		if e.Entry != "outbox" || e.FromAgent != ws.ID {
			continue
		}
		switch e.Kind {
		case engine.FactEdit:
			edit = outboxBody(e.Payload)
		case engine.FactCommit:
			commit = outboxBody(e.Payload)
		}
	}
	require.NotNil(t, edit, arbortest.Dump(r))
	assert.Contains(t, edit["diff"], "+func Add(a, b int) int { return a + b }")
	assert.NotEqual(t, edit["before"], edit["after"])
	require.NotNil(t, commit)
	assert.Len(t, commit["hash"], 40)
	book := domain.ShownOf(ws.Projection)["arbor.coding.workspace"]
	assert.Contains(t, string(book), `"head":"`+commit["hash"].(string)+`"`, "the projection shows the head")
}

// outboxBody is a ledger entry's outbox body.
func outboxBody(raw json.RawMessage) map[string]any {
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if p, ok := out["payload"].(map[string]any); ok {
		return p
	}
	return out
}

// A fork with live tools re-opens the workspace at the head recorded on the
// fork's step, on a branch of the fork's own: the copy starts where the
// original stood.
func TestCodingAForkReopensAtTheRecordedHead(t *testing.T) {
	n, app, _ := codingNode(t, fixerScript)
	sid, _, r := runFixer(t, n, app)
	origin := codingWorkspaceOf(t, r)
	ow, err := n.App.Coding.Store().Get(n.Ctx, origin.ID)
	require.NoError(t, err)

	fork, err := arbortest.CallAs(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do,
		usecase.ForkSessionCmd{At: lastForkPoint(r), Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptLive}, {Cutpoint: "tool", Mode: domain.InterceptLive}}})
	require.NoError(t, err)
	fid := fork.Session.ID
	froot := fork.Agents[r.Agents[0].ID]
	for _, a := range r.Agents {
		if a.ParentID == "" {
			froot = fork.Agents[a.ID]
		}
	}
	_, err = arbortest.CallAs(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), n.App.PostMessage.Coord, fid, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: froot, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"status?"}`)})
	require.NoError(t, err)
	before := len(arbortest.Replies(n.Ledger(fid), froot))
	fr := n.WaitLedger(fid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, froot)) > before })
	replies := arbortest.Replies(fr, froot)
	reply := replies[len(replies)-1]
	assert.Contains(t, reply, ow.Head[:12], "the fork's tree is at the origin's head: %s", reply)
	assert.Contains(t, reply, "the tree is clean")

	fw, err := n.App.Coding.Store().Get(context.Background(), fork.Agents[origin.ID])
	require.NoError(t, err)
	assert.Equal(t, codingmod.StateOpen, fw.State)
	assert.Equal(t, ow.Head, fw.Head)
	assert.Equal(t, origin.ID, fw.Origin)
	assert.NotEqual(t, ow.Clone, fw.Clone)
	assert.Equal(t, codingmod.BranchOf(fid, "repo"), fw.Branch)
	assert.NotEqual(t, ow.Branch, fw.Branch)
}

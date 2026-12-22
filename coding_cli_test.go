package arbor_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The operator's verbs: the session's workspaces, and an operation posted
// to one through the session's post route, its answer read back.
func TestCodingCLIVerbs(t *testing.T) {
	n, app, remote := codingNode(t, fixerScript)
	sid, _, _ := runFixer(t, n, app)
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	run := func(args ...string) (string, error) {
		root := cli.NewRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"--server", n.URL(), "--token", ops.Token}, args...))
		err := root.ExecuteContext(n.Ctx)
		return out.String(), err
	}
	out, err := run("session", "workspace", "list", sid)
	require.NoError(t, err, out)
	assert.Contains(t, out, "repo  app  arbor/")
	assert.Contains(t, out, "  open  ")

	out, err = run("session", "workspace", "log", sid, "repo", "3")
	require.NoError(t, err, out)
	assert.Contains(t, out, "fix Add")
	assert.Contains(t, out, "seed")

	out, err = run("session", "workspace", "status", sid, "repo")
	require.NoError(t, err, out)
	assert.Contains(t, out, "the tree is clean")

	out, err = run("session", "workspace", "push", sid, "repo", "--json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"ok": true`)
	assert.Contains(t, codingGit(t, remote, "branch", "--list", "arbor/*"), "/repo", "an operator's push lands the branch")

	_, err = run("session", "workspace", "status", sid, "nope")
	assert.Error(t, err)
	_, err = run("session", "workspace", "rm", sid, "repo")
	assert.Error(t, err, "rm is not a workspace's operation")
	_, err = run("session", "workspace", sid, "repo", "status")
	assert.Error(t, err, "the operation is the command: the old order runs nothing")
}

// An operator lists a workspace's background processes and kills one from
// the shell: arbor session workspace processes | kill <session> <name> [<id>].
func TestCodingCLIProcesses(t *testing.T) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Calls(scripted.Call{Name: "ws_shell", Args: map[string]any{"command": "sleep 60", "background": true}})
		}
		return scripted.Text("started")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "start it", cust)
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	run := func(args ...string) (string, error) {
		root := cli.NewRoot()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"--server", n.URL(), "--token", ops.Token}, args...))
		err := root.ExecuteContext(n.Ctx)
		return out.String(), err
	}
	sid := ses.Session.ID
	out, err := run("session", "workspace", "list", sid)
	require.NoError(t, err, out)
	assert.Contains(t, out, "  p1", "the listing names the running processes")
	out, err = run("session", "workspace", "processes", sid, "repo")
	require.NoError(t, err, out)
	assert.Contains(t, out, "p1 running: sleep 60")
	out, err = run("session", "workspace", "kill", sid, "repo", "p1", "--yes")
	require.NoError(t, err, out)
	assert.Contains(t, out, "killed process p1")
	out, err = run("session", "workspace", "processes", sid, "repo", "--json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"state": "killed"`)
	_, err = run("session", "workspace", "kill", sid, "repo", "--yes")
	assert.Error(t, err, "kill names a process")
}

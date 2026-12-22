package arbor_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
)

// An operator's push through the CLI of a branch carrying a protected path
// sends nothing to the remote. The route does not refuse at the door (it
// posts the push to the workspace); the CLI follows the workspace's reply to
// it, which is the workspace engine's refusal, auth.forbidden.protected_path,
// returned as the command's error with the path in its reason.
func TestCodingCLIPushOfAProtectedPathSendsNothing(t *testing.T) {
	n, app, remote := codingNode(t, fixerScript)
	sid, _, r := runFixer(t, n, app)
	ws := codingWorkspaceOf(t, r)
	row, err := n.App.Coding.Store().Get(context.Background(), ws.ID)
	require.NoError(t, err)
	wf := filepath.Join(row.Clone, ".github", "workflows", "x.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(wf), 0o755))
	require.NoError(t, os.WriteFile(wf, []byte("on: push\n"), 0o644))
	codingGit(t, row.Clone, "add", "-A")
	codingGit(t, row.Clone, "commit", "-q", "-m", "a workflow")

	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	root := cli.NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--server", n.URL(), "--token", ops.Token, "session", "workspace", "push", sid, "repo"})
	err = root.ExecuteContext(n.Ctx)
	require.Error(t, err, out.String())
	de := domain.As(err)
	require.NotNil(t, de, "%v", err)
	assert.Equal(t, "auth.forbidden.protected_path", de.Code)
	assert.False(t, de.Retryable)
	// the CLI reads the workspace's reply as code and reason only: the
	// path is in the reason, the details do not cross it
	assert.Contains(t, de.Reason, ".github/workflows/x.yml")
	assert.Empty(t, codingGit(t, remote, "branch", "--list", "arbor/*"), "nothing is pushed")
}

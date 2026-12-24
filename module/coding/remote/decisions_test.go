package remote_test

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/enginetest"
)

// workspaceTools are the tools of workspace/1 as the Workspace module's
// v0.12.0 lists them (contract/contract.go Tools()).
var workspaceTools = []string{"change", "download", "edit", "file_snapshots", "git_commit", "git_diff", "git_fetch", "git_log", "git_push", "git_reset", "git_status",
	"glob", "grep", "list", "outline", "patch", "process_kill", "process_list", "process_output", "process_wait", "read", "restore_files", "shell",
	"stat", "upload", "workspace", "write"}

// Every operation of the module is decided here: mapped to tools of the host
// or refused with a code. Adding an operation to the module fails this until
// the table says what a remote workspace does with it.
func TestEveryOperationOfTheModuleIsMappedOrRefused(t *testing.T) {
	ops := coding.Operations()
	decided := remote.Decisions()
	var have []string
	for op := range decided {
		have = append(have, op)
	}
	sort.Strings(have)
	want := append([]string(nil), ops...)
	sort.Strings(want)
	require.Equal(t, want, have, "the operations of the coding module and the table's differ: decide the new one in table.go")
	for op, d := range decided {
		if d.Refused != "" {
			assert.Empty(t, d.Tools, op)
			assert.True(t, strings.HasPrefix(d.Refused, "unavailable.workspace_remote."), "%s is refused with %s: one family", op, d.Refused)
			continue
		}
		require.NotEmpty(t, d.Tools, "%s is neither mapped nor refused", op)
		for _, tool := range d.Tools {
			assert.Contains(t, workspaceTools, tool, "%s names a tool workspace/1 does not have", op)
		}
	}
}

// The process operation's actions are decided the same way, and the table's
// actions are the engine's own: the actions are read from the engine's refusal
// of an action it does not have, which lists them, so an action the engine
// gains that the table does not decide fails here.
func TestEveryActionOfTheProcessOperationIsMappedRefusedOrPolled(t *testing.T) {
	fx := enginetest.NewFixture(t)
	sp, err := fx.Open(t, "w", enginetest.Open{})
	require.NoError(t, err)
	_, err = sp.Engine.Do(context.Background(), engine.Call{ID: "x"}, engine.OpProcess, json.RawMessage(`{"action":"no such action"}`))
	e := domain.As(err)
	require.NotNil(t, e, "%v", err)
	var listed string
	for _, d := range e.Details {
		if d.Field == "action" {
			listed = d.Message
		}
	}
	require.NotEmpty(t, listed, "the engine's refusal no longer lists its actions: %v", e.Details)
	want := strings.Split(listed, "|")
	sort.Strings(want)
	var have []string
	for a := range remote.ProcessDecisions() {
		have = append(have, a)
	}
	sort.Strings(have)
	require.Equal(t, want, have, "the engine's process actions and the table's differ: decide the new one in table.go")
	for a, d := range remote.ProcessDecisions() {
		switch {
		case d.Refused != "":
			assert.True(t, strings.HasPrefix(d.Refused, "unavailable.workspace_remote."), a)
		case d.Polled:
			assert.Empty(t, d.Tools, a)
		default:
			require.Len(t, d.Tools, 1, a)
			assert.Contains(t, workspaceTools, d.Tools[0])
			assert.NotEqual(t, "process_wait", d.Tools[0], "the host's wait blocks inside the call: it is never called")
		}
	}
}

// The codes the host says that the actor's tools say another way: one table,
// both directions.
func TestTheHostsCodesAreTheActorsToolCodesBothWays(t *testing.T) {
	want := map[string]string{"conflict.version": "conflict.stale_read", "conflict.version_required": "conflict.stale_read", "conflict.patch_verification": "req.invalid.patch_verification"}
	assert.Equal(t, want, remote.HostCodes())
	for host, arbor := range want {
		assert.Equal(t, arbor, remote.ArborCode(host))
	}
	assert.Equal(t, "conflict.exists", remote.ArborCode("conflict.exists"))
	assert.Equal(t, "not_found.file", remote.ArborCode("not_found.file"))
	// and the code the tool text promises is the engine's own
	for _, promised := range []string{"conflict.stale_read", "req.invalid.patch_verification"} {
		found := false
		for _, a := range want {
			found = found || a == promised
		}
		assert.True(t, found, promised)
	}
}

// A refused operation never reaches the host, and says why in a stable code.
func TestARefusedOperationIsAnswerWithoutACall(t *testing.T) {
	for op, code := range map[string]string{coding.OpBrowser: remote.CodeBrowser} {
		d := script(t)
		_, err := do(t, d, op, map[string]any{"ref": "main"})
		requireCode(t, err, code, false)
		assert.Empty(t, d.Calls, op)
	}
}

func TestAnUnknownOperationIsRefusedAsInvalid(t *testing.T) {
	_, err := do(t, script(t), "teleport", nil)
	requireCode(t, err, "req.invalid", false)
}

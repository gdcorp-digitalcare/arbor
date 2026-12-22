package arbor_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	sbuild "github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/script/tsgen"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// tsclessNode is a node that finds no tsc: the SDK's copy without
// node_modules, and bin directories (bins) without one. With tsc, a fake
// tsc goes into bins first.
func tsclessNode(t *testing.T, withTSC bool) (*arbortest.Node, string, string) {
	t.Helper()
	sdk := buildtest.SDK(t)
	require.NoError(t, os.RemoveAll(filepath.Join(sdk, "node_modules")))
	bins := t.TempDir()
	if withTSC {
		require.NoError(t, os.WriteFile(filepath.Join(bins, "tsc"), []byte("#!/bin/sh\necho 'Version 9.9.9'\n"), 0o755))
	}
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.SDK = sdk }),
		arbortest.WithArborOptions(arbor.WithTSCDirs(func() []string { return []string{bins} })))
	return n, sdk, bins
}

func logsSaying(n *arbortest.Node, prefix string) []telemetry.Log {
	var out []telemetry.Log
	for _, l := range n.App.Telemetry.Store().Logs(telemetry.Query{}) {
		if strings.HasPrefix(l.Body, prefix) {
			out = append(out, l)
		}
	}
	return out
}

// A node that finds no tsc says so once at boot and on its reflection
// (where it looked), and a publish through it succeeds with the skipped
// check's warning in the build route's body.
func TestANodeWithoutTSCSaysSoAndStillPublishes(t *testing.T) {
	n, sdk, bins := tsclessNode(t, false)
	tc := n.App.Node.Reflection().Typecheck
	require.NotNil(t, tc)
	assert.False(t, tc.Available)
	assert.Nil(t, tc.TSC)
	assert.Contains(t, tc.Looked, filepath.Join(sdk, "node_modules", ".bin"), "beside the SDK")
	assert.Equal(t, bins, tc.Looked[len(tc.Looked)-1], "then the bin directories")
	logs := logsSaying(n, "typecheck unavailable")
	require.Len(t, logs, 1, "said once at boot")
	assert.Equal(t, "WARN", strings.ToUpper(logs[0].Severity))

	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/build", ops.Token, map[string]any{
		"entry": "app.ts", "publish": true, "dev": true,
		"files": map[string]string{"app.ts": "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'unchecked', roots: [front], session: { exposed: [front] } });\n"},
	})
	require.Equal(t, http.StatusOK, code, "%s", raw)
	var body struct {
		OK          bool `json:"ok"`
		Diagnostics []struct {
			File, Message, Severity, Code string
		} `json:"diagnostics"`
		Published *struct {
			App string `json:"app"`
		} `json:"published"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.True(t, body.OK, "a warning fails no publish: %s", raw)
	require.NotNil(t, body.Published, "%s", raw)
	assert.Equal(t, "unchecked", body.Published.App)
	require.Len(t, body.Diagnostics, 1, "%s", raw)
	d := body.Diagnostics[0]
	assert.Equal(t, sbuild.CodeTypecheckSkipped, d.Code)
	assert.Equal(t, "warning", d.Severity)
	assert.Equal(t, "app.ts", d.File)
	assert.Contains(t, d.Message, "the type check was not made")

	// views/nodes carries the same
	n.ReflectNow()
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/views/nodes", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	var view struct {
		Nodes []usecase.EnvNodesRow `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal(raw, &view))
	require.NotEmpty(t, view.Nodes)
	require.NotNil(t, view.Nodes[0].Typecheck)
	assert.False(t, view.Nodes[0].Typecheck.Available)
	assert.Equal(t, tc.Looked, view.Nodes[0].Typecheck.Looked)
}

// A node that finds a tsc says which, and its version, once it answered.
func TestANodeWithTSCSaysWhichAndItsVersion(t *testing.T) {
	n, _, bins := tsclessNode(t, true)
	want := filepath.Join(bins, "tsc")
	require.Eventually(t, func() bool {
		tc := n.App.Node.Reflection().Typecheck
		return tc != nil && tc.TSC != nil && tc.TSC.Version != ""
	}, 20*time.Second, time.Millisecond, "the version answers")
	tc := n.App.Node.Reflection().Typecheck
	assert.True(t, tc.Available)
	assert.Equal(t, &domain.NodeTSC{Path: want, Version: "Version 9.9.9"}, tc.TSC)
	assert.Empty(t, tc.Looked)
	logs := logsSaying(n, "typecheck available")
	require.Len(t, logs, 1)
	assert.Equal(t, want, logs[0].Attributes["tsc.path"])
	assert.Equal(t, "Version 9.9.9", logs[0].Attributes["tsc.version"])
	assert.Empty(t, logsSaying(n, "typecheck unavailable"))
}

// The skipped check's message goes to a builder: it names the places in
// words and holds no directory of the node (its PATH's, its SDK's), which
// stay with the operator on the reflection's looked.
func TestTheSkippedMessageCarriesNoPathOfTheNode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recognisable-path-dir")
	require.NoError(t, os.MkdirAll(path, 0o755))
	t.Setenv("PATH", path)
	sdk := buildtest.SDK(t)
	require.NoError(t, os.RemoveAll(filepath.Join(sdk, "node_modules")))
	// the default's PATH part (Homebrew's left out: a runner may have a tsc there)
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.SDK = sdk }),
		arbortest.WithArborOptions(arbor.WithTSCDirs(func() []string { return sbuild.BinDirs(os.Getenv("PATH"), nil) })))

	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite)
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/build", ops.Token, map[string]any{
		"entry": "app.ts", "publish": true, "dev": true,
		"files": map[string]string{"app.ts": "import { agent, bundle } from '@arbor/sdk';\nconst front = agent('front', { instructions: 'hi' });\nexport default bundle({ app: 'unchecked', roots: [front], session: { exposed: [front] } });\n"},
	})
	require.Equal(t, http.StatusOK, code, "%s", raw)
	var body struct {
		Diagnostics []struct{ Code, Message string } `json:"diagnostics"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Len(t, body.Diagnostics, 1, "%s", raw)
	msg := body.Diagnostics[0].Message
	assert.Equal(t, sbuild.CodeTypecheckSkipped, body.Diagnostics[0].Code)
	assert.NotContains(t, msg, "recognisable-path-dir", "no PATH directory")
	assert.NotContains(t, msg, path)
	assert.NotContains(t, msg, sdk, "no SDK path")
	assert.NotContains(t, msg, filepath.Base(filepath.Dir(sdk)), "nor the SDK's temporary directory")
	assert.Contains(t, msg, "on the node's PATH")

	tc := n.App.Node.Reflection().Typecheck
	require.NotNil(t, tc)
	assert.Contains(t, tc.Looked, path, "the operator's reflection names the directory")
	assert.Contains(t, tc.Looked, filepath.Join(sdk, "node_modules", ".bin"), "and the SDK's")
}

// The node says whether its binary embeds the SDK's declarations (what
// arbor --version ends with) on its reflection and each views/nodes row.
func TestANodeSaysWhetherItsSDKTypesAreEmbedded(t *testing.T) {
	n := arbortest.New(t)
	want := len(tsgen.SDKDeclarations()) > 0
	got := n.App.Node.Reflection().SDKTypes
	require.NotNil(t, got)
	assert.Equal(t, want, *got)
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	var view struct {
		Nodes []map[string]json.RawMessage `json:"nodes"`
	}
	// the reflection reaches the fleet hash at a reflect pass
	n.ReflectNow()
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/views/nodes", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	require.NoError(t, json.Unmarshal(raw, &view))
	require.NotEmpty(t, view.Nodes)
	assert.JSONEq(t, map[bool]string{true: "true", false: "false"}[want], string(view.Nodes[0]["sdk_types"]))
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/nodes", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	assert.Contains(t, string(raw), `"sdk_types":`+map[bool]string{true: "true", false: "false"}[want])
}

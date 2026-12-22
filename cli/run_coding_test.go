package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/sandboxtest"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/workspace/engine/sandbox"

	"github.com/loaapp/arbor/tooltest"
)

const runCodingApp = `
import { agent, bundle, workspace } from '@arbor/sdk';
const fixer = agent('fixer', { instructions: 'Fix things.' }).subagents(workspace);
export default bundle({ app: 'run-coding', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {} } });
`

// arbor run on a project that uses the coding module sets
// coding.workspace.local to the project's own directory (a root the node
// admits) and says so.
func TestRunSetsTheLocalWorkspace(t *testing.T) {
	git := tooltest.Path(t, tooltest.Git)
	// a strategy ARBOR_REQUIRE_SANDBOX names is one this machine can run
	var probes []sandboxtest.Probe
	for _, p := range sandbox.Detect(context.Background(), sandbox.DetectOptions{GOOS: runtime.GOOS, Temp: t.TempDir()}) {
		probes = append(probes, sandboxtest.Probe{Name: p.Name, Available: p.Available, Reason: p.Reason})
	}
	sandboxtest.Available(t, probes)
	proj, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(proj, "app.ts"), []byte(runCodingApp), 0o644))
	init := exec.Command(git, "init", "-q", proj)
	init.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + proj, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	require.NoError(t, init.Run())

	data := t.TempDir()
	cfg := arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-coding", LeaseTTL: 5 * time.Second, DataDir: data}
	var errOut bytes.Buffer
	r := &runner{cfg: &cliConfig{Config: cfg}, out: &bytes.Buffer{}, errOut: &errOut, quiet: true}
	res, err := r.run(context.Background(), runSpec{path: proj, task: "hi", identity: domain.Anonymous(), until: "reply", timeout: 20 * time.Second})
	require.NoError(t, err, errOut.String())
	assert.Equal(t, 0, res.exit)
	assert.Contains(t, errOut.String(), "a local workspace works beside "+proj)
	// and the sandbox it found: the machine's, or why none can run
	if _, err := exec.LookPath("sandbox-exec"); err == nil && runtime.GOOS == "darwin" {
		assert.Contains(t, errOut.String(), "sandbox: seatbelt")
	} else if _, err := exec.LookPath("bwrap"); err != nil {
		assert.Contains(t, errOut.String(), "sandbox: none can run")
	} else if sandboxtest.Requires(sandbox.Bubblewrap) {
		assert.Contains(t, errOut.String(), "sandbox: bubblewrap", "the runner proved bubblewrap, so the run chose it")
	}

	a, err := arbor.Build(context.Background(), arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: data, Secret: "test", NodeID: "read", Behavior: "echo"})
	require.NoError(t, err)
	defer func() { _ = a.Stores.Close(context.Background()) }()
	// the run's node and this one share the coding home, so its runtime
	// root under /tmp: removed with the test
	if a.Coding != nil {
		if root := a.Coding.RuntimeRoot(); root != "" {
			t.Cleanup(func() { _ = os.RemoveAll(root) })
		}
	}
	s, err := a.Stores.Catalog.GetAppSettings(context.Background(), "run-coding")
	require.NoError(t, err)
	c, err := codingmod.ConfigOf(&s, "")
	require.NoError(t, err)
	assert.Equal(t, proj, c.LocalPath())
}

// arbor run with no data directory keeps its workspaces in a temporary
// coding home, removed with the run, and removes that home's runtime root
// under /tmp too, keys and all, once its node has stopped: no later node has
// that coding home, so none would sweep it.
func TestRunLeavesNoRuntimeRoot(t *testing.T) {
	git := tooltest.Path(t, tooltest.Git)
	proj, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(proj, "app.ts"), []byte(runCodingApp), 0o644))
	init := exec.Command(git, "init", "-q", proj)
	init.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + proj, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	require.NoError(t, init.Run())

	cfg := arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-root", LeaseTTL: 5 * time.Second}
	var errOut bytes.Buffer
	var root, home string
	r := &runner{cfg: &cliConfig{Config: cfg}, out: &bytes.Buffer{}, errOut: &errOut, quiet: true,
		nodeBuilt: func(a *arbor.App) {
			require.NotNil(t, a.Coding)
			root, home = a.Coding.RuntimeRoot(), a.Coding.Git().Home()
			require.NotEmpty(t, root)
			// a key a workspace left (a spill file of a command not waited for)
			require.NoError(t, os.MkdirAll(filepath.Join(root, "0123456789ab", "out"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, "0123456789ab", "out", "cmd-1.log"), []byte("x"), 0o600))
		}}
	// whatever the run leaves, the test does not
	t.Cleanup(func() {
		if root != "" {
			_ = os.RemoveAll(root)
		}
	})
	res, err := r.run(context.Background(), runSpec{path: proj, task: "hi", identity: domain.Anonymous(), until: "reply", timeout: 20 * time.Second})
	require.NoError(t, err, errOut.String())
	assert.Equal(t, 0, res.exit)
	require.NotEmpty(t, root)
	_, err = os.Lstat(root)
	assert.True(t, os.IsNotExist(err), "the run's runtime root %s is gone", root)
	_, err = os.Lstat(home)
	assert.True(t, os.IsNotExist(err), "and its coding home %s", home)
}

// Two arbor runs, and an arbor run beside a harness node, do not refuse
// each other: each run's coding home is a temporary one of its own. The
// second run happens inside the first's, while the first holds its lock.
func TestRunsDoNotRefuseEachOther(t *testing.T) {
	git := tooltest.Path(t, tooltest.Git)
	harness := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome = t.TempDir() }))
	require.True(t, harness.App.Coding.Holds())
	proj, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(proj, "app.ts"), []byte(runCodingApp), 0o644))
	init := exec.Command(git, "init", "-q", proj)
	init.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + proj, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	require.NoError(t, init.Run())
	spec := runSpec{path: proj, task: "hi", identity: domain.Anonymous(), until: "reply", timeout: 20 * time.Second}
	runner := func(id string, built func(*arbor.App)) *runner {
		cfg := arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: id, LeaseTTL: 5 * time.Second}
		return &runner{cfg: &cliConfig{Config: cfg}, out: &bytes.Buffer{}, errOut: &bytes.Buffer{}, quiet: true, nodeBuilt: built}
	}
	var inner runResult
	var innerErr error
	held := false
	outer := runner("run-outer", func(a *arbor.App) {
		held = a.Coding.Holds()
		inner, innerErr = runner("run-inner", nil).run(context.Background(), spec)
	})
	res, err := outer.run(context.Background(), spec)
	require.NoError(t, err)
	assert.Equal(t, 0, res.exit)
	assert.True(t, held, "the outer run held its coding home while the inner one ran")
	require.NoError(t, innerErr, "the inner run is not refused")
	assert.Equal(t, 0, inner.exit)
}

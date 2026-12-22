//go:build integration

package integtest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const orphanChildEnv = "ARBOR_TEST_PG_ORPHAN_CHILD"

// TestOrphanChild is the child of TestAnOrphanedServerIsReaped: it boots a
// server through StartPostgres and exits without stopping it, as a test
// process that panicked or was killed would.
func TestOrphanChild(t *testing.T) {
	if os.Getenv(orphanChildEnv) != "1" {
		t.Skip("run by TestAnOrphanedServerIsReaped")
	}
	url, _, err := StartPostgres()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("child %d started %s; exiting without its stop", os.Getpid(), url)
	os.Exit(0)
}

// TestAnOrphanedServerIsReaped boots a real embedded server in a child test
// process that dies without cleanup, sees it orphaned, reaps it through the
// guard with the real ps and signals, and sees it and its directory gone.
// The registry is the test's own, so no other run's servers are touched.
func TestAnOrphanedServerIsReaped(t *testing.T) {
	registry := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^TestOrphanChild$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), orphanChildEnv+"=1", RegistryEnv+"="+registry, PostgresEnv+"=")
	out, err := child.CombinedOutput()
	require.NoError(t, err, "child: %s", out)
	t.Logf("child (pid %d) output:\n%s", child.Process.Pid, out)

	matches, err := filepath.Glob(filepath.Join(registry, "pg-*.json"))
	require.NoError(t, err)
	require.Len(t, matches, 1, "the child registered its server")
	b, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	var reg registration
	require.NoError(t, json.Unmarshal(b, &reg))
	t.Logf("registration: %s", b)
	require.Equal(t, child.Process.Pid, reg.TestPID)

	procs := psProcesses{}
	// whatever happens below, the server is not left running: the guard's
	// own checked stop, never a bare kill
	t.Cleanup(func() {
		if _, alive, _ := procs.inspect(reg.PostgresPID); alive {
			newReaper(registry, t.Logf).reap(context.Background())
		}
	})

	pg, alive, err := procs.inspect(reg.PostgresPID)
	require.NoError(t, err)
	require.True(t, alive, "the server outlived its test process")
	t.Logf("orphan: pid %d, %s", reg.PostgresPID, pg.Command)
	ppid, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(reg.PostgresPID)).Output()
	require.NoError(t, err)
	require.Equal(t, "1", strings.TrimSpace(string(ppid)), "the server's parent is init")
	if p, alive, _ := procs.inspect(reg.TestPID); alive {
		require.NotEqual(t, reg.TestStarted, p.Started, "the child is gone")
	}
	runtimeDir := filepath.Dir(reg.DataDir)
	require.DirExists(t, runtimeDir)

	newReaper(registry, t.Logf).reap(context.Background())

	_, alive, err = procs.inspect(reg.PostgresPID)
	require.NoError(t, err)
	require.False(t, alive, "the orphan is stopped")
	require.NoDirExists(t, runtimeDir, "its runtime directory is removed")
	require.NoFileExists(t, matches[0], "its registration is removed")
}

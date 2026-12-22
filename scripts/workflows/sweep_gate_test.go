package workflows_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/tooltest"
)

// sweepGate runs scripts/sweep-gate.sh as mutation.yml's plan job does after a
// Stress run ended, and returns its one line.
func sweepGate(t *testing.T, env ...string) string {
	t.Helper()
	bash := tooltest.Path(t, tooltest.Bash)
	tooltest.Path(t, tooltest.Python3) // the gate reads the weekday with it
	runs := filepath.Join(t.TempDir(), "stress-runs.json")
	require.NoError(t, os.WriteFile(runs, []byte(`{"workflow_runs":[]}`), 0o600))
	cmd := exec.Command(bash, "scripts/sweep-gate.sh", runs)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), append([]string{"EVENT=workflow_run"}, env...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// TestTheSundaySweepFollowsMainsNightOnly: main and the release branch
// (store-fixes) each have a night, and both end on a Sunday (conductor,
// 2026-12-15). A sweep that a run's end starts sweeps main's head, so only
// main's Sunday night starts it; the release branch's night ending starts
// nothing, and two nights' ends start one sweep.
func TestTheSundaySweepFollowsMainsNightOnly(t *testing.T) {
	night := []string{"RUN_EVENT=workflow_dispatch", "RUN_TITLE=Stress, the nightly"}
	sunday, monday := "RUN_CREATED=2026-12-20T04:20:31Z", "RUN_CREATED=2026-12-21T04:20:31Z"
	cases := []struct {
		name string
		env  []string
		go_  bool
	}{
		{"main's Sunday night", append([]string{"RUN_BRANCH=main", sunday}, night...), true},
		{"the release branch's Sunday night", append([]string{"RUN_BRANCH=store-fixes", sunday}, night...), false},
		{"main's Monday night", append([]string{"RUN_BRANCH=main", monday}, night...), false},
		{"a Stress run by hand on main on a Sunday", []string{"RUN_BRANCH=main", sunday, "RUN_EVENT=workflow_dispatch", "RUN_TITLE=Stress"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			line := sweepGate(t, c.env...)
			assert.Equal(t, c.go_, strings.HasPrefix(line, "go:"), line)
		})
	}
}

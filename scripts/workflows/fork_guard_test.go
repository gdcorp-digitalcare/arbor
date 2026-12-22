package workflows_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A workflow that a pull request starts runs a fork's code on whatever runner its jobs ask for, and our runners
// (the loa-ci pool, the light runner, the owner's laptop) are self-hosted: a fork's pull request must start none
// of them (docs/2026-12-22 swap: arbor and workspace are public). Every job of a workflow with a pull_request
// trigger that runs on a self-hosted runner carries the same-repository guard in its own `if`.
func TestEverySelfHostedJobOfAPullRequestWorkflowRefusesAFork(t *testing.T) {
	const guard = "github.event.pull_request.head.repo.full_name == github.repository"
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var missing []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		var w struct {
			On   any `yaml:"on"`
			Jobs map[string]struct {
				RunsOn any    `yaml:"runs-on"`
				If     string `yaml:"if"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(b, &w), f)
		on, ok := w.On.(map[string]any)
		if !ok {
			continue
		}
		if _, pr := on["pull_request"]; !pr {
			if _, prt := on["pull_request_target"]; !prt {
				continue
			}
		}
		for name, j := range w.Jobs {
			// a runs-on read from a variable still names self-hosted in its default
			selfHosted := strings.Contains(strings.ToLower(toString(j.RunsOn)), "self-hosted")
			if selfHosted && !strings.Contains(j.If, guard) {
				missing = append(missing, filepath.Base(f)+": "+name)
			}
		}
	}
	sort.Strings(missing)
	require.Empty(t, missing, "these jobs run on a self-hosted runner for a pull request without the same-repository guard in their own if")
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, toString(e))
		}
		return strings.Join(s, " ")
	}
	return ""
}

// A workflow_run workflow runs in this repository's context, with its secrets, after any run of the workflow it
// names, a fork's pull request among them: the classic pwn-request path. Every job of one carries the guard that
// the run it follows is this repository's, in its own `if`; and none checks out the run's head_sha, which could be
// a fork's code (a lookup by that sha through the API is not a checkout).
func TestEveryJobOfAWorkflowRunWorkflowRefusesAForksRun(t *testing.T) {
	const guard = "github.event.workflow_run.head_repository.full_name == github.repository"
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	require.NoError(t, err)
	var missing, checkouts []string
	seen := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		var w struct {
			On   any `yaml:"on"`
			Jobs map[string]struct {
				If string `yaml:"if"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(b, &w), f)
		on, ok := w.On.(map[string]any)
		if !ok {
			continue
		}
		if _, wr := on["workflow_run"]; !wr {
			continue
		}
		seen++
		for name, j := range w.Jobs {
			if !strings.Contains(j.If, guard) {
				missing = append(missing, filepath.Base(f)+": "+name)
			}
		}
		if strings.Contains(string(b), "ref: ${{ github.event.workflow_run.head_sha") {
			checkouts = append(checkouts, filepath.Base(f))
		}
	}
	require.NotZero(t, seen, "no workflow_run workflow found: the test reads nothing")
	sort.Strings(missing)
	require.Empty(t, missing, "these jobs follow another workflow's run without the guard that the run is this repository's")
	require.Empty(t, checkouts, "these workflows check out a workflow_run's head_sha, which may be a fork's code")
}

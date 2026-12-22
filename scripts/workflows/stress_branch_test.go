package workflows_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/tooltest"
)

// stressBranchScript is the github-script body of stress-branch.yml's
// dispatch step.
func stressBranchScript(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "stress-branch.yml"))
	require.NoError(t, err)
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &wf))
	for _, s := range wf.Jobs["dispatch"].Steps {
		if strings.HasPrefix(s.Uses, "actions/github-script") {
			return s.With["script"]
		}
	}
	t.Fatal("stress-branch.yml's dispatch job has no github-script step")
	return ""
}

type fakeRun struct {
	Event           string         `json:"event"`
	DisplayTitle    string         `json:"display_title"`
	CreatedAt       string         `json:"created_at"`
	HTMLURL         string         `json:"html_url"`
	TriggeringActor map[string]any `json:"triggering_actor"`
}

// runStressBranch runs the script in node against a fake GitHub whose
// store-fixes has the given stress.yml runs (newest first) and is ahead of
// main, and says whether it dispatched.
func runStressBranch(t *testing.T, runs []fakeRun) bool {
	t.Helper()
	node := tooltest.Path(t, tooltest.Node)
	rj, err := json.Marshal(runs)
	require.NoError(t, err)
	src := `const runs = ` + string(rj) + `;
let dispatched = false;
const github = { rest: {
  repos: { compareCommitsWithBasehead: async () => ({ data: { ahead_by: 3 } }) },
  actions: {
    listWorkflowRuns: async () => ({ data: { workflow_runs: runs } }),
    createWorkflowDispatch: async () => { dispatched = true; },
  } } };
const context = { repo: { owner: 'loaapp', repo: 'arbor' } };
const core = { notice: () => {} };
(async () => {` + stressBranchScript(t) + `})().then(() => console.log(JSON.stringify({ dispatched })), (e) => { console.error(e); process.exit(1); });`
	out, err := exec.Command(node, "-e", src).CombinedOutput()
	require.NoError(t, err, string(out))
	var got struct{ Dispatched bool }
	require.NoError(t, json.Unmarshal(out, &got), string(out))
	return got.Dispatched
}

func hoursAgo(h float64) string {
	return time.Now().Add(-time.Duration(h * float64(time.Hour))).UTC().Format(time.RFC3339)
}

// TestOnlyANightsRunSilencesTheBranchsNight: stress-branch.yml dispatches the
// store branch's night unless a night's run (its own dispatch, or a hand
// dispatch with nightly=true) was made in the last 20 hours; a timing or
// diagnostic run by hand does not count (2026-12-13's timing run silenced
// 12-14's night).
func TestOnlyANightsRunSilencesTheBranchsNight(t *testing.T) {
	bot := map[string]any{"login": "github-actions[bot]"}
	person := map[string]any{"login": "someone"}
	cases := []struct {
		name string
		runs []fakeRun
		want bool
	}{
		{"no run at all", nil, true},
		{"a timing run by hand 10 h ago", []fakeRun{{Event: "workflow_dispatch", DisplayTitle: "Stress", CreatedAt: hoursAgo(10), TriggeringActor: person}}, true},
		{"its own dispatch 10 h ago", []fakeRun{{Event: "workflow_dispatch", DisplayTitle: "Stress", CreatedAt: hoursAgo(10), TriggeringActor: bot}}, false},
		{"a hand nightly 10 h ago", []fakeRun{{Event: "workflow_dispatch", DisplayTitle: "Stress, the nightly", CreatedAt: hoursAgo(10), TriggeringActor: person}}, false},
		{"a hand timing run 2 h ago over its own dispatch 10 h ago", []fakeRun{
			{Event: "workflow_dispatch", DisplayTitle: "Stress", CreatedAt: hoursAgo(2), TriggeringActor: person},
			{Event: "workflow_dispatch", DisplayTitle: "Stress", CreatedAt: hoursAgo(10), TriggeringActor: bot},
		}, false},
		{"its own dispatch 21 h ago", []fakeRun{{Event: "workflow_dispatch", DisplayTitle: "Stress", CreatedAt: hoursAgo(21), TriggeringActor: bot}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, runStressBranch(t, c.runs))
		})
	}
}

// Package rerunlost_test checks scripts/rerun-lost-runner.sh's decision
// against recorded shapes of GitHub's answers: no network, no token. A gh on
// the PATH answers each call the script makes from the case's files, in the
// shape the call's --jq asks for, and records a rerun instead of making it.
package rerunlost_test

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

const run = "45123816087"

// The fake gh. `api <path>` prints the file named for the path ('/' as '_');
// for annotations it prints the failure-level titles when the --jq asks for
// titles, else every message (the file is level, title, message a line).
// `run rerun` appends its arguments to rerun.log.
const fakeGH = `#!/bin/bash
set -eu
if [ "$1" = run ] && [ "$2" = rerun ]; then echo "$*" >> "$GH_CASE/rerun.log"; exit 0; fi
[ "$1" = api ] || { echo "fake gh: $*" >&2; exit 2; }
path="$2"; jq=""
shift 2
while [ $# -gt 0 ]; do case "$1" in --jq) jq="$2"; shift 2 ;; *) shift ;; esac; done
f="$GH_CASE/$(printf '%s' "$path" | tr '/' '_')"
[ -f "$f" ] || { echo "fake gh: no answer for $path" >&2; exit 1; }
case "$path" in
*/annotations)
  case "$jq" in
  *'.title'*) awk -F'\t' '$1 == "failure" { print $2 }' "$f" ;;
  *) cut -f3 "$f" ;;
  esac ;;
*) cat "$f" ;;
esac
`

type job struct {
	id, name, runner string
	failed           int
	steps            [][3]string // number, name, conclusion
	annotations      [][3]string // level, title, message
}

const lane = "Run ./.github/actions/heavy-lane"

// The steps of the ledger's plan survey as GitHub recorded them on run
// 45123816087's first attempt: the lane's start failed, the survey skipped.
func laneTimeoutSteps() [][3]string {
	return [][3]string{
		{"1", "Set up job", "success"},
		{"2", "Run actions/checkout@v4", "success"},
		{"6", "Run ./.github/actions/must-tools", "success"},
		{"7", lane, "failure"},
		{"8", "plan survey, the ledger's page", "skipped"},
		{"9", lane, "success"},
		{"10", "Run ./.github/actions/pool", "success"},
		{"20", "Post Run actions/checkout@v4", "success"},
		{"21", "Complete job", "success"},
	}
}

func noTurn() [][3]string {
	return [][3]string{
		{"failure", "", "Process completed with exit code 1."},
		{"failure", "heavy lane: no turn in 150 minutes on hyperv-i9-2", "still held by: hyperv-i9-2 loaapp/arbor 45094820701 stress (shared) 2026-11-23T06:05:40Z. Nothing of this job's suite ran; the host's heavy suites run one at a time."},
	}
}

func tsv(rows [][3]string) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.Join(r[:], "\t") + "\n")
	}
	return b.String()
}

// decide runs the script on attempt over the jobs, with env added, and
// returns its output and what it reran.
func decide(t *testing.T, attempt string, env []string, jobs ...job) (string, string) {
	t.Helper()
	tooltest.Path(t, tooltest.Bash)
	bin, dir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGH), 0o755))
	put := func(path, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, strings.ReplaceAll(path, "/", "_")), []byte(body), 0o600))
	}
	var list strings.Builder
	for _, j := range jobs {
		list.WriteString(strings.Join([]string{j.id, j.name, j.runner, string(rune('0' + j.failed))}, "\t") + "\n")
		put("repos/loaapp/arbor/actions/jobs/"+j.id, tsv(j.steps))
		put("repos/loaapp/arbor/check-runs/"+j.id+"/annotations", tsv(j.annotations))
	}
	put("repos/loaapp/arbor/actions/runs/"+run+"/attempts/"+attempt+"/jobs", list.String())
	put("repos/loaapp/arbor/actions/runs/"+run, "7\tmain\tworkflow_dispatch\t2026-11-23T06:23:50Z\n")
	put("repos/loaapp/arbor", "main\n")
	cmd := exec.Command("bash", "../rerun-lost-runner.sh", run, attempt)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GH_CASE="+dir, "GITHUB_REPOSITORY=loaapp/arbor")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	reran, err := os.ReadFile(filepath.Join(dir, "rerun.log"))
	if err != nil {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	return string(out), string(reran)
}

func survey(steps, annotations [][3]string) job {
	return job{id: "137523520347", name: "plan survey, the ledger's page", runner: "hyperv-i9-2", failed: 1, steps: steps, annotations: annotations}
}

// Run 45123816087's first attempt: one job waited its lane's 150 minutes and
// ran nothing. It is rerun once, on the first attempt.
func TestALaneTimeoutIsRerunOnce(t *testing.T) {
	out, reran := decide(t, "1", nil, survey(laneTimeoutSteps(), noTurn()))
	assert.Contains(t, out, "no turn on the heavy lane: plan survey, the ledger's page (hyperv-i9-2)")
	assert.Contains(t, out, "rerunning the failed jobs")
	assert.Equal(t, "run rerun "+run+" --repo loaapp/arbor --failed\n", reran)

	out, reran = decide(t, "2", nil, survey(laneTimeoutSteps(), noTurn()))
	assert.Contains(t, out, "never rerun twice")
	assert.Empty(t, reran)
}

// A test that prints the lane's line, and fails, is a failure of its own: the
// failed step is the test's, after the lane's start succeeded.
func TestATestThatPrintsTheLanesLineIsNotRerun(t *testing.T) {
	steps := laneTimeoutSteps()
	steps[3][2] = "success" // the lane's start: a turn
	steps[4][2] = "failure" // the survey ran and failed
	out, reran := decide(t, "1", nil, survey(steps, noTurn()))
	assert.Contains(t, out, "a failure of its own: plan survey, the ledger's page (1 failed step(s))")
	assert.Contains(t, out, "not rerun")
	assert.Empty(t, reran)
}

// The lane's start failed but a step after it ran (not skipped): something of
// the suite ran, so it is not a lane timeout.
func TestALaneFailureAfterWhichAStepRanIsNotRerun(t *testing.T) {
	steps := laneTimeoutSteps()
	steps[4][2] = "success"
	_, reran := decide(t, "1", nil, survey(steps, noTurn()))
	assert.Empty(t, reran)
}

// The lane's step failed without the lane's own annotation (a broken lane:
// no flock, the light runner): not a turn missed, never rerun.
func TestALaneStepThatFailedOtherwiseIsNotRerun(t *testing.T) {
	out, reran := decide(t, "1", nil, survey(laneTimeoutSteps(), [][3]string{
		{"failure", "heavy lane: no flock on hyperv-i9-2", "the host's heavy suites cannot be kept apart without it"},
	}))
	assert.Contains(t, out, "without the lane's no-turn annotation")
	assert.Empty(t, reran)
}

// A lane timeout beside a real failure: nothing is rerun.
func TestALaneTimeoutBesideARealFailureIsNotRerun(t *testing.T) {
	real := job{id: "2", name: "go (rest)", runner: "loa-ci-i-0abc", failed: 1,
		steps: [][3]string{{"1", "Set up job", "success"}, {"5", "go test", "failure"}}}
	out, reran := decide(t, "1", nil, survey(laneTimeoutSteps(), noTurn()), real)
	assert.Contains(t, out, "1 failed otherwise: not rerun")
	assert.Empty(t, reran)
}

// A lane timeout's place is the hyperv host's: on an AWS runner the lane does
// nothing, so a failed step there is a failure of its own.
func TestALaneShapeOffTheHostIsNotRerun(t *testing.T) {
	j := survey(laneTimeoutSteps(), noTurn())
	j.runner = "loa-ci-i-0abc"
	_, reran := decide(t, "1", nil, j)
	assert.Empty(t, reran)
}

// A lost runner is rerun as before, beside a lane timeout too.
func TestALostRunnerBesideALaneTimeoutIsRerun(t *testing.T) {
	lost := job{id: "3", name: "go (sqlite-1)", runner: "loa-ci-i-0def",
		annotations: [][3]string{{"failure", "", "The self-hosted runner lost communication with the server."}}}
	out, reran := decide(t, "1", nil, survey(laneTimeoutSteps(), noTurn()), lost)
	assert.Contains(t, out, "1 job(s) lost a runner, 1 had no turn on the heavy lane and nothing else failed")
	assert.NotEmpty(t, reran)
}

// CLASSIFY (ci.yml's verdict) counts on any attempt and reruns nothing.
func TestClassifyCountsAndRerunsNothing(t *testing.T) {
	real := job{id: "2", name: "go (rest)", runner: "loa-ci-i-0abc", failed: 1,
		steps: [][3]string{{"5", "go test", "failure"}}}
	for _, attempt := range []string{"1", "2"} {
		out, reran := decide(t, attempt, []string{"CLASSIFY=1"}, survey(laneTimeoutSteps(), noTurn()), real)
		assert.True(t, strings.HasSuffix(out, "classified: lost=0 lane=1 other=1\n"), "%s", out)
		assert.Empty(t, reran)
	}
}

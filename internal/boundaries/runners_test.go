package boundaries

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// lightJobs are the jobs that run on the always-on runners for light work
// (loa-light-1 and loa-light-2, label loa-light; before 2026-12 the hyperv
// host's hyperv-light): short jobs that must never wait behind the heavy
// runners, nor be paid for on GitHub's runners. Each asks for
// exactly lightRunner and starts by checking where it landed.
var lightJobs = map[string][]string{
	"ci.yml":                {"changes", "go", "scheduled"},
	"ci-latency.yml":        {"latency"},
	"mutation.yml":          {"spend"},
	"release.yml":           {"decide", "publish", "tap"},
	"rerun-lost-runner.yml": {"rerun"},
	"stress.yml":            {"spend"},
	"stress-branch.yml":     {"spend", "dispatch"},
}

var lightRunner = []string{"self-hosted", "linux", "x64", "loa-light"}

// lightRunnerName is the case pattern of the runners that carry loa-light
// (loa-light-1 and loa-light-2, two processes on one machine); the light jobs'
// check admits them alone (ci.yml's also admits loa-ci-* for CI_LIGHT_LANE)
// and the heavy lane refuses them.
const lightRunnerName = "loa-light-*"

// a JSON list of labels inside a runs-on expression: '["self-hosted","linux"]'
var labelList = regexp.MustCompile(`'(\[[^']*\])'`)

// TestLightAndHeavyRunnersNeverMeet fails when a job could land on the wrong
// kind of runners. GitHub hands a job to any runner holding every label the
// job asks for, so the light runners carry loa-light and not loa-ci, and no
// job asks for both; every job that asks for loa-light
// is one of lightJobs, asks for nothing else, starts with the light runner's
// check and never takes the heavy lane; and the heavy lane refuses the light
// runner, should a heavy job ever reach it.
func TestLightAndHeavyRunnersNeverMeet(t *testing.T) {
	dir := filepath.Join("..", "..", ".github", "workflows")
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows under %s: %v", dir, err)
	}
	seen := map[string]bool{}
	for _, path := range files {
		name := filepath.Base(path)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]struct {
				RunsOn yaml.Node `yaml:"runs-on"`
				Steps  []struct {
					Name string `yaml:"name"`
					Uses string `yaml:"uses"`
					Run  string `yaml:"run"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ids := make([]string, 0, len(wf.Jobs))
		for id := range wf.Jobs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			job := wf.Jobs[id]
			where := name + " job " + id
			sets := runsOn(t, where, job.RunsOn)
			light := false
			for _, set := range sets {
				if slices.Contains(set, "loa-ci") && slices.Contains(set, "loa-light") {
					t.Errorf("%s asks for loa-ci and loa-light together: %v", where, set)
				}
				if slices.Contains(set, "loa-light") {
					light = true
				}
			}
			declared := slices.Contains(lightJobs[name], id)
			if declared {
				seen[name+" "+id] = true
				if len(sets) != 1 || !slices.Equal(sets[0], lightRunner) {
					t.Errorf("%s is a light job and must ask for exactly %v, not %v", where, lightRunner, sets)
				}
				if len(job.Steps) == 0 || job.Steps[0].Name != "on the light runner" ||
					!regexp.MustCompile(`(?m)^\s*`+regexp.QuoteMeta(lightRunnerName)+`\) echo`).MatchString(job.Steps[0].Run) ||
					!regexp.MustCompile(`(?m)^\s*\*\)[^\n]*exit 1`).MatchString(job.Steps[0].Run) {
					t.Errorf("%s is a light job and must start with the step \"on the light runner\", which admits %s alone and exits 1 elsewhere", where, lightRunnerName)
				}
			} else if light {
				t.Errorf("%s asks for loa-light but is not listed in lightJobs; add it there, or run it elsewhere", where)
			}
			if light || declared {
				for _, s := range job.Steps {
					if strings.Contains(s.Uses, "heavy-lane") {
						t.Errorf("%s runs on the light runner and takes the heavy lane (%s)", where, s.Uses)
					}
				}
			}
		}
	}
	for name, ids := range lightJobs {
		for _, id := range ids {
			if !seen[name+" "+id] {
				t.Errorf("lightJobs lists %s job %s, which no workflow has", name, id)
			}
		}
	}

	lane, err := os.ReadFile(filepath.Join("..", "..", ".github", "actions", "heavy-lane", "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	refuse := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(lightRunnerName) + `\)[^\n]*exit 1`).FindIndex(lane)
	host := regexp.MustCompile(`(?m)^\s*hyperv-\*\)`).FindIndex(lane)
	if refuse == nil || (host != nil && host[0] < refuse[0]) {
		t.Errorf("the heavy lane (.github/actions/heavy-lane) must refuse the light runner: a case %s) that exits 1, before its hyperv-*) case", lightRunnerName)
	}
}

// runsOn reads a job's runs-on as the label sets it can ask for: a list of
// labels is one set, a single label another, and an expression each JSON list
// of labels quoted in it.
func runsOn(t *testing.T, where string, n yaml.Node) [][]string {
	t.Helper()
	switch n.Kind {
	case 0:
		return nil // a job that calls a reusable workflow
	case yaml.SequenceNode:
		var set []string
		if err := n.Decode(&set); err != nil {
			t.Fatalf("%s: runs-on: %v", where, err)
		}
		return [][]string{set}
	case yaml.ScalarNode:
		if !strings.Contains(n.Value, "${{") {
			return [][]string{{n.Value}}
		}
		var sets [][]string
		for _, m := range labelList.FindAllStringSubmatch(n.Value, -1) {
			var set []string
			if err := json.Unmarshal([]byte(m[1]), &set); err != nil {
				t.Fatalf("%s: runs-on list %s: %v", where, m[1], err)
			}
			sets = append(sets, set)
		}
		if len(sets) == 0 {
			t.Fatalf("%s: runs-on expression names no list of labels: %s", where, n.Value)
		}
		return sets
	}
	t.Fatalf("%s: runs-on of an unexpected shape", where)
	return nil
}

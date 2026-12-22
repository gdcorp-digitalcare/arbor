package boundaries

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestNoPoolJobWaitsQueuedBehindASibling fails when a job on the AWS pool
// (label loa-ci) caps its matrix with max-parallel. GitHub shows a capped
// matrix's held legs as queued for as long as their siblings run, and the
// pool's scale-up launches a runner for every queued job it sees, again on
// every retry check: on 2026-12-13 the weekly shuffled legs (max-parallel: 1,
// held 25 to 33 minutes) launched a runner a minute that never got a job,
// until AWS's recursive loop detection cut the retry chain (docs/flakes.md).
// Every pool job has an instance of its own, so a leg that must follow
// another says so with needs, which GitHub does not queue until it can run.
func TestNoPoolJobWaitsQueuedBehindASibling(t *testing.T) {
	dir := filepath.Join("..", "..", ".github", "workflows")
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows under %s: %v", dir, err)
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]struct {
				RunsOn   yaml.Node `yaml:"runs-on"`
				Strategy struct {
					MaxParallel any `yaml:"max-parallel"`
				} `yaml:"strategy"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", filepath.Base(path), err)
		}
		for id, job := range wf.Jobs {
			on, err := yaml.Marshal(&job.RunsOn)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(on), "loa-ci") && job.Strategy.MaxParallel != nil {
				t.Errorf("%s job %s runs on the pool (loa-ci) with max-parallel: %v; its held legs sit queued and the scale-up launches a runner for each, every retry. Drop the cap, or order the legs with needs",
					filepath.Base(path), id, job.Strategy.MaxParallel)
			}
		}
	}
}

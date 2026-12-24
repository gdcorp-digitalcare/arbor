package workflows_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A v* tag on the release branch publishes under main's gate (conductor, 2026-12-16): release.yml's
// `decide` releases a tag only when ci.yml's push run on the tagged commit passed, so a merge to
// store-fixes must start that run, and a later merge must never cancel it (v0.2.7 on 2730aed8 had
// none, and nothing was published).
func TestATagOnTheReleaseBranchHasItsMergesRun(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(dir, "ci.yml"))
	require.NoError(t, err)
	var ci struct {
		On struct {
			Push struct {
				Branches []string `yaml:"branches"`
			} `yaml:"push"`
		} `yaml:"on"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
	}
	require.NoError(t, yaml.Unmarshal(b, &ci))

	assert.ElementsMatch(t, []string{"main", "store-fixes"}, ci.On.Push.Branches,
		"a merge to main and to the release branch each gets ci.yml's push run")
	for _, branch := range []string{"main", "store-fixes"} {
		ref := "github.ref == 'refs/heads/" + branch + "'"
		assert.Contains(t, ci.Concurrency.Group, ref, "%s's pushes are each a group of their own (the commit)", branch)
		assert.Contains(t, ci.Concurrency.Cancel, "github.ref != 'refs/heads/"+branch+"'",
			"%s's runs are never cancelled: a release tag waits for each merge's answer", branch)
	}
}

// A tag is released only by the workflow at the tag (conductor, 2026-12-17). Release's runs after a CI
// run (workflow_run) and by hand from main run main's copy of release.yml, which called main's ci.yml
// and built against the tag's tree: v0.2.9 on store-fixes (dfed924b) failed at must-tools, main's ci.yml
// asking for a tool the release branch's tooltest does not know yet. So `decide`, in a run whose ref is
// not the tag, releases nothing here: it dispatches release.yml at the tag, whose own decide, integration
// (its own ci.yml), build, sign, publish and tap then run against the tag's own tree. Every job after
// decide runs only in a run whose ref is the tag, and publish waits for that run's integration.
func TestATagIsReleasedOnlyByTheWorkflowAtTheTag(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(dir, "release.yml"))
	require.NoError(t, err)
	var rel struct {
		Jobs map[string]struct {
			If          string            `yaml:"if"`
			Needs       any               `yaml:"needs"`
			Permissions map[string]string `yaml:"permissions"`
			Steps       []struct {
				ID   string            `yaml:"id"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(b, &rel))

	atTheTag := "github.ref == format('refs/tags/{0}', needs.decide.outputs.tag)"
	require.Contains(t, rel.Jobs, "decide")
	for name, job := range rel.Jobs {
		if name == "decide" {
			continue
		}
		assert.Contains(t, job.If, atTheTag, "job %s runs only in a run of the workflow at the tag", name)
	}

	needs := func(v any) []string {
		switch n := v.(type) {
		case string:
			return []string{n}
		case []any:
			var out []string
			for _, x := range n {
				out = append(out, x.(string))
			}
			return out
		}
		return nil
	}
	assert.Contains(t, needs(rel.Jobs["publish"].Needs), "integration", "nothing publishes without the integration run on its commit")
	assert.Contains(t, needs(rel.Jobs["build"].Needs), "integration", "nothing is built for release before its integration run passed")

	decide := rel.Jobs["decide"]
	assert.Equal(t, "write", decide.Permissions["actions"], "decide dispatches release.yml at the tag")
	var script string
	for _, s := range decide.Steps {
		if s.ID == "decide" {
			script = s.With["script"]
		}
	}
	require.NotEmpty(t, script, "decide's script")
	assert.Contains(t, script, "context.ref !== `refs/tags/${tag}`", "decide asks whether this run is the workflow at the tag")
	assert.Contains(t, script, "createWorkflowDispatch", "and hands the tag to the workflow at the tag when it is not")
	assert.Contains(t, script, "ref: `refs/tags/${tag}`", "dispatched at the tag itself")
}

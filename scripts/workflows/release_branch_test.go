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

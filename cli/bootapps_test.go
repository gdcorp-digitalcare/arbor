package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
	"github.com/loaapp/arbor/module/quality"
)

// Every node serve, node and dev watch boot publishes the quality app (app
// arbor-quality: the judges and the simulated user) beside its other apps,
// unless --no-quality-app; run never boots it (it builds no boot apps).
func TestBootingNodesPublishTheQualityAppUnlessToldNot(t *testing.T) {
	names := func(cfg arbor.Config) []string {
		var out []string
		for _, s := range cfg.AppSources {
			out = append(out, s.Name)
		}
		return out
	}
	for _, name := range []string{"serve", "node", "dev watch"} {
		t.Run(name, func(t *testing.T) {
			c, _, err := NewRoot().Find(strings.Fields(name))
			require.NoError(t, err)
			require.NotNil(t, c.Flags().Lookup("no-quality-app"), "%s --no-quality-app", name)
		})
	}
	run, _, err := NewRoot().Find([]string{"run"})
	require.NoError(t, err)
	assert.Nil(t, run.Flags().Lookup("no-quality-app"), "run boots no apps, so it has no such flag")

	cfg := &cliConfig{}
	cfg.AppSources = []arbor.AppSource{{Name: "pbta (embedded)"}}
	assert.Equal(t, []string{"pbta (embedded)", apps.Quality().Name}, names(cfg.bootConfig()), "the judges join the boot apps")
	assert.Equal(t, []string{"pbta (embedded)"}, names(cfg.Config), "the config itself is untouched")
	cfg.noQualityApp = true
	assert.Equal(t, []string{"pbta (embedded)"}, names(cfg.bootConfig()), "--no-quality-app leaves them out")
	assert.Equal(t, quality.QualityApp, apps.QualityApp, "the module opens its judges' replays in the app the node publishes")
}

package cli

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/apps"
)

// addBootAppFlags is --no-quality-app on the commands that boot apps (serve,
// node, dev watch): every such node publishes the quality app (the grader and
// the simulated user, docs/2026-11-08-design-eval-v2.md §4) at boot unless told not to.
func addBootAppFlags(c *cobra.Command, cfg *cliConfig) {
	c.Flags().BoolVar(&cfg.noQualityApp, "no-quality-app", envOr("ARBOR_NO_QUALITY_APP", "") == "true",
		"do not publish the quality app (app "+apps.QualityApp+": the grader an eval's judge names and the simulated user a case's simulated feed plays) at boot (env ARBOR_NO_QUALITY_APP=true)")
}

// bootConfig is the config serve and node build their node from: the
// parsed config with the quality app's embedded sources after its other boot
// apps, unless --no-quality-app. Its build and settings are idempotent on a
// restart (no new code release, no new revision when nothing changed).
func (c *cliConfig) bootConfig() arbor.Config {
	cfg := c.Config
	sources := slices.Clone(cfg.AppSources)
	if !c.noQualityApp {
		sources = append(sources, apps.Quality())
	}
	cfg.AppSources = sources
	return cfg
}

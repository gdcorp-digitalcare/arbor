package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// The schedules setting's flat key is schedule.<name>.* (defect pass P9):
// every family of the settings schema is singular (role., model., actor.,
// ...). The declaration stays bundle({ schedules }); no help text names
// the setting schedules.<name>.
func TestTheHelpSpellsTheScheduleSettingSingular(t *testing.T) {
	var walk func(c *cobra.Command)
	found := false
	walk = func(c *cobra.Command) {
		text := c.Short + "\n" + c.Long
		assert.NotContains(t, text, "schedules.<name>", "%s: the setting is schedule.<name>", c.CommandPath())
		found = found || strings.Contains(text, "schedule.<name>.spec")
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRoot())
	assert.True(t, found, "arbor schedule's help names the setting it reads")
}

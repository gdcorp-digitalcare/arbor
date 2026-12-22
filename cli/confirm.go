package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// yesUsage is --yes's usage on every destructive command.
const yesUsage = "run it: it cannot be undone; without --yes a terminal on stdin is asked [y/N], and anything else (a pipe, a script, --json) is refused"

// destructive marks c as a command whose effect no other command can undo
// (the Loa CLI standard, docs/tasks.md): it gains --yes, and its RunE runs
// only once confirm says so, before anything else it does, so nothing is
// sent before the confirmation. effect names what it will destroy, from
// its arguments and flags alone, as a verb phrase ("purge session s-1 and
// everything it owns"). Call it after c's RunE is set.
func destructive(c *cobra.Command, effect func(cmd *cobra.Command, args []string) string) *cobra.Command {
	c.Flags().Bool("yes", false, yesUsage)
	run := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := confirm(cmd, effect(cmd, args)); err != nil {
			return err
		}
		return run(cmd, args)
	}
	return c
}

// confirm decides whether cmd may destroy what effect names: with --yes it
// may; without it, on a terminal and without --json, it asks one line on
// stderr and reads one line from stdin (y or yes, in any case, runs it;
// anything else, the end of stdin included, refuses); otherwise it refuses
// at once and never reads stdin. A refusal is req.invalid.params on the
// field yes. The one place the CLI prompts (TestNoCommandPrompts).
func confirm(cmd *cobra.Command, effect string) error {
	if f := cmd.Flags().Lookup("yes"); f != nil && f.Value.String() == "true" {
		return nil
	}
	path := cmd.CommandPath()
	if jsonSet(cmd) || !isTerminal(cmd.InOrStdin()) {
		return domain.Invalid(path+" would "+effect+", which cannot be undone: pass --yes to run it",
			domain.FieldDetail("yes", "required", "a destructive command runs only with --yes; it asks only on a terminal, and never under --json"))
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s; this cannot be undone. Continue? [y/N] ", path, effect)
	answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	return domain.Invalid("not confirmed: "+path+" did not "+effect+"; pass --yes to run it without the question",
		domain.FieldDetail("yes", "declined", "the answer was not y or yes"))
}

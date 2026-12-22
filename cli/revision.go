package cli

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newRevisionCmd is `arbor revision get <r12|12> [--app <app>]`: the
// revision view's one read (docs/2026-10-05-design-rollout.md §5), printed as the node
// returns it.
func newRevisionCmd(cfg *cliConfig) *cobra.Command {
	var app string
	get := &cobra.Command{
		Use:   "get <revision> [--app <app>] [--json]",
		Short: "Show a revision: its configuration, code release, pinned prompts, labels and session counts (revision is 12 or r12)",
		Long: `Shows a revision (GET /v1/admin/apps/{app}/revisions/{n}): its
configuration, its code release, the prompts it pins, its labels and how many
sessions run on it. Prints the route's body as JSON, with or without --json.
The app is the project's (--app names another).

  arbor revision get r12 --env prod
  arbor revision get 12 --app care --json | jq '{release: .release.version, labels, sessions}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(strings.TrimPrefix(args[0], "r"))
			if err != nil || n <= 0 {
				return domain.Invalid("a revision is a positive integer (12 or r12)", domain.FieldDetail("revision", "format", args[0]))
			}
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := t.cl.do(cmd.Context(), "GET", "/v1/admin/apps/"+url.PathEscape(t.app)+"/revisions/"+strconv.Itoa(n), nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	addAppFlag(get, &app)
	addJSONFlag(get, new(bool), jsonAsIs)
	c := &cobra.Command{Use: "revision", Short: "Read a revision of an app: its configuration, release, prompts and labels"}
	c.AddCommand(get)
	return c
}

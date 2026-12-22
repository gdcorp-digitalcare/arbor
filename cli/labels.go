package cli

import (
	"fmt"
	"io"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// newLabelCmd is `arbor label`: an app's labels (docs/2026-10-05-design-rollout.md
// §2), the movable names on its revisions. `set` puts one on a revision the
// app already has (creating or moving it, without rebuilding; moving latest
// back is a rollback that restores that revision's settings with its
// code); `rm` removes one (never latest); `list` reads them. Only new
// sessions follow a label. Inside a project the app is the project's on
// --env; --app names another.
func newLabelCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "label",
		Short: "List, set or remove an app's labels (latest, stable, canary, …) on its revisions",
		Long: `Labels are movable names on an app's revisions; the ingress latest follows
the label latest, and only new sessions follow a label. arbor label set
<label> --revision <n> puts one on a revision (moving latest back is a
rollback: the revision's settings come with it), arbor label rm removes one
(never latest), arbor label list reads them. Inside a project the app is the
project's on --env; outside one name it with --app (and --server, --token).`,
	}

	var listApp string
	list := &cobra.Command{
		Use:   "list [--app <app>] [--json]",
		Short: "An app's labels and the revision each names",
		Long: `Lists an app's labels (GET /v1/admin/apps/{app}/labels) and the revision
each names. Prints the route's body as JSON, with or without --json:
{labels: [{label, revision, updated_at}]}.

  arbor label list --env prod
  arbor label list --app care --json | jq '.labels[] | {label, revision}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := catalogClient(cfg, cmd, listApp)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := t.cl.do(cmd.Context(), "GET", "/v1/admin/apps/"+url.PathEscape(t.app)+"/labels", nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	addAppFlag(list, &listApp)
	addJSONFlag(list, new(bool), jsonAsIs)

	var app string
	var revision int
	var setJSON, rmJSON bool
	labelPath := func(t catalogTarget, label string) (string, error) {
		if revision <= 0 {
			return "", domain.Invalid("--revision is required", domain.FieldDetail("revision", "required", "the revision (rN) the label names"))
		}
		return "/v1/admin/apps/" + url.PathEscape(t.app) + "/revisions/" + strconv.Itoa(revision) + "/labels/" + url.PathEscape(label), nil
	}
	set := &cobra.Command{
		Use:   "set <label> --revision <n> [--app <app>] [--json]",
		Short: "Put a label on a revision (create or move it); new sessions that follow it get that revision",
		Long: `Puts a label on a revision (PUT …/revisions/{n}/labels/{label}): creates it
or moves it, without a rebuild. There is no default label: arbor label set
latest --revision 31 is a rollback (the revision's settings come with it).
Only new sessions follow it. A line says where the label now points; --json
prints the route's body: {label, revision, updated_at}.

Example: arbor label set stable --revision 12 --env prod`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path, err := labelPath(t, args[0])
			if err != nil {
				return err
			}
			var got map[string]any
			if err := t.cl.do(cmd.Context(), "PUT", path, nil, &got); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), setJSON, got, func(w io.Writer) error {
				fmt.Fprintf(w, "%s%s -> revision %d\n", t.prefix(), args[0], revision)
				if args[0] == catalog.LabelLatest {
					fmt.Fprintln(w, "New sessions through the ingress latest get it.")
				}
				return nil
			})
		},
	}
	addJSONFlag(set, &setJSON, "print the route's body as JSON")
	rm := &cobra.Command{
		Use:   "rm <label> --revision <n> --yes [--app <app>] [--json]",
		Short: "Remove a label from the revision it names (latest is never removed)",
		Long: `Removes a label from the revision it names (DELETE
…/revisions/{n}/labels/{label}; conflict.label_moved when it names another).
The route answers no body: a line says what was removed, and --json prints
{"app", "label", "revision", "removed": true}.

  arbor label rm canary --revision 13 --env prod --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path, err := labelPath(t, args[0])
			if err != nil {
				return err
			}
			if err := t.cl.do(cmd.Context(), "DELETE", path, nil, nil); err != nil {
				return err
			}
			body := map[string]any{"app": t.app, "label": args[0], "revision": revision, "removed": true}
			return emit(cmd.OutOrStdout(), rmJSON, body, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%sremoved %s from %s of %s\n", t.prefix(), args[0], catalog.RevisionName(revision), t.app)
				return err
			})
		},
	}
	addJSONFlag(rm, &rmJSON, `print {"app", "label", "revision", "removed": true}`)
	for _, sub := range []*cobra.Command{set, rm} {
		addAppFlag(sub, &app)
		sub.Flags().IntVar(&revision, "revision", 0, "the revision (rN) it names (required)")
	}
	destructive(rm, func(_ *cobra.Command, args []string) string {
		return "remove label " + args[0] + " from " + catalog.RevisionName(revision)
	})
	c.AddCommand(list, set, rm)
	return c
}

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// catalogTarget is what a catalog command (release, revision, label,
// ingress, settings get|replace) talks to: the client, the app it names,
// the environment it shows, and whether a project is in play (its human
// lines then begin with the environment).
type catalogTarget struct {
	cl        *client
	app       string
	env       string
	inProject bool
}

// prefix is the "<env>: " a human line begins with inside a project, and
// nothing outside one.
func (t catalogTarget) prefix() string {
	if !t.inProject {
		return ""
	}
	return t.env + ": "
}

// catalogClient resolves a catalog command's app and client (the brief's
// R4): --app when given (it wins inside a project too), else the
// project's; outside a project without --app it is req.invalid on field
// app. The client is the operator's: --env inside a project, --server and
// --token outside one.
func catalogClient(cfg *cliConfig, cmd *cobra.Command, app string) (catalogTarget, error) {
	p, err := optionalProject()
	if err != nil {
		return catalogTarget{}, err
	}
	if app == "" && p != nil {
		app = p.Name
	}
	if app == "" {
		return catalogTarget{}, errAppRequired()
	}
	return catalogTarget{cl: cfg.operatorClient(cmd), app: app, env: envName(cfg), inProject: p != nil}, nil
}

// addAppFlag is a catalog command's --app.
func addAppFlag(c *cobra.Command, app *string) {
	c.Flags().StringVar(app, "app", "", "the app (default: the project's)")
}

// newReleaseCmd is `arbor release`: the noun, a release of an app's code
// (arbor deploy makes one), and the group of its reads: list, sheet,
// capabilities, tree, diff (docs/2026-10-10-design-application.md §6). It has no flags
// and no run of its own: bare, it prints its help, and a word that is not
// one of its commands is refused as any group refuses it.
func newReleaseCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "release",
		Short: "An app's releases: list them, and read one's sheet, capabilities, files and diff",
		Long: `A release is a version of an app's code, made by arbor deploy. Its commands
read them: arbor release list (every release, newest first), arbor release
sheet [<version>] (its capability sheet), arbor release capabilities
<version> (what it declares against the environment's capability.* policy),
arbor release tree <version> (the files it was built from) and arbor release
diff <version> (what changed since the release before it). Inside a project
the app is the project's on --env; outside one name it with --app (and
--server, --token).

Moving what new sessions get is a label's or an ingress's: arbor label set
<label> --revision <n>, arbor ingress set <name> ….`,
	}
	c.AddCommand(newReleaseListCmd(cfg), newReleaseSheetCmd(cfg), newReleaseCapabilitiesCmd(cfg), newReleaseTreeCmd(cfg), newReleaseDiffCmd(cfg))
	return c
}

func newReleaseListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--app <app>] [--json]",
		Short: "List an app's releases, newest first, with the revisions of each and how each stands against the current settings",
		Long: `Lists an app's releases (GET /v1/admin/apps/{app}/releases), newest first:
a line per release with its revisions and labels; --json prints the route's
body, {app, releases: [{version, digest, note, created_at, created_by,
revisions, labels, check}]}. The app is the project's (--app names another).

  arbor release list --env prod
  arbor release list --app care --json | jq '.releases[] | {version, revisions, labels}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var out struct {
				App      string `json:"app"`
				Releases []struct {
					Version   string    `json:"version"`
					Note      string    `json:"note"`
					CreatedAt time.Time `json:"created_at"`
					Revisions []int     `json:"revisions"`
					Labels    []string  `json:"labels"`
				} `json:"releases"`
			}
			var raw json.RawMessage
			if err := t.cl.do(cmd.Context(), "GET", "/v1/admin/apps/"+url.PathEscape(t.app)+"/releases", nil, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), asJSON, raw, func(w io.Writer) error {
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				if len(out.Releases) == 0 {
					fmt.Fprintf(w, "%s%s has no releases\n", t.prefix(), t.app)
				}
				for _, r := range out.Releases {
					revs := make([]string, 0, len(r.Revisions))
					for _, n := range r.Revisions {
						revs = append(revs, catalog.RevisionName(n))
					}
					fmt.Fprintf(w, "%s  %s  revisions %s  labels %s  %s\n", r.Version, r.CreatedAt.UTC().Format(time.RFC3339),
						orDash(strings.Join(revs, ",")), orDash(strings.Join(r.Labels, ",")), r.Note)
				}
				return nil
			})
		},
	}
	addAppFlag(c, &app)
	addJSONFlag(c, &asJSON, "print the route's body as JSON")
	return c
}

// newReleaseSheetCmd is `arbor release sheet [<version>] [--draft]
// [--app <app>] [--json]`: the capability sheet of a release
// (docs/2026-10-07-design-drafter.md §2), printed as Markdown (GET …/sheet.md), or as
// the document with --json (GET …/sheet).
func newReleaseSheetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var draft, asJSON bool
	c := &cobra.Command{
		Use:   "sheet [<version>] [--draft] [--app <app>] [--json]",
		Short: "Print an app's capability sheet: what it is, its actors and tools, who may use it, its prompts, what it needs and what its configuration sets",
		Long: `Prints an app's capability sheet as Markdown (GET …/sheet.md): what it is,
its actors and tools, who may use it, its prompts, what it needs and what its
configuration sets; a version reads that release's (default: the one the
newest revision runs), --draft the draft's configuration. --json prints the
sheet as the JSON document (GET …/sheet). The app is the project's (--app
names another).

  arbor release sheet --env prod
  arbor release sheet 1.3.0 --app care --json | jq '.sections[] | {key, title}'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			if len(args) == 1 {
				if err := domain.ParseVersion(args[0]); err != nil {
					return domain.Invalid("a release is a semver version (1.2.0)", domain.FieldDetail("version", "format.semver", args[0]))
				}
				q.Set("release", args[0])
			}
			if draft {
				q.Set("draft", "1")
			}
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			query := ""
			if len(q) > 0 {
				query = "?" + q.Encode()
			}
			a := url.PathEscape(t.app)
			if asJSON {
				var out map[string]any
				if err := t.cl.do(cmd.Context(), "GET", "/v1/admin/apps/"+a+"/sheet"+query, nil, &out); err != nil {
					return err
				}
				return printJSON(out)
			}
			raw, err := t.cl.get(cmd.Context(), "/v1/admin/apps/"+a+"/sheet.md"+query)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(raw)
			return err
		},
	}
	addAppFlag(c, &app)
	c.Flags().BoolVar(&draft, "draft", false, "read the draft's configuration when the app has a draft")
	c.Flags().BoolVar(&asJSON, "json", false, "print the sheet as the JSON document")
	return c
}

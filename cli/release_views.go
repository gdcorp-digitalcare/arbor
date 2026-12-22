package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// releaseArg is a release named on the command line: a semver version, or
// latest (and none) for the latest label's.
func releaseArg(args []string) (string, error) {
	if len(args) == 0 || args[0] == "latest" {
		return "latest", nil
	}
	if !domain.IsValidVersion(args[0]) {
		return "", domain.Invalid("a release is a semver version (1.2.0) or latest", domain.FieldDetail("version", "format.semver", args[0]))
	}
	return args[0], nil
}

// capabilitiesView is the part of GET …/view/capabilities the human form
// prints.
type capabilitiesView struct {
	Release      string                          `json:"release"`
	Revision     *int                            `json:"revision"`
	Against      string                          `json:"against"`
	Capabilities []catalog.CapabilityReading     `json:"capabilities"`
	Connections  []catalog.ConnectionRequirement `json:"connections"`
}

func newReleaseCapabilitiesCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var revision int
	var asJSON bool
	c := &cobra.Command{
		Use:   "capabilities [<version>|latest] --env <env> [--revision <n>] [--app <app>] [--json]",
		Short: "Print what a release declares against the environment's capability policy",
		Long: `Reads the capabilities view (GET /v1/admin/apps/{app}/view/capabilities
?release=V, or ?revision=N): every module the release imports or uses, and
every module the settings' capability.* name, each with whether the bundle
declares it, the policy's word on it (granted, refused, or unset: allowed
by default, but arbor:node, which needs a policy) with the setting as
written, and for a declared module how a revision of it stands (ok, absent
from the node, or refused, and why); then the connections the release
declares (uses.connections), each with its recipe, holders and scopes and
how the environment's recipe stands (present, incomplete, absent). A release (default latest, the latest
label's) is read against the live configuration; --revision reads a
revision's release against the settings it pinned. --json prints the view
as the route answers it ({app, release, revision, against,
settings_version, capabilities, connections}). The app is the project's (--app names
another).

  arbor release capabilities 1.2.0 --env prod
  arbor release capabilities --env prod --revision 31 --json | jq '.capabilities[] | select(.check != "ok")'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tgt, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			cl, name, env := tgt.cl, tgt.app, tgt.env
			q := url.Values{}
			if revision > 0 {
				if len(args) > 0 {
					return domain.Invalid("name a release or --revision, not both", domain.FieldDetail("revision", "exclusive", "a revision names its release"))
				}
				q.Set("revision", strconv.Itoa(revision))
			} else {
				v, err := releaseArg(args)
				if err != nil {
					return err
				}
				q.Set("release", v)
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", viewPath(name, "capabilities")+"?"+q.Encode(), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var v capabilitiesView
			if err := json.Unmarshal(raw, &v); err != nil {
				return domain.Internal("decode the capabilities view", err)
			}
			against := "the live configuration"
			if v.Revision != nil {
				against = fmt.Sprintf("what r%d pinned", *v.Revision)
			}
			fmt.Fprintf(out, "%s %s on %s, against %s:\n", name, v.Release, env, against)
			if len(v.Capabilities) == 0 {
				fmt.Fprintln(out, "  none declared or set")
			}
			for _, r := range v.Capabilities {
				line := fmt.Sprintf("  %s: %s", r.Name, r.State)
				if !isNull(r.Policy) {
					line += " (" + string(r.Policy) + ")"
				}
				if !r.Declared {
					line += ", not declared"
				} else if r.Check != catalog.CapabilityOK {
					line += ", " + r.Check + ": " + r.Detail
				}
				fmt.Fprintln(out, line)
			}
			printConnections(out, v.Connections)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().IntVar(&revision, "revision", 0, "read a revision's release against the settings it pinned")
	c.Flags().BoolVar(&asJSON, "json", false, "print the view as JSON")
	return c
}

// printConnections is the release's declared connections, one line each:
// the recipe, the holders, the scopes, how the recipe stands.
func printConnections(out io.Writer, cs []catalog.ConnectionRequirement) {
	if len(cs) == 0 {
		return
	}
	fmt.Fprintln(out, "Connections:")
	for _, c := range cs {
		holders := make([]string, len(c.As))
		for i, h := range c.As {
			holders[i] = string(h)
		}
		line := fmt.Sprintf("  %s: %s, held by %s", c.Name, c.Provider, strings.Join(holders, " then "))
		if c.Role != "" {
			line += " (role " + c.Role + ")"
		}
		if len(c.Scopes) > 0 {
			line += ", scopes " + strings.Join(c.Scopes, " ")
		} else {
			line += ", no scopes declared (the provider's defaults apply; declare what the app needs)"
		}
		switch c.Recipe {
		case catalog.RecipeAbsent:
			line += "; recipe absent (put it: arbor admin recipe set " + c.Provider + ")"
		case catalog.RecipeIncomplete:
			line += "; recipe incomplete (complete it: arbor admin recipe set " + c.Provider + ")"
		case "":
		default:
			line += "; recipe " + c.Recipe
		}
		if len(c.NotOffered) > 0 {
			line += "; not offered: " + strings.Join(c.NotOffered, " ")
		}
		fmt.Fprintln(out, line)
	}
}

// releaseTreeView is the part of GET …/view/release-tree the human form
// prints.
type releaseTreeView struct {
	Release string               `json:"release"`
	Entry   string               `json:"entry"`
	Files   int                  `json:"files"`
	Size    int                  `json:"size"`
	Tree    []catalog.SourceNode `json:"tree"`
}

func newReleaseTreeCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "tree [<version>|latest] --env <env> [--app <app>] [--json]",
		Short: "Print the files a release was built from, as a tree",
		Long: `Reads the release tree view (GET /v1/admin/apps/{app}/view/release-tree
?release=V): the sources a release was built from (default latest, the
latest label's), nested by directory, each file with its size and kind
(ts, md, yaml or other). A release built without its sources is
not_found.source. --json prints the view as the route answers it ({app,
release, digest, entry, files, size, tree}). The app is the project's
(--app names another). arbor pull writes a release's sources out.

  arbor release tree 1.2.0 --env prod
  arbor release tree --env prod --json | jq '.tree[].path'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tgt, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			cl, name, env := tgt.cl, tgt.app, tgt.env
			v, err := releaseArg(args)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", viewPath(name, "release-tree")+"?"+url.Values{"release": {v}}.Encode(), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var t releaseTreeView
			if err := json.Unmarshal(raw, &t); err != nil {
				return domain.Internal("decode the release tree view", err)
			}
			fmt.Fprintf(out, "%s %s on %s: %d files, %d bytes, entry %s\n", name, t.Release, env, t.Files, t.Size, t.Entry)
			printSourceNodes(out, t.Tree, "  ")
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the view as JSON")
	return c
}

func printSourceNodes(w io.Writer, nodes []catalog.SourceNode, indent string) {
	for _, n := range nodes {
		if n.Kind == catalog.SourceDir {
			fmt.Fprintf(w, "%s%s/\n", indent, n.Name)
			printSourceNodes(w, n.Children, indent+"  ")
			continue
		}
		fmt.Fprintf(w, "%s%s  %d\n", indent, n.Name, n.Size)
	}
}

// releaseDiffView is the part of GET …/view/release-diff the human form
// prints.
type releaseDiffView struct {
	From        string               `json:"from"`
	To          string               `json:"to"`
	FromSources bool                 `json:"from_sources"`
	ToSources   bool                 `json:"to_sources"`
	Files       []catalog.FileChange `json:"files"`
	Empty       bool                 `json:"empty"`
}

func newReleaseDiffCmd(cfg *cliConfig) *cobra.Command {
	var app, from string
	var asJSON bool
	c := &cobra.Command{
		Use:   "diff [<version>|latest] --env <env> [--from <version>] [--app <app>] [--json]",
		Short: "Print what changed in a release's sources since the release before it",
		Long: `Reads the release diff view (GET /v1/admin/apps/{app}/view/release-diff
?release=V&from=W): a release (default latest, the latest label's) against
the release before it by version, or --from's (--from= with nothing: against
nothing), file by file as unified diffs, beside the declaration diff (what
the manifest declares that the other did not, did differently, or no longer
does). A release built without its sources diffs as no files (from_sources,
to_sources). The human form prints the file diffs; --json prints the view as
the route answers it ({app, from, to, from_sources, to_sources, files,
declarations, empty}). The app is the project's (--app names another).

  arbor release diff 1.2.0 --env prod
  arbor release diff --env prod --from 1.0.0 --json | jq '.files[].path'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tgt, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			cl, name, env := tgt.cl, tgt.app, tgt.env
			v, err := releaseArg(args)
			if err != nil {
				return err
			}
			q := url.Values{"release": {v}}
			if cmd.Flags().Changed("from") {
				if from != "" && !domain.IsValidVersion(from) {
					return domain.Invalid("--from is a release version, or empty for nothing", domain.FieldDetail("from", "format.semver", from))
				}
				q.Set("from", from)
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", viewPath(name, "release-diff")+"?"+q.Encode(), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var d releaseDiffView
			if err := json.Unmarshal(raw, &d); err != nil {
				return domain.Internal("decode the release diff view", err)
			}
			fmt.Fprintf(out, "%s on %s: %s → %s\n", name, env, orDash(d.From), d.To)
			if d.From != "" && !d.FromSources {
				fmt.Fprintf(out, "%s was built without its sources: every file shows as added.\n", d.From)
			}
			if !d.ToSources {
				fmt.Fprintf(out, "%s was built without its sources: no files to show.\n", d.To)
			}
			if len(d.Files) == 0 {
				fmt.Fprintln(out, "No file changed.")
			}
			for _, f := range d.Files {
				fmt.Fprint(out, f.Diff)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&from, "from", "", "the release to diff against (default: the one before; empty: nothing)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the view as JSON")
	return c
}

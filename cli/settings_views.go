package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The catalog's views from the shell (docs/console-handoff.md "Catalog
// views for the console"): each leaf reads one view route, GET
// /v1/admin/apps/{app}/view/…, and prints it, its body as answered under
// --json.

// viewPath is one of app's view routes.
func viewPath(app, view string) string {
	return "/v1/admin/apps/" + url.PathEscape(app) + "/view/" + view
}

// configurationView is the part of GET …/view/configuration the human
// form prints.
type configurationView struct {
	Revision *int                   `json:"revision"`
	Release  string                 `json:"release"`
	Previous *int                   `json:"previous"`
	Draft    *struct{ Version int } `json:"draft"`
	Fields   []catalog.ConfigNode   `json:"fields"`
	Diff     []catalog.ConfigChange `json:"diff"`
}

func newSettingsTreeCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var revision int
	var draft, asJSON bool
	c := &cobra.Command{
		Use:   "tree --env <env> [--revision <n> | --draft] [--app <app>] [--json]",
		Short: "Print a revision's (or the draft's) configuration key by key: default, override, effective and home",
		Long: `Reads the configuration view (GET /v1/admin/apps/{app}/view/configuration
?revision=N, or ?draft=true): the settings schema instantiated over one
configuration, every key with its default (the bundle's, else the
schema's), its override (what the revision's pinned settings set), its
effective value (what a session on the revision runs) and its home (any,
or environment: never in a deploy's defaults), with the keys that differ
from the revision before it. Without --revision it reads the revision the
latest label names. --draft reads the draft instead: the live
configuration with each key the draft changes marked, and the draft's diff
against what is live. The human form lists the keys that hold a value;
--json prints the view as the route answers it ({app, revision, release,
settings_version, draft, previous, fields, diff}). The app is the
project's (--app names another, outside a project too).

  arbor settings tree --env play
  arbor settings tree --env play --revision 3 --json | jq '.diff'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, name, env, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			if revision > 0 {
				q.Set("revision", strconv.Itoa(revision))
			}
			if draft {
				q.Set("draft", "true")
			}
			path := viewPath(name, "configuration")
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", path, nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var v configurationView
			if err := json.Unmarshal(raw, &v); err != nil {
				return domain.Internal("decode the configuration view", err)
			}
			printConfiguration(out, name, env, v)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().IntVar(&revision, "revision", 0, "the revision (rN) to read; default: the latest label's")
	c.Flags().BoolVar(&draft, "draft", false, "read the draft's configuration instead of a revision's")
	c.Flags().BoolVar(&asJSON, "json", false, "print the view as JSON")
	c.MarkFlagsMutuallyExclusive("revision", "draft")
	return c
}

// printConfiguration prints a configuration view: each key that holds a
// value, then the diff.
func printConfiguration(w io.Writer, app, env string, v configurationView) {
	switch {
	case v.Draft != nil:
		fmt.Fprintf(w, "%s on %s, the draft (on release %s):\n", app, env, orDash(v.Release))
	case v.Revision != nil:
		fmt.Fprintf(w, "%s on %s, r%d (release %s):\n", app, env, *v.Revision, v.Release)
	}
	for _, n := range catalog.ConfigLeaves(v.Fields) {
		if isNull(n.Effective) && !n.Changed {
			continue
		}
		line := fmt.Sprintf("  %s = %s", n.Key, compactRaw(n.Effective))
		switch {
		case !isNull(n.Override) && !isNull(n.Default):
			line += " (default " + compactRaw(n.Default) + ")"
		case isNull(n.Override):
			line += " (default)"
		}
		if n.Home == catalog.HomeEnvironment {
			line += " [environment]"
		}
		if n.Changed {
			line += " → " + compactRaw(n.Pending) + " (draft)"
		}
		fmt.Fprintln(w, line)
	}
	switch {
	case v.Draft != nil:
		fmt.Fprintln(w, "The draft against what is live:")
	case v.Previous != nil:
		fmt.Fprintf(w, "Changed since r%d:\n", *v.Previous)
	default:
		fmt.Fprintln(w, "The first revision; every key is new:")
	}
	printConfigChanges(w, v.Diff)
}

// printConfigChanges prints changes, one key a line (none: "  none").
func printConfigChanges(w io.Writer, changes []catalog.ConfigChange) {
	if len(changes) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, c := range changes {
		fmt.Fprintf(w, "  %s: %s → %s\n", c.Key, shownValue(c.From), shownValue(c.To))
	}
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

func compactRaw(raw json.RawMessage) string {
	if isNull(raw) {
		return "unset"
	}
	return string(raw)
}

// driftView is the part of GET …/view/drift the human form prints.
type driftView struct {
	Revision       *int                   `json:"revision"`
	Keys           []catalog.ConfigChange `json:"keys"`
	Draft          bool                   `json:"draft"`
	PublishPending bool                   `json:"publish_pending"`
}

func newSettingsDriftCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "drift --env <env> [--app <app>] [--json]",
		Short: "Print how the live configuration differs from what the latest revision pinned",
		Long: `Reads the drift view (GET /v1/admin/apps/{app}/view/drift): the live
configuration (the defaults, the environment document and the overrides,
merged) against the settings the latest label's revision pinned. A put of
the environment document, or arbor settings override, changes the live
configuration without minting a revision, so sessions keep running what
latest pinned until the next publish: each key that differs, with the
pinned value and the live one, and whether a publish is pending (drift, or
a draft staged). --json prints the view as the route answers it ({app,
revision, pinned_settings_version, settings_version, keys, drifted, draft,
publish_pending}). The app is the project's (--app names another).

  arbor settings drift --env prod
  arbor settings drift --env prod --json | jq '.keys[].key'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, name, env, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", viewPath(name, "drift"), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var v driftView
			if err := json.Unmarshal(raw, &v); err != nil {
				return domain.Internal("decode the drift view", err)
			}
			against := "no revision (latest is not set)"
			if v.Revision != nil {
				against = "r" + strconv.Itoa(*v.Revision) + ", which latest names"
			}
			fmt.Fprintf(out, "%s on %s: the live configuration against %s:\n", name, env, against)
			printConfigChanges(out, v.Keys)
			switch {
			case v.Draft:
				fmt.Fprintf(out, "A draft is staged: arbor draft review --env %s.\n", env)
			case v.PublishPending:
				fmt.Fprintf(out, "Sessions run what latest pinned until the next publish (arbor deploy, or arbor draft publish --env %s).\n", env)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the view as JSON")
	return c
}

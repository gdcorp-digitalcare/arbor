package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// newDraftCmd is `arbor draft get|review|publish|discard --env <env>`: an
// app's pending changes (docs/2026-10-05-design-rollout.md §3, docs/2026-10-25-design-agent-cli.md
// §4), staged by arbor settings set, an evals promote or the console, read,
// reviewed and published as one revision, or discarded. The app is the
// project's, or --app's.
func newDraftCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "draft",
		Short: "An app's draft: review its staged changes, publish them as one revision, or discard them",
		Long: `The draft is an app's pending changes: the configuration as proposed (arbor
settings set stages keys into it, an experiment's conclusion stages a candidate's, the
console stages one key at a time), the code release to publish, label moves
and ingress moves. get prints it; review shows each change by key against
what is live, what blocks the publish and what it would record as warnings;
publish turns the draft into one revision and moves latest to it; discard
deletes it. The app is the project's (--app names another, outside a
project too). arbor label set latest --revision <n> undoes a publish.

` + shapeRule,
	}
	c.AddCommand(newDraftGetCmd(cfg), newDraftReviewCmd(cfg), newDraftPublishCmd(cfg), newDraftDiscardCmd(cfg))
	return c
}

// draftPath is app's draft route.
func draftPath(app string) string { return "/v1/admin/apps/" + url.PathEscape(app) + "/draft" }

// draftClient is the client of --env and the app a draft command names
// (--app, else the project's).
func draftClient(cfg *cliConfig, cmd *cobra.Command, app string) (*client, string, string, error) {
	cl, p, err := cfg.sessionClient(cmd, cfg.Env)
	if err != nil {
		return nil, "", "", err
	}
	if app == "" && p != nil {
		app = p.Name
	}
	if app == "" {
		return nil, "", "", domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app whose draft to act on"))
	}
	return cl, app, envName(cfg), nil
}

// envName is the environment a command talks to (--env, local by default).
func envName(cfg *cliConfig) string {
	if cfg.Env == "" {
		return localEnv
	}
	return cfg.Env
}

// printDraftHint names the draft's own commands after something staged
// into it.
func printDraftHint(w io.Writer, env string) {
	fmt.Fprintf(w, "Review it with arbor draft review --env %s; publish it with arbor draft publish --env %s, or drop it with arbor draft discard --env %s.\n", env, env, env)
}

func newDraftGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get --env <env> [--app <app>] [--json]",
		Short: "Print the app's draft (not_found.draft when none is pending)",
		Long: `Prints the app's draft (GET …/draft) as YAML: the configuration as proposed,
its base revision, the release, label and ingress moves, the note, and who
staged each key and when (staged). --json prints the route's body.

  arbor draft get --env play
  arbor draft get --env play --json | jq '{base_revision, release, note}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, app, _, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "GET", draftPath(app), nil, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			enc := yaml.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent(2)
			if err := enc.Encode(out); err != nil {
				return domain.Internal("render the draft", err)
			}
			return enc.Close()
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

func newDraftReviewCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "review --env <env> [--app <app>] [--json]",
		Short: "Show what publishing the app's draft would change, what blocks it and what it warns",
		Long: `Prints the draft's review (GET …/draft/review): each change by key (key:
from → to, and who staged it), the release it moves to, then what blocks the publish and what
it would record as warnings. --json prints the route's body.

  arbor draft review --env play
  arbor draft review --env play --json | jq '.changes[] | {path, from, to}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, app, env, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", draftPath(app)+"/review", nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var review draftReviewView
			if err := json.Unmarshal(raw, &review); err != nil {
				return domain.Internal("decode the draft's review", err)
			}
			fmt.Fprintf(out, "%s's draft on %s:\n", app, env)
			printReview(out, review)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

func newDraftPublishCmd(cfg *cliConfig) *cobra.Command {
	var app, note, key string
	var asJSON bool
	c := &cobra.Command{
		Use:   "publish --env <env> [--app <app>] [--note <text>] [--key <key>] [--json]",
		Short: "Publish the app's draft as one revision and move latest to it",
		Long: `Publishes the whole draft (POST …/draft/publish, --note its note) as one
revision, moves latest to it and prints it; refused when the draft's base
moved under it (conflict.draft_stale) or its review blocks it
(req.invalid.draft, each block named). A published draft writes what it
changes as the overrides document. arbor label set latest --revision <n>
moves latest back. --json prints the route's body ({revision}).
The publish goes under an Idempotency-Key (one per run, printed on stderr, or
--key): when the answer was lost, repeat the command under the same --key and
the node answers the revision the first attempt published instead of saying the
draft is gone. A publish that moved only labels and ingresses mints no revision
and keeps no key.

Example: arbor draft publish --env play --note "the cheaper model"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, app, env, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			cl, key = withKey(cl, key)
			var raw json.RawMessage
			if err := cl.do(ctx, "POST", draftPath(app)+"/publish", map[string]any{"note": note}, &raw); err != nil {
				explainRequirements(errOut, err, env)
				explainDraftRefusal(errOut, err, env)
				return keyedFailure(cmd, key, err)
			}
			printKey(cmd, key)
			if asJSON {
				return writeJSON(out, raw)
			}
			var pub struct {
				Revision struct {
					Number  int    `json:"number"`
					Release string `json:"release"`
				} `json:"revision"`
			}
			if err := json.Unmarshal(raw, &pub); err != nil {
				return domain.Internal("decode the published revision", err)
			}
			fmt.Fprintf(out, "- revision %d (bundle %s@%s) - published\n", pub.Revision.Number, app, pub.Revision.Release)
			var labels struct {
				Labels []struct {
					Label    string `json:"label"`
					Revision int    `json:"revision"`
				} `json:"labels"`
			}
			if err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(app)+"/labels", nil, &labels); err != nil {
				return err
			}
			for _, l := range labels.Labels {
				if l.Label == catalog.LabelLatest {
					fmt.Fprintf(out, "- %s -> %d\n", l.Label, l.Revision)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&note, "note", "", "a note on the publish")
	c.Flags().StringVar(&key, "key", "", keyFlagHelp)
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

func newDraftDiscardCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "discard --env <env> --yes [--app <app>] [--json]",
		Short: "Delete the app's draft (none pending is no error)",
		Long: `Deletes the app's draft (DELETE …/draft): nothing it staged is published.
Discarding none is no error. --json prints the route's body ({app,
discarded}).

  arbor draft discard --env play --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, app, env, err := draftClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var res struct {
				App       string `json:"app"`
				Discarded bool   `json:"discarded"`
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "DELETE", draftPath(app), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			if err := json.Unmarshal(raw, &res); err != nil {
				return domain.Internal("decode the discard", err)
			}
			if res.Discarded {
				fmt.Fprintf(out, "discarded %s's draft on %s\n", app, env)
			} else {
				fmt.Fprintf(out, "%s has no draft on %s: nothing discarded\n", app, env)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return destructive(c, func(*cobra.Command, []string) string {
		return "delete the app's draft and everything it staged"
	})
}

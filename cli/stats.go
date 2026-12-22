package cli

import (
	"net/url"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newStatsCmd is `arbor stats`: what an app's revisions, ingresses, actors
// or models (or, without --app, the apps or the models) have done over a
// window (GET /v1/admin/apps/{app}/stats, GET /v1/admin/stats). Actor and
// model come from the nodes' metrics, a day at most (usecase.AppStats).
func newStatsCmd(cfg *cliConfig) *cobra.Command {
	var app, by, window string
	c := &cobra.Command{
		Use:   "stats [--app <app>] [--by revision|ingress|actor|model|app] [--window 1h|24h|7d|all]",
		Short: "Show sessions, turns, errors and spend by revision, ingress or actor of an app, by model, or by app (the cost rollup), over a window",
		Long: `Shows what an app's revisions, ingresses or actors (or, without
--app, the apps or the models) have done over a window (GET
/v1/admin/apps/{app}/stats, GET /v1/admin/stats): a row per group with its
sessions, turns, steps, errors, calls, tokens and spend. Actor and model come
from the nodes' metrics (source: metrics), a day at most: each node's own
metrics since it started, kept in memory, so a node restarted shows no model
or actor spend from before the restart, while a session's meter (arbor admin
session get --session <id>) is on the session row and keeps all of it. A
metric-backed row counts no sessions of its own (its sessions are 0): the
result's sessions is the sessions the app (or every app) opened in the
window the metrics cover. Inside a project, grouping by revision, ingress
or actor reads the project's app unless --app names another.
Prints the route's body as JSON, with or without --json: {window, by, source,
total_micros, rows: [{key, sessions, turns, steps, …}]}.

  arbor stats --app care --by ingress --window 7d
  arbor stats --by app --json | jq '.rows[] | {key, turns, spend: .spend.total_micros}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if by == "" {
				by = "revision"
				if app == "" {
					by = "app"
				}
			}
			if app == "" && by != "app" && by != "model" {
				// a grouping that needs an app reads the project's, as every
				// project command does
				p, err := optionalProject()
				if err != nil {
					return err
				}
				if p != nil {
					app = p.Name
				}
			}
			path := "/v1/admin/stats"
			if app != "" {
				path = "/v1/admin/apps/" + url.PathEscape(app) + "/stats"
			} else if by != "app" && by != "model" {
				return domain.Invalid("grouping by "+by+" needs an app", domain.FieldDetail("app", "required", "--app is required outside a project"))
			}
			q := url.Values{"by": {by}}
			if window != "" {
				q.Set("window", window)
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", path+"?"+q.Encode(), nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (to group by revision, ingress or actor; default: the project's)")
	c.Flags().StringVar(&by, "by", "", "group by revision, ingress (the one a session came through) or actor (of --app), by model (of --app or every app), or by app (default: revision with --app, app without)")
	c.Flags().StringVar(&window, "window", "24h", "the window: 1h, 24h, 7d or all")
	addJSONFlag(c, new(bool), jsonAsIs)
	return c
}

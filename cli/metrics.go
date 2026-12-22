package cli

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newMetricsCmd is `arbor metrics`: the metrics component's reads
// (docs/2026-11-10-design-telemetry-read.md §3): the stored metrics (GET
// /v1/admin/metrics's names) and one metric's series (GET
// /v1/admin/metrics/series).
func newMetricsCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "metrics", Short: "List the stored metrics, or read one's series over a window filtered by its dimensions"}

	list := &cobra.Command{
		Use:   "list",
		Short: "List every stored metric with its kind, unit and dimensions",
		Long: `Lists every metric the node's metrics component holds (GET /v1/admin/metrics's
names): its name, kind (counter, gauge, histogram), unit and dimensions, the
attribute keys its series carry and arbor metrics series filters by. A node on
Redis lists every node's metrics, any other node its own. Prints {names:
[{name, kind, unit, dimensions}]}, with or without --json.

  arbor metrics list
  arbor metrics list --json | jq '.names[] | select(.kind == "gauge") | .name'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out struct {
				Names json.RawMessage `json:"names"`
			}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", "/v1/admin/metrics", nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	addJSONFlag(list, new(bool), jsonAsIs)

	var window, step, agg string
	var where []string
	series := &cobra.Command{
		Use:   "series <metric> [--window 1h] [--step 1m] [--agg rate|sum|last|mean|p50|p95|p99] [--where <dimension>=<value>]...",
		Short: "Show a stored metric's series over a window, filtered by its dimensions",
		Long: `Shows one metric's series (GET /v1/admin/metrics/series): the window back from
now in steps, each step aggregated as the metric's kind says (a counter's rate,
the default, or sum; a gauge's last, the default, or mean; a histogram's p95,
the default, p50 or p99, from its buckets), one series per attribute set, each
--where an equality filter on one of the metric's dimensions (arbor metrics
list). A node on Redis reads every node's samples, kept six hours at a
minute's resolution; any other node its own. Prints the route's body as JSON,
with or without --json: {as_of, name, kind, unit, agg, step_seconds,
dimensions, series: [{dimensions, points: [[t, v]]}]}, t in Unix seconds, the
step's end.

  arbor metrics series arbor.process.memory.rss_bytes --window 1h --step 1m --where node.id=node-a
  arbor metrics series arbor.llm.latency_seconds --agg p99 --where bundle.app=care --json | jq '.series[].points'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{"name": {args[0]}}
			for _, w := range where {
				k, v, ok := strings.Cut(w, "=")
				if !ok || k == "" {
					return domain.Invalid("a filter is dimension=value", domain.FieldDetail("where", "format", w))
				}
				q.Add(k, v)
			}
			for k, v := range map[string]string{"window": window, "step": step, "agg": agg} {
				if v != "" {
					q.Set(k, v)
				}
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", "/v1/admin/metrics/series?"+q.Encode(), nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	series.Flags().StringVar(&window, "window", "", "how far back: a duration (default 1h)")
	series.Flags().StringVar(&step, "step", "", "a point every: a duration (default the window over 60)")
	series.Flags().StringVar(&agg, "agg", "", "the aggregation: rate|sum (counter), last|mean (gauge), p50|p95|p99 (histogram); default the kind's first")
	series.Flags().StringArrayVar(&where, "where", nil, "an equality filter on a dimension, dimension=value (repeatable): node.id=node-a")
	addJSONFlag(series, new(bool), jsonAsIs)

	c.AddCommand(list, series)
	return c
}

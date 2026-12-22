package load_test

// Where a turn's time goes (docs/model.md §2.4): from what the nodes
// already measure, the histograms the driver reads from each node's GET
// /v1/admin/metrics before and after the drive (cli/soak nodeDelta).
//
//	arbor.runtime.turn.duration_seconds    a turn, from its claim to its end
//	arbor.runtime.step.duration_seconds    a committed step, from the end of the
//	                                       turn's previous commit (or the start of
//	                                       Receive) to its own commit returning
//	arbor.llm.latency_seconds              a model call
//	arbor.runtime.commit.duration_seconds  the store's CommitStep call alone
//
// A row is a metric's n, mean, p50, p95 and p99 (the quantiles from the
// histogram's buckets, so good to a bucket) and its SUM, n x mean, which is
// exact (the histogram's own sum). Sums add where counts do not: a turn has
// more than one step, a step one model call and one commit. The share is a
// sum over the sum of turn time; "per turn" is the sum over the turns, the
// figure that adds up to a turn's mean. Two rows are derived, never
// measured: the turn's time beyond its model calls and its commits, and the
// turn's time outside its steps.
//
// Not covered by any metric: what happens in the turn between the claim and
// the first step's start and between the last commit and the turn's end
// (outside the steps), and, inside a step, everything that is neither the
// model call nor the commit: loading the context, the behavior's own work,
// the stream append the commit's reply triggers (the stream store has no
// duration metric of its own: arbor.store.call.* is the SQLite store's
// alone), a tool call (arbor.tool.latency_seconds: read, and counted here,
// though this load's app has no tool). A metric that would cover the stream
// append is a duration histogram of the ephemeral store's calls by method.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// TimeRow is one row of the time table.
type TimeRow struct {
	Name    string  `json:"name"`
	Metric  string  `json:"metric"` // the metric's name, or "derived"
	N       int     `json:"n"`
	MeanMS  float64 `json:"mean_ms"`
	P50MS   float64 `json:"p50_ms,omitempty"`
	P95MS   float64 `json:"p95_ms,omitempty"`
	P99MS   float64 `json:"p99_ms,omitempty"`
	SumMS   float64 `json:"sum_ms"`
	PerTurn float64 `json:"per_turn_ms"` // the sum over the turns
	Share   float64 `json:"share_of_turn"`
}

// ToolRead is the tool-call histogram's count and sum over a window.
type ToolRead struct {
	N     int     `json:"n"`
	SumMS float64 `json:"sum_ms"`
}

// TimeTable is a run's drive phase: its rows and the tool calls counted.
type TimeTable struct {
	TurnMeanMS float64   `json:"turn_mean_ms"`
	Rows       []TimeRow `json:"rows"`
	Tool       *ToolRead `json:"tool_calls,omitempty"`
}

func distRow(name, metric string, d soak.Dist, turnN int, turnSum float64) TimeRow {
	sum := d.Mean * float64(d.N)
	return TimeRow{Name: name, Metric: metric, N: d.N, MeanMS: d.Mean, P50MS: d.P50, P95MS: d.P95, P99MS: d.P99,
		SumMS: sum, PerTurn: sum / float64(turnN), Share: sum / turnSum}
}

func derivedRow(name string, turnN int, sum, turnSum float64) TimeRow {
	return TimeRow{Name: name, Metric: "derived", N: turnN, MeanMS: sum / float64(turnN), SumMS: sum, PerTurn: sum / float64(turnN), Share: sum / turnSum}
}

// timeTable is the table of a report's drive phase; nil when no turn was
// counted. tool is the tool calls read over the run, nil when not read.
func timeTable(rep *soak.LoadReport, tool *ToolRead) *TimeTable {
	n := rep.Drive.Node
	if n.TurnMS.N == 0 {
		return nil
	}
	turnN := n.TurnMS.N
	turnSum := n.TurnMS.Mean * float64(turnN)
	if turnSum <= 0 {
		return nil
	}
	llm := distRow("model call", telemetry.MetricLLMLatency, n.LLMMS, turnN, turnSum)
	commit := distRow("commit", telemetry.MetricRuntimeCommitTime, n.CommitMS, turnN, turnSum)
	step := distRow("step", telemetry.MetricRuntimeStepTime, n.StepMS, turnN, turnSum)
	return &TimeTable{TurnMeanMS: n.TurnMS.Mean, Tool: tool, Rows: []TimeRow{
		distRow("turn", telemetry.MetricRuntimeTurnTime, n.TurnMS, turnN, turnSum),
		llm, commit, step,
		derivedRow("rest of the turn (turn - model call - commit)", turnN, turnSum-llm.SumMS-commit.SumMS, turnSum),
		derivedRow("outside the steps (turn - step)", turnN, turnSum-step.SumMS, turnSum),
	}}
}

// line is the table's sentence: of a turn's mean, the model call, the
// commits and the rest.
func (t *TimeTable) line() string {
	r := t.Rows
	return fmt.Sprintf("of a turn's mean of %.2f ms: the model call %.2f ms, the commits %.2f ms, the rest %.2f ms",
		t.TurnMeanMS, r[1].PerTurn, r[2].PerTurn, r[4].PerTurn)
}

func msDuration(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// timeMarkdown is the Markdown of every run's table, a section per
// configuration (in the order of gs), each followed by a line per run that
// says it in a sentence.
func timeMarkdown(gs []*group) string {
	var b strings.Builder
	var lines []string
	flush := func() {
		if len(lines) > 0 {
			b.WriteString("\n" + strings.Join(lines, "\n") + "\n")
			lines = nil
		}
	}
	current := ""
	started := false
	for _, g := range gs {
		for _, r := range g.runs {
			if r.Time == nil {
				continue
			}
			if g.config != current {
				flush()
				if !started {
					started = true
					b.WriteString("\n## Where a turn's time goes\n\nFrom the nodes' own histograms over the drive phase (the metrics are named in tests/load/timetable_test.go); a quantile is good to its histogram bucket, a sum (n x mean) is exact. Per turn is a row's sum over the turns, so the rows add to the turn's mean; the share is of the sum of turn time. The two derived rows are differences of sums, not measured.\n")
				}
				current = g.config
				fmt.Fprintf(&b, "\n### Time of a turn: %s\n\n", g.config)
				b.WriteString("| load | run | row | metric | n | mean ms | p50 | p95 | p99 | sum ms | per turn ms | share of turn |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
			}
			load := fmt.Sprintf("%d x %d, %s", g.sessions, g.turns, latencyName(msDuration(g.latencyMS)))
			for _, row := range r.Time.Rows {
				if row.Metric == "derived" {
					fmt.Fprintf(&b, "| %s | %d | %s | derived | %d | %.2f | | | | %.0f | %.2f | %.0f%% |\n", load, r.Run, row.Name, row.N, row.MeanMS, row.SumMS, row.PerTurn, 100*row.Share)
					continue
				}
				fmt.Fprintf(&b, "| %s | %d | %s | %s | %d | %.2f | %.2f | %.2f | %.2f | %.0f | %.2f | %.0f%% |\n", load, r.Run, row.Name, row.Metric, row.N, row.MeanMS, row.P50MS, row.P95MS, row.P99MS, row.SumMS, row.PerTurn, 100*row.Share)
			}
			tool := "tool calls (arbor.tool.latency_seconds): not read"
			if r.Time.Tool != nil {
				tool = fmt.Sprintf("tool calls (arbor.tool.latency_seconds) over the run: %d, %.2f ms in all", r.Time.Tool.N, r.Time.Tool.SumMS)
			}
			lines = append(lines, fmt.Sprintf("- %s, %s, run %d: %s; %s", g.config, load, r.Run, r.Time.line(), tool))
		}
	}
	flush()
	return b.String()
}

// readToolCalls is the tool-call histogram's count and sum (as ms) in each
// node's own GET /v1/admin/metrics, added over nodes and series.
func readToolCalls(ctx context.Context, nodes []*arbortest.Node) (ToolRead, error) {
	var out ToolRead
	for _, n := range nodes {
		who := n.Identity("time-reader", domain.AudienceEmployee, domain.ScopeAdminRead)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+"/v1/admin/metrics", nil)
		if err != nil {
			return out, err
		}
		req.Header.Set("Authorization", "Bearer "+who.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return out, fmt.Errorf("read %s's metrics: %w", n.App.Cfg.NodeID, err)
		}
		var got struct {
			Metrics []telemetry.Metric `json:"metrics"`
		}
		err = json.NewDecoder(resp.Body).Decode(&got)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			return out, fmt.Errorf("read %s's metrics: %s, %v", n.App.Cfg.NodeID, resp.Status, err)
		}
		for _, m := range got.Metrics {
			if m.Name == telemetry.MetricToolLatency {
				out.N += int(m.Count)
				out.SumMS += m.Value * 1000
			}
		}
	}
	return out, nil
}

package soak

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// writeLoad writes load.md and load.json under OutDir.
func writeLoad(rep *LoadReport, opts LoadOptions) error {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "load.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	var b strings.Builder
	LoadMarkdown(&b, rep)
	return os.WriteFile(filepath.Join(opts.OutDir, "load.md"), []byte(b.String()), 0o644)
}

func fmtDist(d Dist) string {
	if d.N == 0 {
		return "none observed"
	}
	s := fmt.Sprintf("p50 %.2f, p95 %.2f, p99 %.2f", d.P50, d.P95, d.P99)
	if d.Max > 0 {
		s += fmt.Sprintf(", max %.2f", d.Max)
	}
	return s + fmt.Sprintf(" ms (mean %.2f, n %d)", d.Mean, d.N)
}

// LoadMarkdown renders a load report: the method first, then each number
// with where it came from.
func LoadMarkdown(w io.Writer, r *LoadReport) {
	title := r.Label
	if title == "" {
		title = r.App
	}
	fmt.Fprintf(w, "# Load: %s\n\n", title)
	fmt.Fprintf(w, "- app %s, %d session(s) x %d turns, %d follower(s), as %s, started %s\n- node(s): %s\n\n",
		r.App, r.Sessions, r.TurnsPerSession, r.Followers, r.Subject, r.StartedAt.Format("2006-01-02 15:04:05Z"), strings.Join(r.Servers, ", "))
	fmt.Fprintf(w, "## Method\n\n")
	for _, m := range r.Method {
		fmt.Fprintf(w, "- %s\n", m)
	}
	fmt.Fprintf(w, "\n## Open (all sessions at once)\n\n| number | value | source |\n|---|---|---|\n")
	fmt.Fprintf(w, "| sessions opened | %d in %.2f s (boot turns done at %.2f s) | driver's clock |\n", r.Opened, r.OpenSeconds, r.Open.Seconds)
	fmt.Fprintf(w, "| opens/s | %.1f | driver's clock |\n", r.OpensPerSec)
	fmt.Fprintf(w, "| open latency | %s | driver's clock |\n", fmtDist(r.OpenMS))
	phaseRows(w, r.Open)

	fmt.Fprintf(w, "\n## Drive (every session's turns, sessions in parallel)\n\n| number | value | source |\n|---|---|---|\n")
	fmt.Fprintf(w, "| wall time | %.2f s | driver's clock |\n", r.Drive.Seconds)
	fmt.Fprintf(w, "| posts | %d, %.1f/s | driver's clock |\n", r.Posts, r.PostsPerSec)
	fmt.Fprintf(w, "| post latency | %s | driver's clock |\n", fmtDist(r.PostMS))
	fmt.Fprintf(w, "| replies | %d, %.1f/s; %d timed out | driver's clock |\n", r.Replies, r.RepliesPerSec, r.Timeouts)
	fmt.Fprintf(w, "| turn latency (post to reply frame) | %s | driver's clock |\n", fmtDist(r.TurnMS))
	phaseRows(w, r.Drive)

	fmt.Fprintf(w, "\n## Followers\n\n| number | value | source |\n|---|---|---|\n")
	fmt.Fprintf(w, "| followers | %d, %d frames, %d matched to their ledger rows | driver |\n", r.Lag.Followers, r.Lag.Frames, r.Lag.Matched)
	fmt.Fprintf(w, "| delivery lag (receive minus commit) | %s | driver's clock minus the node's |\n", fmtDist(r.Lag.MS))

	if len(r.Errors) > 0 {
		fmt.Fprintf(w, "\n## Errors\n\n")
		for _, e := range r.Errors {
			fmt.Fprintf(w, "- %s\n", e)
		}
	}
}

func phaseRows(w io.Writer, p Phase) {
	src := "node: GET /v1/admin/metrics delta"
	exits := make([]string, 0, len(p.Node.TurnsByExit))
	for k := range p.Node.TurnsByExit {
		exits = append(exits, k)
	}
	sort.Strings(exits)
	var by []string
	for _, k := range exits {
		by = append(by, fmt.Sprintf("%s %.0f", k, p.Node.TurnsByExit[k]))
	}
	fmt.Fprintf(w, "| turns | %.0f, %.1f/s (%s) | %s, arbor.runtime.turns |\n", p.Node.Turns, p.TurnsPerSec, strings.Join(by, ", "), src)
	fmt.Fprintf(w, "| steps | %.0f, %.1f steps/s | %s, arbor.meter.steps |\n", p.Node.Steps, p.StepsPerSec, src)
	fmt.Fprintf(w, "| commits | %.0f, %.1f/s | %s, arbor.runtime.commit.duration_seconds count |\n", p.Node.Commits, p.CommitsPerSec, src)
	fmt.Fprintf(w, "| step latency (start to commit) | %s | %s, arbor.runtime.step.duration_seconds buckets |\n", fmtDist(p.Node.StepMS), src)
	fmt.Fprintf(w, "| commit latency | %s | %s, arbor.runtime.commit.duration_seconds buckets |\n", fmtDist(p.Node.CommitMS), src)
	fmt.Fprintf(w, "| turn duration | mean %.2f ms over %d | %s, arbor.runtime.turn.duration_seconds |\n", p.Node.TurnMS.Mean, p.Node.TurnMS.N, src)
	fmt.Fprintf(w, "| model call | mean %.2f ms over %d | %s, arbor.llm.latency_seconds |\n", p.Node.LLMMS.Mean, p.Node.LLMMS.N, src)
}

// LoadSummary is the run's headline numbers for stdout.
func LoadSummary(w io.Writer, r *LoadReport) {
	fmt.Fprintf(w, "load %s: %d sessions x %d turns on %d node(s)\n", r.Label, r.Sessions, r.TurnsPerSession, len(r.Servers))
	fmt.Fprintf(w, "  open   %d in %.2fs, %.1f/s, %s\n", r.Opened, r.OpenSeconds, r.OpensPerSec, fmtDist(r.OpenMS))
	fmt.Fprintf(w, "  drive  %d posts %.1f/s, %d replies %.1f/s, %d timeouts; turn %s\n", r.Posts, r.PostsPerSec, r.Replies, r.RepliesPerSec, r.Timeouts, fmtDist(r.TurnMS))
	fmt.Fprintf(w, "  node   %.1f turns/s, %.1f steps/s, %.1f commits/s; step %s; commit %s\n", r.Drive.TurnsPerSec, r.Drive.StepsPerSec, r.Drive.CommitsPerSec, fmtDist(r.Drive.Node.StepMS), fmtDist(r.Drive.Node.CommitMS))
	fmt.Fprintf(w, "  follow %d frames, lag %s\n", r.Lag.Frames, fmtDist(r.Lag.MS))
	for _, e := range r.Errors {
		fmt.Fprintf(w, "  error: %s\n", e)
	}
}

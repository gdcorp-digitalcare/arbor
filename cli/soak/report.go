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

// writeReport writes report.md and report.json under OutDir.
func writeReport(res *Result, opts Options) error {
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "report.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	var b strings.Builder
	Markdown(&b, res, opts)
	return os.WriteFile(filepath.Join(opts.OutDir, "report.md"), []byte(b.String()), 0o644)
}

func dollars(micros int64) string { return fmt.Sprintf("$%.4f", float64(micros)/1e6) }

func secs(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) }

// Markdown renders the full report.
func Markdown(w io.Writer, res *Result, opts Options) {
	fmt.Fprintf(w, "# Soak: %s\n\n", res.App)
	fmt.Fprintf(w, "- server: %s (as %s)\n- sessions: %d, turns offered: %d, stop at %d micros, live: %v\n- snapshots: `%s/<session>/`\n\n",
		opts.Server, res.Subject, len(res.Sessions), len(opts.Turns), opts.StopMicros, opts.Live, res.OutDir)
	for _, s := range res.Sessions {
		fmt.Fprintf(w, "## Session %s\n\n", s.SessionID)
		fmt.Fprintf(w, "- turns %d, replies %d, spent %s", s.Turns, s.Replies, dollars(s.SpentMicros))
		if s.BudgetMicros > 0 {
			fmt.Fprintf(w, " of a %s budget", dollars(s.BudgetMicros))
		}
		fmt.Fprintf(w, "\n- reply latency p50 %s, max %s\n", secs(s.LatencyP50MS), secs(s.LatencyMaxMS))
		if s.Stopped != "" {
			fmt.Fprintf(w, "- stopped: %s\n", s.Stopped)
		}
		fmt.Fprintf(w, "- entry-agent prefix stability: mean %.3f over %d consecutive calls, %d breaks (< %.2f)\n",
			s.MeanStab, max(len(s.Exchanges)-1, 0), s.PrefixBreaks, PrefixBreakRatio)
		if s.Largest != nil {
			fmt.Fprintf(w, "- largest exchange: %s (turn %d, e%d s%d, %d request bytes)\n", s.Largest.Ref, s.Largest.Turn, s.Largest.Epoch, s.Largest.Step, s.Largest.RequestBytes)
		}

		fmt.Fprintf(w, "\n### Findings\n\n")
		if len(s.Findings) == 0 {
			fmt.Fprintf(w, "None.\n")
		}
		for _, f := range s.Findings {
			fmt.Fprintf(w, "- **%s**: %s\n", f.Kind, f.Message)
		}

		fmt.Fprintf(w, "\n### Turns\n\n| # | outcome | latency | cost | spent after | llm calls (entry) | tool calls | steps |\n|---|---|---|---|---|---|---|---|\n")
		for _, t := range s.PerTurn {
			fmt.Fprintf(w, "| %d | %s | %s | %d | %d | %d (%d) | %d | %d |\n", t.N, orDash(t.Outcome), secs(t.LatencyMS), t.CostMicros, t.SpentMicros, t.LLMCalls, t.EntryLLMCalls, t.ToolCalls, t.Steps)
		}

		fmt.Fprintf(w, "\n### Ledger events\n\n")
		writeCounts(w, s.Events)
		fmt.Fprintf(w, "\n### Messages\n\n")
		writeCounts(w, s.Messages)

		fmt.Fprintf(w, "\n### Entry-agent exchanges\n\n")
		if len(s.Exchanges) == 0 {
			fmt.Fprintf(w, "None recorded (the exchanges knob may be off).\n")
		} else {
			fmt.Fprintf(w, "| turn | e/s | purpose | request bytes | items bytes | shared prefix | stability | instructions | latency |\n|---|---|---|---|---|---|---|---|---|\n")
			for _, x := range s.Exchanges {
				instr := "same"
				if x.InstructionsChanged {
					instr = "**changed**"
				}
				fmt.Fprintf(w, "| %d | e%d s%d | %s | %d | %d | %d | %.3f | %s | %s |\n", x.Turn, x.Epoch, x.Step, x.Purpose, x.RequestBytes, x.ItemsBytes, x.SharedPrefix, x.Stability, instr, secs(x.LatencyMS))
			}
		}
		fmt.Fprintln(w)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func writeCounts(w io.Writer, m map[string]int) {
	if len(m) == 0 {
		fmt.Fprintf(w, "None.\n")
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "- %s: %d\n", k, m[k])
	}
}

// Summary prints the short version: a few lines per session and its
// findings.
func Summary(w io.Writer, res *Result) {
	for _, s := range res.Sessions {
		fmt.Fprintf(w, "session %s: %d turns, %d replies, spent %s, latency p50 %s max %s, prefix stability %.3f (%d breaks)\n",
			s.SessionID, s.Turns, s.Replies, dollars(s.SpentMicros), secs(s.LatencyP50MS), secs(s.LatencyMaxMS), s.MeanStab, s.PrefixBreaks)
		if s.Stopped != "" {
			fmt.Fprintf(w, "  stopped: %s\n", s.Stopped)
		}
		if len(s.Findings) == 0 {
			fmt.Fprintf(w, "  no findings\n")
		}
		for _, f := range s.Findings {
			fmt.Fprintf(w, "  FINDING %s: %s\n", f.Kind, f.Message)
		}
	}
	fmt.Fprintf(w, "report: %s\n", filepath.Join(res.OutDir, "report.md"))
}

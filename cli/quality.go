package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// `arbor quality` (docs/2026-11-08-design-eval-v2.md, docs/2026-10-04-design-resource.md §7):
// the quality module's routes under /v1/apps/{app}/m/quality from the
// shell, area then entity then verb: eval, benchmark, case, experiment,
// probe. Every leaf takes --json (the route's body); a list pages with
// --limit and --after. The CI entry is `arbor quality benchmark run`,
// which exits non-zero when a replay could not run.

// CodeQualityFailed is how a run's command ends when the run failed or a
// replay could not run (exit 1).
const CodeQualityFailed = "quality.failed"

func newQualityCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "quality",
		Short: "An app's quality on an environment: evals and grades, benchmarks, cases, experiments, probes",
		Long: `The quality module's routes (/v1/apps/{app}/m/quality) from the shell.
An eval is a question asked of any ledger (a matcher, checks, a judge); a
grade its verdict on one moment. A case is a kept slice of a session (its
prefix, the original's grades) with one owner, an experiment or a
benchmark; keeping it into another copies it. A benchmark is the standing
owner, run against each new revision. An experiment is a base revision,
numbered candidates (an overlay on the base each), its cases (each tuning
or held out), the evals it decides by: run it, read
the summary, drop what did not work, propose again, run its holdout once,
conclude by promoting a candidate into the draft or abandoning it. A probe
is the ad hoc what-if at one point of a live session; keep it as a case or
formalize it as an experiment. --app defaults to the project's. The --env's
credentials must be an operator's.`,
	}
	es := &cobra.Command{Use: "eval", Short: "Write, read and delete evals; grade a session by one; read its grades"}
	es.AddCommand(newEvalSetCmd(cfg), newEvalListCmd(cfg), newEvalGetCmd(cfg), newEvalRmCmd(cfg), newEvalGradeCmd(cfg), newEvalGradesCmd(cfg), newEvalMatchesCmd(cfg))
	bs := &cobra.Command{Use: "benchmark", Short: "Benchmarks: the standing owners of cases, run against each new revision"}
	bcases := &cobra.Command{Use: "case", Short: "A benchmark's cases: add (keep copies into it), rm, list, mark"}
	bcases.AddCommand(newBenchmarkCaseAddCmd(cfg), newBenchmarkCaseRmCmd(cfg), newBenchmarkCaseListCmd(cfg), newBenchmarkCaseMarkCmd(cfg))
	bs.AddCommand(newBenchmarkSetCmd(cfg), newBenchmarkListCmd(cfg), newBenchmarkGetCmd(cfg), newBenchmarkRmCmd(cfg), bcases,
		newBenchmarkRunCmd(cfg), newBenchmarkRunsCmd(cfg),
		newBenchmarkHistoryCmd(cfg), newBenchmarkHeatmapCmd(cfg), cancelCmd(cfg, "benchmarks"))
	cs := &cobra.Command{Use: "case", Short: "List, read, delete cases; keep one into another owner"}
	cs.AddCommand(newCaseListCmd(cfg), newCaseGetCmd(cfg), newCaseRmCmd(cfg), newCaseKeepCmd(cfg), newCaseAddCmd(cfg))
	gather := &cobra.Command{Use: "gather", Short: "An experiment's gather: store it (set), run it (run)"}
	gather.AddCommand(newExperimentGatherCmd(cfg), newExperimentGatherRunCmd(cfg))
	xs := &cobra.Command{Use: "experiment", Short: "Experiments: their candidates, gather, runs, holdout and conclusion"}
	cands := &cobra.Command{Use: "candidate", Short: "Propose, drop, restore and list an experiment's candidates"}
	cands.AddCommand(newCandidateAddCmd(cfg), newCandidateStatusCmd(cfg, "drop"), newCandidateStatusCmd(cfg, "restore"), newCandidateListCmd(cfg))
	xcases := &cobra.Command{Use: "case", Short: "An experiment's cases: list them, hold one out (or tune on it again)"}
	xcases.AddCommand(newExperimentCaseListCmd(cfg), newExperimentCaseHoldCmd(cfg))
	xs.AddCommand(newExperimentAddCmd(cfg), newExperimentListCmd(cfg), newExperimentGetCmd(cfg), newExperimentRmCmd(cfg), cands,
		gather, newExperimentSkipCmd(cfg), newExperimentRunCmd(cfg, false), newExperimentRunCmd(cfg, true), newExperimentRunsCmd(cfg),
		newExperimentReportCmd(cfg), newExperimentConcludeCmd(cfg), xcases,
		cancelCmd(cfg, "experiments"))
	ps := &cobra.Command{Use: "probe", Short: "Probe a live session; keep the point as a case, or formalize it as an experiment"}
	ps.AddCommand(newProbeAddCmd(cfg), newProbeListCmd(cfg), newProbeGetCmd(cfg), newProbeRmCmd(cfg), newProbeKeepCmd(cfg), newProbeFormalizeCmd(cfg))
	ms := &cobra.Command{Use: "monitor", Short: "Monitors: evals run over live sessions by a filter, a sample and a trigger"}
	ms.AddCommand(newMonitorSetCmd(cfg), newMonitorListCmd(cfg), newMonitorGetCmd(cfg), newMonitorRmCmd(cfg),
		newMonitorPauseCmd(cfg, true), newMonitorPauseCmd(cfg, false), newMonitorMatchesCmd(cfg, "due"), newMonitorMatchesCmd(cfg, "graded"))
	c.AddCommand(es, bs, cs, xs, ps, ms)
	return c
}

// evalClient is the command's client and the app it names (--app, else
// the project's).
func evalClient(cfg *cliConfig, cmd *cobra.Command, app string) (*client, string, error) {
	cl, p, err := cfg.sessionClient(cmd, cfg.Env)
	if err != nil {
		return nil, "", err
	}
	if app == "" && p != nil {
		app = p.Name
	}
	if app == "" {
		return nil, "", domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app whose quality to read"))
	}
	return cl, app, nil
}

func evalPath(app, rest string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/m/quality" + rest
}

// flagInvalid is a malformed flag refused as the request the command will
// not make: req.invalid (exit 2), never the exit 1 a run keeps for a
// replay that could not run.
func flagInvalid(flag, reason string) error {
	return domain.Invalid(reason, domain.FieldDetail(flag, "format", reason))
}

// untilBody reads --until: reply | turn | rest | close | none | steps:N
// (reply:N and turn:N name their backstop).
func untilBody(s string) (map[string]any, error) {
	kind, n, hasN := strings.Cut(s, ":")
	u := map[string]any{"kind": kind}
	switch kind {
	case "steps", "reply", "turn", "rest", "close", "none":
	default:
		return nil, flagInvalid("until", fmt.Sprintf("--until %q: reply | turn | rest | close | none | steps:N", s))
	}
	if hasN {
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil || v < 1 {
			return nil, flagInvalid("until", fmt.Sprintf("--until %q: N is a count of steps, 1 or more", s))
		}
		u["steps"] = v
	} else if kind == "steps" {
		return nil, flagInvalid("until", "--until steps:N names N")
	}
	return u, nil
}

// evalOverlay reads --overlay, each --prompt (session fork's form) and
// each --set key=value over them (a flat key of the configuration; the
// value JSON when it parses, else a string; key= with nothing is null, the
// key removed from the base revision's document).
func evalOverlay(in io.Reader, path string, prompts, sets []string) (map[string]any, error) {
	o, err := overlayBody(in, path, prompts)
	if err != nil {
		return nil, flagInvalid("overlay", err.Error())
	}
	if len(sets) == 0 {
		return o, nil
	}
	pairs, err := parsePairs(sets, nil)
	if err != nil {
		return nil, flagInvalid("set", err.Error())
	}
	if o == nil {
		o = map[string]any{}
	}
	for _, pr := range pairs {
		o[pr.key] = pr.value
	}
	return o, nil
}

// overlayKeysHelp names the flat keys a candidate or a probe may set.
const overlayKeysHelp = `key=value: a flat key of the configuration (actor.front.model.model=m2,
prompt.style='{"text": "..."}', tool.lookup.description=..., var.TONE=warm),
over --overlay's and --prompt's (repeatable)`

// overlayFlags are the flags an overlay is written with.
type overlayFlags struct {
	file    string
	prompts []string
	sets    []string
}

func (o *overlayFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&o.file, "overlay", "", "the overlay, a JSON object of flat keys: a file, or - for stdin")
	c.Flags().StringArrayVar(&o.prompts, "prompt", nil, "id=file: a prompt's text from a file (repeatable)")
	c.Flags().StringArrayVar(&o.sets, "set", nil, overlayKeysHelp)
}

func (o *overlayFlags) body(cmd *cobra.Command) (map[string]any, error) {
	return evalOverlay(cmd.InOrStdin(), o.file, o.prompts, o.sets)
}

// textOrFile reads a flag that is a text, or @file: the file's text.
func textOrFile(flag, v string) (string, error) {
	if !strings.HasPrefix(v, "@") {
		return v, nil
	}
	b, err := os.ReadFile(v[1:])
	if err != nil {
		return "", flagInvalid(flag, fmt.Sprintf("--%s %s: %v", flag, v, err))
	}
	return strings.TrimSpace(string(b)), nil
}

// interceptsBody reads each --intercept (session fork's form).
func interceptsBody(rows []string) ([]map[string]any, error) {
	var out []map[string]any
	for _, s := range rows {
		row, err := interceptRow(s)
		if err != nil {
			return nil, flagInvalid("intercept", err.Error())
		}
		out = append(out, row)
	}
	return out, nil
}

// objectiveBody reads --objective: comma-separated eval=weight pairs (an
// eval's floor as eval=weight/floor) and cost=weight, each a number from 0
// to 1 (the module checks the range).
func objectiveBody(s string) (map[string]any, error) {
	if s == "" {
		return nil, nil
	}
	o := map[string]any{}
	var terms []map[string]any
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		w, floor, hasFloor := strings.Cut(v, "/")
		f, err := strconv.ParseFloat(w, 64)
		if !ok || k == "" || err != nil {
			return nil, flagInvalid("objective", fmt.Sprintf("--objective %q: eval=weight[/floor],...,cost=weight, each a number from 0 to 1", s))
		}
		if k == "cost" {
			o["cost_weight"] = f
			continue
		}
		t := map[string]any{"eval": k, "weight": f}
		if hasFloor {
			fl, err := strconv.ParseFloat(floor, 64)
			if err != nil {
				return nil, flagInvalid("objective", fmt.Sprintf("--objective %s: the floor %q is not a number", k, floor))
			}
			t["floor"] = fl
		}
		terms = append(terms, t)
	}
	o["evals"] = terms
	return o, nil
}

// policyFlags are a run's policy's flags.
type policyFlags struct {
	parallel, repeat int
	keep, failFast   bool
	cellTimeout      time.Duration
	backstop         int64
}

func (p *policyFlags) add(c *cobra.Command) {
	c.Flags().IntVar(&p.parallel, "parallel", 0, "replays at once (default the module's, 4)")
	c.Flags().IntVar(&p.repeat, "repeat", 0, "replays of each cell, each under its own seed (default 1, at most 20)")
	c.Flags().BoolVar(&p.keep, "keep", false, "keep the replays (archived) instead of purging them once graded")
	c.Flags().BoolVar(&p.failFast, "fail-fast", false, "fail the run at the first replay that cannot start")
	c.Flags().DurationVar(&p.cellTimeout, "cell-timeout", 0, `how long a replay may take to reach its end before its cell fails "timeout" (default the module's, 5m)`)
	c.Flags().Int64Var(&p.backstop, "backstop", 0, "the step cap behind a reply or a turn until whose case names none (default the module's, 8)")
}

func (p *policyFlags) body() (map[string]any, error) {
	if p.cellTimeout < 0 {
		return nil, flagInvalid("cell-timeout", "--cell-timeout is a duration, 0 (the default, 5m) or more")
	}
	out := map[string]any{}
	if p.parallel != 0 {
		out["parallel"] = p.parallel
	}
	if p.repeat != 0 {
		out["repeat"] = p.repeat
	}
	if p.keep {
		out["keep"] = true
	}
	if p.failFast {
		out["fail_fast"] = true
	}
	if p.cellTimeout > 0 {
		out["cell_timeout"] = p.cellTimeout.String()
	}
	if p.backstop != 0 {
		out["backstop"] = p.backstop
	}
	return out, nil
}

// spaceBody reads --space: comma-separated keys or prefixes.
func spaceBody(s string) []string {
	if s == "" {
		return nil
	}
	keys := strings.Split(s, ",")
	for i, k := range keys {
		keys[i] = strings.TrimSpace(k)
	}
	return keys
}

// pageFlags are a listing's --limit and --after.
type pageFlags struct {
	limit int
	after string
}

func (p *pageFlags) add(c *cobra.Command) {
	c.Flags().IntVar(&p.limit, "limit", 0, "items on the page (default and at most 500)")
	c.Flags().StringVar(&p.after, "after", "", "the next a page printed: the page after it")
}

func (p *pageFlags) query(q url.Values) string {
	if p.limit > 0 {
		q.Set("limit", strconv.Itoa(p.limit))
	}
	if p.after != "" {
		q.Set("after", p.after)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// listPage reads a paged listing into its items and next, printing the
// route's body under --json.
func listPage[T any](cmd *cobra.Command, cl *client, path string, asJSON bool) ([]T, string, bool, error) {
	var raw json.RawMessage
	if err := cl.do(cmd.Context(), "GET", path, nil, &raw); err != nil {
		return nil, "", false, err
	}
	if asJSON {
		return nil, "", true, writeJSON(cmd.OutOrStdout(), raw)
	}
	var page struct {
		Items []T    `json:"items"`
		Next  string `json:"next"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", false, domain.Internal("read the listing", err)
	}
	return page.Items, page.Next, false, nil
}

// printNext says when more is left.
func printNext(w io.Writer, next string) {
	if next != "" {
		fmt.Fprintf(w, "more: --after %s\n", next)
	}
}

// show prints a route's answer: its JSON under --json, else what human
// makes of it.
func show[T any](cmd *cobra.Command, raw json.RawMessage, asJSON bool, human func(io.Writer, T)) error {
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, raw)
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return domain.Internal("read the answer", err)
	}
	human(out, v)
	return nil
}

// call sends one request and shows its answer.
func call[T any](cmd *cobra.Command, cl *client, method, path string, body any, asJSON bool, human func(io.Writer, T)) error {
	var raw json.RawMessage
	if err := cl.do(cmd.Context(), method, path, body, &raw); err != nil {
		return err
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	return show(cmd, raw, asJSON, human)
}

func appFlag(c *cobra.Command, app *string) {
	c.Flags().StringVar(app, "app", "", "the app (default: the project's)")
}

func jsonFlag(c *cobra.Command, asJSON *bool, what string) {
	c.Flags().BoolVar(asJSON, "json", false, "print "+what+" as JSON")
}

// ---- the wire shapes -------------------------------------------------------------------------

type qCase struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Origin struct {
		Prefix  string `json:"prefix"`
		Session string `json:"session"`
		At      int64  `json:"at"`
	} `json:"origin"`
	Slice *struct {
		From int64 `json:"from"`
		To   int64 `json:"to"`
	} `json:"slice"`
	Grades []evalGrade `json:"grades"`
	Until  struct {
		Kind  string `json:"kind"`
		Steps int64  `json:"steps"`
	} `json:"until"`
	Source *struct {
		Probe string `json:"probe"`
	} `json:"source"`
	Holdout    bool   `json:"holdout"`
	Experiment string `json:"experiment"`
	Benchmark  string `json:"benchmark"`
}

func (c qCase) origin() string {
	switch {
	case c.Origin.Session != "":
		return fmt.Sprintf("%s@%d", c.Origin.Session, c.Origin.At)
	case c.Origin.Prefix != "":
		return "prefix " + c.Origin.Prefix[:min(12, len(c.Origin.Prefix))]
	}
	return "fresh"
}

func printCase(w io.Writer, c qCase) {
	fmt.Fprintf(w, "case %s  %s  from %s  until %s", c.ID, c.Name, c.origin(), c.Until.Kind)
	if c.Until.Steps > 0 {
		fmt.Fprintf(w, ":%d", c.Until.Steps)
	}
	fmt.Fprintln(w)
	if c.Slice != nil {
		fmt.Fprintf(w, "  the original's slice %d..%d\n", c.Slice.From, c.Slice.To)
	}
	for _, g := range c.Grades {
		v := "-"
		if g.Value != nil {
			v = fmt.Sprintf("%.2f", *g.Value)
		}
		fmt.Fprintf(w, "  graded %s by version %d\n", v, g.Version)
	}
}

type qArm struct {
	Name      string          `json:"name"`
	Revision  int             `json:"revision"`
	Candidate string          `json:"candidate"`
	Overlay   json.RawMessage `json:"overlay"`
}

type qRun struct {
	ID         string          `json:"id"`
	Label      string          `json:"label"`
	Benchmark  string          `json:"benchmark"`
	Experiment string          `json:"experiment"`
	Holdout    bool            `json:"holdout"`
	Cases      []string        `json:"cases"`
	Arms       []qArm          `json:"arms"`
	Status     string          `json:"status"`
	Error      string          `json:"error"`
	Evals      map[string]int  `json:"evals"`
	Space      []string        `json:"space"`
	Summary    json.RawMessage `json:"summary"`
	Created    time.Time       `json:"created_at"`
}

func (r qRun) final() bool {
	return r.Status == "done" || r.Status == "failed" || r.Status == "cancelled"
}

type qEvalSummary struct {
	Eval    string  `json:"eval"`
	Count   int     `json:"count"`
	Mean    float64 `json:"mean"`
	Ungrad  int     `json:"ungraded"`
	Unfired int     `json:"unfired"`
	Fired   *struct {
		N  int `json:"n"`
		Of int `json:"of"`
	} `json:"fired"`
}

type qSummary struct {
	Cells int `json:"cells"`
	Done  int `json:"done"`
	Arms  []struct {
		Arm        string         `json:"arm"`
		Revision   int            `json:"revision"`
		Cells      int            `json:"cells"`
		Done       int            `json:"done"`
		Failed     int            `json:"failed"`
		CostMicros int64          `json:"cost_micros"`
		Score      *float64       `json:"score"`
		Evals      []qEvalSummary `json:"evals"`
		Objective  *float64       `json:"objective"`
		Rank       int            `json:"rank"`
	} `json:"arms"`
	Replays []struct {
		Case      string `json:"case"`
		Arm       string `json:"arm"`
		EndReason string `json:"end_reason"`
		Failed    bool   `json:"failed"`
	} `json:"replays"`
}

func (s qSummary) failed() int {
	n := 0
	for _, a := range s.Arms {
		n += a.Failed
	}
	return n
}

// printRun prints a run and its summary: a row per arm (its revision, its
// cells done and failed, its score (the mean of every grade), each eval's
// mean and count, "didn't fire on N of M" when it did not fire on every
// original, its cost and rank), then each cell that could not run.
func printRun(w io.Writer, r qRun) {
	kind := "run"
	if r.Holdout {
		kind = "holdout run"
	}
	fmt.Fprintf(w, "%s %s  %s  %d cases", kind, r.ID, r.Status, len(r.Cases))
	if r.Label != "" {
		fmt.Fprintf(w, "  %s", r.Label)
	}
	if r.Error != "" {
		fmt.Fprintf(w, "  %s", r.Error)
	}
	fmt.Fprintln(w)
	var s qSummary
	if len(r.Summary) == 0 || json.Unmarshal(r.Summary, &s) != nil {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "arm\trevision\tdone\tnot run\tscore\tevals\tcost\trank")
	for _, a := range s.Arms {
		var evals []string
		for _, e := range a.Evals {
			part := fmt.Sprintf("%s %.3f (%d)", e.Eval, e.Mean, e.Count)
			if e.Fired != nil && e.Unfired > 0 {
				part += fmt.Sprintf(" didn't fire on %d of %d", e.Unfired, e.Fired.Of)
			}
			evals = append(evals, part)
		}
		rank := "-"
		if a.Rank > 0 {
			rank = strconv.Itoa(a.Rank)
		}
		fmt.Fprintf(tw, "%s\tr%d\t%d/%d\t%d\t%s\t%s\t$%.6f\t%s\n", a.Arm, a.Revision, a.Done, a.Cells, a.Failed, scoreText(a.Score), strings.Join(evals, ", "), float64(a.CostMicros)/1e6, rank)
	}
	_ = tw.Flush()
	for _, c := range s.Replays {
		if c.Failed {
			fmt.Fprintf(w, "  %s/%s did not run: %s\n", c.Case, c.Arm, c.EndReason)
		}
	}
	if len(r.Evals) > 0 {
		var vs []string
		for _, k := range slices.Sorted(mapsKeys(r.Evals)) {
			vs = append(vs, fmt.Sprintf("%s v%d", k, r.Evals[k]))
		}
		fmt.Fprintf(w, "graded by %s\n", strings.Join(vs, ", "))
	}
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// follow reads the run at path every poll until it is over, saying its
// progress on stderr; then prints it (its JSON under --json) and fails
// with CodeQualityFailed when it failed or a replay could not run.
func follow(cmd *cobra.Command, cl *client, path string, run qRun, poll time.Duration, asJSON bool) error {
	ctx := cmd.Context()
	errOut := cmd.ErrOrStderr()
	fmt.Fprintf(errOut, "run %s started\n", run.ID)
	every, done := max(poll, time.Millisecond), -1
	var raw json.RawMessage
	for {
		if err := cl.do(ctx, "GET", path, nil, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &run); err != nil {
			return domain.Internal("read the run", err)
		}
		var s qSummary
		if json.Unmarshal(run.Summary, &s) == nil && s.Done != done {
			done = s.Done
			fmt.Fprintf(errOut, "%d of %d replays\n", s.Done, s.Cells)
		}
		if run.final() {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
	out := cmd.OutOrStdout()
	if asJSON {
		if err := writeJSON(out, raw); err != nil {
			return err
		}
	} else {
		printRun(out, run)
	}
	var s qSummary
	_ = json.Unmarshal(run.Summary, &s)
	switch {
	case run.Status != "done":
		return domain.New(CodeQualityFailed, "run "+run.ID+" "+run.Status+": "+run.Error)
	case s.failed() == 1:
		return domain.New(CodeQualityFailed, "run "+run.ID+": 1 replay could not run")
	case s.failed() > 1:
		return domain.New(CodeQualityFailed, fmt.Sprintf("run %s: %d replays could not run", run.ID, s.failed()))
	}
	return nil
}

// ---- benchmarks -----------------------------------------------------------------------------

type qBands struct {
	Good       float64 `json:"good"`
	Acceptable float64 `json:"acceptable"`
}

type qBenchmark struct {
	Name          string `json:"name"`
	Note          string `json:"note"`
	EveryRevision bool   `json:"every_revision"`
	Bands         qBands `json:"bands"`
}

func printBenchmark(w io.Writer, b qBenchmark) {
	fmt.Fprintf(w, "benchmark %s  good >= %.2f, acceptable >= %.2f", b.Name, b.Bands.Good, b.Bands.Acceptable)
	if b.EveryRevision {
		fmt.Fprint(w, "  every revision")
	}
	fmt.Fprintln(w)
	if b.Note != "" {
		fmt.Fprintf(w, "  %s\n", b.Note)
	}
}

func newBenchmarkSetCmd(cfg *cliConfig) *cobra.Command {
	var app, note string
	var every, asJSON bool
	var good, acceptable float64
	c := &cobra.Command{
		Use:   "set <name> [--every-revision[=false]] [--note text] [--good 0.85] [--acceptable 0.70] [--app a] [--json]",
		Short: "Write a benchmark: the standing owner of cases, run against each new revision (a merge: a flag left out keeps the field)",
		Long: `Writes the benchmark (PUT …/benchmarks/{name}): a named owner of cases, run
against each new revision beside the one serving, its score tracked over
time: one score per revision, the mean of every grade over its run, read
against its bands (good at or above --good, acceptable at or above
--acceptable, poor below). --every-revision flags it to run on every new
revision (the flag; the run is yours). A set is a merge: it reads the
benchmark (GET …/benchmarks/{name}) and writes it back with what its flags
give changed, so a flag left out keeps its field; a benchmark that does not
exist yet is created from the flags (bands 0.85 and 0.70 unless given). Its
cases are the ones kept into it (case keep, benchmark case add).

  arbor quality benchmark set refunds --every-revision --note "the refunds that went wrong"
  arbor quality benchmark set refunds --good 0.9`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path := evalPath(app, "/benchmarks/"+url.PathEscape(args[0]))
			changed := cmd.Flags().Changed
			body := map[string]any{}
			bands := map[string]any{"good": good, "acceptable": acceptable}
			var stored qBenchmark
			switch err := cl.do(cmd.Context(), "GET", path, nil, &stored); {
			case err == nil:
				body["note"], body["every_revision"] = stored.Note, stored.EveryRevision
				bands = map[string]any{"good": stored.Bands.Good, "acceptable": stored.Bands.Acceptable}
				body["bands"] = bands
			case !domain.HasCode(err, "not_found"):
				return err
			}
			if changed("note") {
				body["note"] = note
			}
			if changed("every-revision") {
				body["every_revision"] = every
			}
			if changed("good") {
				bands["good"] = good
				body["bands"] = bands
			}
			if changed("acceptable") {
				bands["acceptable"] = acceptable
				body["bands"] = bands
			}
			return call(cmd, cl, "PUT", path, body, asJSON, printBenchmark)
		},
	}
	appFlag(c, &app)
	c.Flags().BoolVar(&every, "every-revision", false, "run it on every new revision (=false: no longer)")
	c.Flags().Float64Var(&good, "good", 0.85, "the score at or above which a revision is good")
	c.Flags().Float64Var(&acceptable, "acceptable", 0.70, "the score at or above which a revision is acceptable")
	c.Flags().StringVar(&note, "note", "", "what the benchmark guards")
	jsonFlag(c, &asJSON, "the benchmark")
	return c
}

func newBenchmarkListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--limit n] [--after next] [--app a] [--json]",
		Short: "List the app's benchmarks by name",
		Long: `Lists the benchmarks (GET …/benchmarks), a line each with its flag.

  arbor quality benchmark list --json | jq '.items[].name'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			items, next, done, err := listPage[qBenchmark](cmd, cl, evalPath(app, "/benchmarks"+pg.query(url.Values{})), asJSON)
			if err != nil || done {
				return err
			}
			for _, b := range items {
				printBenchmark(cmd.OutOrStdout(), b)
			}
			printNext(cmd.OutOrStdout(), next)
			return nil
		},
	}
	appFlag(c, &app)
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newBenchmarkGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <name> [--app a] [--json]",
		Short: "Read a benchmark",
		Long: `Reads the benchmark (GET …/benchmarks/{name}): its note and its flag; its
cases are benchmark case list, its runs by revision benchmark history.

  arbor quality benchmark get refunds --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/benchmarks/"+url.PathEscape(args[0])), nil, asJSON, printBenchmark)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the benchmark")
	return c
}

func newBenchmarkRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <name> --yes [--app a] [--json]",
		Short: "Delete a benchmark with its cases (its runs stay)",
		Long: `Deletes the benchmark (DELETE …/benchmarks/{name}) and the cases it owns,
each prefix file with the last case holding it; its runs stay.

  arbor quality benchmark rm refunds --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/benchmarks/"+url.PathEscape(args[0])), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted benchmark %s\n", args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was deleted")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete benchmark " + args[0] + " and the cases it owns"
	})
}

// ownedCasesCmd lists an owner's cases.
func ownedCasesCmd(cfg *cliConfig, owner, use, short string) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + ` (GET …/` + owner + `/{id}/cases), oldest first: each where it was
cut, its until, the original's slice and grades` + map[bool]string{true: `, and whether it is held out.`, false: `.`}[owner == "experiments"] + `

  arbor quality ` + strings.TrimSuffix(owner, "s") + ` case list <id> --json | jq '.items[] | {id, name}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			items, _, done, err := listPage[qCase](cmd, cl, evalPath(app, "/"+owner+"/"+url.PathEscape(args[0])+"/cases"), asJSON)
			if err != nil || done {
				return err
			}
			for _, cs := range items {
				if cs.Holdout {
					fmt.Fprint(cmd.OutOrStdout(), "held out  ")
				}
				printCase(cmd.OutOrStdout(), cs)
			}
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newBenchmarkCaseListCmd(cfg *cliConfig) *cobra.Command {
	return ownedCasesCmd(cfg, "benchmarks", "list <name> [--app a] [--json]", "List a benchmark's cases")
}

func newBenchmarkCaseAddCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var regression, holdout, asJSON bool
	c := &cobra.Command{
		Use:   "add <name> <case id>... [--regression] [--holdout] [--app a] [--json]",
		Short: "Keep cases into a benchmark: a copy each (the prefix shared)",
		Long: `Keeps each case into the benchmark (POST …/cases/{id}/keep {benchmark}): a
copy of the row, its source the case, the prefix shared by its hash; the
case stays its owner's. --regression marks each copy a regression check
(the case of a fixed bug); --holdout marks it held out. Prints the copies.

  arbor quality benchmark case add refunds c-7 c-9 --regression`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{"benchmark": args[0]}
			if regression {
				body["regression"] = true
			}
			if holdout {
				body["holdout"] = true
			}
			var kept []json.RawMessage
			for _, id := range args[1:] {
				var raw json.RawMessage
				if err := cl.do(cmd.Context(), "POST", evalPath(app, "/cases/"+url.PathEscape(id)+"/keep"), body, &raw); err != nil {
					return err
				}
				kept = append(kept, raw)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"items": kept})
			}
			for _, raw := range kept {
				var c qCase
				_ = json.Unmarshal(raw, &c)
				printCase(cmd.OutOrStdout(), c)
			}
			return nil
		},
	}
	appFlag(c, &app)
	c.Flags().BoolVar(&regression, "regression", false, "mark each copy a regression check: the case of a fixed bug")
	c.Flags().BoolVar(&holdout, "holdout", false, "mark each copy held out")
	jsonFlag(c, &asJSON, "the copies")
	return c
}

func newBenchmarkCaseMarkCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var regression, holdout, asJSON bool
	c := &cobra.Command{
		Use:   "mark <name> <case id> [--regression=true|false] [--holdout=true|false] [--app a] [--json]",
		Short: "Mark one of a benchmark's cases a regression check, or held out (each flag given changes; the rest is kept)",
		Long: `Changes one of the benchmark's cases' marks (PUT …/benchmarks/{name}/cases/{case}):
--regression marks it the check of a fixed bug (or, =false, no longer),
--holdout held out (or tuning); a flag not given is kept.

  arbor quality benchmark case mark refunds c-7 --regression`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if cmd.Flags().Changed("regression") {
				body["regression"] = regression
			}
			if cmd.Flags().Changed("holdout") {
				body["holdout"] = holdout
			}
			if len(body) == 0 {
				return flagInvalid("regression", "give --regression or --holdout")
			}
			return call(cmd, cl, "PUT", evalPath(app, "/benchmarks/"+url.PathEscape(args[0])+"/cases/"+url.PathEscape(args[1])), body, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	c.Flags().BoolVar(&regression, "regression", false, "a regression check: the case of a fixed bug")
	c.Flags().BoolVar(&holdout, "holdout", false, "held out")
	jsonFlag(c, &asJSON, "the case")
	return c
}

func newBenchmarkCaseRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <name> <case id>... --yes [--app a] [--json]",
		Short: "Delete cases of a benchmark's",
		Long: `Deletes each of the benchmark's cases (DELETE …/benchmarks/{name}/cases/{case});
a case of another owner's is not found.

  arbor quality benchmark case rm refunds c-12 --yes`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			for _, id := range args[1:] {
				if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/benchmarks/"+url.PathEscape(args[0])+"/cases/"+url.PathEscape(id)), nil, nil); err != nil {
					return err
				}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[1:]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "removed %s from benchmark %s\n", strings.Join(args[1:], ", "), args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was deleted")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete case " + strings.Join(args[1:], ", ") + " of benchmark " + args[0]
	})
}

func newBenchmarkRunCmd(cfg *cliConfig) *cobra.Command {
	var app, label, space string
	var pf policyFlags
	var poll time.Duration
	var asJSON bool
	c := &cobra.Command{
		Use:   "run <name> [rN]... [--parallel n] [--repeat n] [--keep] [--fail-fast] [--cell-timeout 5m] [--label l] [--space key,...] [--poll 1s] [--app a] [--json]",
		Short: "Run a benchmark against revisions, follow it to its end; exit non-zero when a replay could not run",
		Long: `Runs the benchmark (POST …/benchmarks/{name}/runs): its cases replayed under
an arm per revision named (rN..., the latest alone by default), each replay
graded by every eval of the app whose matcher fires on it; no ranking: read
the comparison with the serving revision from the history. Follows the run
to its end and prints a row per arm: its replays done and not run, its
score, each eval's mean and count, its cost. Exits non-zero (1) when the run
failed or a replay could not run (the CI entry); a grade never fails it:
read the history for a drop. --json prints the run.

  arbor quality benchmark run refunds r3 r4 r5`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			revisions := []int{}
			for _, a := range args[1:] {
				n, err := strconv.Atoi(strings.TrimPrefix(a, "r"))
				if err != nil || n < 1 {
					return flagInvalid("revision", fmt.Sprintf("%q: a revision, rN", a))
				}
				revisions = append(revisions, n)
			}
			policy, err := pf.body()
			if err != nil {
				return err
			}
			body := map[string]any{"label": label, "policy": policy}
			if len(revisions) > 0 {
				body["revisions"] = revisions
			}
			if sp := spaceBody(space); sp != nil {
				body["space"] = sp
			}
			base := "/benchmarks/" + url.PathEscape(args[0]) + "/runs"
			var run qRun
			if err := cl.do(cmd.Context(), "POST", evalPath(app, base), body, &run); err != nil {
				return err
			}
			return follow(cmd, cl, evalPath(app, base+"/"+url.PathEscape(run.ID)), run, poll, asJSON)
		},
	}
	appFlag(c, &app)
	pf.add(c)
	c.Flags().StringVar(&label, "label", "", "the run's label")
	c.Flags().StringVar(&space, "space", "", "the keys the tuner may patch, comma-separated")
	c.Flags().DurationVar(&poll, "poll", time.Second, "how often the run is read while it runs")
	jsonFlag(c, &asJSON, "the run")
	return c
}

func newBenchmarkRunsCmd(cfg *cliConfig) *cobra.Command {
	return runsCmd(cfg, "benchmarks", "runs <name> [--status s] [--limit n] [--after next] [--app a] [--json]", "List a benchmark's runs")
}

type qMean struct {
	Mean float64 `json:"mean"`
	N    int     `json:"n"`
}

type qPoint struct {
	Run      string `json:"run"`
	Revision int    `json:"revision"`
	Status   string `json:"status"`
	Score    *qMean `json:"score"`
	Band     string `json:"band"`
	Evals    []struct {
		Eval       string `json:"eval"`
		Grade      qMean  `json:"grade"`
		CostMicros int64  `json:"cost_micros"`
	} `json:"evals"`
	CostMicros int64 `json:"cost_micros"`
}

type qBenchmarkPage struct {
	Benchmark qBenchmark `json:"benchmark"`
	History   []qPoint   `json:"history"`
}

// scoreText is a score to three places, or "-" when there is none.
func scoreText(f *float64) string {
	if f == nil {
		return "-"
	}
	return fmt.Sprintf("%.3f", *f)
}

// meanText is a mean to three places with its count, or "-".
func meanText(m *qMean) string {
	if m == nil {
		return "-"
	}
	return fmt.Sprintf("%.3f (%d)", m.Mean, m.N)
}

func newBenchmarkHistoryCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "history <name> [--app a] [--json]",
		Short: "A benchmark by revision: its score and band, per eval the mean, its count and cost",
		Long: `Reads the benchmark's page (GET …/view/benchmarks/{name}) and prints its
history, a point per revision a run of it measured, newest first (the newest
done run of each): the revision, its score (the mean of every grade over the
run, with its count) and band, per eval its mean, count and judging cost,
and what the run cost. Read a drop against the serving revision's point.
--json prints the page (the note, the bands, the cases, the history, the runs).

  arbor quality benchmark history refunds --json | jq '.history[0].evals'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/view/benchmarks/"+url.PathEscape(args[0])), nil, asJSON, func(w io.Writer, b qBenchmarkPage) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "revision\tstatus\tscore\tband\tevals\tcost\trun")
				for _, p := range b.History {
					var evals []string
					for _, e := range p.Evals {
						evals = append(evals, fmt.Sprintf("%s %.3f (%d)", e.Eval, e.Grade.Mean, e.Grade.N))
					}
					band := p.Band
					if band == "" {
						band = "-"
					}
					fmt.Fprintf(tw, "r%d\t%s\t%s\t%s\t%s\t$%.6f\t%s\n", p.Revision, p.Status, meanText(p.Score), band, strings.Join(evals, ", "), float64(p.CostMicros)/1e6, p.Run)
				}
				_ = tw.Flush()
			})
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

type qHeatmap struct {
	Revisions []struct {
		Revision int  `json:"revision"`
		Serving  bool `json:"serving"`
	} `json:"revisions"`
	Rows []struct {
		Benchmark string `json:"benchmark"`
		Cells     []struct {
			State string `json:"state"`
			Score *qMean `json:"score"`
			Band  string `json:"band"`
		} `json:"cells"`
	} `json:"rows"`
}

func newBenchmarkHeatmapCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var revisions int
	var asJSON bool
	c := &cobra.Command{
		Use:   "heatmap [--revisions 10] [--app a] [--json]",
		Short: "Every benchmark × the last revisions: each cell's score and band, or not run, or running",
		Long: `Reads the benchmarks' heat map (GET …/view/benchmarks?revisions=N): a row
per benchmark, a column per revision (the newest first, --revisions of
them, at most 50; the serving one marked *), each cell the score of the
newest done run of it and its band, "-" when no run measured it, and
running while one is in flight. --json adds the newest revision's profile.

  arbor quality benchmark heatmap --revisions 5 --json | jq '.rows[] | {benchmark, cells}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			if revisions > 0 {
				q.Set("revisions", strconv.Itoa(revisions))
			}
			path := evalPath(app, "/view/benchmarks")
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			return call(cmd, cl, "GET", path, nil, asJSON, func(w io.Writer, h qHeatmap) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprint(tw, "benchmark")
				for _, r := range h.Revisions {
					mark := ""
					if r.Serving {
						mark = "*"
					}
					fmt.Fprintf(tw, "\tr%d%s", r.Revision, mark)
				}
				fmt.Fprintln(tw)
				for _, row := range h.Rows {
					fmt.Fprint(tw, row.Benchmark)
					for _, c := range row.Cells {
						switch {
						case c.State == "running":
							fmt.Fprint(tw, "\trunning")
						case c.Score != nil:
							fmt.Fprintf(tw, "\t%.3f %s", c.Score.Mean, c.Band)
						default:
							fmt.Fprint(tw, "\t-")
						}
					}
					fmt.Fprintln(tw)
				}
				_ = tw.Flush()
			})
		},
	}
	appFlag(c, &app)
	c.Flags().IntVar(&revisions, "revisions", 0, "how many revisions, the latest first (default 10, at most 50)")
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func runsCmd(cfg *cliConfig, owner, use, short string) *cobra.Command {
	var app, status string
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + ` (GET …/` + owner + `/{id}/runs), newest first, a run with its
summary each; --status narrows to one (planned, running, done, failed,
cancelled).

  arbor quality ` + strings.TrimSuffix(owner, "s") + ` runs <id> --json | jq '.items[] | {id, status}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "" {
				q.Set("status", status)
			}
			items, next, done, err := listPage[qRun](cmd, cl, evalPath(app, "/"+owner+"/"+url.PathEscape(args[0])+"/runs"+pg.query(q)), asJSON)
			if err != nil || done {
				return err
			}
			for _, r := range items {
				printRun(cmd.OutOrStdout(), r)
			}
			printNext(cmd.OutOrStdout(), next)
			return nil
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&status, "status", "", "one status's runs")
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

// cancelCmd cancels one of an owner's runs: its replays in flight let go,
// the replays graded kept in its summary.
func cancelCmd(cfg *cliConfig, owner string) *cobra.Command {
	var app string
	var asJSON bool
	noun := strings.TrimSuffix(owner, "s")
	c := &cobra.Command{
		Use:   "cancel <" + noun + "> <run> [--app a] [--json]",
		Short: "Cancel one of a" + map[bool]string{true: "n", false: ""}[noun == "experiment"] + " " + noun + "'s runs: the replays in flight let go, those graded kept",
		Long: `Cancels the run (POST …/` + owner + `/{id}/runs/{run}/cancel): it ends
cancelled, its replays in flight let go, the ones already graded kept in its
summary. Prints the run.

  arbor quality ` + noun + ` cancel <id> <run> --json | jq .status`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "POST", evalPath(app, "/"+owner+"/"+url.PathEscape(args[0])+"/runs/"+url.PathEscape(args[1])+"/cancel"), nil, asJSON, printRun)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the run")
	return c
}

// ---- cases ----------------------------------------------------------------------------------

func newCaseListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var o ownerFlags
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--experiment x | --benchmark b] [--limit n] [--after next] [--app a] [--json]",
		Short: "List the app's cases, oldest first",
		Long: `Lists the cases (GET …/cases), one owner's with --experiment or
--benchmark: a line each, where it was cut from, its until, the original's
slice and grades.

  arbor quality case list --json | jq '.items[] | {id, name}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			if o.experiment != "" {
				q.Set("experiment", o.experiment)
			}
			if o.benchmark != "" {
				q.Set("benchmark", o.benchmark)
			}
			items, next, done, err := listPage[qCase](cmd, cl, evalPath(app, "/cases"+pg.query(q)), asJSON)
			if err != nil || done {
				return err
			}
			for _, cs := range items {
				printCase(cmd.OutOrStdout(), cs)
			}
			printNext(cmd.OutOrStdout(), next)
			return nil
		},
	}
	appFlag(c, &app)
	o.add(c)
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

// ownerFlags name a case's owner: --experiment or --benchmark.
type ownerFlags struct{ experiment, benchmark string }

func (o *ownerFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&o.experiment, "experiment", "", "an experiment, the owner")
	c.Flags().StringVar(&o.benchmark, "benchmark", "", "a benchmark, the owner")
}

func (o *ownerFlags) body() (map[string]any, error) {
	if (o.experiment == "") == (o.benchmark == "") {
		return nil, flagInvalid("experiment", "--experiment or --benchmark: a case has one owner")
	}
	return map[string]any{"experiment": o.experiment, "benchmark": o.benchmark}, nil
}

func newCaseKeepCmd(cfg *cliConfig) *cobra.Command {
	var app, from, slice, eval, into, name string
	var asJSON bool
	c := &cobra.Command{
		Use:   "keep (<id> | --from <session> --slice from:to [--eval e]) --into experiment:<id>|benchmark:<name> [--name n] [--app a] [--json]",
		Short: "Keep a case into another owner, or keep a hit finding matches answered as a case",
		Long: `With a case's id, keeps the case into an experiment or a benchmark (POST
…/cases/{id}/keep): a copy of the row (its source the case; an experiment's
held out as its policy holds a case by default), the prefix shared by its
hash; the case stays its owner's.

With --from and --slice, keeps a hit (POST …/cases with hit): the slice of
the session (with --eval, the eval's moment starting at from), its prefix
cut at the write before it, the tool calls its window records as stubs
answering from the record, the original's grades, its source the hit.
--into names the owner either way. Prints the case.

  arbor quality case keep c-7 --into benchmark:refunds
  arbor quality case keep --from s-9 --slice 14:20 --eval refunds --into experiment:x-1`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body, err := intoArg(into)
			if err != nil {
				return err
			}
			switch {
			case len(args) == 1 && from == "":
				return call(cmd, cl, "POST", evalPath(app, "/cases/"+url.PathEscape(args[0])+"/keep"), body, asJSON, printCase)
			case len(args) == 1:
				return flagInvalid("from", "a case's id or --from, not both")
			case from == "" || slice == "":
				return flagInvalid("from", "a case's id, or --from <session> and --slice from:to")
			}
			lo, hi, err := sliceArg(slice)
			if err != nil {
				return err
			}
			hit := map[string]any{"session": from, "from": lo, "to": hi}
			if eval != "" {
				hit = map[string]any{"eval": eval, "session": from, "from": lo}
			}
			body["hit"] = hit
			if name != "" {
				body["name"] = name
			}
			return call(cmd, cl, "POST", evalPath(app, "/cases"), body, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&from, "from", "", "the session a hit is of")
	c.Flags().StringVar(&slice, "slice", "", "from:to: the hit's slice")
	c.Flags().StringVar(&eval, "eval", "", "the eval whose moment at from the hit is")
	c.Flags().StringVar(&into, "into", "", "the owner: experiment:<id> or benchmark:<name>")
	c.Flags().StringVar(&name, "name", "", "a hit's case's name (default: the eval, the session and the slice)")
	jsonFlag(c, &asJSON, "the case")
	return c
}

func newExperimentCaseListCmd(cfg *cliConfig) *cobra.Command {
	return ownedCasesCmd(cfg, "experiments", "list <experiment> [--app a] [--json]", "List an experiment's cases, each tuning or held out")
}

func newExperimentCaseHoldCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var tune, asJSON bool
	c := &cobra.Command{
		Use:   "hold <experiment> <case id> [--tune] [--app a] [--json]",
		Short: "Hold one of an experiment's cases out (--tune: tune on it again)",
		Long: `Flips one of the experiment's cases (PUT …/experiments/{id}/cases/{case}):
held out, it is never replayed while the experiment iterates and is graded
once, by its holdout run; --tune puts it back among the tuning cases.

  arbor quality experiment case hold x-1 c-7`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "PUT", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/cases/"+url.PathEscape(args[1])), map[string]any{"holdout": !tune}, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	c.Flags().BoolVar(&tune, "tune", false, "tune on the case: no longer held out")
	jsonFlag(c, &asJSON, "the case")
	return c
}

func newCaseGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <id> [--app a] [--json]",
		Short: "Read a case",
		Long: `Reads the case (GET …/cases/{id}): where it was cut, its until, the
original's slice and grades, where it came from.

  arbor quality case get c-7 --json | jq .grades`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/cases/"+url.PathEscape(args[0])), nil, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the case")
	return c
}

func newCaseRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <id> --yes [--app a] [--json]",
		Short: "Delete a case from its owner (its prefix file with the last case holding it)",
		Long: `Deletes the case (DELETE …/cases/{id}) from its owner; a copy kept
elsewhere stays.

  arbor quality case rm c-7 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/cases/"+url.PathEscape(args[0])), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted case %s\n", args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was deleted")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete case " + args[0] + " from its owner"
	})
}

// ---- experiments ----------------------------------------------------------------------------

type qCandidate struct {
	Name      string          `json:"name"`
	Overlay   json.RawMessage `json:"overlay"`
	Note      string          `json:"note"`
	Status    string          `json:"status"`
	Runs      []string        `json:"runs"`
	BestDelta *float64        `json:"best_delta"`
}

type qExperiment struct {
	ID         string          `json:"id"`
	Question   string          `json:"question"`
	Base       int             `json:"base"`
	Candidates []qCandidate    `json:"candidates"`
	Gather     json.RawMessage `json:"gather"`
	Evals      []string        `json:"evals"`
	Status     string          `json:"status"`
	Conclusion *struct {
		Outcome   string `json:"outcome"`
		Candidate string `json:"candidate"`
		Note      string `json:"note"`
	} `json:"conclusion"`
}

func printCandidate(w io.Writer, c qCandidate) {
	fmt.Fprintf(w, "%s  %s  %s", c.Name, c.Status, compactJSON(c.Overlay))
	if c.BestDelta != nil {
		fmt.Fprintf(w, "  best delta %+.3f", *c.BestDelta)
	}
	if c.Note != "" {
		fmt.Fprintf(w, "  %s", c.Note)
	}
	fmt.Fprintln(w)
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func printExperiment(w io.Writer, e qExperiment) {
	fmt.Fprintf(w, "experiment %s  %s  base r%d\n  %s\n", e.ID, e.Status, e.Base, e.Question)
	if len(e.Evals) > 0 {
		fmt.Fprintf(w, "  decides by %s\n", strings.Join(e.Evals, ", "))
	}
	for _, c := range e.Candidates {
		if c.Status == "dropped" {
			continue
		}
		fmt.Fprint(w, "  ")
		printCandidate(w, c)
	}
	if c := e.Conclusion; c != nil {
		fmt.Fprintf(w, "  concluded: %s %s %s\n", c.Outcome, c.Candidate, c.Note)
	}
}

func newExperimentAddCmd(cfg *cliConfig) *cobra.Command {
	var app, question, label, objective string
	var base int
	var evals, cases []string
	var holdout float64
	var seed int64
	var of overlayFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "add --question text [--base n | --label l] [--eval e]... [--objective eval=w[/floor],...,cost=w] [--case id]... [--holdout share] [--seed n] [--overlay file|-] [--prompt id=file]... [--set key=value]... [--app a] [--json]",
		Short: "Write an experiment: a question, a base revision, its cases, a first candidate",
		Long: `Writes an experiment (POST …/experiments), proposed: its question, its base
(--base a revision, --label a label's revision now; the latest by default),
the evals it decides by (--eval) and its objective (--objective: each eval's
weight and floor, and cost's weight; none: its evals alike), its cases (a
copy of each --case; a share held out by default with --holdout, picked by
--seed),
and a first candidate c1 when an overlay is given (--overlay a file or - for
stdin, --prompt, --set). Prints the experiment.

  arbor quality experiment add --question "does a brief style refund better?" --eval refunds --set prompt.style='{"text":"brief"}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{"question": question, "evals": evals, "cases": cases, "holdout": map[string]any{"share": holdout, "seed": seed}}
			switch {
			case base > 0 && label != "":
				return flagInvalid("base", "--base or --label, not both")
			case base > 0:
				body["base"] = map[string]any{"revision": base}
			case label != "":
				body["base"] = map[string]any{"label": label}
			}
			if o, err := objectiveBody(objective); err != nil {
				return err
			} else if o != nil {
				body["objective"] = o
			}
			o, err := of.body(cmd)
			if err != nil {
				return err
			}
			if len(o) > 0 {
				body["candidates"] = []map[string]any{{"overlay": o}}
			}
			return call(cmd, cl, "POST", evalPath(app, "/experiments"), body, asJSON, printExperiment)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&question, "question", "", "the experiment's question, a sentence (required)")
	c.Flags().IntVar(&base, "base", 0, "the base revision (default the latest)")
	c.Flags().StringVar(&label, "label", "", "the base: a label's revision now")
	c.Flags().StringArrayVar(&evals, "eval", nil, "an eval it decides by (repeatable)")
	c.Flags().StringVar(&objective, "objective", "", "the ranking: eval=weight[/floor],...,cost=weight, each from 0 to 1")
	c.Flags().StringArrayVar(&cases, "case", nil, "a case to keep into it, a copy (repeatable)")
	c.Flags().Float64Var(&holdout, "holdout", 0, "the share of a case added held out by default, 0 to under 1")
	c.Flags().Int64Var(&seed, "seed", 0, "the seed the default holdout picks by")
	of.add(c)
	jsonFlag(c, &asJSON, "the experiment")
	_ = c.MarkFlagRequired("question")
	return c
}

// qRow is an experiment as the listing shows it (quality.ExperimentRow).
type qRow struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Base     int    `json:"base"`
	Status   string `json:"status"`
	Current  *struct {
		Name string   `json:"name"`
		Keys []string `json:"keys"`
	} `json:"current"`
	Dropped int `json:"dropped"`
	Cases   int `json:"cases"`
	Latest  *struct {
		Better    int     `json:"better"`
		Of        int     `json:"of"`
		MeanDelta float64 `json:"mean_delta"`
	} `json:"latest"`
	CostMicros int64 `json:"cost_micros"`
}

func newExperimentListCmd(cfg *cliConfig) *cobra.Command {
	var app, status string
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--status s] [--limit n] [--after next] [--app a] [--json]",
		Short: "List the app's experiments, newest first",
		Long: `Lists the experiments (GET …/view/experiments, the listing's view), a row each: its status, base,
current candidate and the keys it changes, the dropped, the cases, the
latest run's word on the current candidate (better than the base on k of n
evals, the mean delta), the cost; --status narrows to proposed, testing or
concluded.

  arbor quality experiment list --status testing --json | jq '.items[] | {id, latest}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "" {
				q.Set("status", status)
			}
			items, next, done, err := listPage[qRow](cmd, cl, evalPath(app, "/view/experiments"+pg.query(q)), asJSON)
			if err != nil || done {
				return err
			}
			out := cmd.OutOrStdout()
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "id\tstatus\tbase\tcurrent\tdropped\tcases\tlatest\tcost\tquestion")
			for _, r := range items {
				cur, latest := "-", "-"
				if r.Current != nil {
					cur = r.Current.Name + " " + strings.Join(r.Current.Keys, ",")
				}
				if r.Latest != nil {
					latest = fmt.Sprintf("better on %d of %d, %+.3f", r.Latest.Better, r.Latest.Of, r.Latest.MeanDelta)
				}
				fmt.Fprintf(tw, "%s\t%s\tr%d\t%s\t%d\t%d\t%s\t$%.6f\t%s\n", r.ID, r.Status, r.Base, cur, r.Dropped, r.Cases, latest, float64(r.CostMicros)/1e6, r.Question)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			printNext(out, next)
			return nil
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&status, "status", "", "one status's experiments")
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newExperimentGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <id> [--app a] [--json]",
		Short: "Read an experiment: its question, base, candidates, gather, holdout policy and conclusion",
		Long: `Reads the experiment (GET …/experiments/{id}); its report is experiment
report.

  arbor quality experiment get x-1 --json | jq .candidates`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/experiments/"+url.PathEscape(args[0])), nil, asJSON, printExperiment)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the experiment")
	return c
}

func newExperimentRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <id> --yes [--app a] [--json]",
		Short: "Delete an experiment with its cases and its runs",
		Long: `Deletes the experiment (DELETE …/experiments/{id}) with its cases and its
runs, their kept replays let go; one with a run going is refused.

  arbor quality experiment rm x-1 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/experiments/"+url.PathEscape(args[0])), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted experiment %s\n", args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was deleted")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete experiment " + args[0] + " with its cases and its runs"
	})
}

func newCandidateAddCmd(cfg *cliConfig) *cobra.Command {
	var app, note string
	var of overlayFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "add <experiment> [--overlay file|-] [--prompt id=file]... [--set key=value]... [--note text] [--app a] [--json]",
		Short: "Propose a candidate: an overlay on the experiment's base, the next number",
		Long: `Proposes a candidate (POST …/experiments/{id}/candidates): an overlay of
flat keys on the experiment's base (--overlay a file or - for stdin, --prompt,
--set), immutable, numbered after the last (c1, c2, …). A tweak is a new
candidate. Prints the candidate.

  arbor quality experiment candidate add x-1 --set prompt.style='{"text":"warm"}' --note warmer`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			o, err := of.body(cmd)
			if err != nil {
				return err
			}
			return call(cmd, cl, "POST", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/candidates"), map[string]any{"overlay": o, "note": note}, asJSON, printCandidate)
		},
	}
	appFlag(c, &app)
	of.add(c)
	c.Flags().StringVar(&note, "note", "", "what the candidate tries")
	jsonFlag(c, &asJSON, "the candidate")
	return c
}

func newCandidateStatusCmd(cfg *cliConfig, verb string) *cobra.Command {
	var app string
	var asJSON bool
	short := `Drop a candidate ("that didn't work"): hidden, kept in the run history`
	if verb == "restore" {
		short = "Restore a dropped candidate to where it was"
	}
	c := &cobra.Command{
		Use:   verb + " <experiment> <cN> [--app a] [--json]",
		Short: short,
		Long: short + ` (POST …/experiments/{id}/candidates/{cN}/` + verb + `).

  arbor quality experiment candidate ` + verb + ` x-1 c2`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "POST", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/candidates/"+url.PathEscape(args[1])+"/"+verb), nil, asJSON, printExperiment)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the experiment")
	return c
}

func newCandidateListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var all, asJSON bool
	c := &cobra.Command{
		Use:   "list <experiment> [--all] [--app a] [--json]",
		Short: "List an experiment's candidates with the runs that included each",
		Long: `Lists the candidates (GET …/experiments/{id}/candidates): each its status,
its overlay and the runs that included it; the dropped are left out unless
--all. Each one's best delta against the base is the experiment's view's
(experiment report).

  arbor quality experiment candidate list x-1 --all --json | jq '.items[] | {name, status, runs}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path := "/experiments/" + url.PathEscape(args[0]) + "/candidates"
			if all {
				path += "?all=true"
			}
			items, _, done, err := listPage[qCandidate](cmd, cl, evalPath(app, path), asJSON)
			if err != nil || done {
				return err
			}
			for _, cd := range items {
				printCandidate(cmd.OutOrStdout(), cd)
			}
			return nil
		},
	}
	appFlag(c, &app)
	c.Flags().BoolVar(&all, "all", false, "the dropped candidates too")
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newExperimentGatherCmd(cfg *cliConfig) *cobra.Command {
	var app, eval, ingress string
	var window time.Duration
	var revision, limit int
	var labels []string
	var open, closed, asJSON bool
	c := &cobra.Command{
		Use:   "set <experiment> [--eval e [--window 168h] [--revision n] [--ingress i] [--label k=v]... [--open | --closed] [--hits n]] [--app a] [--json]",
		Short: "Store an experiment's gather (a saved find-matches query), or show it",
		Long: `With --eval, stores the experiment's gather (PUT …/experiments/{id}/gather):
the eval whose matcher finds the moments, how far back (--window, 7 days by
default), the sessions' revision, ingress and labels, open or closed ones
only, and the most hits (--hits, 50 by default). gather run runs it. Without
--eval, prints the gather stored.

  arbor quality experiment gather set x-1 --eval refunds --window 72h --hits 20`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path := evalPath(app, "/experiments/"+url.PathEscape(args[0]))
			human := func(w io.Writer, e qExperiment) {
				if len(e.Gather) == 0 || string(e.Gather) == "null" {
					fmt.Fprintf(w, "experiment %s has no gather\n", e.ID)
					return
				}
				fmt.Fprintf(w, "gather %s\n", compactJSON(e.Gather))
			}
			if eval == "" {
				return call(cmd, cl, "GET", path, nil, asJSON, human)
			}
			body := map[string]any{"eval": eval, "ingress": ingress, "revision": revision, "limit": limit}
			if window > 0 {
				body["window"] = window.String()
			}
			switch {
			case open && closed:
				return flagInvalid("open", "--open or --closed, not both")
			case open:
				body["open"] = true
			case closed:
				body["open"] = false
			}
			if len(labels) > 0 {
				ls := map[string]string{}
				for _, l := range labels {
					k, v, ok := strings.Cut(l, "=")
					if !ok {
						return flagInvalid("label", "--label k=v")
					}
					ls[k] = v
				}
				body["labels"] = ls
			}
			return call(cmd, cl, "PUT", path+"/gather", body, asJSON, human)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&eval, "eval", "", "the eval whose matcher finds the moments")
	c.Flags().DurationVar(&window, "window", 0, "how far back to look (default 168h)")
	c.Flags().IntVar(&revision, "revision", 0, "the sessions' revision")
	c.Flags().StringVar(&ingress, "ingress", "", "the sessions' ingress")
	c.Flags().StringArrayVar(&labels, "label", nil, "k=v: a label the sessions carry (repeatable)")
	c.Flags().BoolVar(&open, "open", false, "open sessions only")
	c.Flags().BoolVar(&closed, "closed", false, "closed sessions only")
	c.Flags().IntVar(&limit, "hits", 0, "the most hits the gather keeps (default 50)")
	jsonFlag(c, &asJSON, "the experiment")
	return c
}

func newExperimentRunCmd(cfg *cliConfig, holdout bool) *cobra.Command {
	var app, label, space string
	var candidates []string
	var pf policyFlags
	var poll time.Duration
	var asJSON bool
	use, short, verb := "run", "Run an experiment's tuning cases under its base and candidates; follow it to its end", "runs"
	long := `Runs the experiment (POST …/experiments/{id}/runs): its tuning
cases (never the holdout) replayed under the base and each --candidate (none:
every one not dropped), each replay graded by every eval of the app whose
matcher fires on it, the arms ranked by the experiment's objective. Follows
the run and prints a row per arm: its score, each eval's mean and count
("didn't fire on N of M" when an eval that graded the cases' originals did
not fire on N of their replays), the cost, the rank. Exits non-zero (1) when the run failed or a replay could
not run. --json prints the run.

  arbor quality experiment run x-1 --repeat 3`
	if holdout {
		use, short, verb = "holdout", "Grade an experiment's holdout once: its held-out cases under the base and the candidates run", "holdout"
		long = `Runs the experiment's holdout (POST …/experiments/{id}/holdout): a run
flagged holdout of its held-out cases under the base and each
--candidate (none: every one a run has tried, not dropped, whose holdout no
holdout run has graded), each candidate's holdout graded once; reported
apart from the tuning runs (experiment report). Follows the run as run does.

  arbor quality experiment holdout x-1`
	}
	c := &cobra.Command{
		Use:   use + " <experiment> [--candidate cN]... [--parallel n] [--repeat n] [--keep] [--fail-fast] [--cell-timeout 5m] [--label l] [--space key,...] [--poll 1s] [--app a] [--json]",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			policy, err := pf.body()
			if err != nil {
				return err
			}
			body := map[string]any{"label": label, "policy": policy}
			if len(candidates) > 0 {
				body["candidates"] = candidates
			}
			if sp := spaceBody(space); sp != nil {
				if holdout {
					return flagInvalid("space", "--space is a tuning run's")
				}
				body["space"] = sp
			}
			base := "/experiments/" + url.PathEscape(args[0])
			var run qRun
			if err := cl.do(cmd.Context(), "POST", evalPath(app, base+"/"+verb), body, &run); err != nil {
				return err
			}
			return follow(cmd, cl, evalPath(app, base+"/runs/"+url.PathEscape(run.ID)), run, poll, asJSON)
		},
	}
	appFlag(c, &app)
	c.Flags().StringArrayVar(&candidates, "candidate", nil, "a candidate to run (repeatable; none: every live one)")
	pf.add(c)
	c.Flags().StringVar(&label, "label", "", "the run's label")
	if !holdout {
		c.Flags().StringVar(&space, "space", "", "the keys the tuner may patch, comma-separated: flat keys or prefixes")
	}
	c.Flags().DurationVar(&poll, "poll", time.Second, "how often the run is read while it runs")
	jsonFlag(c, &asJSON, "the run")
	return c
}

func newExperimentRunsCmd(cfg *cliConfig) *cobra.Command {
	return runsCmd(cfg, "experiments", "runs <experiment> [--status s] [--limit n] [--after next] [--app a] [--json]", "List an experiment's runs, its holdout runs among them")
}

// qReport is an experiment's view (quality.ExperimentReport).
type qReport struct {
	Experiment qExperiment `json:"experiment"`
	Latest     *qGrid      `json:"latest"`
	Holdout    []qGrid     `json:"holdout"`
	Runs       []struct {
		Run     string         `json:"run"`
		Holdout bool           `json:"holdout"`
		Status  string         `json:"status"`
		Evals   map[string]int `json:"evals"`
		Differs bool           `json:"differs"`
	} `json:"runs"`
	RulersDiffer bool         `json:"rulers_differ"`
	Candidates   []qCandidate `json:"candidates"`
}

type qGrid struct {
	Run  string `json:"run"`
	Grid []struct {
		Eval  string   `json:"eval"`
		Arm   string   `json:"arm"`
		Grade qMean    `json:"grade"`
		Delta *float64 `json:"delta"`
	} `json:"grid"`
	Arms []struct {
		Arm        string `json:"arm"`
		CostMicros int64  `json:"cost_micros"`
		Rank       int    `json:"rank"`
	} `json:"arms"`
}

func printGrid(w io.Writer, title string, g qGrid) {
	fmt.Fprintf(w, "%s %s\n", title, g.Run)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  eval\tarm\tmean\tcount\tdelta")
	for _, c := range g.Grid {
		d := "-"
		if c.Delta != nil {
			d = fmt.Sprintf("%+.3f", *c.Delta)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%.3f\t%d\t%s\n", c.Eval, c.Arm, c.Grade.Mean, c.Grade.N, d)
	}
	_ = tw.Flush()
	for _, a := range g.Arms {
		rank := ""
		if a.Rank > 0 {
			rank = fmt.Sprintf(", rank %d", a.Rank)
		}
		fmt.Fprintf(w, "  %s cost $%.6f%s\n", a.Arm, float64(a.CostMicros)/1e6, rank)
	}
}

func newExperimentReportCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "report <experiment> [--app a] [--json]",
		Short: "Show an experiment's view: the latest run's grid, the holdout apart, its candidates' best deltas",
		Long: `Reads the experiment's view (GET …/view/experiments/{id}): the
experiment, the latest done tuning run's grid (per deciding eval and arm the
mean, the count, the delta against the base; each arm's cost and rank), the
holdout runs' grids apart (none until the holdout ran), whether the runs
were graded by differing eval versions, each candidate's best delta. --json
prints the view, with the lineage (per eval, per run, the best
candidate's mean).

  arbor quality experiment report x-1 --json | jq '.latest.grid'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/view/experiments/"+url.PathEscape(args[0])), nil, asJSON, func(w io.Writer, r qReport) {
				printExperiment(w, r.Experiment)
				if r.Latest != nil {
					printGrid(w, "latest run", *r.Latest)
				} else {
					fmt.Fprintln(w, "no run yet")
				}
				for _, h := range r.Holdout {
					printGrid(w, "holdout", h)
				}
				if r.RulersDiffer {
					fmt.Fprintln(w, "the runs were graded by different eval versions:")
					for _, run := range r.Runs {
						if run.Differs {
							fmt.Fprintf(w, "  run %s: %v\n", run.Run, run.Evals)
						}
					}
				}
				for _, cd := range r.Candidates {
					fmt.Fprint(w, "  ")
					printCandidate(w, cd)
				}
			})
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the view")
	return c
}

func newExperimentConcludeCmd(cfg *cliConfig) *cobra.Command {
	var app, promote, from, note string
	var abandon, asJSON bool
	c := &cobra.Command{
		Use:   "conclude <experiment> (--promote cN [--from latest|tested] | --abandon) [--note text] [--app a] [--json]",
		Short: "Conclude an experiment: stage a candidate's overlay into the draft, or abandon it",
		Long: `Concludes the experiment (POST …/experiments/{id}/conclude). --promote
stages the candidate's overlay into the app's draft (from latest, the
default: merged into the draft; --from tested: the base revision's document
with the overlay over it, staged over the newest revision), publishing
nothing: review and publish the draft as any change (arbor draft review,
draft publish); a base that moved prints its keys. --abandon drops every
candidate left. Needs settings:write beside the module's write action.

  arbor quality experiment conclude x-1 --promote c2 --note "warmer refunds"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if (promote == "") == !abandon {
				return flagInvalid("promote", "--promote cN or --abandon")
			}
			body := map[string]any{"note": note}
			if promote != "" {
				body["promote"], body["from"] = promote, from
			} else {
				body["abandon"] = true
			}
			type concluded struct {
				Experiment qExperiment `json:"experiment"`
				BaseDiff   []struct {
					Key    string          `json:"key"`
					Tested json.RawMessage `json:"tested"`
					Latest json.RawMessage `json:"latest"`
				} `json:"base_diff"`
				Warnings []struct {
					Code   string `json:"code"`
					Reason string `json:"reason"`
				} `json:"warnings"`
			}
			return call(cmd, cl, "POST", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/conclude"), body, asJSON, func(w io.Writer, c concluded) {
				for _, wn := range c.Warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning %s: %s\n", wn.Code, wn.Reason)
				}
				printExperiment(w, c.Experiment)
				if promote != "" {
					fmt.Fprintln(w, "staged into the draft: review it (arbor draft review), then publish it")
				}
				for _, d := range c.BaseDiff {
					fmt.Fprintf(w, "  base moved: %s is %s tested, %s now\n", d.Key, d.Tested, d.Latest)
				}
			})
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&promote, "promote", "", "the candidate to stage into the draft")
	c.Flags().StringVar(&from, "from", "", "what the promote stages over: latest (default) | tested")
	c.Flags().BoolVar(&abandon, "abandon", false, "abandon the experiment: every candidate left dropped")
	c.Flags().StringVar(&note, "note", "", "the conclusion's note (first in the draft's)")
	jsonFlag(c, &asJSON, "the conclusion")
	return c
}

// ---- probes ---------------------------------------------------------------------------------

type qProbeReplay struct {
	Session   string      `json:"session"`
	Until     string      `json:"until"`
	EndReason string      `json:"end_reason"`
	Failed    bool        `json:"failed"`
	Grades    []evalGrade `json:"grades"`
	Meter     map[string]int64
}

type qProbe struct {
	Probe  qRun          `json:"probe"`
	Replay *qProbeReplay `json:"replay"`
	Base   *qProbeReplay `json:"base"`
}

func printProbe(w io.Writer, p qProbe) {
	fmt.Fprintf(w, "probe %s  %s\n", p.Probe.ID, p.Probe.Status)
	r := p.Replay
	if r == nil {
		fmt.Fprintln(w, "  not in yet: arbor quality probe get "+p.Probe.ID)
		return
	}
	fmt.Fprintf(w, "  replay %s  until %s  %s\n", r.Session, r.Until, r.EndReason)
	for _, g := range r.Grades {
		printGrade(w, g)
	}
	if b := p.Base; b != nil {
		fmt.Fprintf(w, "  base %s  until %s  %s\n", b.Session, b.Until, b.EndReason)
		for _, g := range b.Grades {
			printGrade(w, g)
		}
	}
}

func newProbeAddCmd(cfg *cliConfig) *cobra.Command {
	var app, session, until, label string
	var withBase bool
	var at int64
	var revision int
	var seed int64
	var intercepts []string
	var of overlayFlags
	var wait time.Duration
	var asJSON bool
	c := &cobra.Command{
		Use:   "add --session <id> --at <pos> [--revision n] [--base] [--overlay file|-] [--prompt id=file]... [--set key=value]... [--intercept cutpoint=mode[:json]]... [--until reply|turn|rest|close|none|steps:N] [--seed n] [--label l] [--wait 60s] [--app a] [--json]",
		Short: "Probe a live session: fork it at a position under a change, grade the replay",
		Long: `Probes (POST …/probes): forks the live session at --at on --revision (the
session's own by default) under the change (--overlay a file or - for stdin,
--prompt, --set), with --intercept rows, runs the replay to its --until
(reply by default) and grades it by every eval of the app whose matcher
fires on it; --base runs the revision unchanged beside it, the baseline its
replay is compared with. Waits up to --wait for it. Prints the grades. Keep
the point as a case (probe keep) or formalize it (probe formalize).

  arbor quality probe add --session s-1 --at 42 --set prompt.style='{"text":"brief"}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			o, err := of.body(cmd)
			if err != nil {
				return err
			}
			rows, err := interceptsBody(intercepts)
			if err != nil {
				return err
			}
			body := map[string]any{"session": session, "at": at, "revision": revision, "label": label}
			if withBase {
				body["base"] = true
			}
			if len(o) > 0 {
				body["overlay"] = o
			}
			if len(rows) > 0 {
				body["intercepts"] = rows
			}
			if until != "" {
				u, err := untilBody(until)
				if err != nil {
					return err
				}
				body["until"] = u
			}
			if cmd.Flags().Changed("seed") {
				body["seed"] = seed
			}
			if wait > 0 {
				body["wait"] = wait.String()
			}
			return call(cmd, cl, "POST", evalPath(app, "/probes"), body, asJSON, printProbe)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&session, "session", "", "the live session to fork (required)")
	c.Flags().Int64Var(&at, "at", 0, "the ledger position to fork at (required)")
	c.Flags().IntVar(&revision, "revision", 0, "the revision to run (default the session's own)")
	c.Flags().BoolVar(&withBase, "base", false, "run the revision unchanged beside it, the baseline")
	of.add(c)
	c.Flags().StringArrayVar(&intercepts, "intercept", nil, "cutpoint=mode[:json]: who answers a call (repeatable)")
	c.Flags().StringVar(&until, "until", "", "how far the replay goes: reply (default) | turn | rest | close | none | steps:N")
	c.Flags().Int64Var(&seed, "seed", 0, "the replay's seed")
	c.Flags().StringVar(&label, "label", "", "the probe's label")
	c.Flags().DurationVar(&wait, "wait", 0, "how long to wait for the replay (default 60s)")
	jsonFlag(c, &asJSON, "the probe")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("at")
	return c
}

func newProbeListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--limit n] [--after next] [--app a] [--json]",
		Short: "List the app's probes, newest first",
		Long: `Lists the probes (GET …/probes), a line each with its status.

  arbor quality probe list --json | jq '.items[] | {id, status}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			items, next, done, err := listPage[qRun](cmd, cl, evalPath(app, "/probes"+pg.query(url.Values{})), asJSON)
			if err != nil || done {
				return err
			}
			for _, r := range items {
				fmt.Fprintf(cmd.OutOrStdout(), "probe %s  %s  %s\n", r.ID, r.Status, r.Created.Format(time.RFC3339))
			}
			printNext(cmd.OutOrStdout(), next)
			return nil
		},
	}
	appFlag(c, &app)
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newProbeGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <id> [--app a] [--json]",
		Short: "Read a probe and its replay's grades",
		Long: `Reads the probe (GET …/probes/{id}) and its replay once it is in.

  arbor quality probe get p-1 --json | jq .replay.grades`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", evalPath(app, "/probes/"+url.PathEscape(args[0])), nil, asJSON, printProbe)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the probe")
	return c
}

func newProbeRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <id> --yes [--app a] [--json]",
		Short: "Drop a probe: its replay let go (a case kept from it stays)",
		Long: `Drops the probe (DELETE …/probes/{id}): its replay let go, its record
removed; a case kept from it stays.

  arbor quality probe rm p-1 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/probes/"+url.PathEscape(args[0])), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "dropped probe %s\n", args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was dropped")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "drop probe " + args[0] + " and let its replay go"
	})
}

func newProbeKeepCmd(cfg *cliConfig) *cobra.Command {
	var app, name string
	var o ownerFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "keep <id> (--experiment x | --benchmark b) [--name n] [--app a] [--json]",
		Short: "Keep a probe's point as a case of an experiment or a benchmark",
		Long: `Keeps the probe's point as a case (POST …/probes/{id}/keep): the live
session captured as a prefix at the point, the probe's intercepts and until,
the original's first moment past the point an eval matched as its slice, and
what the app's evals said of it there; its owner --experiment or
--benchmark. Prints the case.

  arbor quality probe keep p-1 --name "refund, asked twice" --experiment x-1`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body, err := o.body()
			if err != nil {
				return err
			}
			body["name"] = name
			return call(cmd, cl, "POST", evalPath(app, "/probes/"+url.PathEscape(args[0])+"/keep"), body, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&name, "name", "", "the case's name (default the probe's)")
	o.add(c)
	jsonFlag(c, &asJSON, "the case")
	return c
}

func newProbeFormalizeCmd(cfg *cliConfig) *cobra.Command {
	var app, question, objective string
	var evals []string
	var holdout float64
	var seed int64
	var asJSON bool
	c := &cobra.Command{
		Use:   "formalize <id> --question text [--eval e]... [--objective eval=w[/floor],...,cost=w] [--holdout share] [--seed n] [--app a] [--json]",
		Short: "Formalize a probe as an experiment: its revision the base, its change c1, its point the first case",
		Long: `Formalizes the probe (POST …/probes/{id}/formalize): a new experiment with
the probe's revision as its base, the probe's change as its candidate c1, the
probe's point kept as its first case. Prints the experiment.

  arbor quality probe formalize p-1 --question "does brief refund better?" --eval refunds`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{"question": question, "evals": evals, "holdout": map[string]any{"share": holdout, "seed": seed}}
			if o, err := objectiveBody(objective); err != nil {
				return err
			} else if o != nil {
				body["objective"] = o
			}
			type formalized struct {
				Experiment qExperiment `json:"experiment"`
				Case       qCase       `json:"case"`
			}
			return call(cmd, cl, "POST", evalPath(app, "/probes/"+url.PathEscape(args[0])+"/formalize"), body, asJSON, func(w io.Writer, f formalized) {
				printExperiment(w, f.Experiment)
				printCase(w, f.Case)
			})
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&question, "question", "", "the experiment's question (required)")
	c.Flags().StringArrayVar(&evals, "eval", nil, "an eval it decides by (repeatable)")
	c.Flags().StringVar(&objective, "objective", "", "the ranking: eval=weight[/floor],...,cost=weight")
	c.Flags().Float64Var(&holdout, "holdout", 0, "the share of a case added held out by default")
	c.Flags().Int64Var(&seed, "seed", 0, "the seed the default holdout picks by")
	jsonFlag(c, &asJSON, "the experiment and its case")
	_ = c.MarkFlagRequired("question")
	return c
}

// checksBody reads each --check, a JSON object, and parses the list as the
// module will (check.ParseList): a field no check has is
// req.invalid.check, its detail naming the check by index, before anything
// is sent.
func checksBody(checks []string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	for _, c := range checks {
		if !json.Valid([]byte(c)) || !strings.HasPrefix(strings.TrimSpace(c), "{") {
			return nil, flagInvalid("check", fmt.Sprintf("--check %q: a check is a JSON object, e.g. {\"slot\":\"sent\",\"kind\":\"reply\",\"match\":\"refund\"}", c))
		}
		out = append(out, json.RawMessage(c))
	}
	if len(out) > 0 {
		raw, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		if _, err := check.ParseList(raw); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// clipped is a text on one line, at most 60 runes.
func clipped(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 60 {
		text = string(r[:60]) + "…"
	}
	return text
}

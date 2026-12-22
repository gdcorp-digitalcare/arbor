package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// The second design's evals (docs/2026-11-08-design-eval-v2.md §6): an eval is a
// matcher, its judgements and its grade rule, versioned, the app's; a
// grade one eval's verdict on one moment of a session. `arbor quality eval set |
// list | get | rm` are the eval's routes (…/evals/{eval}), `grade` grades a
// session now (POST …/grades), `grades` lists the grades with their
// aggregate (GET …/grades?eval=).

// evalEntity is an eval as the routes answer it (quality.Eval).
type evalEntity struct {
	Name    string            `json:"name"`
	Version int               `json:"version"`
	Note    string            `json:"note,omitempty"`
	Matcher json.RawMessage   `json:"matcher"`
	Checks  []json.RawMessage `json:"checks,omitempty"`
	Judge   *struct {
		Agent  string `json:"agent,omitempty"`
		Rubric string `json:"rubric,omitempty"`
		Score  string `json:"score,omitempty"`
	} `json:"judge,omitempty"`
	Rule string `json:"rule"`
}

// judgeName is the eval's judge in a word: its agent (the grader for
// none) and the score it grades by.
func (e evalEntity) judgeName() string {
	if e.Judge == nil {
		return "-"
	}
	agent, score := e.Judge.Agent, e.Judge.Score
	if agent == "" {
		agent = "grader"
	}
	if score == "" {
		score = "score"
	}
	return agent + " (" + score + ")"
}

// evalGrade is a grade as the routes answer it (quality.Grade).
type evalGrade struct {
	Session string      `json:"session"`
	Version int         `json:"version"`
	Slice   match.Slice `json:"slice"`
	Checks  []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"checks"`
	Judge *struct {
		Agent   string `json:"agent"`
		Reason  string `json:"reason"`
		Error   string `json:"error"`
		Skipped bool   `json:"skipped"`
	} `json:"judge"`
	Value      *float64           `json:"value"`
	Measures   map[string]float64 `json:"measures"`
	CostMicros int64              `json:"cost_micros"`
	Error      string             `json:"error"`
	Revision   int                `json:"revision"`
	Arm        string             `json:"arm"`
	Run        string             `json:"run"`
	Source     struct {
		Kind    string `json:"kind"`
		RunKind string `json:"run_kind"`
	} `json:"source"`
}

// evalAggregate is a group's mean and count (quality.GradeAggregate).
type evalAggregate struct {
	Revision   int     `json:"revision"`
	Arm        string  `json:"arm"`
	Source     string  `json:"source"`
	Bucket     *string `json:"bucket"`
	Count      int     `json:"count"`
	Mean       float64 `json:"mean"`
	Ungraded   int     `json:"ungraded"`
	CostMicros int64   `json:"cost_micros"`
	Measures   map[string]struct {
		Count int     `json:"count"`
		Mean  float64 `json:"mean"`
	} `json:"measures"`
}

// measuresLine is the measures by name: "tone 0.50, care 0.25".
func measuresLine(ms map[string]float64) string {
	names := make([]string, 0, len(ms))
	for k := range ms {
		names = append(names, k)
	}
	sort.Strings(names)
	var parts []string
	for _, k := range names {
		parts = append(parts, fmt.Sprintf("%s %.2f", k, ms[k]))
	}
	return strings.Join(parts, ", ")
}

// printGrade is a grade's lines: the moment, the grade, its measures and
// cost, then each check's verdict and the judge's reason.
func printGrade(w io.Writer, g evalGrade) {
	value := "-"
	if g.Value != nil {
		value = fmt.Sprintf("%.2f", *g.Value)
	}
	line := fmt.Sprintf("%s %s  %s", g.Session, g.Slice, value)
	if m := measuresLine(g.Measures); m != "" {
		line += "  " + m
	}
	line += fmt.Sprintf("  $%.6f", float64(g.CostMicros)/1e6)
	if g.Error != "" {
		line += "  " + g.Error
	}
	fmt.Fprintln(w, line)
	for _, c := range g.Checks {
		fmt.Fprintf(w, "  %s  %s  %s\n", c.Status, c.Name, c.Reason)
	}
	if j := g.Judge; j != nil {
		switch {
		case j.Skipped:
			fmt.Fprintf(w, "  %s: not asked (a check failed)\n", j.Agent)
		case j.Error != "":
			fmt.Fprintf(w, "  %s could not grade: %s\n", j.Agent, j.Error)
		default:
			fmt.Fprintf(w, "  %s: %s\n", j.Agent, j.Reason)
		}
	}
}

// storedEval is an eval as GET …/evals/{eval} answers it, the fields a
// set writes back.
type storedEval struct {
	Note      string            `json:"note"`
	Matcher   json.RawMessage   `json:"matcher"`
	Checks    []json.RawMessage `json:"checks"`
	Judge     map[string]any    `json:"judge"`
	Rule      string            `json:"rule"`
	Threshold *float64          `json:"threshold"`
	ReadableN *int              `json:"readable_n"`
}

func newEvalSetCmd(cfg *cliConfig) *cobra.Command {
	var app, matcher, note, judge, rubric, score string
	var checks []string
	var asJSON bool
	c := &cobra.Command{
		Use:   "set <name> [--matcher <json|@file>] [--check json]... [--rubric text|@file] [--judge <agent>] [--score name] [--note text] [--app a] [--json]",
		Short: "Write an eval: its matcher, checks and judge (a merge: a flag left out keeps the field); an edit is a new version; prints the version",
		Long: `Writes an eval of the app (PUT …/evals/{name}, docs/2026-11-08-design-eval-v2.md §4).
A set is a merge: it reads the latest version (GET …/evals/{name}), changes
what its flags give and writes the rest back as it was, so a flag left out
never clears a field; an eval that does not exist yet is created from the
flags, and needs --matcher. --matcher is when it applies, a JSON object or
@file ({"when": {"actor_ran": {"definition": "triage"}}, "once": true,
"window": {"extend": "subtree"}, "context": {"turns": 3}}; the vocabulary:
actor_ran, tool_called, message_arrived, cap_fired, session_closed,
label_set, and, or, not); --check (repeatable) is a check read against the
window, and the checks given replace the eval's (the reference: arbor docs
get 2026-10-21-design-eval.md --heading "7.1 The check reference"); --rubric, --judge
or --score give it a judge, each changing its own field: the shipped grader
(no --judge) or a root of the app's own, scoring against --rubric, the
score named --score (default score) the grade, its other scores measures.
The grade rule is the default: a failed check is 0, else the judge's score,
else 1. A set of what the latest version says writes nothing; any other is
a new version. The matcher and the checks are checked before anything is
sent. --json prints the eval as one object.

  arbor quality eval set asks-first --matcher '{"when":{"actor_ran":{"definition":"triage"}}}' --rubric "Asks before it refunds." --score asked
  arbor quality eval set refunds --matcher @refunds.json --check '{"slot":"recorded","call":"refund"}' --json | jq .version
  arbor quality eval set refunds --note "the refunds that went wrong"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if matcher != "" {
				mt, err := textOrFile("matcher", matcher)
				if err != nil {
					return err
				}
				parsed, err := match.Parse(json.RawMessage(mt))
				if err != nil {
					return err
				}
				body["matcher"] = parsed
			}
			var cs []json.RawMessage
			if cs, err = checksBody(checks); err != nil {
				return err
			}
			if rubric, err = textOrFile("rubric", rubric); err != nil {
				return err
			}
			path := evalPath(app, "/evals/"+url.PathEscape(args[0]))
			var stored storedEval
			switch err := cl.do(cmd.Context(), "GET", path, nil, &stored); {
			case err == nil:
				// the stored fields first, the flags' over them
				if _, ok := body["matcher"]; !ok {
					body["matcher"] = stored.Matcher
				}
				body["note"] = stored.Note
				if stored.Checks != nil {
					body["checks"] = stored.Checks
				}
				if stored.Judge != nil {
					body["judge"] = stored.Judge
				}
				if stored.Rule != "" {
					body["rule"] = stored.Rule
				}
				if stored.Threshold != nil {
					body["threshold"] = *stored.Threshold
				}
				if stored.ReadableN != nil {
					body["readable_n"] = *stored.ReadableN
				}
			case domain.HasCode(err, "not_found"):
				if _, ok := body["matcher"]; !ok {
					return flagInvalid("matcher", "--matcher says when the eval applies: a JSON object or @file (a new eval needs one)")
				}
			default:
				return err
			}
			if cmd.Flags().Changed("note") {
				body["note"] = note
			}
			if cmd.Flags().Changed("check") {
				body["checks"] = cs
			}
			if judge != "" || rubric != "" || score != "" {
				j := map[string]any{}
				if prev, ok := body["judge"].(map[string]any); ok {
					for k, v := range prev {
						j[k] = v
					}
				}
				if judge != "" {
					j["agent"] = judge
				}
				if rubric != "" {
					j["rubric"] = rubric
				}
				if score != "" {
					j["score"] = score
				}
				body["judge"] = j
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "PUT", path, body, &raw); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), raw)
			}
			var e evalEntity
			if err := json.Unmarshal(raw, &e); err != nil {
				return domain.Internal("read the eval", err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "eval %s version %d\n", e.Name, e.Version)
			return err
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&matcher, "matcher", "", "when the eval applies: a JSON object {when, once?, window?, context?}, or @file (required for a new eval)")
	c.Flags().StringArrayVar(&checks, "check", nil, `a check read against the window, a JSON object {"slot": ..., fields} (repeatable; the checks given replace the eval's)`)
	c.Flags().StringVar(&rubric, "rubric", "", "what the judge grades against: a text, or @file")
	c.Flags().StringVar(&judge, "judge", "", "a root of the app's own that judges (default: the shipped grader)")
	c.Flags().StringVar(&score, "score", "", "the judge's score that is the grade (default score); its others are measures")
	c.Flags().StringVar(&note, "note", "", "what the eval tests and why")
	c.Flags().BoolVar(&asJSON, "json", false, "print the eval as JSON")
	return c
}

func newEvalListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--app a] [--json]",
		Short: "List the app's evals, the latest version of each",
		Long: `Lists the app's evals (GET …/evals), by name, the latest version of each: its
version, its judge and the score it grades by, its checks, its note. The
route does not page. --json prints the evals, [{name, version, matcher,
checks, judge, rule, note, …}].

  arbor quality eval list
  arbor quality eval list --json | jq '.[] | {name, version}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var raw struct {
				Items []json.RawMessage `json:"items"`
			}
			if err := cl.do(cmd.Context(), "GET", evalPath(app, "/evals"), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw.Items)
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "name\tversion\tjudge\tchecks\tnote")
			for _, item := range raw.Items {
				var e evalEntity
				if err := json.Unmarshal(item, &e); err != nil {
					return domain.Internal("read an eval", err)
				}
				fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%s\n", e.Name, e.Version, e.judgeName(), len(e.Checks), clipped(e.Note))
			}
			return tw.Flush()
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the evals as JSON")
	return c
}

func newEvalGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var version int
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <name> [--version n] [--app a] [--json]",
		Short: "Print an eval: its version, note, matcher, checks and judge",
		Long: `Prints an eval of the app (GET …/evals/{name}): the latest version, or
--version's. --json prints the eval as one object.

  arbor quality eval get asks-first
  arbor quality eval get asks-first --version 1 --json | jq .matcher`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			path := "/evals/" + url.PathEscape(args[0])
			if version > 0 {
				path += "?version=" + strconv.Itoa(version)
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", evalPath(app, path), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var e evalEntity
			if err := json.Unmarshal(raw, &e); err != nil {
				return domain.Internal("read the eval", err)
			}
			fmt.Fprintf(out, "eval %s version %d\n", e.Name, e.Version)
			if e.Note != "" {
				fmt.Fprintf(out, "note: %s\n", e.Note)
			}
			fmt.Fprintf(out, "matcher: %s\n", e.Matcher)
			for _, c := range e.Checks {
				fmt.Fprintf(out, "check: %s\n", c)
			}
			if e.Judge != nil {
				fmt.Fprintf(out, "judge: %s\n", e.judgeName())
				if e.Judge.Rubric != "" {
					fmt.Fprintf(out, "rubric: %s\n", e.Judge.Rubric)
				}
			}
			_, err = fmt.Fprintf(out, "rule: %s\n", e.Rule)
			return err
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().IntVar(&version, "version", 0, "the version (default: the latest)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the eval as JSON")
	return c
}

func newEvalRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <name> --yes [--app a] [--json]",
		Short: "Delete an eval: every version, and the grades it took",
		Long: `Deletes an eval of the app (DELETE …/evals/{name}): every version, and every
grade it took. --json prints {"deleted": name}.

  arbor quality eval rm asks-first --yes
  arbor quality eval rm asks-first --yes --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", evalPath(app, "/evals/"+url.PathEscape(args[0])), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"deleted": args[0]})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "eval %s deleted\n", args[0])
			return err
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print what was deleted as JSON")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete eval " + args[0] + " (every version, and the grades it took)"
	})
}

func newEvalGradeCmd(cfg *cliConfig) *cobra.Command {
	var app, session string
	var asJSON bool
	c := &cobra.Command{
		Use:   "grade <eval> --session <id> [--app a] [--json]",
		Short: "Grade a session by an eval now; print its grades",
		Long: `Grades a session of the app by the eval's latest version (POST
…/grades {eval, session}, the grades' source on_demand): each moment its matcher finds, its checks read
against the moment's window, its judge (when it has one and no check
failed) asked once; the grades are written, replacing the session's grades
of that version. A live session is read as it stands (a window that
reaches past its end is graded so far); a closed or archived one whole.
Prints a grade a moment: the session and the window, the grade (0 to 1; -
when the judge could not answer), its measures and cost, each check's
verdict, the judge's reason. --json prints the grades, [{session, slice,
value, measures, checks, judge, …}].

  arbor quality eval grade asks-first --session s-1
  arbor quality eval grade asks-first --session s-1 --json | jq '.[] | {slice, value}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var raw struct {
				Items []json.RawMessage `json:"items"`
			}
			if err := cl.do(cmd.Context(), "POST", evalPath(app, "/grades"), map[string]any{"eval": args[0], "session": session}, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw.Items)
			}
			if len(raw.Items) == 0 {
				fmt.Fprintf(out, "eval %s found no moment in %s\n", args[0], session)
			}
			for _, item := range raw.Items {
				var g evalGrade
				if err := json.Unmarshal(item, &g); err != nil {
					return domain.Internal("read a grade", err)
				}
				printGrade(out, g)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&session, "session", "", "the session to grade (required)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the grades as JSON")
	_ = c.MarkFlagRequired("session")
	return c
}

func newEvalGradesCmd(cfg *cliConfig) *cobra.Command {
	var app, session, run, since, until, by, bucket, after string
	var version, limit int
	var live, asJSON bool
	c := &cobra.Command{
		Use:   "grades <eval> [--version n] [--session id] [--run id | --live] [--since t] [--until t] [--by revision|arm|source] [--bucket 24h] [--limit n] [--after next] [--app a] [--json]",
		Short: "List an eval's grades, newest first, with their mean and count by revision, arm or source",
		Long: `Lists the grades an eval took (GET …/grades?eval=), newest first by when
their moment ended, narrowed to a --version, a --session, a --run's
replays or the --live sessions' only, and the moments that ended from
--since to before --until (RFC 3339 times); first the aggregate of every
grade the filter holds, a mean and a count by revision (--by arm: by the
replay's arm; --by source: by the component that graded, on_demand,
run:experiment, run:holdout, run:regression, probe), in windows of --bucket (24h:
a day's) when given, with the grades taken with no value and each
measure's mean; then a grade a moment. The route pages: --limit (default
and at most 500) and --after the next a page printed; the human form says
when more is left. --json prints the route's body, {items, next?,
aggregate}.

  arbor quality eval grades asks-first --bucket 24h --since 2026-11-01T00:00:00Z
  arbor quality eval grades asks-first --limit 50 --json | jq '{next, aggregate}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			q := url.Values{}
			for k, v := range map[string]string{"eval": args[0], "session": session, "run": run, "since": since, "until": until, "by": by, "bucket": bucket, "after": after} {
				if v != "" {
					q.Set(k, v)
				}
			}
			if version > 0 {
				q.Set("version", strconv.Itoa(version))
			}
			if limit > 0 {
				q.Set("limit", strconv.Itoa(limit))
			}
			if live {
				q.Set("live", "true")
			}
			path := "/grades?" + q.Encode()
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "GET", evalPath(app, path), nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var page struct {
				Items     []evalGrade     `json:"items"`
				Next      string          `json:"next"`
				Aggregate []evalAggregate `json:"aggregate"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return domain.Internal("read the grades", err)
			}
			group := "revision"
			if by == "arm" || by == "source" {
				group = by
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			head := group + "\tcount\tmean\tungraded\tcost\tmeasures"
			if bucket != "" {
				head = group + "\tfrom\tcount\tmean\tungraded\tcost\tmeasures"
			}
			fmt.Fprintln(tw, head)
			for _, a := range page.Aggregate {
				key := "r" + strconv.Itoa(a.Revision)
				switch group {
				case "arm":
					key = a.Arm
					if key == "" {
						key = "(live)"
					}
				case "source":
					key = a.Source
				}
				ms := map[string]float64{}
				for k, m := range a.Measures {
					ms[k] = m.Mean
				}
				row := fmt.Sprintf("%s\t%d\t%.3f\t%d\t$%.6f\t%s", key, a.Count, a.Mean, a.Ungraded, float64(a.CostMicros)/1e6, measuresLine(ms))
				if bucket != "" {
					from := "-"
					if a.Bucket != nil {
						from = *a.Bucket
					}
					row = fmt.Sprintf("%s\t%s\t%d\t%.3f\t%d\t$%.6f\t%s", key, from, a.Count, a.Mean, a.Ungraded, float64(a.CostMicros)/1e6, measuresLine(ms))
				}
				fmt.Fprintln(tw, row)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			for _, g := range page.Items {
				printGrade(out, g)
			}
			if page.Next != "" {
				fmt.Fprintf(out, "more: --after %s\n", page.Next)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().IntVar(&version, "version", 0, "one version's grades (default: every version's)")
	c.Flags().StringVar(&session, "session", "", "one session's grades")
	c.Flags().StringVar(&run, "run", "", "one run's grades (its replays')")
	c.Flags().BoolVar(&live, "live", false, "the live sessions' grades only (no run's)")
	c.Flags().StringVar(&since, "since", "", "the moments that ended at or after this time (RFC 3339)")
	c.Flags().StringVar(&until, "until", "", "the moments that ended before this time (RFC 3339)")
	c.Flags().StringVar(&by, "by", "", "the aggregate's groups: revision (default) | arm | source")
	c.Flags().StringVar(&bucket, "bucket", "", "the aggregate's windows of time, a duration (1h, 24h)")
	c.Flags().IntVar(&limit, "limit", 0, "grades on the page (default and at most 500)")
	c.Flags().StringVar(&after, "after", "", "the next a page printed: the page after it")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

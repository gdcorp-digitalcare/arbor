package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// The operator's loop from the shell (model.md §2.12): fork a session
// (onto a revision or a label, as a replay), replay it against its recorded
// exchanges, and compare two sessions.

// forkFlags are the flags session fork and session replay share.
type forkFlags struct {
	session, app, label, table string
	at, through                int64
	revision                   int
	intercepts, tolerate       []string
	strict                     bool
	seed                       int64
}

func (f *forkFlags) add(c *cobra.Command, atHelp string) {
	c.Flags().StringVar(&f.session, "session", "", "the session to fork (required)")
	addAppFlag(c, &f.app)
	c.Flags().Int64Var(&f.at, "at", 0, atHelp)
	c.Flags().IntVar(&f.revision, "revision", 0, "run revision N of the session's app instead of the session's own (admitted when every actor the fork copies is still defined there)")
	c.Flags().StringVar(&f.label, "label", "", "run the revision this label names (stable, canary, ...) instead of the session's own")
	c.Flags().StringArrayVar(&f.intercepts, "intercept", nil, `<cutpoint>=<mode>[:<json>] or <cutpoint>=fault,after:<n>[,every:<n>]: who answers a cutpoint's calls (repeatable): tool:lookup=stub:{"ok":true}, model=recorded, tool:lookup=fuzz, http:api.example.com=fault:{"kind":"timeout"}, kernel:commit=fault,after:3 (a --dev node's); the JSON is a stub's value, a fault's {kind, retryable, message, after, every}, a fuzz's {invalid}`)
	c.Flags().StringVar(&f.table, "intercepts", "", "a table of intercepts, a JSON array of rows {cutpoint, mode, values, ...}, from a file or - for stdin; --intercept rows are added to it")
	c.Flags().StringSliceVar(&f.tolerate, "tolerate", nil, "the request parts the model's recorded row leaves out of its match up to --through: instructions, tools, model, options")
	c.Flags().Int64Var(&f.through, "through", 0, "the origin's position --tolerate holds through (default: the fork's position)")
	c.Flags().BoolVar(&f.strict, "strict", false, "end the fork at the model's branch point instead of going on live (the model's recorded row)")
	c.Flags().Int64Var(&f.seed, "seed", 0, "seed the fork's randomness: fuzz and the sandbox's Math.random repeat under the same seed")
	_ = c.MarkFlagRequired("session")
}

// body is the fork route's body for these flags: the table is the
// --intercepts document, then each --intercept row; --tolerate, --through
// and --strict go on the model's recorded row (replay adds one).
func (f *forkFlags) body(cmd *cobra.Command, replay bool) (map[string]any, error) {
	if f.revision > 0 && f.label != "" {
		return nil, domain.Invalid("--revision or --label, not both", domain.FieldDetail("label", "exclusive", "name a revision or a label"))
	}
	body := map[string]any{"at": f.at}
	if f.revision > 0 {
		body["revision"] = f.revision
	}
	if f.label != "" {
		body["label"] = f.label
	}
	var rows []map[string]any
	if f.table != "" {
		raw, err := readFileOrStdin(cmd.InOrStdin(), f.table)
		if err != nil {
			return nil, fmt.Errorf("--intercepts: %w", err)
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("--intercepts %s: not a JSON array of rows: %v", f.table, err)
		}
	}
	for _, s := range f.intercepts {
		row, err := interceptRow(s)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	model := -1
	for i, r := range rows {
		if r["cutpoint"] == "model" {
			model = i
		}
	}
	if replay && model < 0 {
		rows, model = append(rows, map[string]any{"cutpoint": "model", "mode": "recorded"}), len(rows)
	}
	if len(f.tolerate) > 0 || f.through != 0 || f.strict {
		if model < 0 || rows[model]["mode"] != "recorded" {
			return nil, fmt.Errorf("--tolerate, --through and --strict are the model's recorded row's: add --intercept model=recorded")
		}
		if len(f.tolerate) > 0 {
			rows[model]["tolerate"] = f.tolerate
		}
		if f.through != 0 {
			rows[model]["through"] = f.through
		}
		if f.strict {
			rows[model]["strict"] = true
		}
	}
	if len(rows) > 0 {
		body["intercepts"] = rows
	}
	if flagChanged(cmd, "seed") {
		body["seed"] = f.seed
	}
	return body, nil
}

// interceptRow reads one --intercept: <cutpoint>=<mode>[:<json>], the JSON
// a stub's value, a fault's {kind, retryable, message, after, every}, a
// fuzz's {invalid}.
func interceptRow(s string) (map[string]any, error) {
	cut, spec, ok := strings.Cut(s, "=")
	if comma, colon := strings.IndexByte(spec, ','), strings.IndexByte(spec, ':'); ok && cut != "" && comma >= 0 && (colon < 0 || comma < colon) {
		return faultSchedule(s, cut, spec)
	}
	mode, arg, hasArg := strings.Cut(spec, ":")
	if !ok || cut == "" || mode == "" {
		return nil, fmt.Errorf("--intercept %q: want <cutpoint>=<mode>[:<json>]", s)
	}
	row := map[string]any{"cutpoint": cut, "mode": mode}
	if !hasArg {
		return row, nil
	}
	if !json.Valid([]byte(arg)) {
		return nil, fmt.Errorf("--intercept %q: %q is not JSON", s, arg)
	}
	switch mode {
	case "stub":
		row["values"] = []json.RawMessage{json.RawMessage(arg)}
	case "fault", "fuzz":
		var o map[string]json.RawMessage
		if err := json.Unmarshal([]byte(arg), &o); err != nil {
			return nil, fmt.Errorf("--intercept %q: a %s's JSON is an object", s, mode)
		}
		fault := map[string]json.RawMessage{}
		for k, v := range o {
			switch k {
			case "after", "every", "invalid":
				row[k] = v
			default:
				fault[k] = v
			}
		}
		if len(fault) > 0 {
			row["fault"] = fault
		}
	default:
		return nil, fmt.Errorf("--intercept %q: %s takes no JSON", s, mode)
	}
	return row, nil
}

// faultSchedule reads a fault row whose schedule is inline:
// <cutpoint>=fault,after:<n>[,every:<n>] (each a count of calls, 1 or
// more), the chaos rows' short form (kernel:commit=fault,after:3).
func faultSchedule(s, cut, spec string) (map[string]any, error) {
	parts := strings.Split(spec, ",")
	if parts[0] != "fault" {
		return nil, fmt.Errorf("--intercept %q: only a fault takes after and every inline", s)
	}
	row := map[string]any{"cutpoint": cut, "mode": "fault"}
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, ":")
		n, err := strconv.Atoi(v)
		if k != "after" && k != "every" || err != nil || n < 1 {
			return nil, fmt.Errorf("--intercept %q: want <cutpoint>=fault,after:<n>[,every:<n>], each a count of calls (1 or more)", s)
		}
		row[k] = n
	}
	return row, nil
}

// readFileOrStdin reads path, or in when path is "-".
func readFileOrStdin(in io.Reader, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(in)
	}
	return os.ReadFile(path)
}

// newSessionForkCmd is `arbor session fork`: POST /v1/apps/{app}/sessions/{id}/fork.
// It prints the fork's session id first, then the rest, or the whole
// answer with --json.
func newSessionForkCmd(cfg *cliConfig) *cobra.Command {
	var f forkFlags
	var replay, asJSON bool
	var overlay string
	var prompts []string
	var untilSteps int64
	c := &cobra.Command{
		Use:   "fork --session <id> --at <pos> [--revision n | --label l] [--replay] [--intercept cutpoint=mode[:json]]... [--intercepts file|-] [--tolerate parts] [--through pos] [--strict] [--seed n] [--overlay file|-] [--prompt id=file] [--until-steps n]",
		Short: "Fork a session at a ledger position (a replay outside --dev); prints the fork's session id first",
		Long: `Forks a session at a ledger position (POST /v1/apps/{app}/sessions/{id}/fork): the end
of a write, an entry marked fork_point in the ledger. The fork runs the
session's revision, or --revision / --label's when every actor it copies is
still defined there (conflict.fork_incompatible otherwise, with the
declaration diff). Who answers its calls is its table of intercepts: each
--intercept <cutpoint>=<mode>[:<json>] is a row (cutpoints model,
model:<role>, tool, tool:<name>, module:<name>.<method>, http:<host>, and
on a --dev node kernel:commit|lease|ephemeral|artifact; modes live, recorded,
stub, generate, fuzz, fault; a fault's schedule inline as
<cutpoint>=fault,after:<n>[,every:<n>]), --intercepts a JSON array of rows;
with none its tools answer from the origin's record and its model live.
--tolerate, --through and --strict go on the model's recorded row; --seed
seeds its randomness. A plain fork is a development
node's (--dev); --replay forks as a replay on any node: kept out of the
session list and the stats, archived when it ends. --overlay puts a
document ({prompts, tools, models}) over the definition the fork runs, and
--prompt id=<file> gives one declared prompt's text; --until-steps stops
the fork N steps past the point (its actors parked, cap_reached). The
fork's session id is printed alone on the first line, the rest after it;
--json prints the whole answer. --intercepts - and --overlay - read stdin.

  arbor session fork --session s-1 --at 42 --replay --intercept model=recorded
  arbor session fork --session s-1 --at 42 --replay --json | jq -r .session_id`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, f.app, f.session)
			if err != nil {
				return err
			}
			body, err := f.body(cmd, false)
			if err != nil {
				return err
			}
			if replay {
				body["replay"] = true
			}
			if o, err := overlayBody(cmd.InOrStdin(), overlay, prompts); err != nil {
				return err
			} else if o != nil {
				body["overlay"] = o
			}
			if untilSteps != 0 {
				body["until"] = map[string]any{"steps": untilSteps}
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "POST", ref.path("/fork"), body, &out); err != nil {
				return nearestForkPoints(err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out["session_id"])
			delete(out, "session_id")
			return writeJSON(cmd.OutOrStdout(), out)
		},
	}
	f.add(c, "the ledger position to fork at, inclusive: the end of a write (an entry marked fork_point; required)")
	c.Flags().BoolVar(&replay, "replay", false, "fork as a replay: admitted outside --dev, kept out of the session list and the stats, archived when it ends")
	c.Flags().BoolVar(&asJSON, "json", false, "print the whole answer as one JSON object instead of the session id first")
	c.Flags().StringVar(&overlay, "overlay", "", "an overlay, a JSON object of flat keys ({\"prompt.style\": {\"text\": \"...\"}, \"actor.front.model.model\": \"...\"}), from a file or - for stdin: put over the definition the fork runs")
	c.Flags().StringArrayVar(&prompts, "prompt", nil, "id=<file>: a declared prompt's text from a file, over the overlay's (repeatable)")
	c.Flags().Int64Var(&untilSteps, "until-steps", 0, "stop the fork this many steps past the point: its actors are parked (cap_reached)")
	_ = c.MarkFlagRequired("at")
	return c
}

// overlayBody is the fork's overlay, a map of flat keys
// (docs/2026-10-23-design-overlay.md §3.2): the document at path ("-": in, "" none)
// with each --prompt id=<file> as its key prompt.<id>, the text inline,
// over the document's; nil for none.
func overlayBody(in io.Reader, path string, prompts []string) (map[string]any, error) {
	o := map[string]any{}
	if path != "" {
		var raw []byte
		var err error
		if path == "-" {
			raw, err = io.ReadAll(in)
		} else {
			raw, err = os.ReadFile(path)
		}
		if err != nil {
			return nil, fmt.Errorf("--overlay: %w", err)
		}
		if err := json.Unmarshal(raw, &o); err != nil || o == nil {
			return nil, fmt.Errorf("--overlay %s: not a JSON object: %v", path, err)
		}
	}
	for _, p := range prompts {
		id, file, ok := strings.Cut(p, "=")
		if !ok || id == "" || file == "" {
			return nil, fmt.Errorf("--prompt %q: want id=<file>", p)
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("--prompt %s: %w", id, err)
		}
		o[domain.JoinKey(domain.KeyPrefixPrompt, id)] = map[string]any{"text": string(text)}
	}
	if len(o) == 0 {
		return nil, nil
	}
	return o, nil
}

// replayAnswer is POST /v1/apps/{app}/sessions/{id}/replay/next's answer.
type replayAnswer struct {
	SessionID  string               `json:"session_id"`
	Status     string               `json:"status"`
	Fed        *replayFed           `json:"fed"`
	Left       int                  `json:"left"`
	AtRest     bool                 `json:"at_rest"`
	Done       bool                 `json:"done"`
	Branch     *domain.ReplayBranch `json:"branch"`
	Stopped    string               `json:"stopped,omitempty"`
	AdvancedMS int64                `json:"advanced_ms,omitempty"`
	Timers     int                  `json:"timers,omitempty"`
}

type replayFed struct {
	Pos     int64           `json:"pos"`
	Agent   string          `json:"agent"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// newSessionReplayCmd is `arbor session replay`: a replay fork whose model
// calls are answered from the origin's recorded exchanges, fed the
// origin's inputs after the fork point one at a time, followed until it
// rests or branches; then the branch point (when it diverged) and the
// compare summary.
func newSessionReplayCmd(cfg *cliConfig) *cobra.Command {
	var f forkFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "replay --session <id> [--revision n | --label l] [--at pos] [--intercept cutpoint=mode[:json]]... [--tolerate parts] [--through pos] [--strict] [--seed n]",
		Short: "Replay a session against its recorded exchanges (onto a revision); print where it branched and the compare",
		Long: `Replays a session (model.md §2.12 "Intercepts" (recorded)): a replay fork at --at (default
0: the session's first write) whose model calls are answered from the
session's recorded exchanges, matched request by request, at zero cost. The
fork is fed what the session was told after the fork point, one input at a
time, each once the fork is at rest, and followed until it rests with
nothing left or branches: the first model request the record does not hold.
On --revision or --label the fork runs that revision, so a changed prompt
branches where it first changes a request. Without --strict a branch goes
on live; with it the replay ends there. --tolerate leaves request parts
(instructions, tools, model, options) out of the match up to --through, so
a changed prompt replays from the record to that point and branches past
it. Other --intercept rows answer the fork's tools. Prints the branch point (the step,
the actor, which parts of the request differed) and the compare summary
(both sides' spend and the first differing step); --json prints both.
--intercepts - reads the table from stdin.

  arbor session replay --session s-1 --label canary
  arbor session replay --session s-1 --at 42 --json | jq .compare.first_difference`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, f.app, f.session)
			if err != nil {
				return err
			}
			body, err := f.body(cmd, true)
			if err != nil {
				return err
			}
			body["replay"] = true
			var fork struct {
				SessionID string `json:"session_id"`
			}
			if err := cl.do(cmd.Context(), "POST", ref.path("/fork"), body, &fork); err != nil {
				return nearestForkPoints(err)
			}
			errOut, out := cmd.ErrOrStderr(), cmd.OutOrStdout()
			fmt.Fprintf(errOut, "replay %s of %s\n", fork.SessionID, f.session)
			every := cfg.replayPoll
			if every <= 0 {
				every = 250 * time.Millisecond
			}
			var last replayAnswer
			for {
				var a replayAnswer
				if err := cl.do(cmd.Context(), "POST", sessionPath(ref.App, fork.SessionID, "/replay/next"), nil, &a); err != nil {
					return err
				}
				prev := last
				last = a
				if a.Fed != nil {
					fmt.Fprintf(errOut, "fed %s at %d to %s (%d left)\n", a.Fed.Kind, a.Fed.Pos, a.Fed.Agent, a.Left)
				}
				if a.AdvancedMS > prev.AdvancedMS {
					fmt.Fprintf(errOut, "advanced the fork's clock by %s (%d timers made due), as the origin's time passed\n",
						time.Duration(a.AdvancedMS-prev.AdvancedMS)*time.Millisecond, a.Timers-prev.Timers)
				}
				if a.Done || a.Branch != nil && a.AtRest {
					break
				}
				select {
				case <-cmd.Context().Done():
					return cmd.Context().Err()
				case <-time.After(every):
				}
			}
			var cmp map[string]any
			if err := cl.do(cmd.Context(), "GET", "/v1/admin/sessions/"+url.PathEscape(f.session)+"/compare?with="+url.QueryEscape(fork.SessionID), nil, &cmp); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, map[string]any{"fork": fork.SessionID, "replay": last, "compare": cmp})
			}
			fmt.Fprintln(out, fork.SessionID)
			if b := last.Branch; b != nil {
				fmt.Fprintf(out, "branched at step %d of %s (%s, epoch %d, call %d): %s differed from %s\n",
					b.Step, b.Definition, b.Agent, b.Epoch, b.Call, strings.Join(b.Diff, ", "), recordedOrNone(b.Exchange))
			} else {
				fmt.Fprintln(out, "replayed whole: no branch")
			}
			printCompare(out, cmp)
			return nil
		},
	}
	f.add(c, "the ledger position to fork at (0: the session's first write)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the replay's last answer and the compare as one JSON object")
	return c
}

// newSessionCompareCmd is `arbor session compare`: GET
// /v1/admin/sessions/{id}/compare.
func newSessionCompareCmd(cfg *cliConfig) *cobra.Command {
	var session, with string
	var from int64
	var asJSON bool
	c := &cobra.Command{
		Use:   "compare --session <a> --with <b> [--from pos]",
		Short: "Compare two sessions step by step from the fork point; print each side's spend and the first difference",
		Long: `Compares two sessions (GET /v1/admin/sessions/{id}/compare): an origin and its
fork, or any two. Each side's steps from --from (default: the fork point
when one is the other's fork) are aligned by actor definition and order and
judged by what a step commits: the messages it consumed, its calls, what it
sent, the state it left. Prints each side's spend, the first differing step
and a replay's branch point; --json prints the whole comparison.

  arbor session compare --session s-1 --with s-2
  arbor session compare --session s-1 --with s-2 --json | jq .first_difference`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			path := "/v1/admin/sessions/" + url.PathEscape(session) + "/compare?with=" + url.QueryEscape(with)
			if flagChanged(cmd, "from") {
				path += "&from=" + strconv.FormatInt(from, 10)
			}
			var cmp map[string]any
			if err := cl.do(cmd.Context(), "GET", path, nil, &cmp); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), cmp)
			}
			printCompare(cmd.OutOrStdout(), cmp)
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session (A; required)")
	c.Flags().StringVar(&with, "with", "", "the session to compare it with (B; required)")
	c.Flags().Int64Var(&from, "from", 0, "start at this position of A's ledger (default: the fork point when one is the other's fork)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the whole comparison as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("with")
	return c
}

// printCompare is the compare summary: each side's spend and steps, the
// first differing step and what differed, a replay's branch point.
func printCompare(w io.Writer, cmp map[string]any) {
	side := func(name string) {
		s, _ := cmp[name].(map[string]any)
		sp, _ := s["spend"].(map[string]any)
		fmt.Fprintf(w, "%s %v: r%v, %v steps, %v micros\n", name, s["session_id"], s["revision"], s["steps"], sp["total_micros"])
	}
	side("a")
	side("b")
	first, _ := cmp["first_difference"].(float64)
	rows, _ := cmp["rows"].([]any)
	if first < 0 || int(first) >= len(rows) {
		fmt.Fprintln(w, "no difference")
		return
	}
	row, _ := rows[int(first)].(map[string]any)
	var at []string
	for _, k := range []string{"a", "b"} {
		if st, ok := row[k].(map[string]any); ok {
			at = append(at, fmt.Sprintf("%s step %v (epoch %v) at %v", k, st["step"], st["epoch"], st["pos"]))
		}
	}
	var differs []string
	if ds, ok := row["differs"].([]any); ok {
		for _, d := range ds {
			differs = append(differs, fmt.Sprint(d))
		}
	}
	fmt.Fprintf(w, "first difference: %s #%v (%s): %s\n", row["definition"], row["index"], strings.Join(at, ", "), strings.Join(differs, ", "))
}

func recordedOrNone(s string) string {
	if s == "" {
		return "no recorded request"
	}
	return s
}

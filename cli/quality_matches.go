package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Finding matches (docs/2026-11-08-design-eval-v2.md §6): an eval's matcher asked of
// the app's history, its hits read and kept as cases, or skipped on an
// experiment's gather.

type qHit struct {
	Eval     string `json:"eval"`
	Version  int    `json:"version"`
	Session  string `json:"session"`
	Revision int    `json:"revision"`
	Ingress  string `json:"ingress"`
	Open     bool   `json:"open"`
	Slice    struct {
		From int64 `json:"from"`
		To   int64 `json:"to"`
	} `json:"slice"`
	Preview string `json:"preview"`
}

func printHit(w io.Writer, h qHit) {
	state := "closed"
	if h.Open {
		state = "open"
	}
	fmt.Fprintf(w, "%s/%d  %s %d..%d  r%d  %s", h.Session, h.Slice.From, h.Session, h.Slice.From, h.Slice.To, h.Revision, state)
	if h.Ingress != "" {
		fmt.Fprintf(w, "  via %s", h.Ingress)
	}
	if h.Preview != "" {
		fmt.Fprintf(w, "  %q", h.Preview)
	}
	fmt.Fprintln(w)
}

func newEvalMatchesCmd(cfg *cliConfig) *cobra.Command {
	var app, since, until, ingress, partition string
	var revision int
	var labels []string
	var open, closed, asJSON bool
	var pg pageFlags
	c := &cobra.Command{
		Use:   "matches <eval> [--since t] [--until t] [--revision n] [--ingress i] [--partition p] [--label k=v]... [--open | --closed] [--limit n] [--after next] [--app a] [--json]",
		Short: "Find where an eval's matcher fires in the app's sessions",
		Long: `Finds the eval's moments in the app's live sessions (POST …/evals/{eval}/matches):
the sessions are prefiltered on their columns (created since --since, 7 days
back by default, until --until; --revision, --ingress, --partition, --label,
--open or --closed), then each is read (live, or from its archive file) and
matched; a hit is a session, a slice and a preview, newest session first.
Keep one with case keep --from <session> --slice from:to --into ....

  arbor quality eval matches refunds --since 2026-11-01T00:00:00Z --ingress web --json | jq '.items[]'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			body := map[string]any{"revision": revision, "ingress": ingress, "partition": partition, "limit": pg.limit, "after": pg.after}
			window := map[string]any{}
			for _, f := range []struct{ name, v string }{{"since", since}, {"until", until}} {
				if f.v == "" {
					continue
				}
				t, err := time.Parse(time.RFC3339, f.v)
				if err != nil {
					return flagInvalid(f.name, "--"+f.name+" is a time, RFC 3339 (2026-11-01T00:00:00Z)")
				}
				window[f.name] = t.UTC().Format(time.RFC3339Nano)
			}
			if len(window) > 0 {
				body["window"] = window
			}
			switch {
			case open && closed:
				return flagInvalid("open", "--open or --closed, not both")
			case open:
				body["open"] = true
			case closed:
				body["open"] = false
			}
			ls, err := labelsBody(labels)
			if err != nil {
				return err
			}
			if ls != nil {
				body["labels"] = ls
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "POST", evalPath(app, "/evals/"+url.PathEscape(args[0])+"/matches"), body, &raw); err != nil {
				return err
			}
			return showPage(cmd, raw, asJSON, printHit)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&since, "since", "", "sessions created at or after this time (default: 7 days back)")
	c.Flags().StringVar(&until, "until", "", "sessions created before this time")
	c.Flags().IntVar(&revision, "revision", 0, "the sessions' revision")
	c.Flags().StringVar(&ingress, "ingress", "", "the sessions' ingress")
	c.Flags().StringVar(&partition, "partition", "", "the sessions' partition")
	c.Flags().StringArrayVar(&labels, "label", nil, "k=v: a label the sessions carry (repeatable)")
	c.Flags().BoolVar(&open, "open", false, "open sessions only")
	c.Flags().BoolVar(&closed, "closed", false, "closed sessions only")
	pg.add(c)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newExperimentGatherRunCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "run <experiment> [--app a] [--json]",
		Short: "Run an experiment's gather: the hits not kept or skipped yet",
		Long: `Runs the experiment's saved gather (POST …/experiments/{id}/gather/run): its
eval's matcher over the sessions its bounds admit, its window back from now,
the hits its cases hold and those skipped left out, at most its hits; the
run's time is recorded. Keep a hit with case keep --from, skip one with
experiment skip.

  arbor quality experiment gather run x-1 --json | jq '.items[]'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "POST", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/gather/run"), nil, &raw); err != nil {
				return err
			}
			return showPage(cmd, raw, asJSON, printHit)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the route's body")
	return c
}

func newExperimentSkipCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "skip <experiment> <session/from> [--app a] [--json]",
		Short: "Skip a hit of an experiment's gather: it is not offered again",
		Long: `Remembers a hit the experiment's gather offered and you do not keep (POST
…/experiments/{id}/gather/skip): the session and the slice's start, as a hit
prints them (session/from); its gather does not offer it again.

  arbor quality experiment skip x-1 s-9/14`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			session, from, err := hitArg(args[1])
			if err != nil {
				return err
			}
			return call(cmd, cl, "POST", evalPath(app, "/experiments/"+url.PathEscape(args[0])+"/gather/skip"),
				map[string]any{"session": session, "from": from}, asJSON, func(w io.Writer, e qExperiment) {
					fmt.Fprintf(w, "skipped %s/%d on experiment %s\n", session, from, e.ID)
				})
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the experiment")
	return c
}

// hitArg reads a hit's key: session/from.
func hitArg(s string) (string, int64, error) {
	i := strings.LastIndex(s, "/")
	if i <= 0 {
		return "", 0, flagInvalid("hit", "a hit is session/from, as a hit prints it")
	}
	from, err := strconv.ParseInt(s[i+1:], 10, 64)
	if err != nil || from < 1 {
		return "", 0, flagInvalid("hit", "a hit is session/from, from a position")
	}
	return s[:i], from, nil
}

// sliceArg reads --slice from:to.
func sliceArg(s string) (int64, int64, error) {
	a, b, ok := strings.Cut(s, ":")
	from, err1 := strconv.ParseInt(a, 10, 64)
	to, err2 := strconv.ParseInt(b, 10, 64)
	if !ok || err1 != nil || err2 != nil || from < 1 || to < from {
		return 0, 0, flagInvalid("slice", "--slice is from:to, positions, from 1 or more")
	}
	return from, to, nil
}

// intoArg reads --into experiment:<id> | benchmark:<name> as an owner.
func intoArg(s string) (map[string]any, error) {
	kind, id, ok := strings.Cut(s, ":")
	if !ok || id == "" || kind != "experiment" && kind != "benchmark" {
		return nil, flagInvalid("into", "--into is experiment:<id> or benchmark:<name>")
	}
	return map[string]any{kind: id}, nil
}

func newCaseAddCmd(cfg *cliConfig) *cobra.Command {
	var app, session, slice, into, name, until string
	var at int64
	var asJSON bool
	c := &cobra.Command{
		Use:   "add --session s [--at n | --slice from:to] --into experiment:<id>|benchmark:<name> [--name n] [--until reply|turn|rest|close|none|steps:N] [--app a] [--json]",
		Short: "Make a case from a session: its prefix cut at a position, or a slice of it",
		Long: `Makes a case of an owner from a live or closed session (POST …/cases): its
prefix captured at --at (0: the session's head), or, with --slice from:to,
cut at the slice's fork point with the slice as the original (its grades
taken from the app's evals, the until its extent by default). --into names
the owner. A hit an eval found is kept with case keep --from, which records
the slice's tool calls too.

  arbor quality case add --session s-9 --slice 14:20 --into benchmark:refunds --name "asked twice"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if session == "" {
				return flagInvalid("session", "--session names the session the case is cut from")
			}
			body, err := intoArg(into)
			if err != nil {
				return err
			}
			if name == "" {
				name = "from " + session
			}
			body["name"] = name
			origin := map[string]any{"session": session, "at": at}
			if slice != "" {
				if cmd.Flags().Changed("at") {
					return flagInvalid("at", "--at or --slice, not both")
				}
				from, to, err := sliceArg(slice)
				if err != nil {
					return err
				}
				body["hit"] = map[string]any{"session": session, "from": from, "to": to}
			} else {
				body["origin"] = origin
			}
			if until != "" {
				u, err := untilBody(until)
				if err != nil {
					return err
				}
				body["until"] = u
			}
			return call(cmd, cl, "POST", evalPath(app, "/cases"), body, asJSON, printCase)
		},
	}
	appFlag(c, &app)
	c.Flags().StringVar(&session, "session", "", "the session the case is cut from")
	c.Flags().Int64Var(&at, "at", 0, "the position its prefix is cut at (0: the session's head)")
	c.Flags().StringVar(&slice, "slice", "", "from:to: the slice the case is of (cut at its fork point)")
	c.Flags().StringVar(&into, "into", "", "the owner: experiment:<id> or benchmark:<name>")
	c.Flags().StringVar(&name, "name", "", "the case's name")
	c.Flags().StringVar(&until, "until", "", "how far its replay goes: reply | turn | rest | close | none | steps:N")
	jsonFlag(c, &asJSON, "the case")
	return c
}

// showPage prints a paged answer's items, or its JSON.
func showPage[T any](cmd *cobra.Command, raw json.RawMessage, asJSON bool, human func(io.Writer, T)) error {
	return show(cmd, raw, asJSON, func(w io.Writer, p struct {
		Items []T    `json:"items"`
		Next  string `json:"next"`
	}) {
		for _, it := range p.Items {
			human(w, it)
		}
		if len(p.Items) == 0 {
			fmt.Fprintln(w, "no hits")
		}
		printNext(w, p.Next)
	})
}

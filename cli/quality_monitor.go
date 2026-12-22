package cli

import (
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// The monitors (docs/2026-11-08-design-eval-v2.md §3, §4 "When a monitor grades"):
// a monitor binds evals to live sessions by a filter, a sample and a
// trigger; set writes one, a merge that creates it when absent (the
// console's recipes name these flags), resume and pause turn it, due lists
// what waits to be graded and why, graded what it graded.

type qMonitor struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Note   string `json:"note"`
	On     bool   `json:"on"`
	Filter struct {
		Ingress   string            `json:"ingress,omitempty"`
		Revision  int               `json:"revision,omitempty"`
		Partition string            `json:"partition,omitempty"`
		Labels    map[string]string `json:"labels,omitempty"`
	} `json:"filter"`
	Sample struct {
		Rate    float64 `json:"rate"`
		Ceiling int     `json:"ceiling,omitempty"`
	} `json:"sample"`
	Evals   []string `json:"evals"`
	Trigger struct {
		Kind     string `json:"kind"`
		Duration string `json:"duration,omitempty"`
	} `json:"trigger"`
}

func (m qMonitor) trigger() string {
	if m.Trigger.Duration == "" {
		return m.Trigger.Kind
	}
	d, err := time.ParseDuration(m.Trigger.Duration)
	if err != nil {
		return m.Trigger.Kind + ":" + m.Trigger.Duration
	}
	return m.Trigger.Kind + ":" + shortDuration(d)
}

// shortDuration is 24h, not 24h0m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	s = strings.TrimSuffix(s, "0s")
	return strings.TrimSuffix(s, "0m")
}

func printMonitor(w io.Writer, m qMonitor) {
	state := "on"
	if !m.On {
		state = "off"
	}
	fmt.Fprintf(w, "monitor %s  %s  evals %s  trigger %s  sample %g", m.ID, state, strings.Join(m.Evals, ","), m.trigger(), m.Sample.Rate)
	if m.Sample.Ceiling > 0 {
		fmt.Fprintf(w, "  ceiling %d/h", m.Sample.Ceiling)
	}
	var filter []string
	if m.Filter.Ingress != "" {
		filter = append(filter, "ingress "+m.Filter.Ingress)
	}
	if m.Filter.Revision > 0 {
		filter = append(filter, "r"+strconv.Itoa(m.Filter.Revision))
	}
	if m.Filter.Partition != "" {
		filter = append(filter, "partition "+m.Filter.Partition)
	}
	keys := make([]string, 0, len(m.Filter.Labels))
	for k := range m.Filter.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		filter = append(filter, k+"="+m.Filter.Labels[k])
	}
	if len(filter) > 0 {
		fmt.Fprintf(w, "  where %s", strings.Join(filter, " "))
	}
	fmt.Fprintln(w)
	if m.Note != "" {
		fmt.Fprintf(w, "  %s\n", m.Note)
	}
}

// monitorFlags are the fields set writes, each a flag.
type monitorFlags struct {
	name, note, ingress, partition, trigger, evals string
	revision, ceiling                              int
	sample                                         float64
	labels                                         []string
	off                                            bool
}

func (f *monitorFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&f.evals, "evals", "", "the evals the monitor runs, comma separated")
	c.Flags().StringVar(&f.trigger, "trigger", "", "when a match is graded: on_match | after:<duration> | quiet:<duration> | at_close")
	c.Flags().Float64Var(&f.sample, "sample", 1, "the share of matches graded, 0 to 1")
	c.Flags().IntVar(&f.ceiling, "ceiling", 0, "the most grades an hour (0: none)")
	c.Flags().StringVar(&f.ingress, "ingress", "", "only sessions that arrived through this ingress")
	c.Flags().IntVar(&f.revision, "revision", 0, "only sessions of this revision")
	c.Flags().StringVar(&f.partition, "partition", "", "only sessions of this partition")
	c.Flags().StringArrayVar(&f.labels, "label", nil, "only sessions with this label, k=v (repeat for more)")
	c.Flags().StringVar(&f.name, "name", "", "a name to show")
	c.Flags().StringVar(&f.note, "note", "", "what the monitor watches and why")
	c.Flags().BoolVar(&f.off, "off", false, "write it off (a new monitor is on; pause and resume turn one)")
}

// triggerBody reads --trigger.
func triggerBody(s string) (map[string]any, error) {
	kind, dur, has := strings.Cut(strings.TrimSpace(s), ":")
	switch kind {
	case "on_match", "at_close":
		if has {
			return nil, flagInvalid("trigger", kind+" takes no duration")
		}
		return map[string]any{"kind": kind}, nil
	case "after", "quiet":
		d, err := time.ParseDuration(dur)
		if !has || err != nil || d <= 0 {
			return nil, flagInvalid("trigger", kind+" takes a duration: "+kind+":24h")
		}
		return map[string]any{"kind": kind, "duration": dur}, nil
	}
	return nil, flagInvalid("trigger", "--trigger is on_match | after:<duration> | quiet:<duration> | at_close")
}

func labelsBody(rows []string) (map[string]string, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	out := map[string]string{}
	for _, row := range rows {
		k, v, ok := strings.Cut(row, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, flagInvalid("label", "--label is k=v")
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

func splitList(s string) []string {
	out := []string{}
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// apply writes the flags the command was given over body (a monitor as
// the route answers it, or none): every flag given replaces its field.
func (f *monitorFlags) apply(cmd *cobra.Command, body map[string]any) error {
	changed := cmd.Flags().Changed
	filter, _ := body["filter"].(map[string]any)
	if filter == nil {
		filter = map[string]any{}
	}
	sample, _ := body["sample"].(map[string]any)
	if sample == nil {
		sample = map[string]any{}
	}
	if changed("evals") {
		body["evals"] = splitList(f.evals)
	}
	if changed("trigger") {
		t, err := triggerBody(f.trigger)
		if err != nil {
			return err
		}
		body["trigger"] = t
	}
	if changed("sample") {
		sample["rate"] = f.sample
	}
	if changed("ceiling") {
		sample["ceiling"] = f.ceiling
	}
	if changed("ingress") {
		filter["ingress"] = f.ingress
	}
	if changed("revision") {
		filter["revision"] = f.revision
	}
	if changed("partition") {
		filter["partition"] = f.partition
	}
	if changed("label") {
		ls, err := labelsBody(f.labels)
		if err != nil {
			return err
		}
		filter["labels"] = ls
	}
	if changed("name") {
		body["name"] = f.name
	}
	if changed("note") {
		body["note"] = f.note
	}
	if changed("off") {
		body["on"] = !f.off
	}
	body["filter"], body["sample"] = filter, sample
	return nil
}

func monitorPath(app, id string) string { return evalPath(app, "/monitors/"+url.PathEscape(id)) }

func newMonitorSetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var f monitorFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "set <id> [--evals a,b] [--trigger on_match|after:24h|quiet:2h|at_close] [--sample 0.25] [--ceiling 40] [--ingress web] [--revision n] [--partition p] [--label k=v] [--name n] [--note text] [--off] [--app a] [--json]",
		Short: "Write a monitor: evals run over the live sessions a filter admits, sampled, graded when the trigger says (a merge: a flag left out keeps the field; created when absent)",
		Long: `Writes the monitor (PUT …/monitors/{id}). A set is a merge: it reads the
monitor (GET …/monitors/{id}) and writes it back with each field a flag
gives replaced, the rest kept; a monitor that does not exist yet is created
from the flags, and needs --evals and --trigger. The fields: the evals it
runs (--evals), the sessions it follows (--ingress, --revision, --partition
read at a session's open; --label k=v as the session goes, the labels
replaced whole), how many matches it grades (--sample, the share;
--ceiling, the most grades an hour: both decided at grading time, after the
match, so what was matched and what was not graded are counted), when a
match is graded (--trigger: on_match; after:24h since the match; quiet:2h,
once the session has had no row that long; at_close), --name and --note. A
session that closes first is graded at its close. A new monitor is on
(--off writes it off); pause and resume turn one.

  arbor quality monitor set web-refunds --evals refunds --trigger after:24h --sample 0.25 --ceiling 40 --ingress web
  arbor quality monitor set web-refunds --ceiling 80`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if cmd.Flags().NFlag() == 0 || onlyAppAndJSON(cmd) {
				return domain.Invalid("nothing to set", domain.FieldDetail("", "required", "a flag naming a field: --ceiling, --sample, --trigger, --evals, ..."))
			}
			body := map[string]any{}
			var cur map[string]any
			switch err := cl.do(cmd.Context(), "GET", monitorPath(app, args[0]), nil, &cur); {
			case err == nil:
				for _, k := range []string{"name", "note", "on", "filter", "sample", "evals", "trigger"} {
					if v, ok := cur[k]; ok {
						body[k] = v
					}
				}
			case domain.HasCode(err, "not_found"):
				if !cmd.Flags().Changed("evals") || !cmd.Flags().Changed("trigger") {
					return domain.Invalid("a new monitor names its evals and its trigger", domain.FieldDetail("evals", "required", "--evals and --trigger"))
				}
			default:
				return err
			}
			if err := f.apply(cmd, body); err != nil {
				return err
			}
			return call(cmd, cl, "PUT", monitorPath(app, args[0]), body, asJSON, printMonitor)
		},
	}
	appFlag(c, &app)
	f.add(c)
	jsonFlag(c, &asJSON, "the monitor")
	return c
}

// onlyAppAndJSON says the command was given no flag but --app and --json.
func onlyAppAndJSON(cmd *cobra.Command) bool {
	n := cmd.Flags().NFlag()
	for _, name := range []string{"app", "json", "env", "server"} {
		if cmd.Flags().Changed(name) {
			n--
		}
	}
	return n <= 0
}

func newMonitorListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var pg pageFlags
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--limit n] [--after next] [--app a] [--json]",
		Short: "List the app's monitors by id",
		Long: `Lists the monitors (GET …/monitors), a line each: on or off, its evals, its
trigger, its sample and its filter.

  arbor quality monitor list --json | jq '.items[] | {id, on}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			items, next, done, err := listPage[qMonitor](cmd, cl, evalPath(app, "/monitors"+pg.query(url.Values{})), asJSON)
			if err != nil || done {
				return err
			}
			for _, m := range items {
				printMonitor(cmd.OutOrStdout(), m)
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

func newMonitorGetCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <id> [--app a] [--json]",
		Short: "Read a monitor",
		Long: `Reads the monitor (GET …/monitors/{id}): its filter, sample, evals and
trigger, on or off.

  arbor quality monitor get web-refunds --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "GET", monitorPath(app, args[0]), nil, asJSON, printMonitor)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the monitor")
	return c
}

func newMonitorRmCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "rm <id> --yes [--app a] [--json]",
		Short: "Delete a monitor (its grades, matches and counters stay)",
		Long: `Deletes the monitor (DELETE …/monitors/{id}): the sessions it followed are
followed by it no more and its due grades are dropped when they come due;
its grades, its matches and its counters stay.

  arbor quality monitor rm web-refunds --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := cl.do(cmd.Context(), "DELETE", monitorPath(app, args[0]), nil, nil); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted monitor %s\n", args[0])
			return nil
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "what was deleted")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "delete monitor " + args[0]
	})
}

// newMonitorPauseCmd is `quality monitor resume` (on) or `pause`: the
// monitor turned on or off (POST …/monitors/{id}/on|off).
func newMonitorPauseCmd(cfg *cliConfig, on bool) *cobra.Command {
	var app string
	var asJSON bool
	verb, route := "resume", "on"
	short := "Resume a monitor: the sessions it admits from now are followed"
	if !on {
		verb, route, short = "pause", "off", "Pause a monitor: it follows nothing new and records nothing"
	}
	c := &cobra.Command{
		Use:   verb + " <id> [--app a] [--json]",
		Short: short,
		Long: short + ` (POST …/monitors/{id}/` + route + `). A monitor follows
the sessions opened while it is on; a paused monitor records no match and
grades nothing.

  arbor quality monitor ` + verb + ` web-refunds`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			return call(cmd, cl, "POST", monitorPath(app, args[0])+"/"+route, nil, asJSON, printMonitor)
		},
	}
	appFlag(c, &app)
	jsonFlag(c, &asJSON, "the monitor")
	return c
}

type qMatch struct {
	Monitor string `json:"monitor"`
	Eval    string `json:"eval"`
	Version int    `json:"version"`
	Session string `json:"session"`
	Slice   struct {
		From int64 `json:"from"`
		To   int64 `json:"to"`
	} `json:"slice"`
	MatchedAt  time.Time  `json:"matched_at"`
	Status     string     `json:"status"`
	DueAt      *time.Time `json:"due_at"`
	Reason     string     `json:"reason"`
	DecidedAt  *time.Time `json:"decided_at"`
	Value      *float64   `json:"value"`
	CostMicros int64      `json:"cost_micros"`
	Error      string     `json:"error"`
}

func printMatch(w io.Writer, m qMatch) {
	fmt.Fprintf(w, "%s  %s v%d  %s %d..%d", m.Status, m.Eval, m.Version, m.Session, m.Slice.From, m.Slice.To)
	switch {
	case m.Status == "due" && m.DueAt != nil:
		fmt.Fprintf(w, "  due %s", m.DueAt.UTC().Format(time.RFC3339))
	case m.Status == "due":
		fmt.Fprint(w, "  due at close")
	case m.Value != nil:
		fmt.Fprintf(w, "  %.3f  %s", *m.Value, dollars(m.CostMicros))
	}
	if m.Reason != "" {
		fmt.Fprintf(w, "  (%s)", m.Reason)
	}
	if m.Error != "" {
		fmt.Fprintf(w, "  %s", m.Error)
	}
	fmt.Fprintln(w)
}

func dollars(micros int64) string { return fmt.Sprintf("$%.6f", float64(micros)/1e6) }

// newMonitorMatchesCmd lists a monitor's due grades (due) or what it
// graded (graded).
func newMonitorMatchesCmd(cfg *cliConfig, verb string) *cobra.Command {
	var app string
	var pg pageFlags
	var asJSON bool
	short, long := "List a monitor's due grades with why each is due", `Lists the matches the monitor will grade (GET …/monitors/{id}/due), soonest
due first: the session, the eval and the slice, when it is due and why
(after 24h since the match at …, quiet since …, at close).`
	if verb == "graded" {
		short, long = "List what a monitor graded, newest first", `Lists the matches the monitor graded (GET …/monitors/{id}/graded), newest
first: the session, the eval and the slice, the grade and its cost.`
	}
	c := &cobra.Command{
		Use:   verb + " <id> [--limit n] [--after next] [--app a] [--json]",
		Short: short,
		Long:  long + "\n\n  arbor quality monitor " + verb + " web-refunds --json | jq '.items[]'",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, app, err := evalClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			items, next, done, err := listPage[qMatch](cmd, cl, monitorPath(app, args[0])+"/"+verb+pg.query(url.Values{}), asJSON)
			if err != nil || done {
				return err
			}
			for _, m := range items {
				printMatch(cmd.OutOrStdout(), m)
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

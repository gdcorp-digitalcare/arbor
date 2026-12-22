package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// scheduleView is one schedule as GET /v1/admin/apps/{app}/schedules
// returns it (usecase.ScheduleView).
type scheduleView struct {
	Name            string     `json:"name"`
	Description     string     `json:"description,omitempty"`
	Spec            string     `json:"spec,omitempty"`
	Partition       string     `json:"partition,omitempty"`
	PartitionSource string     `json:"partition_source,omitempty"`
	Overlap         string     `json:"overlap"`
	Paused          bool       `json:"paused"`
	PausedReason    string     `json:"paused_reason,omitempty"`
	Armed           bool       `json:"armed"`
	Reason          string     `json:"reason,omitempty"`
	Root            string     `json:"root,omitempty"`
	Kind            string     `json:"kind"`
	NextRun         *time.Time `json:"next_run,omitempty"`
	// after a resume: the module's hold it lifted, and who still pauses it
	ModuleHoldCleared bool             `json:"module_hold_cleared,omitempty"`
	StillPausedBy     string           `json:"still_paused_by,omitempty"`
	Attempts          int              `json:"attempts,omitempty"`
	LastRun           *scheduleFiring  `json:"last_run,omitempty"`
	Firings           []scheduleFiring `json:"firings"`
}

type scheduleFiring struct {
	Tick    time.Time `json:"tick"`
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	Session string    `json:"session_id,omitempty"`
	Opened  bool      `json:"opened,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// newScheduleCmd is `arbor schedule`: an app's schedules on an
// environment (docs/2026-10-04-design-resource.md §6), read, paused and resumed.
func newScheduleCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "schedule",
		Short: "List an app's schedules on an environment, or pause and resume one",
		Long: `A schedule is declared in the code (bundle({ schedules })) and armed by the
environment's settings (schedule.<name>.spec: a cron expression or
"every 15m", in UTC); it fires as a post to its partition. list reads
GET /v1/admin/apps/{app}/schedules: each schedule's spec, where it posts,
whether it is armed, paused, its next run and its last. pause and resume
write the schedule's paused in the environment's settings (POST
…/schedules/{name}/pause, /resume): a paused schedule's ticks pass without
firing. The --env's credentials must be an operator's (admin:read to list,
settings:write to pause).`,
	}
	c.AddCommand(newScheduleListCmd(cfg), newSchedulePauseCmd(cfg, true), newSchedulePauseCmd(cfg, false))
	return c
}

// schedulesApp is the app a schedules command names: --app, else the
// project's.
func schedulesApp(app string, p *project) (string, error) {
	if app == "" && p != nil {
		app = p.Name
	}
	if app == "" {
		return "", domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app whose schedules to read"))
	}
	return app, nil
}

func newScheduleListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--app <app>] [--env <env>] [--json]",
		Short: "List the app's schedules: spec, partition, overlap, armed or paused, next and last run",
		Long: `Lists the app's schedules (GET /v1/admin/apps/{app}/schedules), a line each:
its spec, partition, overlap, whether it is armed or paused, its next run and
its last. --json prints the route's body: {app, schedules: [{name, spec,
partition, overlap, paused, armed, next_run, last_run, firings, …}]}.

  arbor schedule list --env prod
  arbor schedule list --env prod --json | jq '.schedules[] | {name, armed, paused, next_run}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			if app, err = schedulesApp(app, p); err != nil {
				return err
			}
			var read struct {
				App       string         `json:"app"`
				Schedules []scheduleView `json:"schedules"`
			}
			if err := cl.do(cmd.Context(), "GET", "/v1/admin/apps/"+url.PathEscape(app)+"/schedules", nil, &read); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(w, read)
			}
			if len(read.Schedules) == 0 {
				fmt.Fprintf(w, "app %s declares no schedules\n", read.App)
			}
			for _, s := range read.Schedules {
				fmt.Fprintln(w, scheduleLine(s))
				if l := s.LastRun; l != nil {
					line := "  last " + l.Tick.UTC().Format(time.RFC3339) + " " + l.Outcome
					switch {
					case l.Error != "":
						line += "  " + l.Error
					case l.Opened:
						line += "  opened " + l.Session
					case l.Session != "":
						line += "  " + l.Session
					}
					fmt.Fprintln(w, line)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the read as JSON")
	return c
}

// scheduleLine is a schedule's first line in the listing.
func scheduleLine(s scheduleView) string {
	spec := "-"
	if s.Spec != "" {
		spec = s.Spec + " UTC"
	}
	where := "the app"
	if s.Partition != "" {
		where = "partition " + s.Partition
		if s.PartitionSource != "" {
			where += " (" + s.PartitionSource + ")"
		}
	}
	state := "armed"
	switch {
	case !s.Armed:
		state = "not armed: " + s.Reason
	case s.Paused:
		state = "paused"
		if s.PausedReason != "" {
			state += " (" + strings.ReplaceAll(s.PausedReason, "_", " ") + ": resume it to fire again)"
		}
	}
	line := fmt.Sprintf("%s  %s  %s  %s  %s", s.Name, spec, where, s.Overlap, state)
	if s.NextRun != nil {
		line += "  next " + s.NextRun.UTC().Format(time.RFC3339)
	}
	if s.Attempts > 0 {
		line += fmt.Sprintf("  attempts %d", s.Attempts)
	}
	return line
}

// newSchedulePauseCmd is `arbor schedule pause` (pause) or `resume`.
func newSchedulePauseCmd(cfg *cliConfig, pause bool) *cobra.Command {
	var app string
	var asJSON bool
	verb, short := "resume", "Resume a paused schedule: its next tick fires"
	if pause {
		verb, short = "pause", "Pause a schedule: its ticks pass without firing (the environment's settings keep it)"
	}
	c := &cobra.Command{
		Use:   verb + " <name> [--app <app>] [--env <env>] [--json]",
		Short: short,
		Long: short + ` (POST …/schedules/{name}/` + verb + `). A line says where the
schedule stands; --json prints the route's body, the schedule as schedules
list reads it ({name, paused, next_run, …}).

  arbor schedule ` + verb + ` nightly --env prod
  arbor schedule ` + verb + ` nightly --env prod --json | jq '{name, paused, next_run}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			if app, err = schedulesApp(app, p); err != nil {
				return err
			}
			path := "/v1/admin/apps/" + url.PathEscape(app) + "/schedules/" + url.PathEscape(args[0]) + "/resume"
			if pause {
				path = "/v1/admin/apps/" + url.PathEscape(app) + "/schedules/" + url.PathEscape(args[0]) + "/pause"
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "POST", path, nil, &raw); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), raw)
			}
			var s scheduleView
			if err := json.Unmarshal(raw, &s); err != nil {
				return domain.Internal("read the schedule", err)
			}
			next := "none"
			if s.NextRun != nil {
				next = s.NextRun.UTC().Format(time.RFC3339)
			}
			w := cmd.OutOrStdout()
			if s.Paused {
				if s.StillPausedBy != "" {
					fmt.Fprintf(w, "%s: the module's own hold is cleared, but the %s still pause it (next run %s: it passes without firing until schedule.%s.paused changes there)\n", s.Name, s.StillPausedBy, next, s.Name)
					return nil
				}
				fmt.Fprintf(w, "%s paused (next run %s: it passes without firing)\n", s.Name, next)
				return nil
			}
			fmt.Fprintf(w, "%s resumed: next run %s\n", s.Name, next)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	addJSONFlag(c, &asJSON, "print the route's body as JSON")
	return c
}

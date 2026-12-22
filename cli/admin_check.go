package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// checkAnswer is the consistency check's body: {findings, skipped, read, next}.
type checkAnswer struct {
	Findings []domain.CheckFinding `json:"findings"`
	Skipped  []domain.CheckSkipped `json:"skipped"`
	Read     int                   `json:"read"`
	Next     string                `json:"next"`
}

// newAdminCheckCmd is `arbor admin check`: the in-node consistency checker
// (docs/2026-12-16-design-consistency-checker.md). Both leaves read only.
func newAdminCheckCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "check", Short: "Check the node's rows against each other: a sweep of closed and archived sessions and the modules' rows, and the residue of an erase or a purge"}
	c.AddCommand(newAdminCheckRunCmd(cfg), newAdminCheckResidueCmd(cfg))
	return c
}

func newAdminCheckRunCmd(cfg *cliConfig) *cobra.Command {
	var app, partition, kind, after string
	var checks []string
	var limit int
	var asJSON bool
	c := &cobra.Command{
		Use:   "run [--app a] [--partition p] [--check orphans|stale|blobs|positions|counters]... [--kind closed|archived] [--limit n] [--after cursor] [--json]",
		Short: "Run one call of the consistency sweep; exit 1 when it found an error",
		Long: `Runs one call of the consistency sweep (GET /v1/admin/check, admin:read), which
only reads. It checks the closed and archived sessions (they never change, so
one read is a fixed point; the live ones are listed as skipped, not looked
at): each ledger's positions and the counters of its actors and session against
the steps they add up to, the state documents its steps name, an archive file
read through the same checks; the rows each resource module keeps for a
session the node no longer has (orphans); and the owed lifecycle calls
attempted more than an hour ago and still owed (stale). --check names the
checks to run (none: every one).

A call reads at most --limit rows (default 5000, at most 50000) and prints the
cursor to continue from as next, which --after takes; the sweep is done when
there is none. A page is stateless over its cursor, so a call is refused
(conflict.check_running, exit 5) while another runs on this node. A session
whose head moved between two calls is checked again from its start and named in
skipped. A finding is {check, severity, app?, partition?, session?, actor?,
what, detail}: an error is a defect the node should not leave, a warning a
loss its own rules allow (a state document whose put failed). Exits 1 when any
finding is an error, so CI can gate on it; a warning alone is 0. Prints the
route's body as JSON with --json.

--app and --partition scope the sessions swept and the stale owed calls. A
module's orphan finding is left out when its row names another app (or
partition); one whose row names none (a schedules row, for instance) cannot be
judged against the scope and is reported as a warning. --partition does not
scope the modules' orphan sweep: a module's table is read whole past its own
cursor, and only the findings that name a partition are filtered.

  arbor admin check run --app care --limit 2000
  arbor admin check run --check orphans --json | jq '.findings[] | select(.severity == "error")'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			for k, v := range map[string]string{"app": app, "partition": partition, "kind": kind, "after": after} {
				if v != "" {
					q.Set(k, v)
				}
			}
			if len(checks) > 0 {
				q.Set("check", strings.Join(checks, ","))
			}
			if limit > 0 {
				q.Set("limit", fmt.Sprint(limit))
			}
			path := "/v1/admin/check"
			if len(q) > 0 {
				path += "?" + q.Encode()
			}
			var out checkAnswer
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", path, nil, &out); err != nil {
				return err
			}
			return printCheck(cmd, out, asJSON, "arbor admin check run")
		},
	}
	c.Flags().StringVar(&app, "app", "", "check this app's sessions only")
	c.Flags().StringVar(&partition, "partition", "", "check this partition's sessions only")
	c.Flags().StringSliceVar(&checks, "check", nil, "a check to run: orphans, stale, blobs, positions or counters (repeatable; none: every one)")
	c.Flags().StringVar(&kind, "kind", "", "sessions to check: closed or archived (default both)")
	c.Flags().IntVar(&limit, "limit", 0, "rows one call may read (default 5000, at most 50000)")
	c.Flags().StringVar(&after, "after", "", "the cursor a call's next gave")
	addJSONFlag(c, &asJSON, jsonAsIs)
	return c
}

func newAdminCheckResidueCmd(cfg *cliConfig) *cobra.Command {
	var from, app, partition string
	var sessions, actors []string
	var limit int
	var asJSON bool
	c := &cobra.Command{
		Use:   "residue (--from <file|-> | --session <id>...) [--app a] [--actor <id>...] [--limit n] [--json]",
		Short: "Look for what an erase or a purge said it removed; exit 1 when some is still there",
		Long: `Looks for what is left of the sessions an erase or a purge answered it removed
(POST /v1/admin/check/residue, admin:read; it only reads): the session's row, its
blobs, its session-level ephemeral keys, an owed lifecycle call other than the
purge-only one, and what each resource module still keeps of it. Nothing is
stored node side: the answer of the erase or the purge is the only record, so
--from takes it, a file or - for stdin: an erase's answer ({app, partition,
sessions, imported_sessions}) or a purge's ({session_id, actors}, the answer of
arbor admin session purge --json), with --app for a purge, whose answer does
not name it. Or name the sessions with --session (repeatable), and a purge's
actors with --actor.

The per-actor ephemeral keys of an erased partition's sessions are not checked:
an erase's answer names no actors, since the list is unbounded; they expire
(the outbox and delta streams an hour after their last write), and keys_kept
in the erase's answer already says when a delete failed. A purge's answer names
its actors, and its keys are checked. The answer says so in skipped. The node
pages the check by a budget of rows (--limit, default 5000, at most 50000) and
a cursor; this command sends the sessions again with each cursor until there is
none, so an erase of any size is checked in the end, and prints every page's
findings. Exits 1
when any finding is an error. Prints the route's body as JSON with --json.

  arbor admin partition erase care acme --yes --json | arbor admin check residue --from -
  arbor admin session purge --session s-1 --yes --json | arbor admin check residue --from - --app care`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{"app": app, "partition": partition, "sessions": sessions}
			if len(actors) > 0 {
				body["actors"] = actors
			}
			if from != "" {
				raw, err := readFileOrStdin(cmd.InOrStdin(), from)
				if err != nil {
					return flagInvalid("from", err.Error())
				}
				var ans struct {
					App       string   `json:"app"`
					Partition string   `json:"partition"`
					SessionID string   `json:"session_id"`
					Sessions  []string `json:"sessions"`
					Imported  []string `json:"imported_sessions"`
					Actors    []string `json:"actors"`
				}
				if err := json.Unmarshal(raw, &ans); err != nil {
					return flagInvalid("from", "not the JSON answer of an erase or a purge: "+err.Error())
				}
				if ans.App != "" && app == "" {
					body["app"] = ans.App
				}
				if ans.Partition != "" && partition == "" {
					body["partition"] = ans.Partition
				}
				all := append([]string{}, sessions...)
				if ans.SessionID != "" {
					all = append(all, ans.SessionID)
				}
				all = append(all, ans.Sessions...)
				body["sessions"] = all
				if len(ans.Imported) > 0 {
					body["imported_sessions"] = ans.Imported
				}
				if len(actors) == 0 && len(ans.Actors) > 0 {
					body["actors"] = ans.Actors
				}
			}
			if s, _ := body["sessions"].([]string); len(s) == 0 {
				return flagInvalid("session", "name the sessions: --from an erase's or a purge's answer, or --session")
			}
			if limit > 0 {
				body["limit"] = limit
			}
			var out checkAnswer
			seen := map[domain.CheckSkipped]bool{}
			for {
				var page checkAnswer
				if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/admin/check/residue", body, &page); err != nil {
					return err
				}
				out.Findings = append(out.Findings, page.Findings...)
				for _, sk := range page.Skipped {
					if !seen[sk] {
						seen[sk] = true
						out.Skipped = append(out.Skipped, sk)
					}
				}
				out.Read += page.Read
				if page.Next == "" {
					break
				}
				body["after"] = page.Next
			}
			return printCheck(cmd, out, asJSON, "")
		},
	}
	c.Flags().StringVar(&from, "from", "", "the answer of an erase or a purge, a file or - for stdin")
	c.Flags().StringVar(&app, "app", "", "the app of the sessions (a purge's answer does not name it)")
	c.Flags().StringVar(&partition, "partition", "", "the partition the sessions were of")
	c.Flags().StringArrayVar(&sessions, "session", nil, "a session removed (repeatable)")
	c.Flags().StringArrayVar(&actors, "actor", nil, "an actor of a purged session, whose per-actor keys are looked for (repeatable)")
	c.Flags().IntVar(&limit, "limit", 0, "the rows a page reads (default 5000, at most 50000)")
	addJSONFlag(c, &asJSON, jsonAsIs)
	return c
}

// printCheck prints a check's answer, the body with --json and a table else,
// and fails with exit 1 when a finding is an error. again names the command
// that continues a paged sweep.
func printCheck(cmd *cobra.Command, a checkAnswer, asJSON bool, again string) error {
	errors := 0
	for _, f := range a.Findings {
		if f.Severity == domain.CheckSeverityError {
			errors++
		}
	}
	if asJSON {
		if a.Findings == nil {
			a.Findings = []domain.CheckFinding{}
		}
		if a.Skipped == nil {
			a.Skipped = []domain.CheckSkipped{}
		}
		if err := printJSON(a); err != nil {
			return err
		}
	} else {
		out := cmd.OutOrStdout()
		for _, f := range a.Findings {
			who := f.Session
			if f.Actor != "" {
				who += "/" + f.Actor
			}
			fmt.Fprintf(out, "%-5s %-9s %-26s %-24s %s\n", f.Severity, f.Check, f.What, who, f.Detail)
		}
		for _, s := range a.Skipped {
			fmt.Fprintf(out, "skipped %s: %s\n", s.Session, s.Reason)
		}
		if len(a.Findings) == 0 {
			fmt.Fprintln(out, "no findings")
		}
		fmt.Fprintf(out, "read %d rows\n", a.Read)
		if a.Next != "" && again != "" {
			fmt.Fprintf(out, "more: %s --after %s\n", again, a.Next)
		}
	}
	if errors > 0 {
		return domain.New("internal.check_failed", fmt.Sprintf("%d findings are errors", errors))
	}
	return nil
}

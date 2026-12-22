package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// An archive file in and out of a node from the shell (docs/model.md
// §2.13): a session's archive written to a file, up to a position (a
// case's prefix), and a file imported as a new session on any node.

// newSessionArchiveCmd is `arbor session archive`: GET
// /v1/admin/sessions/{id}/archive[?head=], written to a file.
func newSessionArchiveCmd(cfg *cliConfig) *cobra.Command {
	var session, out string
	var at int64
	var asJSON bool
	c := &cobra.Command{
		Use:   "archive --session <id> [--at <pos>] -o <file|-> [--json]",
		Short: "Write a session's archive file (up to a ledger position) to a file, for arbor session import",
		Long: `Writes a session's archive file (GET /v1/admin/sessions/{id}/archive): an
archived session's as it is stored, any other session's written now from
the session read whole. --at cuts it at that ledger position, the end of a
write (an entry marked fork_point): a case's prefix, which arbor session
import makes a session of on any node. -o - writes it to stdout. The
session is not archived by this (arbor admin session archive does that).
A line on stderr says what was written; --json prints {"session", "output",
"bytes", "at"} on stdout instead (not with -o -, where the file is the
output).

  arbor session archive --session s-1 --at 42 -o case.jsonl.gz
  arbor session archive --session s-1 -o s-1.jsonl.gz --json | jq .bytes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON && out == "-" {
				return domain.Invalid("--json or -o -", domain.FieldDetail("json", "exclusive", "with -o - the archive file is the output; write it to a file for --json"))
			}
			path := "/v1/admin/sessions/" + url.PathEscape(session) + "/archive"
			if at > 0 {
				path += "?head=" + strconv.FormatInt(at, 10)
			}
			raw, err := cfg.operatorClient(cmd).get(cmd.Context(), path)
			if err != nil {
				return nearestForkPoints(err)
			}
			if out == "-" {
				_, err := cmd.OutOrStdout().Write(raw)
				return err
			}
			if err := os.WriteFile(out, raw, 0o600); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"session": session, "output": out, "bytes": len(raw), "at": at})
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s (%d bytes)\n", out, len(raw))
			return nil
		},
	}
	addJSONFlag(c, &asJSON, `print {"session", "output", "bytes", "at"} (not with -o -)`)
	c.Flags().StringVar(&session, "session", "", "the session (required)")
	c.Flags().Int64Var(&at, "at", 0, "cut the archive at this ledger position, the end of a write (default: the session's head)")
	c.Flags().StringVarP(&out, "output", "o", "", "the file to write, or - for stdout (required)")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("output")
	return c
}

// newSessionImportCmd is `arbor session import`: POST
// /v1/apps/{app}/sessions/import with the file as the body.
func newSessionImportCmd(cfg *cliConfig) *cobra.Command {
	var app, label, table, overlay, scenario string
	var revision int
	var replay, asJSON bool
	var intercepts, prompts []string
	var untilSteps, seed int64
	c := &cobra.Command{
		Use:   "import --app <app> <file|-> [--replay] [--revision n | --label l] [--intercept cutpoint=mode[:json]]... [--intercepts file|-] [--seed n] [--scenario text] [--overlay file|-] [--prompt id=file] [--until-steps n]",
		Short: "Import an archive file as a new session (a replay outside --dev); prints the session id first",
		Long: `Imports an archive file (POST /v1/apps/{app}/sessions/import): its rows up to
its head become a new session of --app with fresh ids, as a fork at the
head would copy them, with no origin on this node (the session view's
imported says where it came from). The file is one arbor session archive
wrote (a session's, or its prefix with --at), or a transcript written in
the archive's shape. It runs the archived pin, whose build must be on this
node (not_found.build with the digest otherwise), or --revision / --label's
when every actor it imports is still defined there
(conflict.fork_incompatible otherwise). A plain import is a development
node's (--dev); --replay imports as a replay on any node. --intercept rows,
--intercepts, --seed, --scenario, --overlay, --prompt and --until-steps are
as arbor session fork's (recorded, a fork's, has no origin to answer from).
The session id is printed alone on the first line, the rest after it;
--json prints the whole answer. The file - reads it from stdin.

  arbor session import --app care case.jsonl.gz --replay --until-steps 4
  arbor session archive --session s-1 -o - | arbor session import --app care - --replay --json | jq -r .session_id`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if revision > 0 && label != "" {
				return domain.Invalid("--revision or --label, not both", domain.FieldDetail("label", "exclusive", "name a revision or a label"))
			}
			file, err := readFileOrStdin(cmd.InOrStdin(), args[0])
			if err != nil {
				return err
			}
			opts := map[string]any{}
			if replay {
				opts["replay"] = true
			}
			if revision > 0 {
				opts["revision"] = revision
			}
			if label != "" {
				opts["label"] = label
			}
			var rows []map[string]any
			if table != "" {
				raw, err := readFileOrStdin(cmd.InOrStdin(), table)
				if err != nil {
					return fmt.Errorf("--intercepts: %w", err)
				}
				if err := json.Unmarshal(raw, &rows); err != nil {
					return fmt.Errorf("--intercepts %s: not a JSON array of rows: %v", table, err)
				}
			}
			for _, s := range intercepts {
				row, err := interceptRow(s)
				if err != nil {
					return err
				}
				rows = append(rows, row)
			}
			if len(rows) > 0 {
				opts["intercepts"] = rows
			}
			if flagChanged(cmd, "seed") {
				opts["seed"] = seed
			}
			if scenario != "" {
				opts["scenario"] = scenario
			}
			if o, err := overlayBody(cmd.InOrStdin(), overlay, prompts); err != nil {
				return err
			} else if o != nil {
				opts["overlay"] = o
			}
			if untilSteps != 0 {
				opts["until"] = map[string]any{"steps": untilSteps}
			}
			path := "/v1/apps/" + url.PathEscape(app) + "/sessions/import"
			if len(opts) > 0 {
				raw, err := json.Marshal(opts)
				if err != nil {
					return err
				}
				path += "?options=" + url.QueryEscape(string(raw))
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := cl.doRaw(cmd.Context(), "POST", path, "application/gzip", file, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out["id"])
			delete(out, "id")
			return writeJSON(cmd.OutOrStdout(), out)
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app the session is imported into (required)")
	c.Flags().BoolVar(&replay, "replay", false, "import as a replay: admitted outside --dev, kept out of the session list and the stats, archived when it ends")
	c.Flags().IntVar(&revision, "revision", 0, "run revision N of the app instead of the archived pin (admitted when every actor imported is still defined there)")
	c.Flags().StringVar(&label, "label", "", "run the revision this label names (stable, canary, ...) instead of the archived pin")
	c.Flags().StringArrayVar(&intercepts, "intercept", nil, `<cutpoint>=<mode>[:<json>]: who answers a cutpoint's calls (repeatable), as arbor session fork's`)
	c.Flags().StringVar(&table, "intercepts", "", "a table of intercepts, a JSON array of rows, from a file or - for stdin; --intercept rows are added to it")
	c.Flags().Int64Var(&seed, "seed", 0, "seed the session's randomness: fuzz and the sandbox's Math.random repeat under the same seed")
	c.Flags().StringVar(&scenario, "scenario", "", "the scenario that steers its generated answers")
	c.Flags().StringVar(&overlay, "overlay", "", "an overlay document, {prompts, tools, models}, from a file or - for stdin: put over the definition the session runs")
	c.Flags().StringArrayVar(&prompts, "prompt", nil, "id=<file>: a declared prompt's text from a file, over the overlay's (repeatable)")
	c.Flags().Int64Var(&untilSteps, "until-steps", 0, "stop the session this many steps past the archive's head: its actors are parked (cap_reached)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the whole answer as one JSON object instead of the session id first")
	_ = c.MarkFlagRequired("app")
	return c
}

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// The workspaces' verbs (docs/2026-11-09-design-coding-tools.md §6): the session's
// workspaces as the coding module lists them, and an operator's operation
// on one, a post to the workspace actor through the session's post route,
// its answer read back from the workspace's coding.result on the ledger.

// workspaceRow is one workspace as GET /v1/apps/{app}/m/coding/workspaces
// lists it.
type workspaceRow struct {
	Actor  string `json:"actor"`
	Name   string `json:"name"`
	Repo   string `json:"repo,omitempty"`
	Local  bool   `json:"local,omitempty"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	Head   string `json:"head,omitempty"`
	State  string `json:"state"`
	Origin string `json:"origin,omitempty"`
	// Processes are its background processes (id, command, state, ports).
	Processes []struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Ports []int  `json:"ports,omitempty"`
	} `json:"processes,omitempty"`
}

// listWorkspaces is the session's workspaces.
// The session is read first, so a session not in its app is told as
// such before the coding module's route is asked.
func listWorkspaces(ctx context.Context, cl *client, session sessionRef) ([]workspaceRow, error) {
	if err := cl.do(ctx, "GET", session.path(""), nil, nil); err != nil {
		return nil, err
	}
	var got struct {
		Items []workspaceRow `json:"items"`
	}
	path := "/v1/apps/" + url.PathEscape(session.App) + "/m/coding/workspaces?" + url.Values{"session": {session.ID}}.Encode()
	if err := cl.do(ctx, "GET", path, nil, &got); err != nil {
		return nil, err
	}
	if got.Items == nil {
		got.Items = []workspaceRow{}
	}
	return got.Items, nil
}

func short12(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// newSessionWorkspaceCmd is `arbor session workspace`: a session's
// workspaces listed, and an operator's operation on one, each operation a
// command of its own.
func newSessionWorkspaceCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "workspace",
		Short: "A session's workspaces: list them, or run an operation on one (status, log, diff, checkout, push, processes, kill)",
		Long: `A session's workspaces (docs/2026-11-09-design-coding-tools.md §6): arbor session
workspace list <session> lists them; each operation is a command,
arbor session workspace <op> <session> <name> [args], posted to the workspace
actor as any operation and answered from its coding.result on the ledger.`,
	}
	c.AddCommand(newSessionWorkspaceListCmd(cfg))
	for _, op := range workspaceOps {
		c.AddCommand(newSessionWorkspaceOpCmd(cfg, op))
	}
	return c
}

func newSessionWorkspaceListCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list <session> [--json]",
		Short: "List a session's workspaces: each one's repository, branch, head and state",
		Long: `Lists the session's workspaces (GET /v1/apps/{app}/m/coding/workspaces?session=,
the coding module's action coding.read): each one's name, its repository
alias (or local), its branch, its head and whether it is open, closed or
pruned. arbor session workspace status <session> <name> shows a workspace's
changed files.

  arbor session workspace list s-1
  arbor session workspace list s-1 --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, args[0])
			if err != nil {
				return err
			}
			rows, err := listWorkspaces(cmd.Context(), cl, ref)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"items": rows})
			}
			if len(rows) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no workspaces")
				return nil
			}
			for _, w := range rows {
				repo := w.Repo
				if w.Local {
					repo = "local"
				}
				procs := ""
				for _, p := range w.Processes {
					if p.State != "running" {
						continue
					}
					procs += "  " + p.ID
					for _, port := range p.Ports {
						procs += fmt.Sprintf(":%d", port)
					}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %s  %s  %s  (%s)%s\n", w.Name, repo, w.Branch, short12(w.Head), w.State, w.Actor, procs)
			}
			return nil
		},
	}
	addAppFlag(c, &app)
	addJSONFlag(c, &asJSON, `print {"items": [...]}`)
	return c
}

// workspaceOps are the operations an operator posts from the shell, each a
// command of arbor session workspace.
var workspaceOps = []string{"status", "log", "diff", "checkout", "push", "processes", "kill"}

// workspaceOpHelp is each operation's arguments, its line and its example.
var workspaceOpHelp = map[string]struct{ args, short, example string }{
	"status":    {"", "Show a workspace's branch and changed files", "arbor session workspace status s-1 repo"},
	"log":       {" [n]", "Show a workspace's newest commits (n of them)", "arbor session workspace log s-1 repo 5"},
	"diff":      {" [path]", "Show a workspace's uncommitted changes, or one path's", "arbor session workspace diff s-1 repo app.ts"},
	"checkout":  {" <ref>", "Restore a workspace's tree to a commit of its branch (a dirty tree is committed as a checkpoint first)", "arbor session workspace checkout s-1 repo 3f2a91c"},
	"push":      {"", "Send a workspace's branch to its repository", "arbor session workspace push s-1 repo --json"},
	"processes": {"", "List a workspace's background processes: each one's id, state and the ports it listens on", "arbor session workspace processes s-1 repo"},
	"kill":      {" <id> --yes", "End one of a workspace's background processes and everything it started", "arbor session workspace kill s-1 repo p2 --yes"},
}

// workspaceOpBody is the operation's post: {kind: op, ...} from its
// arguments.
func workspaceOpBody(op string, rest []string) (map[string]any, error) {
	body := map[string]any{"kind": op}
	switch op {
	case "status", "push":
		if len(rest) > 0 {
			return nil, domain.Invalid(op+" takes no arguments", domain.FieldDetail("args", "unexpected", strings.Join(rest, " ")))
		}
	case "log":
		if len(rest) > 0 {
			n, err := strconv.Atoi(rest[0])
			if err != nil || n <= 0 {
				return nil, domain.Invalid("log takes a count", domain.FieldDetail("n", "format", rest[0]))
			}
			body["limit"] = n
		}
	case "diff":
		if len(rest) > 0 {
			body["path"] = strings.Join(rest, " ")
		}
	case "checkout":
		if len(rest) != 1 {
			return nil, domain.Invalid("checkout takes a ref", domain.FieldDetail("ref", "required", "a commit, a checkpoint or a tag"))
		}
		body["ref"] = rest[0]
	case "processes":
		if len(rest) > 0 {
			return nil, domain.Invalid("processes takes no arguments", domain.FieldDetail("args", "unexpected", strings.Join(rest, " ")))
		}
		body = map[string]any{"kind": "process", "action": "list"}
	case "kill":
		if len(rest) != 1 {
			return nil, domain.Invalid("kill takes a process's id", domain.FieldDetail("id", "required", "a process id from processes, p1"))
		}
		body = map[string]any{"kind": "process", "action": "kill", "id": rest[0]}
	}
	return body, nil
}

func newSessionWorkspaceOpCmd(cfg *cliConfig, op string) *cobra.Command {
	var app string
	var wait time.Duration
	var asJSON bool
	h := workspaceOpHelp[op]
	c := &cobra.Command{
		Use:   op + " <session> <name>" + h.args + " [--wait 30s] [--json]",
		Short: h.short,
		Long: h.short + `. Posts the operation to the workspace (POST
/v1/apps/{app}/m/coding/workspaces/{actor}/ops?session=, the coding module's
coding.write: a user message {kind: <op>, ...} the coding service posts to the
workspace actor, which performs and records it as any operation), then waits
up to --wait for the workspace's answer (its coding.result on the ledger) and
prints its text. The workspace is named by its name or its actor's id
(arbor session workspace list <session> lists them).

  ` + h.example,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			session, name := args[0], args[1]
			body, err := workspaceOpBody(op, args[2:])
			if err != nil {
				return err
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			rows, err := listWorkspaces(ctx, cl, ref)
			if err != nil {
				return err
			}
			var actor string
			var names []string
			for _, w := range rows {
				names = append(names, w.Name)
				if w.Name == name || w.Actor == name {
					actor = w.Actor
				}
			}
			if actor == "" {
				return domain.NotFound("workspace", name).WithDetails(domain.FieldDetail("name", "unknown", "the session's workspaces: "+strings.Join(names, ", ")))
			}
			var posted struct {
				MessageID string `json:"message_id"`
				Seq       int64  `json:"seq"`
			}
			path := "/v1/apps/" + url.PathEscape(ref.App) + "/m/coding/workspaces/" + url.PathEscape(actor) + "/ops?" + url.Values{"session": {ref.ID}}.Encode()
			if err := cl.do(ctx, "POST", path, body, &posted); err != nil {
				return err
			}
			kind, _ := body["kind"].(string)
			res, err := awaitWorkspaceResult(ctx, cl, ref, actor, kind, posted.Seq, wait)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			if !res.OK {
				return domain.New(res.Error.Code, res.Error.Reason).WithDetails(res.Error.Details...)
			}
			var text struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(res.Result, &text)
			fmt.Fprintln(cmd.OutOrStdout(), text.Text)
			return nil
		},
	}
	addAppFlag(c, &app)
	c.Flags().DurationVar(&wait, "wait", 30*time.Second, "how long to wait for the workspace's answer")
	addJSONFlag(c, &asJSON, `print the workspace's answer, {op, ok, result | error}`)
	if op == "kill" {
		destructive(c, func(_ *cobra.Command, args []string) string {
			return "end process " + strings.Join(args[2:], " ") + " of workspace " + args[1] + " in session " + args[0] + " and everything it started"
		})
	}
	return c
}

// workspaceResult is a workspace's coding.result.
type workspaceResult struct {
	Op     string          `json:"op"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string          `json:"code"`
		Reason  string          `json:"reason"`
		Details []domain.Detail `json:"details,omitempty"`
	} `json:"error,omitempty"`
}

// awaitWorkspaceResult reads the session's ledger until the workspace
// answers op, or wait passes.
func awaitWorkspaceResult(ctx context.Context, cl *client, session sessionRef, actor, op string, seq int64, wait time.Duration) (workspaceResult, error) {
	deadline := time.Now().Add(wait)
	var after int64
	seen := false
	for {
		var page struct {
			Entries []struct {
				Pos       int64           `json:"pos"`
				Entry     string          `json:"entry"`
				Kind      string          `json:"kind"`
				FromAgent string          `json:"from_agent"`
				ToAgent   string          `json:"to_agent"`
				Seq       int64           `json:"seq"`
				Payload   json.RawMessage `json:"payload"`
			} `json:"entries"`
			Next struct {
				After int64 `json:"after"`
			} `json:"next"`
		}
		q := url.Values{"after": {strconv.FormatInt(after, 10)}}
		if err := cl.do(ctx, "GET", session.path("/ledger?"+q.Encode()), nil, &page); err != nil {
			return workspaceResult{}, err
		}
		for _, e := range page.Entries {
			// the answer is the workspace's first coding.result for op after
			// it consumed the post (its inbox sequence seq)
			if e.Entry == "processed" && e.ToAgent == actor && e.Seq == seq {
				seen = true
			}
			if seen && e.Entry == "outbox" && e.FromAgent == actor && e.Kind == "coding.result" {
				var r workspaceResult
				body := e.Payload
				var wrapped struct {
					Payload json.RawMessage `json:"payload"`
				}
				if json.Unmarshal(body, &wrapped) == nil && len(wrapped.Payload) > 0 {
					body = wrapped.Payload
				}
				if json.Unmarshal(body, &r) == nil && r.Op == op {
					return r, nil
				}
			}
		}
		if page.Next.After > after {
			after = page.Next.After
		}
		if time.Now().After(deadline) {
			return workspaceResult{}, domain.Unavailable(fmt.Sprintf("the workspace did not answer %s within %s", op, wait), nil)
		}
		select {
		case <-ctx.Done():
			return workspaceResult{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

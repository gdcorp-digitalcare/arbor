package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// newSessionCmd is `arbor session`: the participant routes from the shell
// (docs/2026-10-10-design-application.md §6), what @arbor/client does for a program,
// for a person or an agent at a terminal.
func newSessionCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "session",
		Short: "Talk to an app as a participant: open or join a session, send, follow, answer calls, chat; list and terminate sessions",
		Long: `The participant routes from the shell: open a session of an app, or join
one that is open in a role (join, leave, identify), send it user messages,
follow what it says (the outbox, or one root's stream), list and answer the
calls waiting on you (a client tool, an approval), or chat (send and watch
the reply in one command). An operator also forks a session (fork), replays
it against its recorded exchanges (replay) and compares two sessions
(compare). Every command takes --env (default local: the project's dev
node) and prints JSON with --json. The role an open gives you is the app's
role map's to decide (open has no --role); a join names its role
(join --role).

A session is a child of its app, and its routes say so
(/v1/apps/{app}/sessions/{id}/…). A command on a session (every one but open
and list, here and under arbor admin session) finds the app in one order:
--app when given; else the project's app; else, with an operator's
credentials, the app the operator's listing names for the session
(GET /v1/sessions?id=); else it is refused and says to pass --app. A session
of another app answers as one that does not exist: run from a project, the
refusal says there is no such session in the project's app and that a
session of another app needs --app.

  arbor session join --session s-1 --role helper
  arbor session get --session s-1 --app care`,
	}
	call := &cobra.Command{Use: "call", Short: "The calls waiting on you in a session: client tools to run and approvals of a held tool call (a workspace's ws_push among them); list them, answer one"}
	call.AddCommand(newSessionCallListCmd(cfg), newSessionCallAnswerCmd(cfg))
	c.AddCommand(newSessionOpenCmd(cfg), newSessionGetCmd(cfg), newSessionListCmd(cfg), newSessionSendCmd(cfg), newSessionFollowCmd(cfg), newSessionOutboxCmd(cfg),
		newSessionJoinCmd(cfg), newSessionLeaveCmd(cfg), newSessionIdentifyCmd(cfg),
		call, newChatCmd(cfg), newSessionTerminateCmd(cfg),
		newSessionForkCmd(cfg), newSessionImportCmd(cfg), newSessionArchiveCmd(cfg), newSessionReplayCmd(cfg), newSessionCompareCmd(cfg), newSessionArtifactCmd(cfg), newSessionRootCmd(cfg),
		newSessionWorkspaceCmd(cfg), newSessionActivityCmd(cfg))
	return c
}

// sessionClient is the client of --env for a session command: the
// project's environment when the working directory is in one, local's
// default port (or --server) otherwise.
func (cfg *cliConfig) sessionClient(cmd *cobra.Command, env string) (*client, *project, error) {
	if cmd.Flag("server") == nil && cfg.Server != "" {
		// a command built outside the tree talks to the config's server
		return newClient(cfg), nil, nil
	}
	p, err := optionalProject()
	if err != nil {
		return nil, nil, err
	}
	cl, _, err := cfg.nodeClient(cmd, p, cfg.Env)
	return cl, p, err
}

func newSessionOpenCmd(cfg *cliConfig) *cobra.Command {
	var app, externalID, root, ingress, key string
	var revision int
	var inputs, labels []string
	var asJSON bool
	var stepsCap, stepsGrace int64
	var sets []string
	c := &cobra.Command{
		Use:   "open [--app <app>] [--ingress <name>] [--root <name>] [--input k=v]... [--label k=v]... [--env <env>] | open --revision <n> [--root <name>] ...",
		Short: "Open a session; prints its id alone on stdout (SID=$(arbor session open)), the rest on stderr",
		Long: `Opens a session of the app (default: the project's app) as the caller,
through an ingress (POST /v1/apps/{app}/ingress/{ingress}/sessions;
--ingress defaults to latest), talking to --root (an exposed root by its
name; default the first the app exposes), with --input values as its inputs (a value
that parses as JSON is JSON, else a string) and --label values as its
labels. The session id is printed alone on stdout so a shell can capture
it; its roots, and the session token an anonymous caller gets, go to
stderr. --json prints the whole answer instead. --external-id is your own
key: a repeat answers the session it already names. The open also goes under
an Idempotency-Key (one per run, printed on stderr, or --key): with no
--external-id the node derives the session's from it, so a run repeated
under the same --key after its answer was lost returns the first session
(the session's external id then shows as key:...). --revision N is the
explicit open instead (POST /v1/apps/{app}/sessions): an operator's or a
service's, on revision N, with no ingress. --steps-cap
(and --steps-grace) is the session's steps cap over the app's: its entry
root is told at the cap, and past the grace its actors are held. --set
key=value (repeatable) gives the session a value of a configuration key
tagged session (arbor settings schema shows each key's scopes), for this
session alone: app.caps is the first, the session's caps in place of the
app's. A key that may not be set at a session's open is refused
(req.invalid.params, the key and its scopes named).

  arbor session open --app care --ingress latest --input name=Pat
  arbor session open --root desk --json | jq -r .session_id
  arbor session open --set 'app.caps=[{"counter":"steps","scope":"session","thresholds":[{"at":50,"action":"stop"}]}]'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			if app == "" && p != nil {
				app = p.Name
			}
			if app == "" {
				return domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app to open a session of"))
			}
			cl, key = withKey(cl, key)
			body := map[string]any{}
			if len(inputs) > 0 {
				in := map[string]any{}
				for _, kvp := range inputs {
					k, v, ok := strings.Cut(kvp, "=")
					if !ok || k == "" {
						return domain.Invalid("malformed --input", domain.FieldDetail("input", "format", kvp+" (want k=v)"))
					}
					in[k] = parseValue(v)
				}
				body["params"] = in
			}
			if len(labels) > 0 {
				body["labels"] = kv(labels)
			}
			if externalID != "" {
				body["external_id"] = externalID
			}
			if stepsCap != 0 || stepsGrace != 0 {
				body["steps"] = map[string]int64{"cap": stepsCap, "grace": stepsGrace}
			}
			if root != "" {
				body["root"] = root
			}
			if len(sets) > 0 {
				settings := map[string]any{}
				for _, kvp := range sets {
					k, v, ok := strings.Cut(kvp, "=")
					if !ok || k == "" || v == "" {
						return domain.Invalid("malformed --set", domain.FieldDetail("set", "format", kvp+" (want key=value)"))
					}
					settings[k] = parseValue(v)
				}
				body["settings"] = settings
			}
			path := ingressPath(app, ingress) + "/sessions"
			if cmd.Flags().Changed("revision") {
				// the explicit open (docs/2026-10-23-design-ingress.md §3.3)
				if cmd.Flags().Changed("ingress") {
					return domain.Invalid("--ingress or --revision", domain.FieldDetail("revision", "one_of", "the ingress chooses the revision; the explicit open names one and no ingress"))
				}
				body["revision"] = revision
				path = "/v1/apps/" + url.PathEscape(app) + "/sessions"
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "POST", path, body, &out); err != nil {
				return keyedFailure(cmd, key, err)
			}
			if asJSON {
				out["key"] = key
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out["session_id"])
			printKey(cmd, key)
			errOut := cmd.ErrOrStderr()
			if roots, ok := out["roots"].(map[string]any); ok && len(roots) > 0 {
				names := make([]string, 0, len(roots))
				for _, k := range sortedMapKeys(roots) {
					names = append(names, fmt.Sprintf("%s=%v", k, roots[k]))
				}
				fmt.Fprintf(errOut, "roots: %s\n", strings.Join(names, " "))
			}
			if part, ok := out["partition"].(string); ok && part != "" {
				mode, _ := out["partition_mode"].(string)
				if mode == "" {
					mode = string(domain.PartitionMany)
				}
				fmt.Fprintf(errOut, "partition: %s (mode %s)\n", part, mode)
			}
			if tok, ok := out["token"].(string); ok && tok != "" {
				fmt.Fprintf(errOut, "session token (send it as --token for this session): %s\n", tok)
			}
			if ws, ok := out["warnings"].([]any); ok {
				for _, w := range ws {
					raw, _ := json.Marshal(w)
					fmt.Fprintf(errOut, "warning: %s\n", raw)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringArrayVar(&inputs, "input", nil, "an input k=v (repeatable; a value that parses as JSON is JSON)")
	c.Flags().StringArrayVar(&labels, "label", nil, "a label k=v (repeatable)")
	c.Flags().StringVar(&externalID, "external-id", "", "your own key for this session, unique per app; a repeat returns the existing session")
	c.Flags().StringVar(&key, "key", "", keyFlagHelp)
	c.Flags().StringVar(&ingress, "ingress", catalog.IngressLatest, "the ingress to open through")
	c.Flags().StringVar(&root, "root", "", "the root the session talks to, by its name (default: the first the app exposes)")
	c.Flags().IntVar(&revision, "revision", 0, "the explicit open, an operator's or a service's: this revision (rN), no ingress")
	c.Flags().Int64Var(&stepsCap, "steps-cap", 0, "the session's steps cap over the app's (0: the app's)")
	c.Flags().Int64Var(&stepsGrace, "steps-grace", 0, "steps past the cap before the session's actors are held (0: the app's, else a tenth of the cap, at least 10)")
	c.Flags().StringArrayVar(&sets, "set", nil, "a configuration key tagged session, key=value, for this session alone (repeatable; a value that parses as JSON is JSON)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the whole answer as JSON")
	return c
}

// newSessionGetCmd is `arbor session get`: one session as the caller
// reads it (GET /v1/apps/{app}/sessions/{id}), its status, partition and mode, the
// session it continues and the one that continues it (docs/model.md §2.1
// "The successor"), and, to a reader of spend, its steps against its cap.
func newSessionGetCmd(cfg *cliConfig) *cobra.Command {
	var session, app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get --session <id> [--json]",
		Short: "Show a session: its status, partition, the sessions it continues and continues as, its steps, its relays, who its actors refuse",
		Long: `Shows one session as you read it (GET /v1/apps/{app}/sessions/{id}): its status, its
partition and mode, the session it continues and the one that continues it,
and, to a reader of spend, its steps against its cap; then each relay of the
session (docs/model.md §3 "The relay"): its name, id and status, and the
actor that spawned it; then each actor whose
inbox control refuses a role (docs/model.md §2.2 "The inbox control"): who
it refuses, who set it and the words a refused poster reads. --json prints
the session: {id, app, status, partition, entry_agent, …}.

  arbor session get --session s-1
  arbor session get --session s-1 --json | jq '.session | {id, status, successor}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			var out struct {
				Session map[string]json.RawMessage `json:"session"`
				Agents  []sessionShowAgent         `json:"agents"`
			}
			if err := cl.do(cmd.Context(), "GET", ref.path(""), nil, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out.Session)
			}
			var s struct {
				ID            string           `json:"id"`
				App           string           `json:"app"`
				Release       string           `json:"release"`
				Revision      int              `json:"revision"`
				Status        string           `json:"status"`
				Partition     string           `json:"partition"`
				PartitionMode string           `json:"partition_mode"`
				Successor     string           `json:"successor"`
				Predecessor   string           `json:"predecessor"`
				Meter         map[string]int64 `json:"meter"`
				Steps         *struct {
					Cap   int64 `json:"cap"`
					Grace int64 `json:"grace"`
				} `json:"steps"`
			}
			raw, _ := json.Marshal(out.Session)
			if err := json.Unmarshal(raw, &s); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "session %s  %s@%s r%d  %s\n", s.ID, s.App, s.Release, s.Revision, s.Status)
			if s.Partition != "" {
				mode := s.PartitionMode
				if mode == "" {
					mode = string(domain.PartitionMany)
				}
				fmt.Fprintf(w, "partition: %s (mode %s)\n", s.Partition, mode)
			}
			if s.Predecessor != "" {
				fmt.Fprintf(w, "continued from: %s\n", s.Predecessor)
			}
			if s.Successor != "" {
				fmt.Fprintf(w, "continues as: %s\n", s.Successor)
			}
			if steps, ok := s.Meter[domain.CounterSteps]; ok || s.Steps != nil {
				line := fmt.Sprintf("steps: %d", steps)
				if s.Steps != nil {
					line += fmt.Sprintf(" of a cap of %d (+%d grace)", s.Steps.Cap, s.Steps.Grace)
				}
				fmt.Fprintln(w, line)
			}
			relayLines(w, out.Agents)
			inboxLines(w, out.Agents)
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().BoolVar(&asJSON, "json", false, "print the session as JSON")
	_ = c.MarkFlagRequired("session")
	return c
}

// sessionView is GET /v1/apps/{app}/sessions/{id}, what the session commands read.
type sessionView struct {
	Session struct {
		ID         string            `json:"id"`
		Status     string            `json:"status"`
		EntryAgent string            `json:"entry_agent"`
		Roots      map[string]string `json:"roots"`
	} `json:"session"`
}

// readSession reads a session as the caller.
func readSession(ctx context.Context, cl *client, ref sessionRef) (sessionView, error) {
	var v sessionView
	err := cl.do(ctx, "GET", ref.path(""), nil, &v)
	return v, err
}

// rootNames is a session's root names by agent id.
func (v sessionView) rootNames() map[string]string {
	out := make(map[string]string, len(v.Session.Roots))
	for name, id := range v.Session.Roots {
		out[id] = name
	}
	return out
}

// entryRoot is the name of the session's entry root.
func (v sessionView) entryRoot() (string, error) {
	if len(v.Session.Roots) == 1 {
		for name := range v.Session.Roots {
			return name, nil
		}
	}
	for name, id := range v.Session.Roots {
		if id == v.Session.EntryAgent {
			return name, nil
		}
	}
	return "", domain.Invalid("the session names no entry root", domain.FieldDetail("root", "required", "send to a root by name: --root <name>"))
}

func newSessionSendCmd(cfg *cliConfig) *cobra.Command {
	var session, root, partition, app, ingress, key string
	var artifacts, inputs, labels []string
	var asJSON bool
	c := &cobra.Command{
		Use:   "send (--session <id> [--root <name>] | --partition <key> --root <name> [--app <app>] [--ingress <name>] [--input k=v]...) [--artifact <ref>]... <text>",
		Short: "Send a user message to a session's entry root or a root by name, or to a partition",
		Long: `Posts a user message (POST /v1/apps/{app}/sessions/{id}/roots/{name}/messages) to the
session's entry root, or to --root. --artifact references one of the
session's stored artifacts by its ref (repeatable; arbor session artifact
add stores a file and prints its ref): the node refuses a ref you may not
read (not_found.artifact). Prints the message's id; arbor session follow
shows what comes back.

--partition posts to the partition address instead, through an ingress, to
the root --root names (POST
/v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages;
default app: the project's, --ingress latest; --root is required: there is
no default root): the partition's running session, or a session the post
opens, as the app's partition mode says (many: every post opens one; one: at
most one running, which the post reaches at that root, refused when its
revision has no such root; once: one session ever, refused after it
ended). --input and --label are the open's, when the post opens one. The
session id is printed alone on stdout; whether the post opened it, on
stderr.

The post goes under an Idempotency-Key (one per run, printed on stderr, or
--key): when a run's answer was lost, a failure that leaves it unknown whether
the message was stored, repeat it with the same --key and the node answers the
first attempt (marked repeated) instead of storing a second message; a post to
a partition then reaches the session the first one opened. Without a key
(a request made by other means) a post repeated after it applied is a second
message.

  arbor session send --session s-1 "where is my order?"
  arbor session send --session s-1 --key 7c1f "where is my order?"
  arbor session send --partition acme --root desk "hello" --json`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (session == "") == (partition == "") {
				return domain.Invalid("send to a session or to a partition: one of --session and --partition",
					domain.FieldDetail("session", "one_of", "--session <id> or --partition <key>"))
			}
			if session != "" && (len(inputs) > 0 || len(labels) > 0 || cmd.Flags().Changed("ingress")) {
				return domain.Invalid("--input, --label and --ingress are a partition post's: only a post to a partition opens a session",
					domain.FieldDetail("input", "partition_only", "use them with --partition"))
			}
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			cl, key = withKey(cl, key)
			ctx := cmd.Context()
			payload := map[string]any{"text": strings.Join(args, " ")}
			if len(artifacts) > 0 {
				payload["artifacts"] = artifacts
			}
			body := map[string]any{"kind": domain.KindUserMsg, "payload": payload}
			if partition != "" {
				if app == "" && p != nil {
					app = p.Name
				}
				if app == "" {
					return domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app whose partition to post to"))
				}
				if root == "" {
					return domain.Invalid("--root is required with --partition", domain.FieldDetail("root", "required", "a post to a partition names the root it posts to"))
				}
				return sendToPartition(cmd, cl, key, ingressPath(app, ingress), partition, root, body, inputs, labels, asJSON)
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			if root == "" {
				v, err := readSession(ctx, cl, ref)
				if err != nil {
					return err
				}
				if root, err = v.entryRoot(); err != nil {
					return err
				}
			}
			var out map[string]any
			if err := cl.do(ctx, "POST", ref.path("/roots/"+url.PathEscape(root)+"/messages"), body, &out); err != nil {
				return keyedFailure(cmd, key, err)
			}
			if asJSON {
				out["root"] = root
				out["key"] = key
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "sent to %s (message %v)%s\n", root, out["message_id"], repeatedNote(out))
			printKey(cmd, key)
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id")
	c.Flags().StringVar(&root, "root", "", "the root to send to, by its name (default: the session's entry; required with --partition)")
	c.Flags().StringVar(&partition, "partition", "", "a partition to post to instead of a session: its running session, or one the post opens")
	addAppFlag(c, &app)
	c.Flags().StringArrayVar(&inputs, "input", nil, "with --partition: an input k=v for the open (repeatable; a value that parses as JSON is JSON)")
	c.Flags().StringArrayVar(&labels, "label", nil, "with --partition: a label k=v for the open (repeatable)")
	c.Flags().StringVar(&ingress, "ingress", catalog.IngressLatest, "with --partition: the ingress the post comes through")
	c.Flags().StringArrayVar(&artifacts, "artifact", nil, "a stored artifact's ref the message references (repeatable)")
	c.Flags().StringVar(&key, "key", "", keyFlagHelp)
	c.Flags().BoolVar(&asJSON, "json", false, "print the node's answer as JSON")
	return c
}

// repeatedNote is " (repeated: the node had it already)" on a node's
// answer marked repeated, else nothing.
func repeatedNote(out map[string]any) string {
	if rep, _ := out["repeated"].(bool); rep {
		return " (repeated: the node had stored it already)"
	}
	return ""
}

// sendToPartition posts body to the partition at address (the ingress
// path: ingressPath) and prints the session it reached: its id alone on
// stdout, whether the post opened it on stderr.
func sendToPartition(cmd *cobra.Command, cl *client, key, address, partition, root string, body map[string]any, inputs, labels []string, asJSON bool) error {
	if len(inputs) > 0 {
		in := map[string]any{}
		for _, kvp := range inputs {
			k, v, ok := strings.Cut(kvp, "=")
			if !ok || k == "" {
				return domain.Invalid("malformed --input", domain.FieldDetail("input", "format", kvp+" (want k=v)"))
			}
			in[k] = parseValue(v)
		}
		body["params"] = in
	}
	if len(labels) > 0 {
		body["labels"] = kv(labels)
	}
	var out map[string]any
	path := address + "/partitions/" + url.PathEscape(partition) + "/roots/" + url.PathEscape(root) + "/messages"
	if err := cl.do(cmd.Context(), "POST", path, body, &out); err != nil {
		return keyedFailure(cmd, key, err)
	}
	if asJSON {
		out["key"] = key
		return writeJSON(cmd.OutOrStdout(), out)
	}
	fmt.Fprintln(cmd.OutOrStdout(), out["session_id"])
	verb := "sent to"
	if opened, _ := out["opened"].(bool); opened {
		verb = "opened"
	}
	mode := ""
	if m, ok := out["partition_mode"].(string); ok && m != "" {
		mode = " (mode " + m + ")"
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "%s session %v in partition %v%s (message %v)%s\n", verb, out["session_id"], out["partition"], mode, out["message_id"], repeatedNote(out))
	printKey(cmd, key)
	if pred, ok := out["predecessor"].(string); ok && pred != "" {
		// a successor (model.md §2.1 "The successor")
		fmt.Fprintf(cmd.ErrOrStderr(), "session %v continues %s\n", out["session_id"], pred)
	}
	if tok, ok := out["token"].(string); ok && tok != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "session token (send it as --token for this session): %s\n", tok)
	}
	return nil
}

// newSessionArtifactCmd is `arbor session artifact`: the session's stored
// artifacts (POST /v1/apps/{app}/sessions/{id}/artifacts), what @arbor/client's
// session.artifacts does.
func newSessionArtifactCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "artifact", Short: "The session's stored artifacts: add a file and print its ref"}
	var session, app, mimeType string
	var asJSON bool
	put := &cobra.Command{
		Use:   "add --session <id> [--mime <type>] <file>",
		Short: "Store a file in the session and print its ref (for arbor session send --artifact)",
		Long: `Stores the file's bytes in the session's artifact store (POST
/v1/apps/{app}/sessions/{id}/artifacts; the caller needs the session.upload action) and
prints its ref, which arbor session send --artifact references. The mime is
--mime, else the file extension's, else application/octet-stream.

  arbor session artifact add --session s-1 receipt.pdf
  arbor session artifact add --session s-1 receipt.pdf --json | jq -r .ref`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(args[0])
			if err != nil {
				return domain.Invalid("cannot read the file", domain.FieldDetail("file", "io", err.Error()))
			}
			mt := mimeType
			if mt == "" {
				mt = mimeOfFile(args[0])
			}
			var out map[string]any
			if err := cl.doRaw(cmd.Context(), "POST", ref.path("/artifacts"), mt, data, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out["ref"])
			return nil
		},
	}
	put.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(put, &app)
	put.Flags().StringVar(&mimeType, "mime", "", "the file's mime type (default: from its extension)")
	put.Flags().BoolVar(&asJSON, "json", false, "print the stored artifact as JSON")
	_ = put.MarkFlagRequired("session")
	c.AddCommand(put)
	return c
}

// mimeOfFile is a file's mime type by its extension; markdown and the
// unknown read as text/markdown and application/octet-stream.
func mimeOfFile(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown"
	case "":
		return "application/octet-stream"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// outboxEntry is one outbox entry on the wire.
type outboxEntry struct {
	Pos     int64           `json:"pos"`
	Entry   string          `json:"entry"`
	Agent   string          `json:"agent"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	For     string          `json:"for"`
	At      time.Time       `json:"at"`
	// MessageID is a post's message id: what the message read takes
	MessageID string `json:"message_id"`
}

// textOf is a payload's text, when it has one.
func textOf(payload json.RawMessage) string {
	var p struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(payload, &p) == nil && p.Text != "" {
		return p.Text
	}
	return string(payload)
}

func newSessionFollowCmd(cfg *cliConfig) *cobra.Command {
	var session, app, root, until string
	var after int64
	var forDur time.Duration
	var asJSON bool
	c := &cobra.Command{
		Use:   "follow --session <id> [--root <name>] [--after <pos>] [--for 30s] [--until reply]",
		Short: "Print what the session says, from the first entry (or --after), then as it happens",
		Long: `Follows the session's outbox (GET /v1/apps/{app}/sessions/{id}/outbox?follow=true: what
you may read of it, every root) or, with --root, that root's stream
(GET /v1/apps/{app}/sessions/{id}/roots/{name}/events), from the first entry or past
--after, then live until --for elapses or Ctrl-C. --until reply ends sooner: at the
first final reply of the entry root past the position where a turn consumed
the last post of yours to it (GET /v1/apps/{app}/sessions/{id}/messages/{id},
consumed_pos), never a reply of a turn that was already running when the
post landed; or when the root closes; with no post yet, it waits for the
next one. It follows the outbox, so not with --root. A line per entry: position, time, who, kind
and text; --json prints each frame as one JSON object per line (event, id,
data), as it arrives. A position is the session ledger's (see arbor
session outbox). A follow has no end of its own: a stream that is cut (a
node restarting, an edge in between) is opened again from the last
position printed, and the command gives up, with an error, only after
eight opens in a row brought nothing.

  arbor session follow --session s-1 --for 30s
  arbor session send --session s-1 "hi" && arbor session follow --session s-1 --until reply --for 2m
  arbor session follow --session s-1 --after 42 --json | jq -c 'select(.event == "entry") | .data'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case until != "" && until != "reply":
				return flagInvalid("until", fmt.Sprintf("--until %q: reply", until))
			case until != "" && root != "":
				return flagInvalid("until", "--until reply follows the outbox: leave out --root")
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if forDur > 0 {
				ctx, cancel = context.WithTimeout(ctx, forDur)
				defer cancel()
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			v, err := readSession(ctx, cl, ref)
			if err != nil {
				return err
			}
			names := v.rootNames()
			var reply *replyWatch
			if until == "reply" {
				entry, err := v.entryRoot()
				if err != nil {
					return err
				}
				reply = &replyWatch{cl: cl, session: ref, root: entry, agent: v.Session.Roots[entry], nudge: make(chan struct{}, 1)}
				var watchCtx context.Context
				watchCtx, cancel = context.WithCancel(ctx)
				defer cancel()
				go reply.watch(watchCtx, cancel)
				ctx = watchCtx
			}
			out := cmd.OutOrStdout()
			var path string
			if root == "" {
				path = ref.path("/outbox?follow=true&after=" + strconv.FormatInt(after, 10))
			} else {
				path = ref.path("/roots/" + url.PathEscape(root) + "/events")
				if after > 0 {
					path += "?cursor=" + strconv.FormatInt(after, 10) + "-0"
				}
			}
			err = cl.stream(ctx, path, func(event, id, data string) {
				if reply != nil {
					reply.saw(event, data)
				}
				if asJSON {
					raw, _ := json.Marshal(map[string]any{"event": event, "id": id, "data": json.RawMessage(orNull(data))})
					fmt.Fprintln(out, string(raw))
					return
				}
				printFrame(out, root, names, event, id, data)
			})
			if ctx.Err() != nil && cmd.Context().Err() == nil {
				return nil // --for elapsed, or --until reply met
			}
			return err
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&root, "root", "", "follow this root's stream instead of the whole outbox")
	c.Flags().StringVar(&until, "until", "", "end sooner: reply (at the entry root's first final reply past the turn that consumed your last post)")
	c.Flags().Int64Var(&after, "after", 0, "start past this position (0: from the first entry)")
	c.Flags().DurationVar(&forDur, "for", 0, "stop after this long (0: until Ctrl-C)")
	c.Flags().BoolVar(&asJSON, "json", false, "print each frame as a JSON line")
	_ = c.MarkFlagRequired("session")
	return c
}

// replyWatch is `session follow --until reply`: it notes the last post of
// the caller's to the entry root that the outbox shows (the entry names the
// message), and ends the follow by the one rule (replyRule): the first final
// reply of the entry root past the position at which a turn consumed the
// post, or the root closed. A post the caller did not make is not its to
// wait for (the message read is its sender's): the watch leaves it and
// waits for one of the caller's own.
type replyWatch struct {
	cl          *client
	session     sessionRef
	root, agent string
	nudge       chan struct{}
	rule        replyRule

	mu    sync.Mutex
	posts []string        // the posts' message ids, in position order
	last  int64           // the position of the last
	skip  map[string]bool // the posts that are not the caller's
}

// saw notes a followed frame: a post to the entry root moves the mark, a
// final reply of the entry root is kept for the rule.
func (w *replyWatch) saw(event, data string) {
	var e outboxEntry
	if event != "entry" || json.Unmarshal([]byte(data), &e) != nil || e.Agent != w.agent {
		return
	}
	switch {
	case e.Entry == domain.OutsidePosted && e.MessageID != "":
		w.mu.Lock()
		if e.Pos > w.last {
			w.posts, w.last = append(w.posts, e.MessageID), e.Pos
		}
		w.mu.Unlock()
	case e.Entry == domain.OutsideEmitted && e.Kind == "reply":
		w.rule.Reply(e.Pos, textOf(e.Payload))
	}
	select {
	case w.nudge <- struct{}{}:
	default:
	}
}

// watch reads the post's message on every post and every replyPoll until the
// rule is met, then calls done.
func (w *replyWatch) watch(ctx context.Context, done func()) {
	tick := time.NewTicker(replyPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w.nudge:
		}
		w.mu.Lock()
		id := ""
		for i := len(w.posts) - 1; i >= 0 && id == ""; i-- {
			if !w.skip[w.posts[i]] {
				id = w.posts[i]
			}
		}
		w.mu.Unlock()
		if id == "" {
			continue
		}
		if w.rule.Message() != id {
			w.rule.Post(id)
		}
		if !w.rule.Known() {
			pos, err := messageConsumedPos(ctx, w.cl, w.session, w.agent, id)
			switch {
			case domain.HasCode(err, "auth.forbidden"):
				w.mu.Lock()
				if w.skip == nil {
					w.skip = map[string]bool{}
				}
				w.skip[id] = true
				w.mu.Unlock()
				continue
			case err != nil:
				continue // the stream says what is wrong, or --for ends it
			}
			w.rule.Consumed(pos)
		}
		if _, ok := w.rule.Answer(); ok || rootClosed(ctx, w.cl, w.session, w.root) {
			done()
			return
		}
	}
}

// printFrame prints one followed frame as a line.
func printFrame(w io.Writer, root string, names map[string]string, event, id, data string) {
	switch event {
	case "delta", "tool_progress", "retract", "fallback", "heartbeat", "ping":
		return // live text the entry repeats when it lands
	case "gap":
		fmt.Fprintf(w, "[gap: the stream resumes at %s]\n", data)
		return
	}
	if root == "" {
		var e outboxEntry
		if event != "entry" || json.Unmarshal([]byte(data), &e) != nil {
			return
		}
		who := names[e.Agent]
		if who == "" {
			who = e.Agent
		}
		switch e.Entry {
		case "posted":
			who = "-> " + who
		case "fact":
			who = "session"
		}
		fmt.Fprintf(w, "%d %s [%s] %s: %s\n", e.Pos, e.At.UTC().Format(time.RFC3339), who, e.Kind, textOf(e.Payload))
		return
	}
	pos, _, _ := strings.Cut(id, "-")
	fmt.Fprintf(w, "%s [%s] %s: %s\n", pos, root, event, textOf(json.RawMessage(data)))
}

func orNull(s string) string {
	if strings.TrimSpace(s) == "" || !json.Valid([]byte(s)) {
		raw, _ := json.Marshal(s)
		return string(raw)
	}
	return s
}

// newSessionOutboxCmd is `arbor session outbox`: GET /v1/apps/{app}/sessions/{id}/outbox,
// what a participant reads of a session (docs/2026-10-04-design-access.md §4
// "Decided" 1), from the first entry (or --after a position) to the latest,
// every page, one entry per line as JSON; with --limit, one page of at most
// that many, ending with where to continue when more is left.
func newSessionOutboxCmd(cfg *cliConfig) *cobra.Command {
	var session, app string
	var after int64
	var limit int
	var asJSON bool
	c := &cobra.Command{
		Use:   "outbox --session <id> [--after <pos>] [--limit <n>] [--json]",
		Short: "Read a session as a participant does: the outbox, one JSON entry per line",
		Long: `Reads what you may read of a session (GET /v1/apps/{app}/sessions/{id}/outbox), one
entry per line as JSON, from the first entry or past --after: every page to
the latest, or with --limit one page of at most that many, and then, when
more is left, "more entries (--after <pos>)" on stderr. --json prints one
object instead, {"entries": [...], "next": <pos>}: next is the --after that
continues, absent when nothing is left. A pos is a ledger position, drawn
from the node's one sequence every session shares: it orders the session's
entries and --after resumes at one, but a fresh session starts high and the
numbers between two entries may be other sessions'. Pass back a pos or next.

  arbor session outbox --session s-1 --after 40 --limit 20
  arbor session outbox --session s-1 --limit 50 --json | jq '.entries[] | {pos, kind, text: .payload.text}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			if limit < 0 {
				return domain.Invalid("--limit is a positive number", domain.FieldDetail("limit", "range", strconv.Itoa(limit)))
			}
			base := ref.path("/outbox")
			read := outboxPage{Entries: []json.RawMessage{}}
			for {
				q := url.Values{"after": {strconv.FormatInt(after, 10)}}
				if limit > 0 {
					q.Set("limit", strconv.Itoa(limit))
				}
				var page struct {
					Entries []json.RawMessage `json:"entries"`
					Next    struct {
						After int64 `json:"after"`
					} `json:"next"`
					More bool `json:"more"`
				}
				if err := cl.do(cmd.Context(), "GET", base+"?"+q.Encode(), nil, &page); err != nil {
					return err
				}
				read.Entries = append(read.Entries, page.Entries...)
				if !asJSON {
					for _, e := range page.Entries {
						fmt.Fprintln(cmd.OutOrStdout(), string(e))
					}
				}
				moved := page.Next.After != after
				after = page.Next.After
				if page.More && moved && limit > 0 {
					read.Next = &after
				}
				if !page.More || !moved || limit > 0 {
					break
				}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), read)
			}
			if read.Next != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "more entries (--after %d)\n", *read.Next)
			}
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().Int64Var(&after, "after", 0, "read past this position (0: from the first entry)")
	c.Flags().IntVar(&limit, "limit", 0, "one page of at most this many entries (0: every page to the latest)")
	addJSONFlag(c, &asJSON, `print {"entries": [...], "next": <pos>} (next absent when nothing is left)`)
	_ = c.MarkFlagRequired("session")
	return c
}

// outboxPage is what session outbox --json prints: the entries read and,
// when more is left past them, the position to continue after.
type outboxPage struct {
	Entries []json.RawMessage `json:"entries"`
	Next    *int64            `json:"next,omitempty"`
}

// waitingCall is one call waiting on the caller.
type waitingCall struct {
	AgentID   string          `json:"agent_id"`
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Reason    string          `json:"reason"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Prompt    string          `json:"prompt,omitempty"`
	// State is waiting, or answered: an answer landed and the agent has
	// not taken it yet (only the answerer's repeat is taken)
	State string `json:"state"`
}

func listCalls(ctx context.Context, cl *client, session sessionRef) ([]waitingCall, error) {
	var got struct {
		Calls []waitingCall `json:"calls"`
	}
	if err := cl.do(ctx, "GET", session.path("/calls"), nil, &got); err != nil {
		return nil, err
	}
	if got.Calls == nil {
		got.Calls = []waitingCall{}
	}
	return got.Calls, nil
}

func newSessionCallListCmd(cfg *cliConfig) *cobra.Command {
	var session, app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list --session <id> [--json]",
		Short: "List the calls waiting on you in a session: client tools to run, approvals to give",
		Long: `Lists the calls waiting on you (GET /v1/apps/{app}/sessions/{id}/calls): client tools
to run and approvals to give, a line each; answer one with arbor session
call answer. A call answered but not yet taken by its agent is marked
(answered). --json prints {calls: [{agent_id, call_id, tool, reason, arguments,
prompt, state}]}, state waiting or answered.

  arbor session call list --session s-1
  arbor session call list --session s-1 --json | jq '.calls[] | {call_id, tool, reason}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			calls, err := listCalls(cmd.Context(), cl, ref)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"calls": calls})
			}
			if len(calls) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no calls wait on you")
			}
			for _, c := range calls {
				mark := ""
				if c.State == "answered" {
					mark = " (answered)"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s (%s)%s from %s %s\n", c.CallID, c.Tool, c.Reason, mark, c.AgentID, string(c.Arguments))
			}
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().BoolVar(&asJSON, "json", false, "print the calls as JSON")
	_ = c.MarkFlagRequired("session")
	return c
}

func newSessionCallAnswerCmd(cfg *cliConfig) *cobra.Command {
	var session, app, call, result, errMsg, note string
	var approve, deny, asJSON bool
	c := &cobra.Command{
		Use:   "answer --session <id> --call <id> (--result <json> | --error <message> | --approve | --deny)",
		Short: "Answer a call waiting on you: a client tool's result or error, or an approval",
		Long: `Answers a waiting call at the actor holding it
(POST /v1/apps/{app}/sessions/{id}/agents/{agent}/calls/{call}): a client tool's
--result (JSON) or --error, or an approval's --approve or --deny (with
--note). A call nobody waits on is not_found.call; one already answered is
a conflict. The call's id is the flag --call, never a word after the command.

An approval addressed to a role is answered by a participant seated in it. A
seated participant answers as themselves with their own token (--token; on a
dev node, arbor dev token --subject <s> --audience <a> mints it, and arbor
session join --token seats it), and the answer's by is then that participant,
not the operator whose credentials the command otherwise uses.

  arbor session call answer --session s-1 --call c-7 --approve
  arbor session call answer --session s-1 --call c-8 --result '{"ok": true}' --json
  TOKEN=$(arbor dev token --subject sam --audience employee)
  arbor session call answer --session s-1 --call c-7 --approve --token "$TOKEN"`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			// the call's id is a flag, one spelling: a word where it was
			// meant is refused with the command that works
			sess := session
			if sess == "" {
				sess = "<id>"
			}
			return domain.Invalid(fmt.Sprintf("the call's id goes in --call: arbor session call answer --session %s --call %s --approve", sess, args[0]),
				domain.FieldDetail("call", "flag", args[0]))
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{}
			n := 0
			if cmd.Flags().Changed("result") {
				n++
				if !json.Valid([]byte(result)) {
					return domain.Invalid("--result is JSON", domain.FieldDetail("result", "format.json", result))
				}
				body["result"] = json.RawMessage(result)
			}
			if errMsg != "" {
				n++
				body["error"] = errMsg
			}
			if approve || deny {
				n++
				body["approved"] = approve
				if note != "" {
					body["note"] = note
				}
			}
			if n != 1 || (approve && deny) {
				return domain.Invalid("one answer", domain.FieldDetail("result", "one_of", "give exactly one of --result, --error, --approve and --deny"))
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
			calls, err := listCalls(ctx, cl, ref)
			if err != nil {
				return err
			}
			holder := ""
			for _, c := range calls {
				if c.CallID == call {
					holder = c.AgentID
				}
			}
			if holder == "" {
				e := domain.NotFound("call", call)
				e.Reason = "no call " + call + " waits on you in this session"
				return e
			}
			var out map[string]any
			if err := cl.do(ctx, "POST", ref.path("/agents/"+url.PathEscape(holder)+"/calls/"+url.PathEscape(call)), body, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "answered %s (message %v)\n", call, out["message_id"])
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&call, "call", "", "the call's id (required; arbor session call list lists them)")
	c.Flags().StringVar(&result, "result", "", "a client tool's result, as JSON")
	c.Flags().StringVar(&errMsg, "error", "", "a client tool's error")
	c.Flags().BoolVar(&approve, "approve", false, "approve the call")
	c.Flags().BoolVar(&deny, "deny", false, "deny the call")
	c.Flags().StringVar(&note, "note", "", "an approval's note")
	c.Flags().BoolVar(&asJSON, "json", false, "print the node's answer as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("call")
	return c
}

// participantOut is a participant as the participants routes answer it
// ({participant: {...}}).
type participantOut struct {
	ID       string     `json:"id"`
	Role     string     `json:"role"`
	Subject  string     `json:"subject"`
	Audience string     `json:"audience"`
	Name     string     `json:"name,omitempty"`
	JoinedAt time.Time  `json:"joined_at"`
	LeftAt   *time.Time `json:"left_at,omitempty"`
}

// participantsPath is a session's participants route.
func participantsPath(session sessionRef) string {
	return session.path("/participants")
}

// printParticipant writes a participants route's answer: the body under
// --json, else line(p).
func printParticipant(cmd *cobra.Command, raw json.RawMessage, asJSON bool, line func(participantOut) string) error {
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), raw)
	}
	var out struct {
		Participant participantOut `json:"participant"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.Internal("decode participant", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), line(out.Participant))
	return nil
}

// newSessionJoinCmd is `arbor session join`: a seat in a session that is
// open (POST /v1/apps/{app}/sessions/{id}/participants, domain.JoinRequest's fields).
func newSessionJoinCmd(cfg *cliConfig) *cobra.Command {
	var session, app, role, subject, audience, name string
	var asJSON bool
	c := &cobra.Command{
		Use:   "join --session <id> --role <role> [--subject <id>] [--audience <a>] [--name <name>] [--json]",
		Short: "Join an open session in a role, or invite someone into one; prints the participant's id alone on stdout",
		Long: `Takes a seat in a session that is already open (POST
/v1/apps/{app}/sessions/{id}/participants): with no --subject you join yourself, in a
role the app's settings admit you to and that is joined by the person
themselves; with --subject you invite that identity (--audience, default the
first the role admits), which needs session.grant on the session. --name is
a display name. A role that is full, or a subject already present, is a
conflict. The participant's id is printed alone on stdout
(PID=$(arbor session join ...)); --json prints the route's body:
{participant: {id, role, subject, audience, name, joined_at}}.

  arbor session join --session s-1 --role helper
  arbor session join --session s-1 --role customer --subject pat --audience customer --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			body := map[string]any{"role": role}
			for k, v := range map[string]string{"subject": subject, "audience": audience, "name": name} {
				if v != "" {
					body[k] = v
				}
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "POST", participantsPath(ref), body, &raw); err != nil {
				return err
			}
			return printParticipant(cmd, raw, asJSON, func(p participantOut) string { return p.ID })
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&role, "role", "", "the role to join in (required; the app's roles)")
	c.Flags().StringVar(&subject, "subject", "", "invite this identity instead of joining yourself (needs session.grant)")
	c.Flags().StringVar(&audience, "audience", "", "the invitee's audience (default: the first the role admits); a self-join takes yours")
	c.Flags().StringVar(&name, "name", "", "a display name")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("role")
	return c
}

// newSessionLeaveCmd is `arbor session leave`: a seat given up
// (DELETE /v1/apps/{app}/sessions/{id}/participants/{pid}).
func newSessionLeaveCmd(cfg *cliConfig) *cobra.Command {
	var session, app, participant string
	var asJSON bool
	c := &cobra.Command{
		Use:   "leave --session <id> [--participant <pid>] [--json]",
		Short: "Leave a session's seat: yours, or with session.grant anyone's",
		Long: `Gives up a seat (DELETE /v1/apps/{app}/sessions/{id}/participants/{pid}). With no
--participant it is your own: the participant present in the session under
your subject (GET /v1/me, then the session's participants); none is
not_found.participant. Removing another participant needs session.grant.
Leaving twice is not an error. --json prints the route's body:
{participant: {id, role, subject, audience, joined_at, left_at}}.

  arbor session leave --session s-1
  arbor session leave --session s-1 --participant p-2 --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if participant == "" {
				if participant, err = ownSeat(ctx, cl, ref); err != nil {
					return err
				}
			}
			var raw json.RawMessage
			if err := cl.do(ctx, "DELETE", participantsPath(ref)+"/"+url.PathEscape(participant), nil, &raw); err != nil {
				return err
			}
			return printParticipant(cmd, raw, asJSON, func(p participantOut) string { return "left " + p.ID })
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&participant, "participant", "", "the participant to take out (default: your own seat)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	_ = c.MarkFlagRequired("session")
	return c
}

// ownSeat is the id of the participant present in session under the
// caller's subject.
func ownSeat(ctx context.Context, cl *client, session sessionRef) (string, error) {
	var me struct {
		Subject string `json:"subject"`
	}
	if err := cl.do(ctx, "GET", "/v1/me", nil, &me); err != nil {
		return "", err
	}
	var list struct {
		Participants []participantOut `json:"participants"`
	}
	if err := cl.do(ctx, "GET", participantsPath(session), nil, &list); err != nil {
		return "", err
	}
	for _, p := range list.Participants {
		if p.Subject == me.Subject && p.LeftAt == nil {
			return p.ID, nil
		}
	}
	e := domain.NotFound("participant", me.Subject)
	e.Reason = "you (" + me.Subject + ") hold no seat in session " + session.ID + ": name one with --participant"
	return "", e
}

// newSessionIdentifyCmd is `arbor session identify`: an anonymous
// participant given the identity they signed in with
// (POST /v1/apps/{app}/sessions/{id}/participants/{pid}/identify).
func newSessionIdentifyCmd(cfg *cliConfig) *cobra.Command {
	var session, app, participant, subject, audience, sessionToken string
	var asJSON bool
	c := &cobra.Command{
		Use:   "identify --session <id> --participant <pid> (--session-token <token> | --subject <id> --audience <a>) [--json]",
		Short: "Give an anonymous participant the identity they signed in with",
		Long: `Identifies an anonymous participant (POST
/v1/apps/{app}/sessions/{id}/participants/{pid}/identify). Either you are that person,
signed in (--token, or --env's), proving it with the session token the
anonymous participant was given (--session-token, sent as
X-Arbor-Session-Token); or you hold session.grant and name the identity
(--subject and --audience). A participant already identified as someone else
is conflict.session_principal. --json prints the route's body:
{participant: {id, role, subject, audience, joined_at}}.

  arbor session identify --session s-1 --participant p-1 --session-token "$SESSION_TOKEN"
  arbor session identify --session s-1 --participant p-1 --subject pat --audience customer --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if subject == "" && sessionToken == "" {
				return domain.Invalid("--session-token or --subject", domain.FieldDetail("subject", "one_of",
					"identify yourself with the participant's --session-token, or name the identity with --subject and --audience"))
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			if sessionToken != "" {
				cl = cl.withHeader(httpapi.SessionTokenHeader, sessionToken)
			}
			body := map[string]any{}
			for k, v := range map[string]string{"subject": subject, "audience": audience} {
				if v != "" {
					body[k] = v
				}
			}
			var raw json.RawMessage
			if err := cl.do(cmd.Context(), "POST", participantsPath(ref)+"/"+url.PathEscape(participant)+"/identify", body, &raw); err != nil {
				return err
			}
			return printParticipant(cmd, raw, asJSON, func(p participantOut) string {
				return fmt.Sprintf("%s is %s (%s)", p.ID, p.Subject, p.Audience)
			})
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&participant, "participant", "", "the anonymous participant's id (required)")
	c.Flags().StringVar(&sessionToken, "session-token", "", "the anonymous participant's session token: identify yourself as them")
	c.Flags().StringVar(&subject, "subject", "", "the identity to give them (needs session.grant)")
	c.Flags().StringVar(&audience, "audience", "", "that identity's audience (with --subject)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("participant")
	return c
}

// ingressPath is the address of app's ingress (docs/2026-10-23-design-ingress.md
// §3.3): /v1/apps/{app}/ingress/{ingress}. "" is the ingress latest.
func ingressPath(app, ingress string) string {
	if ingress == "" {
		ingress = catalog.IngressLatest
	}
	return "/v1/apps/" + url.PathEscape(app) + "/ingress/" + url.PathEscape(ingress)
}

package cli

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// inboxSet is POST /v1/apps/{app}/sessions/{id}/agents/{agent}/inbox's body
// (usecase.SetInboxResult) as the CLI prints it.
type inboxSet struct {
	MessageID string `json:"message_id"`
	Seq       int64  `json:"seq"`
	Inbox     struct {
		Refuse  []string `json:"refuse"`
		Reason  string   `json:"reason"`
		Message string   `json:"message"`
	} `json:"inbox"`
}

// newAdminSessionInboxCmd is `arbor admin session inbox`: an operator sets which
// roles' user messages an actor refuses while it stays open (docs/model.md
// §2.2 "The inbox control").
func newAdminSessionInboxCmd(cfg *cliConfig) *cobra.Command {
	var session, app, agent, refuse, reason, message string
	var accept, asJSON bool
	c := &cobra.Command{
		Use:   "inbox --session <id> --agent <id> (--refuse <role>[,<role>...]|all [--reason <text>] [--message <text>] | --accept) [--json]",
		Short: "Set which roles an actor refuses while it stays open, or accept everyone again (an operator's)",
		Long: `Posts POST /v1/apps/{app}/sessions/{id}/agents/{agent}/inbox: the whole list of roles
whose user messages the actor refuses (--refuse customer,vendor, or all for
every role the app declares), replacing what it refuses now, with a reason
for the record and a message a client may show the refused poster; --accept
clears the list. The write is a message the actor's next step applies (by
operator), with no model call; a turn running now finishes first. A refused
role's post comes back conflict.inbox_refused. A role the app does not
declare is req.invalid; a parked or closed actor refuses the write. The
--env's credentials must be an operator's (admin:write). --json prints the
route's body: {message_id, seq, inbox: {refuse, reason, message}}.

  arbor admin session inbox --session s-1 --agent a-2 --refuse customer --message "A person will write to you."
  arbor admin session inbox --session s-1 --agent a-2 --accept --json | jq .inbox`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if accept == (refuse != "") {
				return domain.Invalid("give --refuse <roles>|all or --accept", domain.FieldDetail("refuse", "one_of", "--refuse <role>[,<role>...] or all, or --accept"))
			}
			if accept && (reason != "" || message != "") {
				return domain.Invalid("--accept takes no words", domain.FieldDetail("accept", "exclusive", "--reason and --message go with --refuse"))
			}
			body := map[string]any{"refuse": []string{}}
			if refuse == "all" {
				body["refuse"] = "all"
			} else if refuse != "" {
				var roles []string
				for _, r := range strings.Split(refuse, ",") {
					if r = strings.TrimSpace(r); r != "" {
						roles = append(roles, r)
					}
				}
				body["refuse"] = roles
			}
			if reason != "" {
				body["reason"] = reason
			}
			if message != "" {
				body["message"] = message
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			var out inboxSet
			if err := cl.do(cmd.Context(), "POST", ref.path("/agents/"+url.PathEscape(agent)+"/inbox"), body, &out); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(w, out)
			}
			printInboxSet(w, agent, out)
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&agent, "agent", "", "the actor's id (required)")
	c.Flags().StringVar(&refuse, "refuse", "", "the roles to refuse, comma-separated, or all")
	c.Flags().BoolVar(&accept, "accept", false, "accept everyone again")
	c.Flags().StringVar(&reason, "reason", "", "why, for the record (one line)")
	c.Flags().StringVar(&message, "message", "", "the words a client may show a refused poster")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("agent")
	return c
}

func printInboxSet(w io.Writer, agent string, out inboxSet) {
	if len(out.Inbox.Refuse) == 0 {
		fmt.Fprintf(w, "%s accepts everyone once its next step applies it (message %s)\n", agent, out.MessageID)
		return
	}
	line := fmt.Sprintf("%s refuses %s once its next step applies it (message %s)", agent, strings.Join(out.Inbox.Refuse, ", "), out.MessageID)
	fmt.Fprintln(w, line)
	if out.Inbox.Reason != "" {
		fmt.Fprintln(w, "  reason: "+out.Inbox.Reason)
	}
	if out.Inbox.Message != "" {
		fmt.Fprintln(w, "  message: "+out.Inbox.Message)
	}
}

// inboxLines is `arbor session get`'s line per actor whose inbox control
// refuses someone: "inbox: <name> (<id>) refuses customer, by self: <message>".
func inboxLines(w io.Writer, agents []sessionShowAgent) {
	for _, a := range agents {
		if a.Inbox == nil || len(a.Inbox.Refuse) == 0 {
			continue
		}
		name := a.Name
		if name == "" {
			name = a.Definition
		}
		line := fmt.Sprintf("inbox: %s (%s) refuses %s, by %s", name, a.ID, strings.Join(a.Inbox.Refuse, ", "), a.Inbox.By)
		if a.Inbox.Message != "" {
			line += ": " + a.Inbox.Message
		}
		fmt.Fprintln(w, line)
	}
}

// sessionShowAgent is what `arbor session get` reads of an agent.
type sessionShowAgent struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Definition string             `json:"definition"`
	Inbox      *domain.InboxState `json:"inbox"`
	ParentID   string             `json:"parent_id"`
	Status     string             `json:"status"`
	Relay      bool               `json:"relay"`
}

// relayLines is `arbor session get`'s line per relay of the session
// (docs/model.md §3 "The relay"): "relay: <name> (<id>), <status>", and
// the parent a spawned one is under.
func relayLines(w io.Writer, agents []sessionShowAgent) {
	for _, a := range agents {
		if !a.Relay {
			continue
		}
		name := a.Name
		if name == "" {
			name = a.Definition
		}
		line := fmt.Sprintf("relay: %s (%s), %s", name, a.ID, a.Status)
		if a.ParentID != "" {
			line += ", spawned by " + a.ParentID
		}
		fmt.Fprintln(w, line)
	}
}

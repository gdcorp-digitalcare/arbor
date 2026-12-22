package cli

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newSessionRootCmd is `arbor session root`: a session's roots by name
// (model.md §4 "Route modes").
func newSessionRootCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "root", Short: "A session's roots by name: open an instance of a root instanced by a key"}
	c.AddCommand(newSessionRootOpenCmd(cfg))
	return c
}

// newSessionRootOpenCmd is `arbor session root open`: an instance of a
// key-keyed root (instance: 'key') opened in a session (POST
// /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances).
func newSessionRootOpenCmd(cfg *cliConfig) *cobra.Command {
	var session, root, key, app, ingress string
	var asJSON bool
	c := &cobra.Command{
		Use:   "open --session <id> --root <name> [--key <key>] [--app <app>] [--ingress <name>] [--json]",
		Short: "Open the instance of a root instanced by a key; prints the instance's actor id alone on stdout",
		Long: `Opens the instance of a root that declares instance: 'key' (one actor per key
chosen when the instance is opened: a ticket, an order, a task) in a session
you are a party to (POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances).
--key names the key; without it the node mints one. The same key finds the
open instance it opened before. The ingress defaults to the session's own
(the ingress it came through, else latest). The instance's
actor id is printed alone on stdout (ID=$(arbor session root open ...)): post
to it with arbor session send --agent <id>. --json prints the route's body:
{session_id, root, key, agent_id, created}.

  arbor session root open --session s-1 --root ticket --key order-17`,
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
			app = ref.App
			if ingress == "" {
				var read struct {
					Session struct {
						Labels map[string]string `json:"labels"`
					} `json:"session"`
				}
				if err := cl.do(cmd.Context(), "GET", ref.path(""), nil, &read); err != nil {
					return err
				}
				if ingress = read.Session.Labels[domain.LabelIngress]; ingress == "" {
					ingress = "latest"
				}
			}
			body := map[string]any{"session": session}
			if key != "" {
				body["key"] = key
			}
			var raw json.RawMessage
			path := "/v1/apps/" + url.PathEscape(app) + "/ingress/" + url.PathEscape(ingress) + "/roots/" + url.PathEscape(root) + "/instances"
			if err := cl.do(cmd.Context(), "POST", path, body, &raw); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), raw)
			}
			var out struct {
				AgentID string `json:"agent_id"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return domain.Internal("decode the instance", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out.AgentID)
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	c.Flags().StringVar(&root, "root", "", "the key-keyed root's name (required)")
	c.Flags().StringVar(&key, "key", "", "the instance's key (default: the node mints one)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&ingress, "ingress", "", "the ingress (default: the one the session came through, else latest)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	_ = c.MarkFlagRequired("session")
	_ = c.MarkFlagRequired("root")
	return c
}

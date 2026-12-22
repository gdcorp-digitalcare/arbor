package cli

import (
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// connectionView is one connection as GET /v1/apps/{app}/connections
// returns it (usecase.ConnectionView).
type connectionView struct {
	Name       string     `json:"name"`
	Provider   string     `json:"provider"`
	Holder     string     `json:"holder"`
	Connected  bool       `json:"connected"`
	Scopes     []string   `json:"scopes"`
	ObtainedAt *time.Time `json:"obtained_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Expired    bool       `json:"expired"`
	Refresh    bool       `json:"refresh"`
}

// newConnectionCmd is `arbor connection`: a holder's authorizations of
// the connections an app declares (docs/2026-11-10-design-connections.md §4), on an
// environment. The holder is the --env's own subject by default; --as app
// is the app's (an admin's), --as partition with --session the session's
// partition's.
func newConnectionCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "connection",
		Short: "List, authorize or revoke the connections an app declares, for you, the app or a partition",
		Long: `A connection is an authorization an app needs to reach a downstream service as
someone (uses.connections in the bundle: a recipe, the scopes, who holds it).
The tokens are the node's, in its secret plane at the holder's scope; no
command shows one. list reads GET /v1/apps/{app}/connections; authorize starts
the flow (POST …/connections/{name}/authorize) and prints the URL to open,
after which the provider sends the browser to the node's callback
(--public-url + /v1/connections/callback); revoke ends it (DELETE
…/connections/{name}), telling the provider when the recipe has a revocation
endpoint. The holder is you (the --env's subject) unless --as names the app
(admin:write) or the partition of the --session (a member of the declared
role).`,
	}
	c.AddCommand(newConnectionListCmd(cfg), newConnectionAuthorizeCmd(cfg), newConnectionRevokeCmd(cfg))
	return c
}

// connectionsArgs is a command's app and connection: <app> <name>, or
// <name> with --app or the project's app.
func connectionsArgs(args []string, app string, p *project) (string, string, error) {
	name := args[len(args)-1]
	if len(args) == 2 {
		if app != "" && app != args[0] {
			return "", "", domain.Invalid("name the app once", domain.FieldDetail("app", "exclusive", "<app> <name>, or <name> --app <app>"))
		}
		app = args[0]
	}
	app, err := schedulesApp(app, p)
	return app, name, err
}

func connectionsQuery(as, session string) string {
	q := url.Values{}
	if as != "" {
		q.Set("holder", as)
	}
	if session != "" {
		q.Set("session", session)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func newConnectionListCmd(cfg *cliConfig) *cobra.Command {
	var app, as, session string
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--app <app>] [--as participant|app|partition] [--session <id>] [--env <env>] [--json]",
		Short: "The app's declared connections for a holder: connected or not, the scopes, when it expires",
		Long: `Lists the connections the app declares that the holder holds (GET
/v1/apps/{app}/connections?holder=&session=), a line each: the recipe, whether
it is connected, the scopes granted, when it expires, whether a refresh token
is held (the node renews the token within a minute of its expiry; without
one, authorize again after it expires), whether it expired (a refresh the
provider refused: authorize again). Never a token. --json prints the route's
body: {app, holder, connections: [{name, provider, holder, connected, scopes,
obtained_at, expires_at, expired, refresh}]}.

  arbor connection list --env prod
  arbor connection list --env prod --as app --json | jq '.connections[] | select(.connected | not) | .name'`,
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
				App         string           `json:"app"`
				Holder      string           `json:"holder"`
				Connections []connectionView `json:"connections"`
			}
			if err := cl.do(cmd.Context(), "GET", "/v1/apps/"+url.PathEscape(app)+"/connections"+connectionsQuery(as, session), nil, &read); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(w, read)
			}
			if len(read.Connections) == 0 {
				fmt.Fprintf(w, "app %s declares no connection held by the %s\n", read.App, read.Holder)
			}
			for _, cv := range read.Connections {
				line := fmt.Sprintf("%s  %s  ", cv.Name, cv.Provider)
				switch {
				case cv.Expired:
					line += "expired: authorize again (arbor connection authorize " + cv.Name + ")"
				case !cv.Connected:
					line += "not connected (arbor connection authorize " + cv.Name + ")"
				default:
					line += "connected"
					if len(cv.Scopes) > 0 {
						line += fmt.Sprintf("  scopes %v", cv.Scopes)
					}
					if cv.ExpiresAt != nil {
						line += "  expires " + cv.ExpiresAt.UTC().Format(time.RFC3339)
					}
					if cv.Refresh {
						line += "  refresh token held"
					} else if cv.ExpiresAt != nil {
						line += "  no refresh token (authorize again after it expires)"
					}
				}
				fmt.Fprintln(w, line)
			}
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&as, "as", "", "the holder: participant (you, the default), app (an admin's) or partition (with --session)")
	c.Flags().StringVar(&session, "session", "", "the session: a partition's connection, or an anonymous participant's")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

func newConnectionAuthorizeCmd(cfg *cliConfig) *cobra.Command {
	var app, as, session, returnTo string
	var asJSON bool
	c := &cobra.Command{
		Use:   "authorize [<app>] <name> [--app <app>] [--as participant|app|partition] [--session <id>] [--return-to <url>] [--env <env>] [--json]",
		Short: "Start authorizing a declared connection: prints the provider's URL to open in a browser",
		Long: `Starts the authorization of a connection the app declares (POST
/v1/apps/{app}/connections/{name}/authorize) and prints the provider's URL:
open it, consent, and the provider sends the browser to the node's callback,
which stores the tokens in the secret plane at the holder's scope. The URL
holds a state good for ten minutes, once. --as app authorizes the app's own
connection (admin:write): arbor connection authorize <app> <name> --as app.
--return-to is where the callback sends the browser after. --json prints the
route's body: {url, state, expires_at}.

  arbor connection authorize jira --env prod
  arbor connection authorize support github --as app --env prod`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			app, name, err := connectionsArgs(args, app, p)
			if err != nil {
				return err
			}
			body := map[string]any{}
			for k, v := range map[string]string{"holder": as, "session": session, "return_to": returnTo} {
				if v != "" {
					body[k] = v
				}
			}
			var got struct {
				URL       string    `json:"url"`
				State     string    `json:"state"`
				ExpiresAt time.Time `json:"expires_at"`
			}
			if err := cl.do(cmd.Context(), "POST", "/v1/apps/"+url.PathEscape(app)+"/connections/"+url.PathEscape(name)+"/authorize", body, &got); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(w, got)
			}
			fmt.Fprintf(w, "Open this URL to connect %s (good until %s):\n%s\n", name, got.ExpiresAt.UTC().Format(time.RFC3339), got.URL)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&as, "as", "", "the holder: participant (you), app (an admin's) or partition (with --session); default the declaration's first")
	c.Flags().StringVar(&session, "session", "", "the session it is asked from: a partition's connection, or an anonymous participant's")
	c.Flags().StringVar(&returnTo, "return-to", "", "where the callback sends the browser after (an absolute URL)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return c
}

func newConnectionRevokeCmd(cfg *cliConfig) *cobra.Command {
	var app, as, session string
	var asJSON bool
	c := &cobra.Command{
		Use:   "revoke [<app>] <name> --yes [--app <app>] [--as participant|app|partition] [--session <id>] [--env <env>] [--json]",
		Short: "End a holder's connection: the provider told when it can be, the tokens removed",
		Long: `Revokes a holder's connection (DELETE /v1/apps/{app}/connections/{name}): the
provider's revocation endpoint is told when the recipe has one, and the token
record and its status are removed whatever it answers. --json prints the
route's body: {name, holder, at_provider}.

  arbor connection revoke jira --env prod --yes`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			app, name, err := connectionsArgs(args, app, p)
			if err != nil {
				return err
			}
			var got struct {
				Name       string `json:"name"`
				Holder     string `json:"holder"`
				AtProvider bool   `json:"at_provider"`
			}
			if err := cl.do(cmd.Context(), "DELETE", "/v1/apps/"+url.PathEscape(app)+"/connections/"+url.PathEscape(name)+connectionsQuery(as, session), nil, &got); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), asJSON, got, func(w io.Writer) error {
				told := "the recipe has no revocation endpoint, or the provider refused: the tokens are removed here"
				if got.AtProvider {
					told = "the provider revoked it"
				}
				_, err := fmt.Fprintf(w, "revoked %s (the %s's): %s\n", got.Name, got.Holder, told)
				return err
			})
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app (default: the project's)")
	c.Flags().StringVar(&as, "as", "", "the holder: participant (you), app (an admin's) or partition (with --session)")
	c.Flags().StringVar(&session, "session", "", "the session: a partition's connection, or an anonymous participant's")
	c.Flags().BoolVar(&asJSON, "json", false, "print the route's body as JSON")
	return destructive(c, func(_ *cobra.Command, args []string) string {
		return "revoke connection " + args[len(args)-1] + " (its tokens removed and the provider told)"
	})
}

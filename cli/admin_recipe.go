package cli

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newRecipeCmd is `arbor admin recipe`: the environment's connection
// recipes (docs/2026-11-10-design-connections.md §3), how a provider authorizes a
// person's connection. The node ships templates for github, google,
// microsoft and atlassian (oauth2, completed with the client registered
// there) and atlassian-mcp (an mcp recipe, complete with its URL). `put`
// creates one or changes the fields its flags give, keeping the rest;
// `get`, `list` and `delete`.
func newRecipeCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "recipe",
		Short: "Read, put or remove the environment's connection recipes (how a provider authorizes a person's connection)",
	}
	path := func(name string) string { return "/v1/admin/recipes/" + url.PathEscape(name) }
	print := func(cmd *cobra.Command, method, p string) error {
		var out map[string]any
		if err := cfg.operatorClient(cmd).do(cmd.Context(), method, p, nil, &out); err != nil {
			return err
		}
		return printJSON(out)
	}
	list := &cobra.Command{
		Use:   "list [--json]",
		Short: "Every recipe, the shipped templates among them, and whether each is complete",
		Long: `Lists the environment's connection recipes (GET /v1/admin/recipes): the
shipped templates and the admin's own, each with complete (a flow can start
from it). Prints the route's body as JSON, with or without --json:
{recipes: [{name, kind, client_id, complete, …}]}.

  arbor admin recipe list
  arbor admin recipe list --json | jq '.recipes[] | {name, kind, complete}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return print(cmd, "GET", "/v1/admin/recipes") },
	}
	get := &cobra.Command{
		Use:   "get <name> [--json]",
		Short: "One recipe",
		Long: `Shows one recipe (GET /v1/admin/recipes/{name}). Its client secret is a
reference, shown as written. Prints the route's body as JSON, with or without --json.

  arbor admin recipe get atlassian`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return print(cmd, "GET", path(args[0])) },
	}
	var kind, authorizeURL, tokenURL, revokeURL, clientID, clientSecret, tokenAuth, serverURL, note string
	var scopes, params []string
	var pkce bool
	put := &cobra.Command{
		Use: "set <name> [--kind oauth2|mcp] [--authorize-url <url>] [--token-url <url>] [--revoke-url <url>] [--client-id <id>] " +
			"[--client-secret <reference>] [--scope <scope>]... [--pkce=false] [--token-auth basic|post] [--param 'name=value'] [--url <mcp server>] [--note <text>]",
		Short: "Create a recipe, or change the fields given (a shipped template is completed with --client-id and --client-secret)",
		Long: "Create a recipe, or change the fields given and keep the rest. A shipped oauth2 template needs the client\n" +
			"you registered at the provider: its id and its secret, by reference (secret:<name> to a record of the\n" +
			"secret plane, put with `arbor admin secret set env/<name>`, or '${NAME}'); a literal secret is refused.\n" +
			"The callback to register at the provider is the node's --public-url + /v1/connections/callback.\n" +
			"--scope replaces the list of scopes the provider offers. Prints the route's body as JSON, with or without --json.\n\n" +
			"  arbor admin secret set env/github_client --from-env GITHUB_CLIENT_SECRET\n" +
			"  arbor admin recipe set github --client-id Iv1.abc --client-secret secret:github_client\n" +
			"  arbor admin recipe set jira-mcp --kind mcp --url https://mcp.example/v1/mcp",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("client-secret") && clientSecret != "" && !domain.IsSecretRef(clientSecret) {
				return domain.Invalid("--client-secret is a reference, never the secret itself",
					domain.FieldDetail("client_secret", "reference", "put the secret with `arbor admin secret set env/<name>` and pass secret:<name>"))
			}
			cl := cfg.operatorClient(cmd)
			body := map[string]any{}
			err := cl.do(cmd.Context(), "GET", path(args[0]), nil, &body)
			switch {
			case domain.HasCode(err, "not_found"):
				body = map[string]any{}
			case err != nil:
				return err
			}
			for _, k := range []string{"name", "complete", "shipped", "client", "updated_at", "updated_by"} {
				delete(body, k) // read only
			}
			set := func(flag, key, v string) {
				if cmd.Flags().Changed(flag) {
					if v == "" {
						delete(body, key)
					} else {
						body[key] = v
					}
				}
			}
			set("kind", "kind", kind)
			set("authorize-url", "authorize_url", authorizeURL)
			set("token-url", "token_url", tokenURL)
			set("revoke-url", "revoke_url", revokeURL)
			set("client-id", "client_id", clientID)
			set("client-secret", "client_secret", clientSecret)
			set("token-auth", "token_auth", tokenAuth)
			set("url", "url", serverURL)
			set("note", "note", note)
			if cmd.Flags().Changed("scope") {
				body["scopes"] = scopes
			}
			if cmd.Flags().Changed("pkce") {
				body["pkce"] = pkce
			}
			if len(params) > 0 {
				p := map[string]any{}
				if old, ok := body["authorize_params"].(map[string]any); ok {
					p = old
				}
				for _, kv := range params {
					k, v, ok := strings.Cut(kv, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" {
						return domain.Invalid("malformed --param", domain.FieldDetail("param", "format", kv+" (want name=value; name= removes it)"))
					}
					if v == "" {
						delete(p, k)
						continue
					}
					p[k] = v
				}
				body["authorize_params"] = p
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "PUT", path(args[0]), body, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	put.Flags().StringVar(&kind, "kind", "", "oauth2 (a client registered at the provider) or mcp (a remote MCP server's URL)")
	put.Flags().StringVar(&authorizeURL, "authorize-url", "", "oauth2: where a person authorizes")
	put.Flags().StringVar(&tokenURL, "token-url", "", "oauth2: where a code is exchanged and a token refreshed")
	put.Flags().StringVar(&revokeURL, "revoke-url", "", "oauth2: where a token is revoked (RFC 7009); empty: a revoke deletes the record only")
	put.Flags().StringVar(&clientID, "client-id", "", "the client registered at the provider")
	put.Flags().StringVar(&clientSecret, "client-secret", "", "the client's secret, by reference (secret:<name>, ${NAME}); a literal is refused")
	put.Flags().StringArrayVar(&scopes, "scope", nil, "a scope the provider offers (repeatable; replaces the list)")
	put.Flags().BoolVar(&pkce, "pkce", true, "send a PKCE challenge (S256)")
	put.Flags().StringVar(&tokenAuth, "token-auth", "", "how the client authenticates at the token endpoint: basic or post")
	put.Flags().StringArrayVar(&params, "param", nil, "a further authorize parameter, name=value (repeatable; name= removes it)")
	put.Flags().StringVar(&serverURL, "url", "", "mcp: the MCP server's URL")
	put.Flags().StringVar(&note, "note", "", "a note for admins")
	var rmJSON bool
	rm := &cobra.Command{
		Use:   "rm <name> --yes [--json]",
		Short: "Remove a recipe (authorizations made through it stay; a publish naming it is refused until it is put again)",
		Long: `Removes a recipe (DELETE /v1/admin/recipes/{name}). A shipped recipe comes back
as its template at the node's next boot. The route answers no body: a line says
what was removed, and --json prints {"name", "deleted": true}.

  arbor admin recipe rm jira-mcp --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "DELETE", path(args[0]), nil, nil); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), rmJSON, map[string]any{"name": args[0], "deleted": true}, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "deleted recipe %s\n", args[0])
				return err
			})
		},
	}
	addJSONFlag(rm, &rmJSON, `print {"name", "deleted": true}`)
	destructive(rm, func(_ *cobra.Command, args []string) string {
		return "delete recipe " + args[0] + " with its client"
	})
	var registerClient string
	register := &cobra.Command{
		Use:   "register <name> [--client-id <id>] [--json]",
		Short: "Discover an mcp recipe's authorization server and register this node with it (or put a client registered by hand)",
		Long: `Registers the node with an MCP server's authorization server (POST
/v1/admin/recipes/{name}/register): the server's protected-resource metadata
(RFC 9728) names its authorization server, whose metadata (RFC 8414) names the
endpoints; the node registers a public client with PKCE (RFC 7591), its
redirect URI the node's --public-url + /v1/connections/callback, and keeps the
registration in the recipe's client. A recipe's first authorize does the same
on its own. A server that registers no clients is answered with the reason:
register a client there by hand and pass its id with --client-id (the
endpoints are still discovered). Prints the route's body as JSON, with or
without --json.

  arbor admin recipe set jira-mcp --kind mcp --url https://mcp.atlassian.com/v2/mcp
  arbor admin recipe register jira-mcp
  arbor admin recipe register jira-mcp --client-id my-registered-client`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if registerClient != "" {
				body["client_id"] = registerClient
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", path(args[0])+"/register", body, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	register.Flags().StringVar(&registerClient, "client-id", "", "a client registered by hand at the authorization server (no dynamic registration is made)")
	for _, sub := range []*cobra.Command{list, get, put, register} {
		addJSONFlag(sub, new(bool), jsonAsIs)
	}
	c.AddCommand(list, get, put, register, rm)
	return c
}

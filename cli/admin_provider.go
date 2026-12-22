package cli

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newProviderCmd is `arbor admin provider`: the fleet's model providers
// (docs/2026-10-08-design-providers.md), records apps' model configurations name.
// `put` creates one or changes the fields its flags give, keeping the rest
// (its models and their curation, its credentials: a provider is read
// redacted, and a redacted value put back keeps the stored one); `refresh`
// lists the provider's models from its endpoint; `get`, `list` and `rm`.
func newProviderCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "provider",
		Short: "Read, put, refresh or remove the fleet's model providers (an endpoint apps name with `provider`)",
	}
	path := func(name string) string { return "/v1/admin/providers/" + url.PathEscape(name) }
	print := func(cmd *cobra.Command, method, p string) error {
		var out map[string]any
		if err := cfg.operatorClient(cmd).do(cmd.Context(), method, p, nil, &out); err != nil {
			return err
		}
		return printJSON(out)
	}

	list := &cobra.Command{
		Use:   "list [--json]",
		Short: "Every provider, its endpoint (credentials redacted) and its models",
		Long: `Lists the fleet's providers (GET /v1/admin/providers): each one's endpoint,
credentials redacted, and its models. Prints the route's body as JSON, with
or without --json: {providers: [{name, api, base_url, models: [...], …}]}.

  arbor admin provider list
  arbor admin provider list --json | jq '.providers[] | {name, api, models: [.models[].id]}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return print(cmd, "GET", "/v1/admin/providers")
		},
	}
	get := &cobra.Command{
		Use:   "get <name> [--json]",
		Short: "One provider",
		Long: `Shows one provider (GET /v1/admin/providers/{name}), credentials redacted.
Prints the route's body as JSON, with or without --json.

  arbor admin provider get anthropic
  arbor admin provider get anthropic --json | jq '.models[] | {id, offered}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return print(cmd, "GET", path(args[0]))
		},
	}
	var api, baseURL, apiKey, note string
	var rmJSON bool
	var headers []string
	put := &cobra.Command{
		Use:   "set <name> [--api chat|responses|anthropic] [--base-url <url>] [--api-key <key or ${VAR}>] [--header 'name=value'] [--note <text>]",
		Short: "Create a provider, or change the fields given (a header 'name=' removes it); its models are kept",
		Long: "Create a provider, or change the fields given and keep the rest (its models and their curation).\n" +
			"Credentials are best given as references, which the node resolves at use: --api-key '${ANTHROPIC_API_KEY}',\n" +
			"--header 'cf-aig-authorization=Bearer ${CLOUDFLARE_GW_API_TOKEN}' (quote them so the shell does not expand them).\n" +
			"Then `arbor admin provider refresh <name>` lists its models. Prints the route's body as JSON, with or without --json.\n\n" +
			"  arbor admin provider set anthropic --api anthropic --api-key '${ANTHROPIC_API_KEY}'",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl := cfg.operatorClient(cmd)
			body := map[string]any{}
			err := cl.do(cmd.Context(), "GET", path(args[0]), nil, &body)
			switch {
			case domain.HasCode(err, "not_found"):
				body = map[string]any{}
			case err != nil:
				return err
			}
			for _, k := range []string{"name", "listed_at", "listing", "updated_at", "updated_by"} {
				delete(body, k)
			}
			if models, ok := body["models"].([]any); ok {
				for _, m := range models {
					if mm, ok := m.(map[string]any); ok {
						delete(mm, "sheet_price") // read only
					}
				}
			}
			if cmd.Flags().Changed("api") {
				body["api"] = api
			}
			if cmd.Flags().Changed("base-url") {
				body["base_url"] = baseURL
			}
			if cmd.Flags().Changed("api-key") {
				body["api_key"] = apiKey
			}
			if cmd.Flags().Changed("note") {
				body["note"] = note
			}
			if len(headers) > 0 {
				h := map[string]any{}
				if old, ok := body["headers"].(map[string]any); ok {
					h = old
				}
				for _, kv := range headers {
					k, v, ok := strings.Cut(kv, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" {
						return domain.Invalid("malformed --header", domain.FieldDetail("header", "format", kv+" (want name=value; name= removes it)"))
					}
					if v == "" {
						delete(h, k)
						continue
					}
					h[k] = v
				}
				body["headers"] = h
			}
			var out map[string]any
			if err := cl.do(cmd.Context(), "PUT", path(args[0]), body, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	put.Flags().StringVar(&api, "api", "", "the API the endpoint speaks: chat, responses, anthropic, or another registered on the node")
	put.Flags().StringVar(&baseURL, "base-url", "", "the endpoint (may hold a ${VAR}); a hosted API's home when empty")
	put.Flags().StringVar(&apiKey, "api-key", "", "the key: a reference (${NAME}, secret:<ref>) or a literal, shown redacted")
	put.Flags().StringArrayVar(&headers, "header", nil, "a header sent with every request, name=value (repeatable; name= removes it)")
	put.Flags().StringVar(&note, "note", "", "a note for operators")
	refresh := &cobra.Command{
		Use:   "refresh <name> [--json]",
		Short: "List the provider's models from its endpoint: the curation of ids still served is kept, new ones are added un-offered",
		Long: `Lists the provider's models from its endpoint (POST
/v1/admin/providers/{name}/refresh): the curation of ids still served is
kept, new ones are added un-offered. Prints the route's body as JSON, with or
without --json.

  arbor admin provider refresh anthropic
  arbor admin provider refresh anthropic --json | jq '[.models[] | select(.offered | not) | .id]'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return print(cmd, "POST", path(args[0])+"/refresh")
		},
	}
	rm := &cobra.Command{
		Use:   "rm <name> --yes [--json]",
		Short: "Remove a provider (running sessions keep what they pinned; new sessions naming it are refused)",
		Long: `Removes a provider (DELETE /v1/admin/providers/{name}). The route answers
no body: a line says what was removed, and --json prints {"name", "removed": true}.

  arbor admin provider rm ollama --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "DELETE", path(args[0]), nil, nil); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), rmJSON, map[string]any{"name": args[0], "removed": true}, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "removed provider %s\n", args[0])
				return err
			})
		},
	}
	addJSONFlag(rm, &rmJSON, `print {"name", "removed": true}`)
	destructive(rm, func(_ *cobra.Command, args []string) string {
		return "remove provider " + args[0] + " with its endpoint, headers and models"
	})
	for _, sub := range []*cobra.Command{list, get, put, refresh} {
		addJSONFlag(sub, new(bool), jsonAsIs)
	}
	c.AddCommand(list, get, put, refresh, rm)
	return c
}

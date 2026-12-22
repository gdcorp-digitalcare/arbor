package cli

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// newSecretCmd is `arbor admin secret`: the secret plane's records
// (docs/configuration-model.md §7), a secret by scope and name, its value
// sealed by the node and never read back. A value is read from stdin, a
// file or an environment variable, never from the command line (where it
// would sit in the shell's history and the process list).
func newSecretCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "secret",
		Short: "Put, list, rotate or delete the secret plane's records (a value is never read back)",
		Long: `The secret plane: a secret is a record at a scope, env, app/<app>,
app/<app>/partition/<key> or app/<app>/participant/<subject>, named by a
reference in the configuration (secret:<name> walks participant, partition,
app, environment; secret:env/<name> pins one scope). A path is the scope,
then the name: env/jira_token, app/support/jira_token,
app/support/partition/acme/hook_key.`,
	}
	segments := func(p string) (string, error) {
		i := strings.LastIndex(p, "/")
		if i <= 0 || i == len(p)-1 {
			return "", domain.Invalid("a secret's path is its scope, then its name",
				domain.FieldDetail("path", "format", "env/<name>, app/<app>/<name>, app/<app>/partition/<key>/<name>, app/<app>/participant/<subject>/<name>"))
		}
		parts := strings.Split(p, "/")
		for k, s := range parts {
			parts[k] = url.PathEscape(s)
		}
		return "/v1/admin/secrets/" + strings.Join(parts, "/"), nil
	}
	var fromFile, fromEnv string
	value := func(cmd *cobra.Command) (string, error) {
		var raw string
		switch {
		case fromFile != "" && fromEnv != "":
			return "", domain.Invalid("one source for the value", domain.FieldDetail("from", "exclusive", "--from-file or --from-env, not both"))
		case fromFile != "":
			b, err := os.ReadFile(fromFile)
			if err != nil {
				return "", domain.Invalid("cannot read the value's file", domain.FieldDetail("from-file", "read", err.Error()))
			}
			raw = string(b)
		case fromEnv != "":
			// the operator's own shell, read by the CLI: no setting reaches it
			v, ok := os.LookupEnv(fromEnv)
			if !ok {
				return "", domain.Invalid("the variable is not set", domain.FieldDetail("from-env", "required", fromEnv+" is not in this shell's environment"))
			}
			raw = v
		default:
			b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), secrets.MaxValueBytes+2))
			if err != nil {
				return "", domain.Invalid("cannot read the value from stdin", domain.FieldDetail("stdin", "read", err.Error()))
			}
			raw = string(b)
		}
		raw = strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		if raw == "" {
			return "", domain.Invalid("no value", domain.FieldDetail("value", "required", "pipe the value on stdin, or give --from-file or --from-env"))
		}
		return raw, nil
	}
	write := func(method, suffix string) func(cmd *cobra.Command, args []string) error {
		return func(cmd *cobra.Command, args []string) error {
			p, err := segments(args[0])
			if err != nil {
				return err
			}
			v, err := value(cmd)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), method, p+suffix, map[string]any{"value": v}, &out); err != nil {
				return err
			}
			return printJSON(out)
		}
	}
	valueFlags := func(sub *cobra.Command) {
		sub.Flags().StringVar(&fromFile, "from-file", "", "read the value from this file (one trailing newline dropped)")
		sub.Flags().StringVar(&fromEnv, "from-env", "", "read the value from this environment variable of the shell")
	}

	put := &cobra.Command{
		Use:   "set <scope>/<name> [--from-file <path> | --from-env <VAR>] [--json]",
		Short: "Create a secret, or replace its value (the next version; the previous is not kept)",
		Long: `Creates a secret or replaces its value (PUT /v1/admin/secrets/{scope}/{name}):
the record's next version. The value comes from stdin, --from-file or
--from-env, never an argument. Prints the record, without its value.

  printf %s "$JIRA_TOKEN" | arbor admin secret set app/support/jira_token
  arbor admin secret set env/anthropic_key --from-env ANTHROPIC_API_KEY`,
		Args: cobra.ExactArgs(1),
		RunE: write("PUT", ""),
	}
	valueFlags(put)
	rotate := &cobra.Command{
		Use:   "rotate <scope>/<name> [--from-file <path> | --from-env <VAR>] [--json]",
		Short: "Write a secret's next value and keep the previous readable for the node's grace window",
		Long: `Rotates a secret (POST /v1/admin/secrets/{scope}/{name}/rotate): its next
version, the previous one readable for the node's --secret-grace (five
minutes by default) so a request in flight does not fail. The value comes
from stdin, --from-file or --from-env, never an argument. Prints the record,
without its value.

  arbor admin secret rotate env/hook_key --from-file ./new-key`,
		Args: cobra.ExactArgs(1),
		RunE: write("POST", "/rotate"),
	}
	valueFlags(rotate)
	var scope string
	var under bool
	list := &cobra.Command{
		Use:   "list [--scope <scope>] [--under] [--json]",
		Short: "The secrets at a scope, or every one; never a value",
		Long: `Lists the secrets (GET /v1/admin/secrets?scope=&under=1): every one with no
--scope, one scope's with it, and every scope's below it with --under. Each
is its scope, name and versions, never its value. Prints the route's body as
JSON: {secrets: [{scope, name, version, created_at, …}]}.

  arbor admin secret list --scope app/support --under
  arbor admin secret list --json | jq -r '.secrets[] | .scope + "/" + .name'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			if scope != "" {
				q.Set("scope", scope)
			}
			if under {
				q.Set("under", "1")
			}
			p := "/v1/admin/secrets"
			if len(q) > 0 {
				p += "?" + q.Encode()
			}
			var out map[string]any
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", p, nil, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	list.Flags().StringVar(&scope, "scope", "", "the scope: env, app/<app>, app/<app>/partition/<key>, app/<app>/participant/<subject>")
	list.Flags().BoolVar(&under, "under", false, "and every scope below it")
	var delJSON bool
	del := &cobra.Command{
		Use:   "rm <scope>/<name> --yes [--json]",
		Short: "Delete a secret (a reference naming it then resolves at the next scope, or not at all)",
		Long: `Deletes a secret (DELETE /v1/admin/secrets/{scope}/{name}). The route
answers no body: a line says what was deleted, and --json prints
{"scope", "name", "deleted": true}.

  arbor admin secret rm app/support/jira_token --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := segments(args[0])
			if err != nil {
				return err
			}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "DELETE", p, nil, nil); err != nil {
				return err
			}
			i := strings.LastIndex(args[0], "/")
			return emit(cmd.OutOrStdout(), delJSON, map[string]any{"scope": args[0][:i], "name": args[0][i+1:], "deleted": true}, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "deleted secret %s\n", args[0])
				return err
			})
		},
	}
	addJSONFlag(del, &delJSON, `print {"scope", "name", "deleted": true}`)
	destructive(del, func(_ *cobra.Command, args []string) string {
		return "delete secret " + args[0] + " and its value"
	})
	for _, sub := range []*cobra.Command{put, rotate, list} {
		addJSONFlag(sub, new(bool), jsonAsIs)
	}
	c.AddCommand(put, list, rotate, del)
	return c
}

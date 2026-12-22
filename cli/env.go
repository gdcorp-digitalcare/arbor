package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// newEnvCmd is `arbor env`: the nodes a project knows by name
// (docs/2026-10-10-design-application.md §6) and the tokens for them, kept under the
// home directory, never in the project.
func newEnvCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "env",
		Short: "The project's environments: set one, list them, log in to one, print its token",
		Long: `An environment is a node the project knows by name: {name, host} in
arbor.yaml plus a token under ~/.arbor/envs/<project>/<env>/token (mode 0600),
never in the project. local is always there: the project's dev node (arbor dev
watch) at http://127.0.0.1:<port>, which trusts this machine and needs no
token. Every command that talks to a node takes --env (default local).`,
	}
	c.AddCommand(newEnvSetCmd(), newEnvListCmd(), newEnvLoginCmd(cfg), newEnvTokenCmd(cfg))
	return c
}

func newEnvSetCmd() *cobra.Command {
	var name, host string
	var asJSON bool
	c := &cobra.Command{
		Use:   "set --name <env> --host <url>",
		Short: "Add an environment to arbor.yaml (or change its host)",
		Long: `Adds {name, host} to arbor.yaml's environments, or changes the host of the
one already named. A host without a scheme is https. local is the dev node's
and is never listed. Then log in to it: arbor env login --env <name>.
--json prints the result as one object.

  arbor env set --name test --host arbor-test.example.com`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			if name == localEnv || !validEnvName(name) {
				return domain.Invalid("not an environment name", domain.FieldDetail("name", "format",
					fmt.Sprintf("%q: a lowercase name (test, prod, local-prod); local is the dev node's", name)))
			}
			host = normalizeHost(host)
			if host == "" {
				return domain.Invalid("--host is required", domain.FieldDetail("host", "required", "the node's base URL"))
			}
			changed := false
			_, after, err := editProjectFile(p.Dir, func(top *yaml.Node) error {
				envs := mapValue(top, "environments")
				if envs == nil || envs.Kind != yaml.SequenceNode {
					envs = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
					setMapValue(top, "environments", envs)
				}
				envs.Style = 0
				for _, e := range envs.Content {
					if n := mapValue(e, "name"); n != nil && n.Value == name {
						h, err := valueNode(host)
						if err != nil {
							return err
						}
						setMapValue(e, "host", h)
						changed = true
						return nil
					}
				}
				e, err := valueNode(projectEnv{Name: name, Host: host})
				if err != nil {
					return err
				}
				envs.Content = append(envs.Content, e)
				return nil
			})
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(p.Dir, usecase.ProjectFile), after, 0o644); err != nil {
				return domain.Internal("write "+usecase.ProjectFile, err)
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"name": name, "host": host, "changed": changed})
			}
			verb := "added"
			if changed {
				verb = "changed"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%s). Log in: arbor env login --env %s --code <invite> (or --token-stdin)\n", name, host, verb, name)
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "the environment's name (required)")
	c.Flags().StringVar(&host, "host", "", "the node's base URL; https when no scheme is given (required)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	_ = c.MarkFlagRequired("name")
	_ = c.MarkFlagRequired("host")
	return c
}

// envRow is one environment as env list prints it.
type envRow struct {
	Name  string `json:"name"`
	Host  string `json:"host"`
	Token bool   `json:"token"` // a token is stored for it
}

func newEnvListCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--json]",
		Short: "List the project's environments: local first, then arbor.yaml's, with whether a token is stored",
		Long: `Lists the project's environments, local first, then arbor.yaml's, a line
each with its host and whether a token is stored. --json prints
[{name, host, token}].

  arbor env list
  arbor env list --json | jq -r '.[] | select(.token | not) | .name'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			var rows []envRow
			for _, name := range p.envNames() {
				host, err := p.envHost(name)
				if err != nil {
					return err
				}
				tok, err := readToken(p.Name, name)
				if err != nil {
					return err
				}
				rows = append(rows, envRow{Name: name, Host: host, Token: tok != ""})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), rows)
			}
			for _, r := range rows {
				login := ""
				switch {
				case r.Token:
					login = "  (token stored)"
				case r.Name != localEnv:
					login = "  (no token: arbor env login --env " + r.Name + ")"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%-12s %s%s\n", r.Name, r.Host, login)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the environments as JSON")
	return c
}

// meRow is GET /v1/me.
type meRow struct {
	Subject  string   `json:"subject"`
	Audience string   `json:"audience"`
	Scopes   []string `json:"scopes"`
	// Partition is the token's partition claim, "" for none.
	Partition string `json:"partition,omitempty"`
	// Name is the caller's display name, "" for none.
	Name string `json:"name,omitempty"`
	// Issuer is an outside identity's issuer URL, "" for the node's own
	// callers.
	Issuer   string `json:"issuer,omitempty"`
	Identity *struct {
		Name string `json:"name"`
	} `json:"identity,omitempty"`
}

func newEnvLoginCmd(cfg *cliConfig) *cobra.Command {
	var code, displayName string
	var tokenStdin, asJSON bool
	c := &cobra.Command{
		Use:   "login --env <env> (--code <invite> | --token-stdin)",
		Short: "Store a token for an environment: redeem an invite code, or read a token from stdin",
		Long: `Redeems an invite code (POST /v1/auth/redeem: the node's operator invites you,
arbor admin identity or the console's People page) or reads a token on
stdin (--token-stdin, for CI: echo "$TOKEN" | arbor env login --env test
--token-stdin), checks it with the node (GET /v1/me) and stores it under
~/.arbor/envs/<project>/<env>/token, mode 0600. A token the node refuses is
not stored. Prints who the token is (for an outside issuer's token, "signed
in at <issuer> as <name> (<subject>)"); --json prints it as one object.

  arbor env login --env play --code inv-7f3a
  echo "$TOKEN" | arbor env login --env test --token-stdin --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			if (code == "") == !tokenStdin {
				return domain.Invalid("one way to log in", domain.FieldDetail("code", "one_of", "give exactly one of --code and --token-stdin"))
			}
			cl, _, err := cfg.nodeClient(cmd, p, cfg.Env)
			if err != nil {
				return err
			}
			var token string
			if code != "" {
				body := map[string]string{"code": code}
				if displayName != "" {
					body["name"] = displayName
				}
				var out struct {
					Token string `json:"token"`
				}
				if err := cl.do(cmd.Context(), "POST", "/v1/auth/redeem", body, &out); err != nil {
					return err
				}
				token = out.Token
			} else {
				line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
				if err != nil && line == "" {
					return domain.Invalid("no token on stdin", domain.FieldDetail("token-stdin", "required", "pipe the token in"))
				}
				token = strings.TrimSpace(line)
			}
			if token == "" {
				return domain.Invalid("empty token", domain.FieldDetail("token", "required", "the node answered no token"))
			}
			cl.token = token
			var me meRow
			if err := cl.do(cmd.Context(), "GET", "/v1/me", nil, &me); err != nil {
				return err
			}
			path, err := writeToken(p.Name, cfg.Env, token)
			if err != nil {
				return err
			}
			if asJSON {
				row := map[string]any{"env": cfg.Env, "subject": me.Subject, "audience": me.Audience, "scopes": me.Scopes, "token_file": path}
				if me.Partition != "" {
					row["partition"] = me.Partition
				}
				if me.Issuer != "" {
					row["issuer"] = me.Issuer
					if me.Name != "" {
						row["name"] = me.Name
					}
				}
				return writeJSON(cmd.OutOrStdout(), row)
			}
			who := me.Subject
			if me.Identity != nil && me.Identity.Name != "" {
				who = me.Identity.Name + " (" + me.Subject + ")"
			}
			bound := ""
			if me.Partition != "" {
				bound = ", bound to partition " + me.Partition
			}
			if me.Issuer != "" {
				// an outside identity: where it signed in, and who it is
				who = me.Subject
				if me.Name != "" {
					who = me.Name + " (" + me.Subject + ")"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: signed in at %s as %s, audience %s%s; token stored in %s\n", cfg.Env, me.Issuer, who, me.Audience, bound, path)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: logged in as %s, audience %s%s; token stored in %s\n", cfg.Env, who, me.Audience, bound, path)
			return nil
		},
	}
	c.Flags().StringVar(&code, "code", "", "an invite code to redeem")
	c.Flags().StringVar(&displayName, "display-name", "", "your name, when the invite leaves it to you")
	c.Flags().BoolVar(&tokenStdin, "token-stdin", false, "read a token from stdin instead")
	c.Flags().BoolVar(&asJSON, "json", false, "print who the token is as JSON")
	return c
}

func newEnvTokenCmd(cfg *cliConfig) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "token --env <env> [--json]",
		Short: "Print an environment's stored token (export ARBOR_NPM_TOKEN=$(arbor env token --env test))",
		Long: `Prints the token arbor env login stored for the environment, and nothing
else, so a shell can export it: npm's .npmrc.<env> (arbor npm setup) reads
it from ARBOR_NPM_TOKEN. No token stored is not_found.token. --json prints
{"env", "token"}.

  export ARBOR_NPM_TOKEN=$(arbor env token --env test)
  arbor env token --env test --json | jq -r .token`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			if _, err := p.envHost(cfg.Env); err != nil {
				return err
			}
			tok, err := readToken(p.Name, cfg.Env)
			if err != nil {
				return err
			}
			if tok == "" {
				e := domain.NotFound("token", cfg.Env)
				e.Reason = "no token stored for " + cfg.Env + ": arbor env login --env " + cfg.Env
				return e
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"env": cfg.Env, "token": tok})
			}
			fmt.Fprintln(cmd.OutOrStdout(), tok)
			return nil
		},
	}
	addJSONFlag(c, &asJSON, `print {"env", "token"} instead of the token alone`)
	return c
}

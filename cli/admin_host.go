package cli

import (
	"fmt"
	"net/url"

	"github.com/spf13/cobra"
)

// hostBootstrapOut is the body of GET /v1/admin/hosts/bootstrap: the runtime, its ARN, the epoch of its bootstrap
// secret and the SHA-256 of the secret. The secret itself is never sent.
type hostBootstrapOut struct {
	Runtime string `json:"runtime"`
	ARN     string `json:"arn"`
	Epoch   int    `json:"epoch"`
	SHA256  string `json:"sha256"`
}

// newAdminHostCmd is `arbor admin host`: the workspace hosts' operator acts (docs/agentcore-workspaces.md).
func newAdminHostCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{Use: "host", Short: "The operator's acts on workspace hosts (the machines a workspace runs on): the bootstrap hash of an AgentCore runtime"}
	b := &cobra.Command{Use: "bootstrap", Short: "The secret an AgentCore runtime's sessions start from"}
	b.AddCommand(newAdminHostBootstrapGetCmd(cfg))
	c.AddCommand(b)
	return c
}

func newAdminHostBootstrapGetCmd(cfg *cliConfig) *cobra.Command {
	var runtime string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get --runtime <name> [--json]",
		Short: "Print the SHA-256 of an AgentCore runtime's bootstrap secret, to put in the runtime's environment",
		Long: `Prints the hash the runtime's environment holds as WORKSPACE_TOKEN_HASH
(GET /v1/admin/hosts/bootstrap, admin:read). The node derives the bootstrap
secret from its host key, the runtime's ARN and the runtime's epoch
(--coding-agentcore-runtime ...,epoch=N), and sends it only to a daemon that has
not yet taken its host's own token. This command prints the hash alone, never the
secret, and reads the key through the node: it needs the node, not a file.

To rotate: raise the runtime's epoch on every node, run this again, update the
runtime's environment with the new hash. Sessions started before keep their pin.

  arbor admin host bootstrap get --runtime large
  arbor admin host bootstrap get --runtime large --json | jq -r .sha256`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out hostBootstrapOut
			q := url.Values{"runtime": {runtime}}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", "/v1/admin/hosts/bootstrap?"+q.Encode(), nil, &out); err != nil {
				return err
			}
			if asJSON {
				return printJSON(out)
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\n", out.SHA256)
			return err
		},
	}
	c.Flags().StringVar(&runtime, "runtime", "", "the runtime's short name, as --coding-agentcore-runtime names it (required)")
	_ = c.MarkFlagRequired("runtime")
	addJSONFlag(c, &asJSON, `print {"runtime", "arn", "epoch", "sha256"}`)
	return c
}

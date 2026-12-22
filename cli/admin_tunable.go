package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// tunableOut is one tunable as GET /v1/admin/config answers it, the
// fields the human form prints.
type tunableOut struct {
	Key     string            `json:"key"`
	Default string            `json:"default"`
	Live    bool              `json:"live"`
	Value   string            `json:"value"`
	Set     bool              `json:"set"`
	By      string            `json:"by"`
	Nodes   map[string]string `json:"nodes"`
}

// line is the tunable as one line: its key, the fleet's value and who set
// it (unset: the default, which a node's boot configuration may replace),
// and the nodes that run something else.
func (k tunableOut) line() string {
	value, from := k.Default, "default"
	if k.Set {
		value, from = k.Value, "set"
		if k.By != "" {
			from += " by " + k.By
		}
	}
	s := fmt.Sprintf("%s  %s  (%s)", k.Key, orDash(value), from)
	if !k.Live {
		s += "  a node reads it at boot"
	}
	var other []string
	for id, v := range k.Nodes {
		if v != value {
			other = append(other, id+"="+v)
		}
	}
	if len(other) > 0 {
		sort.Strings(other)
		s += "  nodes: " + strings.Join(other, ", ")
	}
	return s
}

// newTunableCmd is `arbor admin tunable list|set|unset`: the fleet's
// tunables (the registered knobs every node reads: GET /v1/admin/config,
// PUT and DELETE /v1/admin/config/{key}). A set value is the fleet's; an
// unset key goes back to each node's boot configuration (--tunables, else
// the default).
func newTunableCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "tunable",
		Short: "Read, set or unset the fleet's tunables (the knobs every node reads)",
	}
	path := func(key string) string { return "/v1/admin/config/" + url.PathEscape(key) }
	var listJSON bool
	list := &cobra.Command{
		Use:   "list [--json]",
		Short: "Every tunable: its value, whether the fleet set it, and the nodes that run another",
		Long: `Lists the fleet's tunables (GET /v1/admin/config): a line per key with its
value, whether it is set for the fleet (and by whom) or the default, and the
nodes that run something else (a boot flag, a key waiting for a restart).
--json prints the
route's body: {writable, keys: [{key, type, default, description, live, enum,
value, set, updated_at, by, nodes, drift}]}.

  arbor admin tunable list
  arbor admin tunable list --json | jq '.keys[] | select(.set) | {key, value, by}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", "/v1/admin/config", nil, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), listJSON, raw, func(w io.Writer) error {
				var out struct {
					Writable bool         `json:"writable"`
					Keys     []tunableOut `json:"keys"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				for _, k := range out.Keys {
					fmt.Fprintln(w, k.line())
				}
				if !out.Writable {
					fmt.Fprintln(w, "this node's tunables are read only: set and unset are refused")
				}
				return nil
			})
		},
	}
	addJSONFlag(list, &listJSON, "print the route's body as JSON")

	// write is set's and unset's answer: the key's row as it now stands.
	write := func(cmd *cobra.Command, asJSON bool, method, key string, body any) error {
		var raw json.RawMessage
		if err := cfg.operatorClient(cmd).do(cmd.Context(), method, path(key), body, &raw); err != nil {
			return err
		}
		return emit(cmd.OutOrStdout(), asJSON, raw, func(w io.Writer) error {
			var k tunableOut
			if err := json.Unmarshal(raw, &k); err != nil {
				return err
			}
			_, err := fmt.Fprintln(w, k.line())
			return err
		})
	}
	var setJSON bool
	set := &cobra.Command{
		Use:   "set <key> <value> [--json]",
		Short: "Set a tunable for the fleet",
		Long: `Sets one tunable for the fleet (PUT /v1/admin/config/{key} with {"value"}):
every node takes a live key within its refresh, the others at its next boot.
The value is written as the key's type reads it (a duration "3m", a number,
true or false, one of its enum). Prints the key as it now stands; --json
prints the route's body, the key's row.

  arbor admin tunable set runtime.stall_timeout 3m
  arbor admin tunable set runtime.stall_timeout 3m --json | jq '{key, value, nodes}'`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return write(cmd, setJSON, "PUT", args[0], map[string]any{"value": args[1]})
		},
	}
	addJSONFlag(set, &setJSON, "print the route's body as JSON")
	var unsetJSON bool
	unset := &cobra.Command{
		Use:   "unset <key> [--json]",
		Short: "Hand a tunable back to each node's boot configuration",
		Long: `Unsets one tunable (DELETE /v1/admin/config/{key}): each node goes back to
its boot configuration's value (--tunables, else the default). Prints the key
as it now stands; --json prints the route's body, the key's row.

  arbor admin tunable unset runtime.stall_timeout`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return write(cmd, unsetJSON, "DELETE", args[0], nil)
		},
	}
	addJSONFlag(unset, &unsetJSON, "print the route's body as JSON")
	c.AddCommand(list, set, unset)
	return c
}

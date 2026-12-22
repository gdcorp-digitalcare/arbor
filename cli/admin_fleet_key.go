package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tokens"
)

// `arbor admin fleet-key` (docs/2026-11-11-design-identity.md §9.3): the fleet's keys
// at the outside issuer, enrolled and rotated on the machine against the
// fleet's store, as `arbor admin bootstrap` is run from the box: no route,
// so the keys never travel over HTTP. Each leaf opens the store inside its
// RunE (after rm's confirmation), with the node's root key
// (--master-key-ref), and prints the public half alone: never the private
// key, its PKCS #8 or a JWK's d.

// fleetKeyOut is a key as the commands print it: its kid, its state
// (active or pending) and its public JWK.
type fleetKeyOut struct {
	Kid   string          `json:"kid"`
	State string          `json:"state"`
	JWK   json.RawMessage `json:"jwk"`
}

func fleetKeyOutOf(k tokens.Key) (fleetKeyOut, error) {
	jwk, err := json.Marshal(k.PublicJWK())
	if err != nil {
		return fleetKeyOut{}, domain.Internal("a fleet key's public half could not be encoded", nil)
	}
	return fleetKeyOut{Kid: k.Kid, State: k.State(), JWK: jwk}, nil
}

// fleetKeyRefusal says the keys' refusal on a store in clear in the
// command's words; any other error is returned as it is.
func fleetKeyRefusal(err error) error {
	if !domain.HasCode(err, domain.CodeTokenSource) {
		return err
	}
	return domain.New(domain.CodeTokenSource, "the fleet's keys are never kept in clear, and this store's secrets are (no root key): pass the root key the fleet's nodes seal secrets with, --master-key-ref (env ARBOR_MASTER_KEY_REF)").
		WithDetails(domain.FieldDetail("master_key_ref", "required", "the nodes' --master-key-ref, so the fleet's key is sealed")).WithRetryable(false)
}

// fleetKeyFlags are the flags every leaf takes beside the root's store
// flags: the root key the store's secrets are sealed under.
type fleetKeyFlags struct {
	masterKeyRef string
	json         bool
}

func (f *fleetKeyFlags) add(c *cobra.Command, jsonUsage string) {
	c.Flags().StringVar(&f.masterKeyRef, "master-key-ref", envOr("ARBOR_MASTER_KEY_REF", ""), "the fleet's root key, as its nodes' --master-key-ref: a reference (secret:<ref>, ${NAME}) to 32 bytes of base64 (env ARBOR_MASTER_KEY_REF; empty: secret:env/root); a store whose secrets are in clear is refused")
	addJSONFlag(c, &f.json, jsonUsage)
}

// withFleetKeys opens the fleet's keys as `arbor admin bootstrap` opens the
// store (SQLite under --data-dir by default, or --store), runs do over
// them and closes the store.
func withFleetKeys(ctx context.Context, cfg *cliConfig, f *fleetKeyFlags, do func(tokens.Keys) error) error {
	c := cfg.Config
	if c.Store == "" && !c.InMemory {
		c.Store = "sqlite"
	}
	c.MasterKeyRef = f.masterKeyRef
	keys, closer, err := arbor.OpenFleetKeys(ctx, c)
	if err != nil {
		return err
	}
	defer func() { _ = closer() }()
	return fleetKeyRefusal(do(keys))
}

func newFleetKeyCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "fleet-key",
		Short: "Enrol and rotate the fleet's key at the outside issuer, on the machine against the fleet's store (no route)",
		Long: `The fleet's keys at the outside issuer (docs/2026-11-11-design-identity.md §9.2, §9.3):
the ECDSA P-256 keys the fleet's nodes sign their client assertions with, as
the principal --identity-client names. One is active (the one the nodes sign
with); every other is pending. The commands open the fleet's store directly,
as arbor admin bootstrap does (SQLite under --data-dir by default, or
--store), with the nodes' root key (--master-key-ref), and print only the
public half.

Rotation adds before it removes: add (pending), register its public JWK at
the issuer for the principal, set <kid> --active, wait 15 minutes for the
old key's tokens to expire, rm the old key here and at the issuer.

  arbor admin fleet-key list --master-key-ref secret:env/root`,
	}

	var lf fleetKeyFlags
	list := &cobra.Command{
		Use:   "list [--json]",
		Short: "Every fleet key: its kid, its state (active or pending) and its public JWK",
		Long: `Lists the fleet's keys: a line per key, its kid and its state (active, the
one the fleet signs with, or pending). --json prints {"keys": [{"kid",
"state", "jwk"}]}, the JWK the public half the operator registers at the
issuer. An empty store is an empty list.

  arbor admin fleet-key list
  arbor admin fleet-key list --json | jq '.keys[] | select(.state == "active") | .jwk'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withFleetKeys(cmd.Context(), cfg, &lf, func(keys tokens.Keys) error {
				held, err := keys.List(cmd.Context())
				if err != nil {
					return err
				}
				out := make([]fleetKeyOut, 0, len(held))
				for _, k := range held {
					o, err := fleetKeyOutOf(k)
					if err != nil {
						return err
					}
					out = append(out, o)
				}
				return emit(cmd.OutOrStdout(), lf.json, map[string]any{"keys": out}, func(w io.Writer) error {
					if len(out) == 0 {
						_, err := fmt.Fprintln(w, "no fleet key: the first node with --identity-client makes one at boot, or arbor admin fleet-key add")
						return err
					}
					for _, o := range out {
						if _, err := fmt.Fprintf(w, "%s  %s\n", o.Kid, o.State); err != nil {
							return err
						}
					}
					return nil
				})
			})
		},
	}
	lf.add(list, `print {"keys": [{"kid", "state", "jwk"}]}`)

	var af fleetKeyFlags
	add := &cobra.Command{
		Use:   "add [--json]",
		Short: "Make a new fleet key, pending: register its public half at the issuer before making it active",
		Long: `Makes a new fleet key, pending: nothing signs with it until it is made
active. Its public JWK (shown by list --json, or add --json) is what the
operator registers at the issuer as a key of the fleet's principal; then
arbor admin fleet-key set <kid> --active. --json prints {"kid", "state",
"jwk"}.

  arbor admin fleet-key add
  arbor admin fleet-key add --json | jq .jwk`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withFleetKeys(cmd.Context(), cfg, &af, func(keys tokens.Keys) error {
				k, err := tokens.AddKey(cmd.Context(), keys)
				if err != nil {
					return err
				}
				o, err := fleetKeyOutOf(k)
				if err != nil {
					return err
				}
				return emit(cmd.OutOrStdout(), af.json, o, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "%s  %s\nregister its public key (arbor admin fleet-key list --json, or add --json) at the issuer for the fleet's principal, then: arbor admin fleet-key set %s --active\n", o.Kid, o.State, o.Kid)
					return err
				})
			})
		},
	}
	af.add(add, `print {"kid", "state", "jwk"}`)

	var sf fleetKeyFlags
	var active bool
	set := &cobra.Command{
		Use:   "set <kid> --active [--json]",
		Short: "Make a key the one the fleet signs with; the key that was active becomes pending",
		Long: `Makes the key <kid> the one the fleet signs with (--active): the key that
was active becomes pending. Each node reads the active key at each
assertion, so no restart; a node's reflection shows the new kid
(issuer.client_kid) at its next assertion. Register the key's public half
at the issuer first. An unknown kid is not_found.fleet_key; a change of the
active key by another writer meanwhile is conflict.fleet_key_active.
--json prints the key: {"kid", "state", "jwk"}.

  arbor admin fleet-key set Xq1… --active
  arbor admin fleet-key set Xq1… --active --json | jq .state`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !active {
				return domain.Invalid("nothing to set: --active makes the key the one the fleet signs with",
					domain.FieldDetail("active", "required", "the one field a fleet key has to set"))
			}
			return withFleetKeys(cmd.Context(), cfg, &sf, func(keys tokens.Keys) error {
				k, err := tokens.ActivateKey(cmd.Context(), keys, args[0])
				if err != nil {
					return err
				}
				o, err := fleetKeyOutOf(k)
				if err != nil {
					return err
				}
				return emit(cmd.OutOrStdout(), sf.json, o, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "%s  %s (the key that was active is pending)\n", o.Kid, o.State)
					return err
				})
			})
		},
	}
	set.Flags().BoolVar(&active, "active", false, "make the key the one the fleet signs with (the key that was active becomes pending)")
	sf.add(set, `print the key: {"kid", "state", "jwk"}`)

	var rf fleetKeyFlags
	rm := &cobra.Command{
		Use:   "rm <kid> --yes [--json]",
		Short: "Erase a fleet key; the active key is refused",
		Long: `Erases the key <kid> from the fleet's store: after a rotation, once the old
key's tokens have expired (15 minutes), or at once for a compromised key;
remove it at the issuer too. The active key is refused
(conflict.fleet_key_active): make another active first. A pending key left
by a node whose first activation failed is removed the same way. --json
prints {"kid", "removed": true}.

  arbor admin fleet-key rm Xq1… --yes
  arbor admin fleet-key rm Xq1… --yes --json | jq .removed`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withFleetKeys(cmd.Context(), cfg, &rf, func(keys tokens.Keys) error {
				if err := tokens.RemoveKey(cmd.Context(), keys, args[0]); err != nil {
					return err
				}
				return emit(cmd.OutOrStdout(), rf.json, map[string]any{"kid": args[0], "removed": true}, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "removed fleet key %s: remove it at the issuer too\n", args[0])
					return err
				})
			})
		},
	}
	rf.add(rm, `print {"kid", "removed": true}`)
	destructive(rm, func(_ *cobra.Command, args []string) string {
		return "erase fleet key " + args[0]
	})

	c.AddCommand(list, add, set, rm)
	return c
}

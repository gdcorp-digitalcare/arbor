package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// inviteOut is an invite as the identity routes answer it.
type inviteOut struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
	Audience  string    `json:"audience"`
	Name      string    `json:"name"`
}

// printInvite is an invite's human form: who it is for, the URL to hand
// over and the code `arbor env login --code` takes.
func printInvite(w io.Writer, raw json.RawMessage) error {
	var out struct {
		Invite inviteOut `json:"invite"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	inv := out.Invite
	who := inv.Audience
	if inv.Name != "" {
		who = inv.Name + " (" + inv.Audience + ")"
	}
	_, err := fmt.Fprintf(w, "invite for %s, one time, expires %s\n  url:  %s\n  code: %s\n",
		who, inv.ExpiresAt.UTC().Format(time.RFC3339), inv.URL, inv.Code)
	return err
}

// newIdentityCmd is `arbor admin identity list|invite|revoke|reissue`:
// the managed identities of a node whose --auth chain runs the users
// authenticator (docs/model.md §4: an invite redeemed for a revocable
// token). A node without it answers unavailable.users.
func newIdentityCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "identity",
		Short: "List, invite, revoke and reissue the node's managed identities (who may sign in)",
	}
	const base = "/v1/admin/identities"
	var listJSON bool
	list := &cobra.Command{
		Use:   "list [--json]",
		Short: "Every managed identity: its subject, name, audience and whether it is pending, active or revoked",
		Long: `Lists the node's managed identities (GET /v1/admin/identities): a line per
identity with its subject, audience, state (pending: an invite is open;
active; revoked) and name. --json prints the route's body:
{identities: [{subject, name, audience, attributes, created_by, created_at,
invited_at, redeemed_at, revoked_at, invite_expires_at}]}.

  arbor admin identity list
  arbor admin identity list --json | jq '.identities[] | select(.revoked_at == null) | {subject, name, audience}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "GET", base, nil, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), listJSON, raw, func(w io.Writer) error {
				var out struct {
					Identities []struct {
						Subject   string     `json:"subject"`
						Name      string     `json:"name"`
						Audience  string     `json:"audience"`
						RevokedAt *time.Time `json:"revoked_at"`
						// an open invite: absent once redeemed or revoked
						InviteExpiresAt *time.Time `json:"invite_expires_at"`
					} `json:"identities"`
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return err
				}
				if len(out.Identities) == 0 {
					fmt.Fprintln(w, "no managed identities")
				}
				for _, m := range out.Identities {
					state := "active"
					switch {
					case m.InviteExpiresAt != nil:
						state = "pending"
					case m.RevokedAt != nil:
						state = "revoked"
					}
					fmt.Fprintf(w, "%s  %s  %s  %s\n", m.Subject, m.Audience, state, orDash(m.Name))
				}
				return nil
			})
		},
	}
	addJSONFlag(list, &listJSON, "print the route's body as JSON")

	var name, audience, ttl string
	var attrs []string
	var inviteJSON bool
	invite := &cobra.Command{
		Use:   "invite --audience <audience> [--name <name>] [--attr name=value]... [--ttl <duration>] [--json]",
		Short: "Mint a one-time invite for a new identity",
		Long: `Mints an invite for a new identity (POST /v1/admin/identities/invites): a
one-time code, redeemed for the identity's token at the URL printed or by
arbor env login --code. --audience is who the identity is (employee,
customer, …: the node's --audience-scopes says what each may do; an inviter
hands out only scopes it holds); --attr sets an attribute a role may admit
by; --ttl is how long the code lasts ("10m", "24h", "7d"; default 24h).
Prints the invite; --json prints the route's body: {invite: {code, url,
expires_at, audience, name, attributes}}.

  arbor admin identity invite --audience employee --name Dana
  arbor admin identity invite --audience customer --attr groups=players --ttl 7d --json | jq -r .invite.url`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{"audience": audience}
			if name != "" {
				body["name"] = name
			}
			if ttl != "" {
				body["ttl"] = ttl
			}
			if len(attrs) > 0 {
				m := map[string]string{}
				for _, kv := range attrs {
					k, v, ok := strings.Cut(kv, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" {
						return domain.Invalid("malformed --attr", domain.FieldDetail("attr", "format", kv+" (want name=value)"))
					}
					m[k] = v
				}
				body["attributes"] = m
			}
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", base+"/invites", body, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), inviteJSON, raw, func(w io.Writer) error { return printInvite(w, raw) })
		},
	}
	invite.Flags().StringVar(&audience, "audience", "", "who the identity is: an audience of the deployment (employee, customer, …) (required)")
	invite.Flags().StringVar(&name, "name", "", "the identity's name (empty: whoever redeems the invite gives theirs)")
	invite.Flags().StringArrayVar(&attrs, "attr", nil, "an attribute of the identity, name=value (repeatable)")
	invite.Flags().StringVar(&ttl, "ttl", "", `how long the invite lasts: "10m", "24h", "7d" (default 24h)`)
	_ = invite.MarkFlagRequired("audience")
	addJSONFlag(invite, &inviteJSON, "print the route's body as JSON")

	var revokeJSON bool
	revoke := &cobra.Command{
		Use:   "revoke <subject> --yes [--json]",
		Short: "Revoke an identity: its tokens stop working and its open invites are dropped",
		Long: `Revokes an identity (POST /v1/admin/identities/{subject}/revoke): its
tokens are refused from the next request and its open invites are dropped.
The row stays, revoked; reissue invites the same subject again. Prints a
line; --json prints the route's body: {identity: {subject, …, revoked_at}}.

  arbor admin identity revoke u_7f3a --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", base+"/"+url.PathEscape(args[0])+"/revoke", nil, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), revokeJSON, raw, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "revoked %s\n", args[0])
				return err
			})
		},
	}
	addJSONFlag(revoke, &revokeJSON, "print the route's body as JSON")
	destructive(revoke, func(_ *cobra.Command, args []string) string {
		return "revoke identity " + args[0] + " (its tokens stop working and its open invites are dropped)"
	})

	var reissueTTL string
	var reissueJSON bool
	reissue := &cobra.Command{
		Use:   "reissue <subject> --yes [--ttl <duration>] [--json]",
		Short: "Revoke an identity's tokens and mint a fresh invite for the same subject",
		Long: `Reissues an identity (POST /v1/admin/identities/{subject}/reissue): its
tokens are revoked and a fresh one-time invite is minted for the same
subject, so what the subject was granted stays its own (a lost token, a
lapsed invite). --ttl as invite's. Prints the invite; --json prints the
route's body: {invite: {code, url, expires_at, audience, name, attributes}}.

  arbor admin identity reissue u_7f3a --yes
  arbor admin identity reissue u_7f3a --yes --ttl 10m --json | jq -r .invite.code`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if reissueTTL != "" {
				body["ttl"] = reissueTTL
			}
			var raw json.RawMessage
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", base+"/"+url.PathEscape(args[0])+"/reissue", body, &raw); err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), reissueJSON, raw, func(w io.Writer) error { return printInvite(w, raw) })
		},
	}
	reissue.Flags().StringVar(&reissueTTL, "ttl", "", `how long the invite lasts: "10m", "24h", "7d" (default 24h)`)
	addJSONFlag(reissue, &reissueJSON, "print the route's body as JSON")
	destructive(reissue, func(_ *cobra.Command, args []string) string {
		return "revoke every token of identity " + args[0] + " and mint a fresh invite for it"
	})
	c.AddCommand(list, invite, revoke, reissue)
	return c
}

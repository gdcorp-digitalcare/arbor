package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// newIngressCmd is `arbor ingress set|list|get|log|rm`: an app's
// ingresses (docs/2026-10-23-design-ingress.md §3.2), the named addresses its
// sessions are opened through, each with its kind, its outbound target and
// the split a session at each exposed root is drawn from, and an ingress's
// log. They are written through the draft: `set` publishes a one-change
// draft that puts one, `rm` one that removes it. Inside a project the app
// is the project's on --env; --app names another.
func newIngressCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "ingress",
		Short: "An app's ingresses (latest, prod, …): set one's target, kind and outbound target; read them, the effective split per exposed root and their log; rm removes one",
		Long: `An ingress is a named address an app's sessions are opened through: its
target (a revision, a label, or a split across them), its kind (the
protocol) and its outbound target. arbor ingress set <name> moves or creates
one, arbor ingress list|get|log read them, arbor ingress rm removes one.
Only new sessions follow an ingress. Inside a project the app is the
project's on --env; outside one name it with --app (and --server, --token).`,
	}
	print := func(cmd *cobra.Command, app string, path func(string) string) error {
		t, err := catalogClient(cfg, cmd, app)
		if err != nil {
			return err
		}
		var out map[string]any
		if err := t.cl.do(cmd.Context(), "GET", path("/v1/admin/apps/"+url.PathEscape(t.app)+"/ingress"), nil, &out); err != nil {
			return err
		}
		return printJSON(out)
	}
	var app string
	list := &cobra.Command{
		Use:   "list [--app <app>] [--json]",
		Short: "Every ingress of the app, latest first",
		Long: `Lists the app's ingresses (GET /v1/admin/apps/{app}/ingress), latest first:
each one's target, its kind (http or a2a), its outbound target, whether it is public,
and the effective split per exposed root. Prints the route's body as JSON,
with or without --json: {ingresses: [{app, name, target, kind, outbound,
public, …}]}.

  arbor ingress list --env prod
  arbor ingress list --app care --json | jq '.ingresses[] | {name, target}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return print(cmd, app, func(base string) string { return base })
		},
	}
	get := &cobra.Command{
		Use:   "get <ingress> [--app <app>] [--json]",
		Short: "One ingress, with the effective split per exposed root",
		Long: `Shows one ingress (GET /v1/admin/apps/{app}/ingress/{name}) with the
effective split per exposed root. Prints the route's body as JSON, with or
without --json.

  arbor ingress get prod --env prod
  arbor ingress get prod --app care --json | jq .target`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return print(cmd, app, func(base string) string { return base + "/" + url.PathEscape(args[0]) })
		},
	}
	log := &cobra.Command{
		Use:   "log <ingress> [--app <app>] [--json]",
		Short: "Who moved an ingress where, and when (oldest first)",
		Long: `Shows an ingress's log (GET /v1/admin/apps/{app}/ingress/{name}/log),
oldest first: what it was before each publish and after it (null: absent),
who moved it and when. Prints the route's body as JSON, with or without
--json: {app, name, moves: [{seq, before, after, by, at}]}.

  arbor ingress log prod --env prod
  arbor ingress log prod --app care --json | jq '.moves[] | {seq, by, at, to: .after.target}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return print(cmd, app, func(base string) string { return base + "/" + url.PathEscape(args[0]) + "/log" })
		},
	}
	for _, sub := range []*cobra.Command{list, get, log} {
		addJSONFlag(sub, new(bool), jsonAsIs)
	}
	var note string
	var rmJSON bool
	rm := &cobra.Command{
		Use:   "rm <ingress> --yes [--note <text>] [--app <app>] [--json]",
		Short: "Remove an ingress: no session opens through it again (latest is never removed)",
		Long: `Removes an ingress as a one-change draft it publishes (PUT
/v1/admin/apps/{app}/draft with the ingress null, then …/draft/publish), the
way arbor ingress set writes one. No new session opens through the
name again; the sessions it opened run on, and its log keeps the removal.
Refused while the app has a draft pending (conflict.draft_pending: publish
or discard it first), for a name the app has no ingress of
(not_found.ingress) and for latest, which follows the label latest. A line
says what was removed; --json prints {"app", "ingress", "removed": true}.

  arbor ingress rm canary --env prod --yes
  arbor ingress rm canary --app care --yes --note "the ramp is over" --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			if err := removeIngress(cmd.Context(), t.cl, t.app, args[0], note); err != nil {
				return err
			}
			body := map[string]any{"app": t.app, "ingress": args[0], "removed": true}
			return emit(cmd.OutOrStdout(), rmJSON, body, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%sremoved ingress %s of %s\n", t.prefix(), args[0], t.app)
				return err
			})
		},
	}
	rm.Flags().StringVar(&note, "note", "", "the publish's note, kept in the ingress's log")
	addJSONFlag(rm, &rmJSON, `print {"app", "ingress", "removed": true}`)
	destructive(rm, func(_ *cobra.Command, args []string) string {
		return "remove ingress " + args[0] + " (no session opens through it again)"
	})
	for _, sub := range []*cobra.Command{list, get, log, rm} {
		addAppFlag(sub, &app)
	}
	c.AddCommand(newIngressSetCmd(cfg), list, get, log, rm)
	return c
}

// newIngressSetCmd is `arbor ingress set <name>`: an ingress moved, or
// created when the app has none of the name, as a one-change draft it
// publishes (docs/2026-10-23-design-ingress.md §6).
func newIngressSetCmd(cfg *cliConfig) *cobra.Command {
	var app, label, split, note, kind, outbound string
	var revision int
	var public, private, asJSON bool
	c := &cobra.Command{
		Use:   "set <name> (--revision <n> | --label <l> | --split r13=10,stable=90) [--kind http|a2a] [--outbound <json>|none] [--public|--private] [--note <text>] [--app <app>] [--json]",
		Short: "Set which revisions an ingress's new sessions get, its kind and its outbound target (created when absent)",
		Long: `Moves an ingress, creating it when the app has none of that name, as a
one-change draft it publishes: --revision fixes one revision, --label
follows a label, --split shares new sessions across revisions and labels
(r13=10,stable=90; the weights sum to 100). --kind is its protocol: http
(the default), or a2a (Agent2Agent, for an app that declares an A2A
composition; any other app is refused; it requires a bearer token, since A2A
cannot carry an anonymous caller's session: for a public, anonymous surface use
an http ingress with the anonymous audience admitted in the settings); --outbound pushes the stream of the
root a session opened through it talks to, as JSON
({"kind":"webhook","url":..., "credential":"secret:<ref>"}; the credential a
reference), or none to stop; --private lets only operators and services open
through it. What a flag leaves out keeps the ingress's current value (a new
ingress: http, public, pushing nothing). Refused while the app has a draft
pending (conflict.draft_pending: publish or discard it first). An ingress
exposes the app: which roots the outside reaches is the bundle's
session.exposed. Only new sessions follow an ingress; arbor ingress list,
get and log read them and their log, and arbor ingress rm removes one. A
line says where the ingress now points; --json prints it as published.

Example: arbor ingress set prod --split latest=90,canary=10 --note ramp --env prod`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			name := args[0]
			got, err := releaseIngress(cmd.Context(), t.cl, t.app, ingressChange{name: name,
				revision: revision, hasRevision: cmd.Flags().Changed("revision"),
				label: label, hasLabel: cmd.Flags().Changed("label"),
				split: split, hasSplit: cmd.Flags().Changed("split"),
				kind: kind, hasKind: cmd.Flags().Changed("kind"),
				outbound: outbound, hasOutbound: cmd.Flags().Changed("outbound"),
				public: public, private: private, note: note, hasNote: cmd.Flags().Changed("note")})
			if err != nil {
				return err
			}
			return emit(cmd.OutOrStdout(), asJSON, got, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%singress %s -> %s\nNew sessions through %s get it.\n", t.prefix(), name, describeIngress(got), name)
				return err
			})
		},
	}
	c.Flags().IntVar(&revision, "revision", 0, "the revision (rN) the ingress fixes")
	c.Flags().StringVar(&label, "label", "", "the label the ingress follows")
	c.Flags().StringVar(&split, "split", "", `a split across revisions and labels, e.g. "r13=10,stable=90" (weights sum to 100)`)
	c.Flags().StringVar(&kind, "kind", "", "its protocol, http (the default for a new ingress) or a2a (requires a bearer token; no anonymous callers)")
	c.Flags().StringVar(&outbound, "outbound", "", `where it pushes the stream of the root a session talks to, as JSON ({"kind":"webhook","url":...,"credential":"secret:<ref>"}), or none`)
	c.Flags().BoolVar(&public, "public", false, "any caller the role map admits may open through it")
	c.Flags().BoolVar(&private, "private", false, "only an operator or a service may open through it")
	c.Flags().StringVar(&note, "note", "", "the ingress's note, and the publish's")
	addAppFlag(c, &app)
	addJSONFlag(c, &asJSON, "print the ingress as published")
	return c
}

var revisionRef = regexp.MustCompile(`^r([0-9]+)$`)

// parseSplit reads --split "r13=10,stable=90": the shares of an ingress's
// split, each a revision (rN) or a label with its weight.
func parseSplit(raw string) ([]catalog.IngressShare, error) {
	var out []catalog.IngressShare
	for _, part := range strings.Split(raw, ",") {
		name, weight, ok := strings.Cut(strings.TrimSpace(part), "=")
		w, err := strconv.Atoi(weight)
		if !ok || err != nil || name == "" {
			return nil, domain.Invalid("malformed --split", domain.FieldDetail("split", "format", part+` (want rN=weight or label=weight, e.g. "r13=10,stable=90")`))
		}
		if m := revisionRef.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(m[1])
			out = append(out, catalog.IngressShare{Revision: n, Weight: w})
			continue
		}
		out = append(out, catalog.IngressShare{Label: name, Weight: w})
	}
	return out, nil
}

// ingressChange is what `arbor ingress set` sets: exactly one target
// (a fixed revision, a label, a split), and optionally its kind, its
// outbound target (JSON, or "none" to push nothing), whether it is public,
// and its note. What it leaves out keeps the ingress's current value (a
// new ingress: http, public, pushing nothing).
type ingressChange struct {
	name                            string
	revision                        int
	label, split                    string
	hasRevision, hasLabel, hasSplit bool
	kind                            string
	hasKind                         bool
	outbound                        string
	hasOutbound                     bool
	public, private                 bool
	note                            string
	hasNote                         bool
}

// target is the change's target, exactly one kind.
func (c ingressChange) target() (catalog.IngressTarget, error) {
	kinds := 0
	var t catalog.IngressTarget
	if c.hasRevision {
		kinds++
		t = catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: c.revision}
	}
	if c.hasLabel {
		kinds++
		t = catalog.IngressTarget{Kind: catalog.IngressLabel, Label: c.label}
	}
	if c.hasSplit {
		kinds++
		shares, err := parseSplit(c.split)
		if err != nil {
			return catalog.IngressTarget{}, err
		}
		t = catalog.IngressTarget{Kind: catalog.IngressSplit, Split: shares}
	}
	if kinds != 1 {
		return catalog.IngressTarget{}, domain.Invalid("one target", domain.FieldDetail("target", "one_of", "give exactly one of --revision, --label and --split"))
	}
	return t, nil
}

// releaseIngress stages and publishes a one-change draft that puts the
// ingress the change describes (docs/2026-10-23-design-ingress.md §6): refused while
// the app has a draft of its own pending (publish or discard it first), so
// nobody's staged changes are published unreviewed. It returns the
// ingress as published.
func releaseIngress(ctx context.Context, cl *client, app string, c ingressChange) (map[string]any, error) {
	if c.public && c.private {
		return nil, domain.Invalid("--public or --private", domain.FieldDetail("public", "one_of", "give at most one of --public and --private"))
	}
	target, err := c.target()
	if err != nil {
		return nil, err
	}
	a := url.PathEscape(app)
	if err := noDraftPending(ctx, cl, app, "setting an ingress"); err != nil {
		return nil, err
	}
	in := catalog.Ingress{Name: c.name, Kind: catalog.IngressHTTP, Public: true}
	var stored catalog.Ingress
	switch err := cl.do(ctx, "GET", "/v1/admin/apps/"+a+"/ingress/"+url.PathEscape(c.name), nil, &stored); {
	case err == nil:
		in = stored
	case !domain.HasCode(err, "not_found"):
		return nil, err
	}
	in.App, in.Name, in.Target = app, c.name, target
	if c.hasKind {
		in.Kind = c.kind
	}
	if c.hasOutbound {
		if c.outbound == "none" {
			in.Outbound = nil
		} else {
			var t domain.OutboundTarget
			if err := json.Unmarshal([]byte(c.outbound), &t); err != nil {
				return nil, domain.Invalid("malformed --outbound", domain.FieldDetail("outbound", "format.json",
					`a target as JSON, e.g. {"kind":"webhook","url":"https://hooks.example/arbor","credential":"secret:hook"}, or none`))
			}
			in.Outbound = &t
		}
	}
	if c.public || c.private {
		in.Public = c.public
	}
	if c.hasNote {
		in.Note = c.note
	}

	if err := publishIngressDraft(ctx, cl, app, c.name, &in, c.note); err != nil {
		return nil, err
	}
	var out map[string]any
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+a+"/ingress/"+url.PathEscape(c.name), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// noDraftPending refuses (conflict.draft_pending) while the app has a
// draft of its own pending, so a one-change draft never publishes
// somebody's staged changes unreviewed; doing is what the caller was
// about to do.
func noDraftPending(ctx context.Context, cl *client, app, doing string) error {
	err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(app)+"/draft", nil, nil)
	if err == nil {
		return domain.Conflict("conflict.draft_pending", fmt.Sprintf("app %q has a draft pending: publish or discard it (arbor draft publish|discard --env <env>) before %s", app, doing))
	}
	if !domain.HasCode(err, "not_found") {
		return err
	}
	return nil
}

// publishIngressDraft stages and publishes a draft whose one change is the
// ingress name: in as proposed, or nil to remove it.
func publishIngressDraft(ctx context.Context, cl *client, app, name string, in *catalog.Ingress, note string) error {
	a := url.PathEscape(app)
	// the draft's base: the live configuration (none: version 0) and the
	// newest revision; the configuration staged as it is, so only the
	// ingress changes
	var live map[string]any
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+a+"/settings", nil, &live); err != nil {
		if !domain.HasCode(err, "not_found") {
			return err
		}
		live = map[string]any{"name": app}
	}
	version := 0
	if v, ok := live["version"].(float64); ok {
		version = int(v)
	}
	var revs struct {
		Revisions []struct {
			Number int `json:"number"`
		} `json:"revisions"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+a+"/revisions", nil, &revs); err != nil && !domain.HasCode(err, "not_found") {
		return err
	}
	newest := 0
	for _, r := range revs.Revisions {
		newest = max(newest, r.Number)
	}
	draft := map[string]any{
		"base_settings": version, "base_revision": newest, "settings": live, "release": "",
		"labels": map[string]int{}, "ingresses": map[string]*catalog.Ingress{name: in}, "note": note,
	}
	if err := cl.do(ctx, "PUT", "/v1/admin/apps/"+a+"/draft", draft, nil); err != nil {
		return err
	}
	if err := cl.do(ctx, "POST", "/v1/admin/apps/"+a+"/draft/publish", map[string]any{"note": note}, nil); err != nil {
		// the draft staged here is this command's alone: a refused publish
		// leaves nothing behind
		_ = cl.do(ctx, "DELETE", "/v1/admin/apps/"+a+"/draft", nil, nil)
		return err
	}
	return nil
}

// removeIngress removes an app's ingress as a one-change draft it
// publishes (docs/2026-10-23-design-ingress.md §5: the draft's ingresses take null
// for a name): not_found.ingress when the app has none of the name,
// refused while a draft is pending, and the node refuses latest.
func removeIngress(ctx context.Context, cl *client, app, name, note string) error {
	if err := noDraftPending(ctx, cl, app, "removing an ingress"); err != nil {
		return err
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(app)+"/ingress/"+url.PathEscape(name), nil, nil); err != nil {
		return err
	}
	return publishIngressDraft(ctx, cl, app, name, nil, note)
}

// describeIngress is an ingress as the line ingress set prints: its target,
// its kind, where it pushes and whether it is public.
func describeIngress(in map[string]any) string {
	raw, _ := json.Marshal(in)
	var v catalog.Ingress
	_ = json.Unmarshal(raw, &v)
	s := ""
	t := v.Target
	switch t.Kind {
	case catalog.IngressLabel:
		s = "follows " + t.Label
	case catalog.IngressRevision:
		s = catalog.RevisionName(t.Revision)
	case catalog.IngressSplit:
		s = "split"
		for i, sh := range t.Split {
			sep := " "
			if i > 0 {
				sep = ", "
			}
			s += sep + (catalog.IngressRef{Revision: sh.Revision, Label: sh.Label}).String() + "=" + strconv.Itoa(sh.Weight)
		}
	}
	kind := v.Normalized().Kind
	if v.Outbound != nil {
		kind += ", pushing to a " + v.Outbound.Kind
	}
	vis := "public"
	if !v.Public {
		vis = "private"
	}
	return fmt.Sprintf("%s · %s · %s", s, kind, vis)
}

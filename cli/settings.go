package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// shapeRule is the rule the project's write commands are split by
// (docs/2026-10-25-design-agent-cli.md §4), said where a person writing a coding
// agent's permission rules reads it, with the pair that rule makes.
const shapeRule = `A write with a different blast radius is a different command, never a flag
on a safe one, so a coding agent's permission rules can tell them apart by
prefix; a flag only narrows, and --env is given on every command:
  allow Bash(arbor settings set:*)
  ask   Bash(arbor draft publish:*)`

// newSettingsCmd is `arbor settings`: an app's configuration on an
// environment (docs/2026-10-10-design-application.md §5, docs/2026-10-23-design-overlay.md §3.5)
// from the shell, addressed by its flat keys.
func newSettingsCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "settings",
		Short: "Read an app's configuration on an environment, list its keys, or stage keys into its draft",
		Long: `An app's configuration is one document addressed by flat keys, the dotted
path to a leaf (actor.front.model.model, prompt.style, tool.lookup.description,
var.GREETING, app.budget.session_micros, role.customer). It is three documents
merged in order (RFC 7386): the defaults (arbor.yaml's, carried by every
deploy), the environment's values (the node's own) and the operator's
overrides. A session runs a revision's snapshot of the three.

schema lists the keys; get reads them; set stages keys into the app's draft,
the proposed document the console's review shows too, and arbor draft
publish publishes it: a published draft writes what it changes against the
defaults and the environment as the overrides document and mints one
revision. So a key set here is an override once published, whichever
document held it before: arbor pull carries it into arbor.yaml unless it is
environment-only (a credential, a provider, a model's configuration, a host),
which stays on the node. override writes the overrides document directly,
without the draft. replace writes a whole document from a file, live: the
overrides, or the environment document, the node's own (arbor settings
replace <file> --kind environment, the node's --settings).

` + shapeRule,
	}
	c.AddCommand(newSettingsSetCmd(cfg), newSettingsOverrideCmd(cfg), newSettingsGetCmd(cfg), newSettingsReplaceCmd(cfg), newSettingsSchemaCmd(cfg), newSettingsTreeCmd(cfg), newSettingsDriftCmd(cfg))
	return c
}

// settingsPair is one key=value of `arbor settings set`; a nil value
// removes the key.
type settingsPair struct {
	key   string
	value any
	shown string
}

// parsePairs reads key=value arguments and --null keys: a value is JSON
// when it parses as JSON, else a string; key= with nothing removes the
// key, as --null does.
func parsePairs(args, nulls []string) ([]settingsPair, error) {
	var out []settingsPair
	for _, a := range args {
		key, value, ok := strings.Cut(a, "=")
		if !ok {
			return nil, domain.Invalid("not a key=value pair", domain.FieldDetail("value", "required",
				a+": give key=value (key= or --null key removes it)"))
		}
		if _, err := settingsPath(key); err != nil {
			return nil, err
		}
		if value == "" {
			out = append(out, settingsPair{key: key, shown: "removed"})
			continue
		}
		out = append(out, settingsPair{key: key, value: parseValue(value), shown: value})
	}
	for _, key := range nulls {
		if _, err := settingsPath(key); err != nil {
			return nil, err
		}
		out = append(out, settingsPair{key: key, shown: "removed"})
	}
	if len(out) == 0 {
		return nil, domain.Invalid("nothing to set", domain.FieldDetail("value", "required", "give one key=value or more, or --null key"))
	}
	return out, nil
}

func newSettingsSetCmd(cfg *cliConfig) *cobra.Command {
	var nulls []string
	var asJSON bool
	var note string
	c := &cobra.Command{
		Use:   "set <key>=<value> ... [--null <key>] --env <env> [--note <text>]",
		Short: "Stage configuration keys into the app's draft and print its review (arbor draft publish publishes it)",
		Long: `Stages each key=value into the app's draft (PATCH …/draft): the key is the
configuration's flat key (actor.front.model.model=claude-sonnet-4-5,
prompt.style='{"text": "Be brief."}', prompt.style=store:style@stable,
tool.lookup.description="Find an order", var.GREETING=hi; arbor settings
schema lists them). The value is JSON when it parses as JSON (42, true,
{"a": 1}, "quoted"), else a string; key= with nothing, or --null key,
removes the key so the bundle's default holds. A draft pending (the
console's, or an earlier set) is merged into, not replaced; when the app has
a release newer than the one its newest revision runs and the draft names
none, that release is staged too, so the publish runs it (the follow-up to a
deploy whose revision waited for a value). --note is the draft's note, and
so the note of the revision it publishes.

It publishes nothing: it prints the draft's review (each change by key, what
blocks the publish and what it warns; --json: {env, draft, review}, the
routes' bodies). arbor draft publish --env <env> publishes it as one
revision, arbor draft discard --env <env> drops it. A published draft writes
what it changes as the overrides document (see arbor settings --help).

Example: arbor settings set actor.front.model.model=claude-sonnet-4-5 var.GREETING=hi --env play`,
		RunE: func(cmd *cobra.Command, args []string) error {
			pairs, err := parsePairs(args, nulls)
			if err != nil {
				return err
			}
			p, err := findProject()
			if err != nil {
				return err
			}
			cl, tgt, err := cfg.nodeClient(cmd, p, cfg.Env)
			if err != nil {
				return err
			}
			return stageSettings(cmd, cl, p.Name, tgt.Env, pairs, note, asJSON)
		},
	}
	c.Flags().StringArrayVar(&nulls, "null", nil, "remove the key (repeatable)")
	c.Flags().StringVar(&note, "note", "", "a note on the draft (and so on the revision it publishes)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the draft and its review as JSON")
	return c
}

func newSettingsOverrideCmd(cfg *cliConfig) *cobra.Command {
	var nulls []string
	var asJSON bool
	c := &cobra.Command{
		Use:   "override <key>=<value> ... [--null <key>] --env <env>",
		Short: "Write configuration keys into the overrides document directly, outside the draft",
		Long: `Writes each key=value into the app's overrides document directly (PUT
…/settings/overrides, with the version it read: a concurrent change is
conflict.stale_version), outside the draft: nothing is reviewed and no
revision is published; the next revision published (arbor draft publish,
arbor deploy) snapshots it. Keys and values are read as arbor settings set
reads them; key= or --null key removes the key. An override is arbor pull's
business: pull carries it into arbor.yaml's defaults, environment-only keys
aside. To stage a change to review and publish, use arbor settings set.
--json prints {env, kind, set, doc, version, warnings}: the document as
written and its new version.

Example: arbor settings override app.budget.session_micros=500000 --env play`,
		RunE: func(cmd *cobra.Command, args []string) error {
			pairs, err := parsePairs(args, nulls)
			if err != nil {
				return err
			}
			p, err := findProject()
			if err != nil {
				return err
			}
			cl, tgt, err := cfg.nodeClient(cmd, p, cfg.Env)
			if err != nil {
				return err
			}
			return setOverrides(cmd, cl, p.Name, tgt.Env, pairs, asJSON)
		},
	}
	c.Flags().StringArrayVar(&nulls, "null", nil, "remove the key (repeatable)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the document as written as JSON")
	return c
}

// draftView is the part of GET …/draft's answer set reads.
type draftView struct {
	BaseRevision int    `json:"base_revision"`
	Release      string `json:"release"`
}

// draftReviewView is GET …/draft/review's answer.
type draftReviewView struct {
	Changes  []catalog.DraftChange `json:"changes"`
	Blocks   []domain.Detail       `json:"blocks"`
	Warnings []domain.Detail       `json:"warnings"`
	Release  *struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"release"`
	Staged map[string]catalog.Staged `json:"staged"`
}

// stageSettings patches pairs into app's draft (the newest release staged
// with them when the draft would run an older one), then prints its review.
func stageSettings(cmd *cobra.Command, cl *client, name, env string, pairs []settingsPair, note string, asJSON bool) error {
	ctx := cmd.Context()
	app := url.PathEscape(name)
	release, err := newestRelease(ctx, cl, app)
	if err != nil {
		return err
	}
	if release == "" {
		return domain.NotFound("release", name).WithDetails(domain.FieldDetail("release", "missing",
			fmt.Sprintf("%s has no release on %s yet: arbor deploy --env %s first; its requirements name what the environment still needs", name, env, env)))
	}
	overlay := map[string]any{}
	for _, pr := range pairs {
		overlay[pr.key] = pr.value
	}
	path := "/v1/admin/apps/" + app + "/draft"
	var raw json.RawMessage
	if err := cl.do(ctx, "PATCH", path, map[string]any{"overlay": overlay, "note": note}, &raw); err != nil {
		explainDraftRefusal(cmd.ErrOrStderr(), err, env)
		return err
	}
	var d draftView
	if err := json.Unmarshal(raw, &d); err != nil {
		return domain.Internal("decode the draft", err)
	}
	if d.Release == "" {
		running, err := revisionRelease(ctx, cl, app, d.BaseRevision)
		if err != nil {
			return err
		}
		if running != release {
			if raw, err = stageRelease(ctx, cl, path, raw, release); err != nil {
				return err
			}
		}
	}
	res := map[string]any{"env": env, "draft": raw}
	out := cmd.OutOrStdout()
	var review draftReviewView
	var reviewRaw json.RawMessage
	if err := cl.do(ctx, "GET", path+"/review", nil, &reviewRaw); err != nil {
		return err
	}
	if err := json.Unmarshal(reviewRaw, &review); err != nil {
		return domain.Internal("decode the draft's review", err)
	}
	if asJSON {
		res["review"] = reviewRaw
		return writeJSON(out, res)
	}
	fmt.Fprintf(out, "staged into %s's draft on %s:\n", name, env)
	printReview(out, review)
	printDraftHint(out, env)
	return nil
}

// printReview prints a draft's review: each change by key (key: from →
// to), the release move, then what blocks the publish and what it warns.
func printReview(w io.Writer, r draftReviewView) {
	for _, ch := range r.Changes {
		switch ch.Kind {
		case catalog.ChangeConfiguration:
			fmt.Fprintf(w, "  %s: %s → %s%s%s\n", ch.Path, shownValue(ch.From), shownValue(ch.To), policyNote(ch.Scopes, ch.Live), stagedNote(r.Staged, ch))
		case catalog.ChangeRelease:
		default:
			fmt.Fprintf(w, "  %s %s: %s → %s%s\n", ch.Kind, ch.Path, shownValue(ch.From), shownValue(ch.To), stagedNote(r.Staged, ch))
		}
	}
	if r.Release != nil {
		fmt.Fprintf(w, "  release: %s → %s%s\n", orDash(r.Release.From), r.Release.To, stagedNote(r.Staged, catalog.DraftChange{Kind: catalog.ChangeRelease}))
	}
	for _, d := range r.Blocks {
		fmt.Fprintf(w, "blocks: %s: %s\n", d.Field, d.Message)
	}
	for _, d := range r.Warnings {
		fmt.Fprintf(w, "warns: %s: %s\n", d.Field, d.Message)
	}
}

// stagedNote is who staged a change, as the review prints it:
// " (staged by ana, 2026-11-10T12:00:00Z)"; "" when the draft does not say.
func stagedNote(staged map[string]catalog.Staged, ch catalog.DraftChange) string {
	st, ok := staged[catalog.StagedKey(ch)]
	if !ok || st.By == "" {
		return ""
	}
	return " (staged by " + st.By + ", " + st.At.UTC().Format(time.RFC3339) + ")"
}

// policyNote is a configuration change's key's policy as the review prints it:
// " [env|actor, live]"; "" for an ordinary pinned key (app alone).
func policyNote(scopes []string, live bool) string {
	var parts []string
	if s := strings.Join(scopes, "|"); s != "" && s != "app" {
		parts = append(parts, s)
	}
	if live {
		parts = append(parts, "live")
	}
	if len(parts) == 0 {
		return ""
	}
	return " [" + strings.Join(parts, ", ") + "]"
}

// shownValue is a review value as one line: compact JSON, or "unset".
func shownValue(v any) string {
	if v == nil {
		return "unset"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// revisionRelease is the release revision n of app runs ("" for n 0 or a
// revision not listed).
func revisionRelease(ctx context.Context, cl *client, app string, n int) (string, error) {
	if n == 0 {
		return "", nil
	}
	var got struct {
		Revisions []struct {
			Number  int    `json:"number"`
			Release string `json:"release"`
		} `json:"revisions"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+app+"/revisions", nil, &got); err != nil {
		return "", err
	}
	for _, r := range got.Revisions {
		if r.Number == n {
			return r.Release, nil
		}
	}
	return "", nil
}

// stageRelease puts the draft as read back (PUT …/draft, on the base it
// read) with release as its code release, and answers the stored draft.
func stageRelease(ctx context.Context, cl *client, path string, draft json.RawMessage, release string) (json.RawMessage, error) {
	var body map[string]any
	if err := json.Unmarshal(draft, &body); err != nil {
		return nil, domain.Internal("decode the draft", err)
	}
	body["release"] = release
	var out json.RawMessage
	if err := cl.do(ctx, "PUT", path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// explainDraftRefusal prints what to do about a draft the node refused for
// its base.
func explainDraftRefusal(w io.Writer, err error, env string) {
	if domain.HasCode(err, catalog.CodeDraftStale) {
		fmt.Fprintf(w, "The draft's base moved under it: review it (arbor draft review --env %s) and discard it (arbor draft discard --env %s) to stage again.\n", env, env)
	}
}

// setOverrides writes pairs into app's overrides document directly.
func setOverrides(cmd *cobra.Command, cl *client, name, env string, pairs []settingsPair, asJSON bool) error {
	ctx := cmd.Context()
	app := url.PathEscape(name)
	kind := catalog.SettingsOverrides
	doc, version, err := readSettingsDoc(ctx, cl, app, kind)
	if err != nil {
		return err
	}
	for _, pr := range pairs {
		keys, _ := settingsPath(pr.key)
		setPath(doc, keys, pr.value, pr.value == nil)
	}
	doc["version"] = version
	var put struct {
		Version  int             `json:"version"`
		Warnings []domain.Detail `json:"warnings"`
	}
	if err := cl.do(ctx, "PUT", "/v1/admin/apps/"+app+"/settings/"+string(kind), doc, &put); err != nil {
		return err
	}
	delete(doc, "version")
	set := map[string]any{}
	for _, pr := range pairs {
		set[pr.key] = pr.value
	}
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, map[string]any{"env": env, "kind": kind, "set": set, "doc": doc, "version": put.Version, "warnings": orNone(put.Warnings)})
	}
	for _, pr := range pairs {
		fmt.Fprintf(out, "%s: %s = %s (an override; arbor pull makes it a default)\n", env, pr.key, pr.shown)
	}
	printWarnings(cmd.ErrOrStderr(), orNone(put.Warnings))
	return nil
}

func newSettingsGetCmd(cfg *cliConfig) *cobra.Command {
	var kind, app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get [<key>] --env <env> [--kind defaults|environment|overrides|effective] [--app <app>] [--json]",
		Short: "Print an app's configuration on an environment, or one key's value",
		Long: `Prints the effective configuration (the three documents merged, what the
next revision snapshots) or one document with --kind, as YAML, or as the
node's JSON with --json. With a key (var.GREETING, actor.front.model, a
leaf or a prefix of leaves) it prints that key's value alone, from the same
document; a key the document does not hold is not_found.setting. Staged
draft changes are not shown: arbor draft review --env <env> shows them.
Credentials are shown redacted unless they are references. The app is the
project's (--app names another; outside a project with --server and
--token).

  arbor settings get actor.front.model --env play
  arbor settings get --env play --kind overrides --json | jq 'keys'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var keys []string
			var err error
			if len(args) == 1 {
				if keys, err = settingsPath(args[0]); err != nil {
					return err
				}
			}
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			cl := t.cl
			path := "/v1/admin/apps/" + url.PathEscape(t.app) + "/settings"
			if kind != "effective" {
				k, err := catalog.ParseSettingsKind(kind)
				if err != nil {
					return err
				}
				path += "/" + string(k)
			}
			var got map[string]any
			if err := cl.do(cmd.Context(), "GET", path, nil, &got); err != nil {
				return err
			}
			show := any(got)
			if kind != "effective" {
				show = got["doc"]
			}
			if keys != nil {
				v, ok := lookupPath(show, keys)
				if !ok {
					return domain.NotFound("setting", args[0])
				}
				show = v
			} else if asJSON {
				show = got
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), show)
			}
			if s, ok := show.(string); ok {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), s)
				return err
			}
			enc := yaml.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent(2)
			if err := enc.Encode(show); err != nil {
				return domain.Internal("render settings", err)
			}
			return enc.Close()
		},
	}
	c.Flags().StringVar(&kind, "kind", "effective", "defaults | environment | overrides | effective (the three merged)")
	addAppFlag(c, &app)
	c.Flags().BoolVar(&asJSON, "json", false, "print the node's answer (or the key's value) as JSON")
	return c
}

// newSettingsReplaceCmd is `arbor settings replace <file>`: one of an
// app's settings documents written whole, live (PUT …/settings/{kind}): its
// own command, since a whole document written live has a different blast
// radius from set (staged into the draft) and override (keys merged).
func newSettingsReplaceCmd(cfg *cliConfig) *cobra.Command {
	var kind, app string
	c := &cobra.Command{
		Use:   "replace <settings.yaml | settings.json> [--kind overrides|environment] [--app <app>] [--json]",
		Short: "Write one of an app's settings documents whole, live (--kind overrides, the default, or environment)",
		Long: `An app's settings are three documents merged in order (docs/2026-10-10-design-application.md §5):
the defaults its arbor.yaml carries with every deploy, the environment's values (the
node's own: credentials, providers, hosts), and the operator's overrides. replace
writes the overrides (the default) or, with --kind environment, the environment's
values, whole and live, from a YAML or JSON file (PUT …/settings/{kind}). The
defaults are written only by a deploy. The app is --app, else the project's,
else the one the file names (its "name"); the node refuses a file that names
another. Prints the route's body as JSON (the document as stored, the
effective settings, the warnings), with or without --json.

Example: arbor settings replace overrides.yaml --env prod`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if kind != string(catalog.SettingsOverrides) && kind != string(catalog.SettingsEnvironment) {
				return domain.Invalid("--kind is overrides or environment",
					domain.FieldDetail("kind", "enum", fmt.Sprintf("%q: replace writes overrides or environment; the defaults travel with a deploy", kind)))
			}
			doc, named, err := arbor.ReadSettingsDoc(args[0])
			if err != nil {
				return err
			}
			if app == "" {
				p, err := optionalProject()
				if err != nil {
					return err
				}
				if p == nil {
					app = named
				}
			}
			t, err := catalogClient(cfg, cmd, app)
			if err != nil {
				return err
			}
			var out map[string]any
			if err := t.cl.do(cmd.Context(), "PUT", "/v1/admin/apps/"+url.PathEscape(t.app)+"/settings/"+kind, doc, &out); err != nil {
				return err
			}
			return printJSON(out)
		},
	}
	c.Flags().StringVar(&kind, "kind", string(catalog.SettingsOverrides), "the document to write: overrides | environment")
	addAppFlag(c, &app)
	addJSONFlag(c, new(bool), jsonAsIs)
	return c
}

// lookupPath is the value at keys in a decoded JSON document.
func lookupPath(v any, keys []string) (any, bool) {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, ok = m[k]; !ok || v == nil {
			return nil, false
		}
	}
	return v, true
}

// settingsPath is a dotted settings path's keys; an empty key is refused.
func settingsPath(path string) ([]string, error) {
	keys := strings.Split(path, ".")
	for _, k := range keys {
		if k == "" {
			return nil, domain.Invalid("not a settings path", domain.FieldDetail("path", "format", path+": dotted keys, e.g. model.smart.model"))
		}
	}
	return keys, nil
}

// parseValue is a value as typed: JSON when it parses, else the string.
func parseValue(s string) any {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		return v
	}
	return s
}

// setPath sets keys in doc to value (creating objects on the way), or
// removes the last key when remove, and with it each object on the way
// that it leaves empty.
func setPath(doc map[string]any, keys []string, value any, remove bool) {
	if len(keys) == 1 {
		if remove {
			delete(doc, keys[0])
		} else {
			doc[keys[0]] = value
		}
		return
	}
	next, ok := doc[keys[0]].(map[string]any)
	if !ok {
		if remove {
			return
		}
		next = map[string]any{}
		doc[keys[0]] = next
	}
	setPath(next, keys[1:], value, remove)
	if remove && len(next) == 0 {
		delete(doc, keys[0])
	}
}

// readSettingsDoc is one of app's settings documents and its version
// (an empty document at version 0 when the app has none yet).
func readSettingsDoc(ctx context.Context, cl *client, app string, kind catalog.SettingsKind) (map[string]any, int, error) {
	var got struct {
		Doc     map[string]any `json:"doc"`
		Version int            `json:"version"`
	}
	err := cl.do(ctx, "GET", "/v1/admin/apps/"+app+"/settings/"+string(kind), nil, &got)
	switch {
	case domain.HasCode(err, "not_found"):
		return map[string]any{}, 0, nil
	case err != nil:
		return nil, 0, err
	}
	if got.Doc == nil {
		got.Doc = map[string]any{}
	}
	return got.Doc, got.Version, nil
}

// newestRelease is app's highest released version ("" when none).
func newestRelease(ctx context.Context, cl *client, app string) (string, error) {
	var got struct {
		Releases []struct {
			Version string `json:"version"`
		} `json:"releases"`
	}
	err := cl.do(ctx, "GET", "/v1/admin/apps/"+app+"/releases", nil, &got)
	if domain.HasCode(err, "not_found") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	best := ""
	for _, r := range got.Releases {
		if best == "" || domain.CompareVersions(r.Version, best) > 0 {
			best = r.Version
		}
	}
	return best, nil
}

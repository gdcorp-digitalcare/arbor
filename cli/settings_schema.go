package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// newSettingsSchemaCmd is `arbor settings schema [<prefix>]`: the
// configuration's keys (docs/2026-10-25-design-agent-cli.md §7), from the tree the
// node's schema route answers (catalog.SettingsSchema, the one the console's
// reference page and the JSON editor read), one line per key or pattern.
func newSettingsSchemaCmd(cfg *cliConfig) *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "schema [<prefix>] --env <env> [--app <app>] [--json]",
		Short: "List the configuration's keys: each key or pattern, its type, its default and what it does",
		Long: `Lists the keys arbor settings set and get address (GET
/v1/admin/settings/schema): one line per key or key pattern, its type, its
default and its description, a key under a map spelled with its entry's
placeholder (actor.<name>.model.model, prompt.<id>, tool.<name>.description,
model.<role>.model, var.<name>), and its scopes: the levels it may be set at
(env the environment document only, app the defaults and the overrides too,
actor an actor.<name> override, session a session's open, arbor session open
--set), with live when a session reads it live instead of pinning it. With the app (the project's, or --app),
the actor, prompt and tool patterns are filled with the app's own names from
its capability sheet (GET …/sheet), and a key the defaults its deploy
carries set shows that value as its default; the other patterns stay
patterns, and without an app (outside a project, no --app) every pattern
does. A prefix narrows the list to the keys that start with it (actor.front,
app.budget). A list is one key; its items' shape is in the description and
the JSON. --json prints the whole tree as the route answers it ({fields}:
path, type, scopes, live, secret, default, enum, description, example,
nested fields), the
prefix aside.

Example: arbor settings schema actor. --env play`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, p, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			if app == "" && p != nil {
				app = p.Name
			}
			ctx := cmd.Context()
			var raw json.RawMessage
			if err := cl.do(ctx, "GET", "/v1/admin/settings/schema", nil, &raw); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, raw)
			}
			var tree struct {
				Fields []catalog.SchemaField `json:"fields"`
			}
			if err := json.Unmarshal(raw, &tree); err != nil {
				return domain.Internal("decode the settings schema", err)
			}
			var names appNames
			var defaults map[string]any
			if app != "" {
				if names, err = readAppNames(ctx, cl, app); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "patterns only: %s's names are not readable (%v)\n", app, err)
				}
				if defaults, _, err = readSettingsDoc(ctx, cl, url.PathEscape(app), catalog.SettingsDefaults); err != nil {
					return err
				}
			}
			prefix := ""
			if len(args) == 1 {
				prefix = args[0]
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			for _, r := range schemaRows(tree.Fields, names, defaults) {
				if !strings.HasPrefix(r.key, prefix) {
					continue
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.key, r.typ, r.scope, orDash(r.def), r.desc)
			}
			return tw.Flush()
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app whose names fill the patterns (default: the project's)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the schema tree as the route answers it")
	return c
}

// schemaRow is one line of settings schema.
type schemaRow struct {
	key, typ, scope, def, desc string
}

// appNames are an app's own names a key pattern is filled with: its
// actors (actor.<name>), its prompts (prompt.<id>) and its own tools
// (tool.<name>), by the map the pattern's first entry is under.
type appNames map[string][]string

// schemaRecord are the record's fields, which no one sets.
var schemaRecord = map[string]bool{"name": true, "version": true, "updated_at": true}

// schemaPlaceholders name a map's entries in a pattern, by the map's path.
var schemaPlaceholders = map[string]string{
	"actor": "<name>", "prompt": "<id>", "tool": "<name>", "tool.*.params": "<param>",
	"role": "<role>", "model": "<role>", "var": "<name>", "schedule": "<name>", "capability": "<module>",
	"http": "<endpoint>", "app.artifacts": "<kind>",
}

// placeholder is the name of the entries of the map at path.
func placeholder(path string) string {
	if ph, ok := schemaPlaceholders[path]; ok {
		return ph
	}
	if strings.HasSuffix(path, ".headers") {
		return "<header>"
	}
	return "<key>"
}

// schemaRows flattens the tree into its keys, in the tree's order: a map's
// entries spelled with a placeholder (an entry of a map with no fields of
// its own is the key), a list one key (its items' fields are its shape, not
// keys), the record's fields left out; the first entry of the actor,
// prompt and tool maps filled with names when names holds them, and a
// concrete key's default the defaults document's value when it sets one.
func schemaRows(fields []catalog.SchemaField, names appNames, defaults map[string]any) []schemaRow {
	var out []schemaRow
	var walk func(fs []catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			if schemaRecord[f.Path] || strings.Contains(f.Path, "[]") {
				continue
			}
			path := f.Path
			if f.Type == catalog.SchemaMap && len(f.Fields) == 0 {
				path += ".*"
			}
			desc := strings.Join(strings.Fields(f.Description), " ")
			// an object's or a map's own line shows no subtree as its default
			leaf := f.Type != catalog.SchemaObject && (f.Type != catalog.SchemaMap || len(f.Fields) == 0)
			for _, key := range fillPattern(path, names) {
				def := f.Default
				if leaf && !strings.Contains(key, "<") {
					if v, ok := lookupPath(defaults, strings.Split(key, ".")); ok {
						def = defaultShown(v)
					}
				}
				scope := f.Scopes.String()
				if f.Live {
					scope += ",live"
				}
				out = append(out, schemaRow{key: key, typ: string(f.Type), scope: scope, def: def, desc: desc})
			}
			walk(f.Fields)
		}
	}
	walk(fields)
	return out
}

// fillPattern spells path's entries: the first, under a map names holds,
// once per name; every other with its placeholder.
func fillPattern(path string, names appNames) []string {
	segs := strings.Split(path, ".")
	first := -1
	for i, s := range segs {
		if s == "*" {
			first = i
			break
		}
	}
	spell := func(fill string) string {
		out := make([]string, len(segs))
		for i, s := range segs {
			switch {
			case s != "*":
				out[i] = s
			case i == first && fill != "":
				out[i] = fill
			default:
				out[i] = placeholder(strings.Join(segs[:i], "."))
			}
		}
		return strings.Join(out, ".")
	}
	if first < 0 {
		return []string{path}
	}
	filled := names[strings.Join(segs[:first], ".")]
	if len(filled) == 0 {
		return []string{spell("")}
	}
	out := make([]string, 0, len(filled))
	for _, n := range filled {
		out = append(out, spell(n))
	}
	return out
}

// defaultShown is a default as one cell: a string as it is, anything else
// compact JSON.
func defaultShown(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return shownValue(v)
}

// readAppNames reads app's actors, prompts and own tools from its
// capability sheet (GET …/sheet): the actors and prompts sections' rows, and
// each agent's "tool <name>" cells the bundle, a client or a skill gives
// (a module's tool is the platform's, never tool.<name>).
func readAppNames(ctx context.Context, cl *client, app string) (appNames, error) {
	var sheet struct {
		Sections []struct {
			Key  string `json:"key"`
			Rows []struct {
				Label string            `json:"label"`
				Cells map[string]string `json:"cells"`
			} `json:"rows"`
		} `json:"sections"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(app)+"/sheet", nil, &sheet); err != nil {
		return nil, err
	}
	seen := map[string]map[string]bool{}
	add := func(m, name string) {
		if seen[m] == nil {
			seen[m] = map[string]bool{}
		}
		seen[m][name] = true
	}
	for _, sec := range sheet.Sections {
		for _, r := range sec.Rows {
			switch sec.Key {
			case "actors":
				add("actor", r.Label)
				for cell, text := range r.Cells {
					tool, ok := strings.CutPrefix(cell, "tool ")
					if ok && (strings.HasSuffix(text, "(bundle)") || strings.HasSuffix(text, "(client)") || strings.Contains(text, "(skill ")) {
						add("tool", tool)
					}
				}
			case "prompts":
				add("prompt", r.Label)
			}
		}
	}
	out := appNames{}
	for m, set := range seen {
		for n := range set {
			out[m] = append(out[m], n)
		}
		sort.Strings(out[m])
	}
	return out, nil
}

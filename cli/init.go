package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// newInitCmd is `arbor init`: the project directory of
// docs/2026-10-10-design-application.md §3, with a scaffold that already runs.
func newInitCmd() *cobra.Command {
	var name, scope, dir string
	var force, asJSON bool
	c := &cobra.Command{
		Use:   "init --name <app> [--scope @org] [--dir <path>] [--force]",
		Short: "Create a project: arbor.yaml, package.json, an app.ts that runs, prompts/, .gitignore, README.md, AGENTS.md",
		Long: `Writes a project directory (docs/2026-10-10-design-application.md §3) in --dir, by
default a new directory named after the app:

  arbor.yaml     the project: the app's name, its npm scope, the environments
                 it deploys to (arbor env set), the settings defaults every
                 deploy carries and a commented dev block (the local node)
  package.json   the bundle's version (0.1.0); a deploy releases it
  app.ts         a plain actor that replies to every message, built from
                 @arbor/sdk (the node's: nothing to install)
  prompts/       prompt defaults, one <id>.md each
  .gitignore     .arbor/ (the CLI's state), .env (secrets), .npmrc.* and
                 node_modules/
  README.md
  AGENTS.md      for a coding agent: the app's name, where environments and
                 tokens come from, the permission recipe to paste, and a
                 pointer at arbor docs get docs/agent.md (the guidance, which
                 ships in the binary)

A directory that is not empty is refused (conflict.not_empty) unless
--force, which overwrites these files and leaves anything else. Next: cd
into it and run arbor dev watch. --json prints the result as one object.

  arbor init --name care --scope @acme
  arbor init --name care --dir ./care --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := domain.CheckAppName(name); err != nil {
				return err
			}
			if scope != "" && !usecase.ValidPackageScope(scope) {
				return domain.Invalid("not an npm scope", domain.FieldDetail("scope", "format.npm_scope", scope+": @ and a lowercase name (@arbor, @my-org)"))
			}
			if scope == "" {
				scope = usecase.DefaultPackageScope
			}
			if _, ok := usecase.PackageName(scope, name); !ok {
				return domain.Invalid("the app cannot be a package", domain.FieldDetail("name", "format.npm_name", scope+"/"+name+" is the node's own package"))
			}
			if dir == "" {
				dir = name
			}
			if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 && !force {
				return domain.Conflict("conflict.not_empty", dir+" is not empty: init writes into an empty directory, or pass --force to overwrite the project's files").
					WithRetryable(false)
			}
			files := scaffold(name, scope)
			for _, p := range sortedMapKeys(files) {
				full := filepath.Join(dir, filepath.FromSlash(p))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					return domain.Internal("create the project", err)
				}
				if err := os.WriteFile(full, []byte(files[p]), 0o644); err != nil {
					return domain.Internal("write "+p, err)
				}
			}
			abs, _ := filepath.Abs(dir)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"dir": abs, "app": name, "scope": scope, "files": sortedMapKeys(files)})
			}
			shown := dir
			if !strings.HasSuffix(shown, "/") {
				shown += "/"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created %s with a local environment.\n", shown)
			if dir != "." {
				fmt.Fprintf(cmd.OutOrStdout(), "Next: cd %s && arbor dev watch\n", dir)
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "Next: arbor dev watch")
			}
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "the app's name: bundle({ app }), the package's name and the directory's; 3 to 30 of a-z, 0-9 and -, a letter first, no - last, no -- (required)")
	c.Flags().StringVar(&scope, "scope", "", "the npm scope of the app's package (default @arbor)")
	c.Flags().StringVar(&dir, "dir", "", "where to write the project (default: a new directory named after the app; . for here)")
	c.Flags().BoolVar(&force, "force", false, "write into a directory that is not empty, overwriting the project's files")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	_ = c.MarkFlagRequired("name")
	return c
}

// scaffold is the files init writes, by slash path.
func scaffold(name, scope string) map[string]string {
	pkg, _ := json.MarshalIndent(map[string]any{"name": name, "version": "0.1.0", "private": true}, "", "  ")
	return map[string]string{
		"arbor.yaml": fmt.Sprintf(`# The project (docs/2026-10-10-design-application.md §3): the app's name, its package
# scope, the environments it deploys to (arbor env set) and the settings
# defaults every deploy carries to every environment. Environment values
# (models, credentials, hosts) live on each node: arbor settings set.
name: %s
scope: "%s"
environments: []
defaults:
  role:
    user: [employee]
# The local node arbor dev watch runs (every key optional; a flag or an
# ARBOR_* variable wins over it). Secrets go in .env, never here: a setting
# may name a variable as ${NAME} and the dev node reads the ones .env defines.
# dev:
#   port: 8787                      # the local node's port
#   ui: http://localhost:5173       # proxy the console (/ui/) to this Vite dev server
#   model:
#     name: '@cf/qwen/qwen3.8-27b'
#     api: chat                     # responses | chat | anthropic
#     base_url: https://…/v1
#     idle_timeout: 4m
#   cors: [http://localhost:3000]   # origins a browser app may call the node from
`, name, scope),
		"package.json": string(pkg) + "\n",
		"app.ts": fmt.Sprintf(`import { actor, bundle, isMessage } from '@arbor/sdk';

// A plain actor: no model, one step per batch of messages. It replies to
// every user message; replace it with what your app does.
const greeter = actor('greeter', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'hello: ' + m.body.text });
    }
  });

export default bundle({ app: '%s', roots: [greeter], session: { exposed: [greeter] } });
`, name),
		"prompts/.gitkeep": "",
		".gitignore":       ".arbor/\n.env\n.npmrc.*\nnode_modules/\n",
		"README.md":        fmt.Sprintf("# %s\n\nAn Arbor app: `arbor dev watch` runs it on a local node, `arbor deploy --env <env>` ships it.\n", name),
		"AGENTS.md":        agentsFile(name),
	}
}

// agentAllow and agentAsk are the permission recipe's two lists
// (docs/2026-10-25-design-agent-cli.md §5): the command prefixes a coding agent runs
// freely (reads and staging), and those it asks before (a publish, a live
// write, a delete). docs/agent.md quotes the same recipe.
func agentAllow() []string {
	return []string{
		"arbor settings get", "arbor settings schema", "arbor settings tree", "arbor settings drift", "arbor settings set",
		"arbor draft get", "arbor draft review", "arbor pull", "arbor build",
		"arbor session", "arbor quality", "arbor stats", "arbor metrics", "arbor docs",
		"arbor env list", "arbor release", "arbor revision",
		"arbor label list", "arbor ingress list", "arbor ingress get", "arbor ingress log",
		"arbor admin session watch",
	}
}

func agentAsk() []string {
	return []string{
		"arbor draft publish", "arbor draft discard", "arbor label set", "arbor label rm",
		"arbor ingress set", "arbor ingress rm", "arbor deploy", "arbor settings override",
		"arbor settings replace", "arbor session terminate", "arbor dev reset", "arbor dev clone",
		"arbor connection revoke", "arbor session workspace kill", "arbor dev token",
		"arbor quality eval rm", "arbor quality benchmark rm", "arbor quality benchmark case rm", "arbor quality case rm",
		"arbor quality experiment rm", "arbor quality monitor rm", "arbor quality probe rm",
	}
}

// permissionRecipe is the recipe in Claude Code's settings form, ready to
// paste into .claude/settings.json.
func permissionRecipe() string {
	rules := func(cmds []string) string {
		lines := make([]string, len(cmds))
		for i, c := range cmds {
			lines[i] = `      "Bash(` + c + `:*)"`
		}
		return strings.Join(lines, ",\n")
	}
	return "{\n  \"permissions\": {\n    \"allow\": [\n" + rules(agentAllow()) +
		"\n    ],\n    \"ask\": [\n" + rules(agentAsk()) + "\n    ]\n  }\n}"
}

// agentsFile is the project's AGENTS.md: short, pointing at the shipped
// page for the guidance, so a binary upgrade updates it without touching
// the repository; it carries only what the project owns.
func agentsFile(name string) string {
	return fmt.Sprintf(`# %[1]s

An Arbor app. Before changing it, read the guidance, which ships in the
arbor binary (so it matches the CLI installed):

    arbor docs get docs/agent.md

## This project

- The app is %[1]s: arbor.yaml's name, bundle({ app: '%[1]s' }) in app.ts.
- Environments are arbor.yaml's environments, added with arbor env set --name
  <env> --host <url> and listed with arbor env list; local is the dev node
  (arbor dev watch). Pass --env right after the command's words, every time.
- Tokens live under ~/.arbor/envs/%[1]s/<env>/token (arbor env login), never
  in this repository.
- A credential in a setting is a reference: secret:<name> (the value put with
  arbor admin secret set) or ${NAME}, which a node reads only if its operator
  lists the variable (--env-refs; the local dev node lists what .env defines).

## Permissions

Run reads and staging freely; ask before arbor draft publish, draft discard,
label set, label rm, ingress set, ingress rm, deploy, settings override,
settings replace, session terminate, dev reset, dev clone, connection revoke,
session workspace kill, dev token and every quality ... rm. A destructive command (rm,
purge, erase, discard, terminate, revoke, kill, reset and their like) runs
only with --yes, after its arguments, and refuses without it: pass --yes once
the person has agreed. In Claude Code, paste this into .claude/settings.json:

`+"```json\n%[2]s\n```"+`

To let the agent publish to a lower environment without asking, add an allow
rule naming it, Bash(arbor draft publish --env test:*), and replace the ask
rule with one naming the others, Bash(arbor draft publish --env prod:*): an
ask rule wins over an allow rule.
`, name, permissionRecipe())
}

// sortedMapKeys is m's keys in order.
func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// writeJSON prints v as indented JSON on w.
func writeJSON(w interface{ Write([]byte) (int, error) }, v any) error {
	return jsonEncoder(w).Encode(v)
}

package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// npmTokenVar is the environment variable an .npmrc.<env> reads the
// registry's token from: the token itself is never written to a file in
// the project.
const npmTokenVar = "ARBOR_NPM_TOKEN"

// newNpmCmd is `arbor npm`: npm's view of the environments' registries
// (docs/2026-10-10-design-application.md §8).
func newNpmCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "npm",
		Short: "Point npm at the environments' registries (.npmrc per environment)",
	}
	c.AddCommand(newNpmSetupCmd())
	return c
}

// npmrcFile is one .npmrc npm setup writes.
type npmrcFile struct {
	File     string `json:"file"`
	Env      string `json:"env"`
	Registry string `json:"registry"`
}

func newNpmSetupCmd() *cobra.Command {
	var app string
	var asJSON bool
	c := &cobra.Command{
		Use:   "setup [--app <app>]",
		Short: "Write .npmrc (local) and .npmrc.<env> (each environment), mapping the package's scope to that node's registry",
		Long: `Every node serves its apps' packages and @arbor/client from its registry at
/npm/, under one scope (arbor.yaml's scope, default @arbor), so the whole
scope resolves to the node and never to the public registry. This writes:

  .npmrc          <scope>:registry=http://127.0.0.1:<port>/npm/ (the local
                  node trusts this machine: no token)
  .npmrc.<env>    <scope>:registry=<host>/npm/ and
                  //<host>/npm/:_authToken=${ARBOR_NPM_TOKEN}

The token is never written: export it from the stored one,
export ARBOR_NPM_TOKEN=$(arbor env token --env <env>), and point npm at the
file (NPM_CONFIG_USERCONFIG=.npmrc.<env>, or copy it over .npmrc in CI).
Known wart: a lockfile's resolved URLs name the registry it was made
against, so generate the lockfile against local and use the matching
.npmrc.<env> in each pipeline. .npmrc.* is gitignored by arbor init.
--json prints the files written.

  arbor npm setup
  arbor npm setup --json | jq -r '.files[].file'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			if app == "" {
				app = p.Name
			}
			pkg, ok := usecase.PackageName(p.scope(), app)
			if !ok {
				return domain.Invalid("the app has no package", domain.FieldDetail("app", "format.npm_name", pkg+" is not a package name"))
			}
			var written []npmrcFile
			for _, env := range p.envNames() {
				host, err := p.envHost(env)
				if err != nil {
					return err
				}
				registry := host + httpapi.RegistryPrefix
				body := p.scope() + ":registry=" + registry + "\n"
				file := ".npmrc"
				if env != localEnv {
					file += "." + env
					body += "//" + hostOnly(registry) + "/:_authToken=${" + npmTokenVar + "}\n"
				}
				if err := os.WriteFile(filepath.Join(p.Dir, file), []byte(body), 0o644); err != nil {
					return domain.Internal("write "+file, err)
				}
				written = append(written, npmrcFile{File: file, Env: env, Registry: registry})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"package": pkg, "files": written, "token_var": npmTokenVar})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "npm is configured to source %s from the project's environments:\n", pkg)
			for _, w := range written {
				fmt.Fprintf(out, "- %-14s -> %-8s (%s)\n", w.File, w.Env, w.Registry)
			}
			for _, w := range written {
				if w.Env != localEnv {
					fmt.Fprintf(out, "For %s: export %s=$(arbor env token --env %s) and NPM_CONFIG_USERCONFIG=%s\n", w.Env, npmTokenVar, w.Env, w.File)
				}
			}
			fmt.Fprintln(out, "Generate the lockfile against local; a lockfile's resolved URLs name one registry, so each CI pipeline uses its matching .npmrc.<env>.")
			fmt.Fprintf(out, "Run `npm i %s` to load it and its peer, @arbor/client.\n", pkg)
			return nil
		},
	}
	c.Flags().StringVar(&app, "app", "", "the app whose package to name (default: arbor.yaml's name)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the files written as JSON")
	return c
}

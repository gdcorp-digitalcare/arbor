package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/ui"
	"github.com/loaapp/arbor/usecase"
)

// ---- the build route ---------------------------------------------------------

// buildReply is POST /v1/admin/build's answer.
type buildReply struct {
	OK          bool                 `json:"ok"`
	Hash        string               `json:"hash"`
	Manifest    json.RawMessage      `json:"manifest"`
	DurationMS  int64                `json:"duration_ms"`
	Diagnostics []buildDiagnosticOut `json:"diagnostics"`
	Build       *struct {
		Digest   string `json:"digest"`
		Contract string `json:"contract"`
		Reused   bool   `json:"reused"`
	} `json:"build"`
	Release *struct {
		Version  string       `json:"version"`
		Contract string       `json:"contract"`
		Note     string       `json:"note"`
		Reused   bool         `json:"reused"`
		Package  *packageInfo `json:"package"`
	} `json:"release"`
	Published *struct {
		App      string `json:"app"`
		Version  string `json:"version"`
		Revision int    `json:"revision"`
		Label    string `json:"label"`
	} `json:"published"`
}

// packageInfo is a release's npm package on the wire.
type packageInfo struct {
	Name      string `json:"name"`
	Integrity string `json:"integrity"`
	Size      int64  `json:"size"`
}

// app is the app the build declared.
func (b buildReply) app() string {
	if b.Published != nil {
		return b.Published.App
	}
	var m struct {
		App string `json:"app"`
	}
	_ = json.Unmarshal(b.Manifest, &m)
	return m.App
}

// buildBody is cmd as the build route's request.
func buildBody(cmd usecase.BuildCmd) map[string]any {
	body := map[string]any{"entry": cmd.Entry, "files": cmd.Files}
	if cmd.Defaults != nil {
		body["defaults"] = cmd.Defaults
	}
	for k, v := range map[string]string{"scope": cmd.Scope, "version": cmd.Version, "label": cmd.Label, "note": cmd.Note, "app": cmd.App} {
		if v != "" {
			body[k] = v
		}
	}
	for k, v := range map[string]bool{"publish": cmd.Publish, "release": cmd.Release, "dev": cmd.Dev} {
		if v {
			body[k] = true
		}
	}
	return body
}

// postBuild posts a build request.
func postBuild(ctx context.Context, cl *client, body map[string]any) (buildReply, error) {
	var out buildReply
	err := cl.do(ctx, "POST", "/v1/admin/build", body, &out)
	if out.Diagnostics == nil {
		out.Diagnostics = []buildDiagnosticOut{}
	}
	return out, err
}

// ---- deploy ------------------------------------------------------------------

// deployResult is what deploy prints with --json.
type deployResult struct {
	Env            string          `json:"env"`
	Host           string          `json:"host"`
	App            string          `json:"app"`
	Version        string          `json:"version"`
	Digest         string          `json:"digest"`
	Contract       string          `json:"contract,omitempty"`
	Reused         bool            `json:"reused"` // the release existed (same digest, same version)
	Package        *packageInfo    `json:"package,omitempty"`
	Revision       int             `json:"revision,omitempty"`
	RevisionReused bool            `json:"revision_reused,omitempty"`
	Label          string          `json:"label,omitempty"`
	AppURL         string          `json:"app_url,omitempty"`
	Warnings       []domain.Detail `json:"warnings"`
	PromotedFrom   string          `json:"promoted_from,omitempty"`
	// Diagnostics is the build's (POST /v1/admin/build's diagnostics),
	// warnings among them: a typecheck/skipped warning says the type check
	// was not made. Also printed on stderr, one line each.
	Diagnostics []buildDiagnosticOut `json:"diagnostics"`
}

func newDeployCmd(cfg *cliConfig) *cobra.Command {
	var label, note, release, from string
	var noLabel, noPublish, asJSON bool
	c := &cobra.Command{
		Use:   "deploy --env <env> [--label <l> | --no-label] [--note <text>] | deploy --env <env> --release <version> --from <env>",
		Short: "Ship the project to an environment: the node builds the sources, releases package.json's version, and publishes a revision",
		Long: `Collects the project's sources (*.ts, README.md, package.json, prompts/*.md,
docs/), arbor.yaml's defaults and scope, and posts them to the environment's
node (POST /v1/admin/build with release: the node never takes built code).
The node builds them and releases package.json's version: the same sources
under a released version reuse the release; other sources under it are
refused (conflict.version_taken, exit 5), naming the lowest version to
release them as (the next patch, or the next line and what changed when the
contract changed); a contract change within a
version's line is refused with the version to release instead and what
changed (conflict.contract_changed); defaults that set what lives only in an
environment are refused (req.invalid.params, environment_only).

Then it publishes a revision of the release with the environment's settings
and moves --label (default latest; --no-label moves none; --no-publish stops
at the release). When the environment still lacks what the release needs,
the release has happened and the revision has not: each missing value is
printed with the commands that set it once for the environment (arbor
settings set <key>=<value> --env <env>, which stages it with the release,
then arbor draft publish --env <env>, which publishes the revision), and
the deploy exits 2.

Promotion by reference: --release <version> --from <env> fetches the released
sources of that version from the environment that has them
(GET …/releases/{version}/source) and the defaults it carries, builds them on
--env first, and refuses (conflict.digest_differs, exit 5) when this node's
build differs from the origin's: what was tested is what ships, or nothing
does. --json prints the result as one object.

The build's diagnostics go to stderr, one line each, and into --json's
diagnostics: a warning fails nothing (typecheck/skipped says the node found
no tsc, so the type check was not made; the publish's own checks still ran).

  arbor deploy --env test --note "the cheaper model"
  arbor deploy --env prod --release 1.4.0 --from test --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			if noLabel && cmd.Flags().Changed("label") {
				return domain.Invalid("--label or --no-label", domain.FieldDetail("label", "one_of", "give one of --label and --no-label"))
			}
			if (release == "") != (from == "") {
				return domain.Invalid("--release and --from go together", domain.FieldDetail("from", "required", "promotion names the version (--release) and the environment that has it (--from)"))
			}
			cl, tgt, err := cfg.nodeClient(cmd, p, cfg.Env)
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			res := deployResult{Env: tgt.Env, Host: tgt.Host, Warnings: []domain.Detail{}, Diagnostics: []buildDiagnosticOut{}}
			var rel buildReply
			if release != "" {
				rel, err = promote(cmd, cfg, p, cl, from, release, note)
				res.PromotedFrom = from
			} else {
				rel, err = releaseProject(cmd.Context(), cl, p, note)
			}
			for _, d := range rel.Diagnostics {
				fmt.Fprintln(errOut, d.String())
			}
			res.Diagnostics = append(res.Diagnostics, rel.Diagnostics...)
			if err != nil {
				explainBuildRefusal(errOut, err)
				return err
			}
			if !rel.OK {
				return domain.Invalid("the build failed; nothing was released", domain.FieldDetail("app", "build", fmt.Sprintf("%d diagnostics", len(rel.Diagnostics))))
			}
			res.App, res.Version, res.Contract = rel.app(), rel.Release.Version, rel.Release.Contract
			res.Reused, res.Package = rel.Release.Reused, rel.Release.Package
			if rel.Build != nil {
				res.Digest = rel.Build.Digest
			}
			if !asJSON {
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Deploying to %s:\n", tgt.Env)
				state := "released"
				if res.Reused {
					state = "already released"
				}
				fmt.Fprintf(out, "- bundle %s@%s (%s) - %s, %dms\n", res.App, res.Version, shortDigest(res.Digest), state, rel.DurationMS)
				if res.Package != nil {
					fmt.Fprintf(out, "- package %s@%s (%s)\n", res.Package.Name, res.Version, res.Package.Integrity)
				}
			}
			if noPublish {
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), res)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Not published: arbor settings set <key>=<value> --env %s stages a change with %s and arbor draft publish --env %s publishes its revision (or the console).\n", tgt.Env, res.Version, tgt.Env)
				return nil
			}
			lbl := label
			if noLabel {
				lbl = ""
			}
			rev, err := publishRevision(cmd.Context(), cl, res.App, res.Version, lbl)
			if err != nil {
				if !asJSON {
					fmt.Fprintf(errOut, "- bundle %s@%s is released on %s; its revision is not published:\n", res.App, res.Version, tgt.Env)
				}
				explainRequirements(errOut, err, tgt.Env)
				return err
			}
			res.Revision, res.RevisionReused, res.Warnings = rev.Revision.Number, rev.Reused, orNone(rev.Warnings)
			if rev.Label != nil {
				res.Label = rev.Label.Label
			}
			res.AppURL = tgt.Host + ui.Prefix + "apps/" + url.PathEscape(res.App) + "/r/" + strconv.Itoa(res.Revision)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			state := "OK"
			if rev.Reused {
				state = "unchanged"
			}
			fmt.Fprintf(out, "- revision %d (bundle %s@%s) - %s\n", res.Revision, res.App, res.Version, state)
			if res.Label != "" {
				fmt.Fprintf(out, "- %s -> %d\n", res.Label, res.Revision)
			}
			printWarnings(errOut, res.Warnings)
			fmt.Fprintf(out, "App: %s\n", res.AppURL)
			if res.Label == "" {
				fmt.Fprintf(out, "Move a label to it with `arbor label set latest --revision %d --env %s`.\n", res.Revision, tgt.Env)
			}
			return nil
		},
	}
	c.Flags().StringVar(&label, "label", catalog.LabelLatest, "the label to move to the new revision")
	c.Flags().BoolVar(&noLabel, "no-label", false, "publish the revision without moving a label (arbor label set moves one later)")
	c.Flags().BoolVar(&noPublish, "no-publish", false, "stop at the release: no revision, no label")
	c.Flags().StringVar(&note, "note", "", "the release's note")
	c.Flags().StringVar(&release, "release", "", "promote this released version from --from instead of building the project's sources")
	c.Flags().StringVar(&from, "from", "", "the environment that has the --release version")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return c
}

// releaseProject builds the project's sources on the node and releases
// package.json's version.
func releaseProject(ctx context.Context, cl *client, p *project, note string) (buildReply, error) {
	src, err := usecase.CollectBundleSources(p.Dir, "")
	if err != nil {
		return buildReply{}, err
	}
	return postBuild(ctx, cl, buildBody(usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Release: true, Note: note,
		Defaults: src.Defaults, Scope: src.Scope}))
}

// promote is promotion by reference: version's released sources from the
// environment from, built on cl's node first to compare digests, then
// released there with the defaults the origin carries.
func promote(cmd *cobra.Command, cfg *cliConfig, p *project, cl *client, from, version, note string) (buildReply, error) {
	ctx := cmd.Context()
	origin, _, err := cfg.nodeClient(cmd, p, from)
	if err != nil {
		return buildReply{}, err
	}
	// --server/--token name the target; the origin is always the project's
	if flagChanged(cmd, "server") || flagChanged(cmd, "token") {
		host, err := p.envHost(from)
		if err != nil {
			return buildReply{}, err
		}
		tok, err := readToken(p.Name, from)
		if err != nil {
			return buildReply{}, err
		}
		origin.server, origin.token = host, tok
	}
	app := url.PathEscape(p.Name)
	var src struct {
		App     string            `json:"app"`
		Version string            `json:"version"`
		Hash    string            `json:"hash"`
		Entry   string            `json:"entry"`
		Files   map[string]string `json:"files"`
	}
	if err := origin.do(ctx, "GET", "/v1/admin/apps/"+app+"/releases/"+url.PathEscape(version)+"/source", nil, &src); err != nil {
		return buildReply{}, err
	}
	var defaults json.RawMessage
	var doc catalog.SettingsDoc
	switch err := origin.do(ctx, "GET", "/v1/admin/apps/"+app+"/settings/"+string(catalog.SettingsDefaults), nil, &doc); {
	case err == nil:
		defaults = doc.Doc
	case !domain.HasCode(err, "not_found"):
		return buildReply{}, err
	}
	// the build alone first: its digest must be the origin's
	check, err := postBuild(ctx, cl, buildBody(usecase.BuildCmd{Entry: src.Entry, Files: src.Files}))
	if err != nil || !check.OK {
		return check, err
	}
	if check.Build == nil || check.Build.Digest != src.Hash {
		got := ""
		if check.Build != nil {
			got = check.Build.Digest
		}
		return buildReply{}, domain.New("conflict.digest_differs",
			fmt.Sprintf("%s@%s builds differently here than on %s: the toolchains differ, so this is not the build that was tested", p.Name, version, from)).
			WithDetails(domain.Detail{Field: "digest", Code: "origin", Message: "the build on " + from, Value: src.Hash},
				domain.Detail{Field: "digest", Code: "target", Message: "the build here", Value: got})
	}
	return postBuild(ctx, cl, buildBody(usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Version: version, Release: true, Note: note,
		Defaults: defaults, Scope: p.Scope}))
}

// publishedRevision is POST …/revisions' answer.
type publishedRevision struct {
	Revision struct {
		Number  int    `json:"number"`
		Release string `json:"release"`
	} `json:"revision"`
	Label *struct {
		Label    string `json:"label"`
		Revision int    `json:"revision"`
	} `json:"label"`
	Reused   bool            `json:"reused"`
	Warnings []domain.Detail `json:"warnings"`
}

// publishRevision publishes a revision of app's release version with the
// environment's settings, moving label ("" moves none). The node's check is
// strict: what the release needs and the settings lack refuses it
// (req.invalid.settings, a detail each).
func publishRevision(ctx context.Context, cl *client, app, version, label string) (publishedRevision, error) {
	var out publishedRevision
	err := cl.do(ctx, "POST", "/v1/admin/apps/"+url.PathEscape(app)+"/revisions", map[string]any{"release": version, "label": label}, &out)
	return out, err
}

// explainBuildRefusal prints what a refused release means and what to do.
func explainBuildRefusal(w io.Writer, err error) {
	de := domain.As(err)
	if de == nil {
		return
	}
	switch {
	case domain.HasCode(err, catalog.CodeVersionTaken):
		fmt.Fprintf(w, "refused: %s\n  A released version is never rebuilt with other sources.\n", de.Reason)
		named := false
		for _, d := range de.Details {
			switch d.Code {
			case "next":
				named = true
				fmt.Fprintf(w, "  Set package.json's version to %s or later.\n", d.Value)
			case "declaration_diff":
				fmt.Fprintln(w, "  The contract changed, so the version starts a new line:")
				var diff catalog.DeclarationDiff
				if json.Unmarshal([]byte(d.Value), &diff) == nil {
					printDeclDiff(w, diff)
				}
			}
		}
		if !named {
			fmt.Fprintln(w, "  Raise the version in package.json.")
		}
	case domain.HasCode(err, catalog.CodeContractChanged):
		fmt.Fprintf(w, "refused: %s\n", de.Reason)
		for _, d := range de.Details {
			switch d.Code {
			case "contract_changed":
				fmt.Fprintf(w, "  %s: set package.json's version to %s or later\n", d.Message, d.Value)
			case "declaration_diff":
				var diff catalog.DeclarationDiff
				if json.Unmarshal([]byte(d.Value), &diff) == nil {
					printDeclDiff(w, diff)
				}
			}
		}
	case domain.HasCode(err, "conflict.digest_differs"):
		fmt.Fprintf(w, "refused: %s\n", de.Reason)
		for _, d := range de.Details {
			fmt.Fprintf(w, "  %s: %s\n", d.Message, d.Value)
		}
	case domain.HasCode(err, "req.invalid"):
		for _, d := range de.Details {
			if d.Code == catalog.CodeEnvironmentOnly {
				fmt.Fprintf(w, "refused: %s may live only in an environment, never in arbor.yaml's defaults.\n  Remove it from arbor.yaml and set it once per environment: `arbor settings set %s=<value> --env <env>`, then `arbor draft publish --env <env>`\n",
					strings.TrimPrefix(d.Field, "defaults."), strings.TrimPrefix(d.Field, "defaults."))
			}
		}
	}
}

// printDeclDiff prints a declaration diff a section at a time.
func printDeclDiff(w io.Writer, d catalog.DeclarationDiff) {
	for _, s := range []struct {
		name string
		sec  catalog.DeclSection
	}{{"roots", d.Roots}, {"roles", d.Roles}, {"peers", d.Peers}, {"inputs", d.Inputs}, {"partition", d.Partition}, {"labels", d.Labels},
		{"vars", d.Vars}, {"imports", d.Imports}, {"models", d.Models}, {"kinds", d.Kinds},
		{"client tools", d.ClientTools}, {"client events", d.ClientEvents}, {"http", d.HTTP}, {"replies", d.Replies}} {
		for _, it := range s.sec.Added {
			fmt.Fprintf(w, "  + %s %s (%s)\n", s.name, it.Name, it.Desc)
		}
		for _, it := range s.sec.Removed {
			fmt.Fprintf(w, "  - %s %s (%s)\n", s.name, it.Name, it.Desc)
		}
		for _, ch := range s.sec.Changed {
			fmt.Fprintf(w, "  ~ %s %s: %s -> %s\n", s.name, ch.Name, ch.From, ch.To)
		}
	}
}

// explainRequirements prints, for a revision the settings refused, each
// missing value and the command that sets it once for the environment.
func explainRequirements(w io.Writer, err error, env string) {
	de := domain.As(err)
	if de == nil || !domain.HasCode(err, "req.invalid") {
		return
	}
	for _, d := range de.Details {
		if d.Field == "" {
			fmt.Fprintf(w, "- %s\n", d.Message)
			continue
		}
		fmt.Fprintf(w, "- %s is missing a value the bundle needs: %s (%s)\n", env, d.Field, d.Message)
		switch {
		case strings.HasPrefix(d.Field, "capability."):
			fmt.Fprintf(w, "  The node lacks or refuses the capability: its operator decides.\n")
		case strings.HasPrefix(d.Field, "prompt."):
			fmt.Fprintf(w, "  Put the prompt in %s's store, or ship it as prompts/<id>.md.\n", env)
		default:
			fmt.Fprintf(w, "  Set it once for this environment: `arbor settings set %s=<value> --env %s`, then `arbor draft publish --env %s`\n", d.Field, env, env)
		}
	}
}

// printWarnings prints a revision's warnings (what it did not block on).
func printWarnings(w io.Writer, ws []domain.Detail) {
	for _, d := range ws {
		fmt.Fprintf(w, "warning: %s: %s\n", d.Field, d.Message)
	}
}

func orNone(ds []domain.Detail) []domain.Detail {
	if ds == nil {
		return []domain.Detail{}
	}
	return ds
}

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// Seed directory layout: <dir>/NN-name/ with app.ts (the entry),
// settings.yaml (names the app), README.md (stored with the version for the
// UI), optional prompts/*.md (file prompts, shipped in the bundle), and an
// optional prompts.yaml mapping store prompt id -> text, put before the
// build as the override demo: the bundle ships its default, the store version is what settings may point at.
const (
	seedEntry        = "app.ts"
	seedSettingsFile = "settings.yaml"
	seedPromptsFile  = "prompts.yaml"
)

// seedDirPattern is a seed app directory's name: a number, a dash, a name.
var seedDirPattern = regexp.MustCompile(`^[0-9]+-[a-z0-9][a-z0-9-]*$`)

// seedOptions is one `arbor seed` run.
type seedOptions struct {
	Dir         string // the directory holding the NN-name app directories
	Only        string // one app: its directory name or its app name; "" = all
	Reset       bool   // terminate the app's running sessions first
	PromptsOnly bool   // put the store prompts and nothing else
	UIBase      string // the node's base URL, for the printed UI links
}

// seedApp is one app directory and the app its settings name.
type seedApp struct {
	Dir      string          // full path
	Name     string          // directory name (NN-name)
	App      string          // settings.app
	Settings json.RawMessage // settings.yaml as JSON: the app's environment document
	Err      error           // the settings could not be read
}

// seedApps lists the seed app directories under dir, ordered by name, with
// their settings read; with only, just the one whose directory or app name
// it is (not_found when none is).
func seedApps(dir, only string) ([]seedApp, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, domain.Invalid("cannot read the seed directory", domain.FieldDetail("dir", "io", err.Error()))
	}
	var out []seedApp
	for _, e := range entries {
		if !e.IsDir() || !seedDirPattern.MatchString(e.Name()) {
			continue
		}
		a := seedApp{Dir: filepath.Join(dir, e.Name()), Name: e.Name()}
		a.Settings, a.App, a.Err = arbor.ReadSettingsDoc(filepath.Join(a.Dir, seedSettingsFile))
		if a.Err == nil && a.App == "" {
			a.Err = domain.Invalid("settings file must name the app", domain.FieldDetail("name", "required", "name is required"))
		}
		if only != "" && only != a.Name && (a.App == "" || only != a.App) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if only != "" && len(out) == 0 {
		return nil, domain.New("not_found.seed_app", fmt.Sprintf("no seed app %q under %s (a directory name like 06-team, or an app name like seed-team)", only, dir))
	}
	if len(out) == 0 {
		return nil, domain.Invalid("no seed apps found", domain.FieldDetail("dir", "empty", "no NN-name directories under "+dir))
	}
	return out, nil
}

// runSeed seeds each app in order: reset (with --reset), store prompts,
// build and publish as latest, settings, and a second publish of the same
// sources so a revision snapshots those settings (model.md §6). The
// settings go after the first build so they are validated against the
// version just built (the boot path's order too).
// One line per app goes to out, diagnostics to errw. A failing app is
// reported and the loop moves on; the error at the end counts the failures.
// The node being unreachable stops the run.
func runSeed(ctx context.Context, c *client, opts seedOptions, out, errw io.Writer) error {
	apps, err := seedApps(opts.Dir, opts.Only)
	if err != nil {
		return err
	}
	width := 0
	for _, a := range apps {
		width = max(width, len(seedLabel(a)))
	}
	var failed []domain.Detail
	for _, a := range apps {
		line, err := seedOne(ctx, c, a, opts, errw)
		if err != nil {
			if domain.Category(err) == "unavailable" {
				return err
			}
			fmt.Fprintf(out, "%-*s  FAILED  %s\n", width, seedLabel(a), oneLine(err))
			failed = append(failed, domain.FieldDetail(a.Name, domain.CodeOf(err), oneLine(err)))
			continue
		}
		fmt.Fprintf(out, "%-*s  %s\n", width, seedLabel(a), line)
	}
	if len(failed) > 0 {
		return domain.Invalid(fmt.Sprintf("%d of %d seed apps failed", len(failed), len(apps)), failed...)
	}
	return nil
}

func seedLabel(a seedApp) string {
	if a.App != "" {
		return a.App
	}
	return a.Name
}

// seedOne seeds one app and returns its report: "v3  <ui link>".
func seedOne(ctx context.Context, c *client, a seedApp, opts seedOptions, errw io.Writer) (string, error) {
	if a.Err != nil {
		return "", a.Err
	}
	app := url.PathEscape(a.App)
	if opts.Reset && !opts.PromptsOnly {
		n, err := seedReset(ctx, c, a.App)
		if err != nil {
			return "", fmt.Errorf("reset: %w", err)
		}
		if n > 0 {
			fmt.Fprintf(errw, "%s: terminated %d running sessions\n", a.App, n)
		}
	}
	prompts, err := readSeedPrompts(filepath.Join(a.Dir, seedPromptsFile))
	if err != nil {
		return "", err
	}
	for _, id := range sortedKeys(prompts) {
		if err := c.do(ctx, "PUT", "/v1/admin/apps/"+app+"/prompts/"+url.PathEscape(id), map[string]string{"text": prompts[id]}, nil); err != nil {
			return "", fmt.Errorf("prompt %s: %w", id, err)
		}
	}
	if opts.PromptsOnly {
		return fmt.Sprintf("%d store prompts", len(prompts)), nil
	}

	src, err := usecase.CollectBundleSources(a.Dir, seedEntry)
	if err != nil {
		return "", err
	}
	body := map[string]any{"app": a.App, "entry": src.Entry, "files": src.Files, "publish": true, "label": "latest",
		"dev": usecase.DevUnlessVersioned(src.Files)}
	if src.Defaults != nil {
		body["defaults"] = src.Defaults
	}
	if src.Scope != "" {
		body["scope"] = src.Scope
	}
	var res struct {
		OK          bool `json:"ok"`
		Diagnostics []struct {
			File     string `json:"file"`
			Line     int    `json:"line"`
			Col      int    `json:"col"`
			Message  string `json:"message"`
			Severity string `json:"severity"`
		} `json:"diagnostics"`
		Published *struct {
			Version string `json:"version"`
		} `json:"published"`
	}
	if err := c.do(ctx, "POST", "/v1/admin/build", body, &res); err != nil {
		return "", fmt.Errorf("build: %w", err)
	}
	for _, d := range res.Diagnostics {
		fmt.Fprintf(errw, "%s: %s/%s:%d:%d: %s: %s\n", a.App, a.Name, d.File, d.Line, d.Col, d.Severity, d.Message)
	}
	if !res.OK || res.Published == nil {
		return "", domain.Invalid(fmt.Sprintf("the build failed (%d diagnostics); nothing was published", len(res.Diagnostics)))
	}

	var putRes struct {
		Warnings []domain.Detail `json:"warnings"`
	}
	if err := c.do(ctx, "PUT", "/v1/admin/apps/"+app+"/settings/environment", a.Settings, &putRes); err != nil {
		return "", fmt.Errorf("settings: %w", err)
	}
	for _, w := range putRes.Warnings {
		fmt.Fprintf(errw, "%s: settings warning: %s: %s\n", a.App, w.Field, w.Message)
	}
	// A session runs a revision's settings snapshot, never the live row
	// (model.md §6 "Builds, releases, revisions"), and stage i publishes a
	// revision only with a build: publishing the same sources again reuses
	// the build and the release and snapshots the settings just put.
	if err := c.do(ctx, "POST", "/v1/admin/build", body, nil); err != nil {
		return "", fmt.Errorf("publish the settings: %w", err)
	}
	return fmt.Sprintf("%s  %sapps/%s", res.Published.Version, httpapi.ConsoleURL(opts.UIBase), app), nil
}

// seedReset terminates the app's running sessions, a page at a time, and
// returns how many. There is no "terminate all for an app" route, so it
// lists and terminates each; a pass that finds only sessions it already
// terminated (still closing) ends it.
func seedReset(ctx context.Context, c *client, app string) (int, error) {
	done := map[string]bool{}
	for {
		var page struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
		}
		q := url.Values{"app": {app}, "status": {"running"}, "limit": {"1000"}}
		if err := c.do(ctx, "GET", "/v1/sessions?"+q.Encode(), nil, &page); err != nil {
			return len(done), err
		}
		fresh := 0
		for _, s := range page.Sessions {
			if done[s.ID] {
				continue
			}
			if err := c.do(ctx, "DELETE", sessionPath(app, s.ID, ""), nil, nil); err != nil && !domain.HasCode(err, "not_found") {
				return len(done), err
			}
			done[s.ID] = true
			fresh++
		}
		if fresh == 0 {
			return len(done), nil
		}
	}
}

// readSeedPrompts reads a prompts.yaml (store prompt id -> text); a missing
// file is no prompts.
func readSeedPrompts(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Invalid("cannot read prompts", domain.FieldDetail(seedPromptsFile, "io", err.Error()))
	}
	var prompts map[string]string
	if err := yaml.Unmarshal(raw, &prompts); err != nil {
		return nil, domain.Invalid(seedPromptsFile+" maps a store prompt id to its text", domain.FieldDetail(seedPromptsFile, "format.yaml", err.Error()))
	}
	return prompts, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// oneLine is an error's message with its details, on one line.
func oneLine(err error) string {
	msg := err.Error()
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			msg += "; " + d.Message
		}
	}
	return strings.ReplaceAll(msg, "\n", " ")
}

// newSeedCmd is `arbor seed`: publish the example apps under examples/seed
// to a node over the API.
func newSeedCmd(cfg *cliConfig) *cobra.Command {
	opts := seedOptions{}
	c := &cobra.Command{
		Use:   "seed [--dir examples/seed] [--only 06-team|seed-team] [--reset] [--prompts]",
		Short: "Publish the seed example apps to a node: store prompts, build from sources as latest, settings",
		Long: `For each NN-name directory under --dir, in name order:

  1. with --reset, terminate the app's running sessions (settings are
     overwritten, not deleted: there is no delete route);
  2. put each store prompt in prompts.yaml (id: text) with
     PUT /v1/admin/apps/{app}/prompts/{id} (an unchanged text is reused);
  3. send app.ts and the other .ts sources, README.md and prompts/*.md to
     POST /v1/admin/build with publish=true and label latest;
  4. put settings.yaml (which names the app) as the app's environment
     document with PUT /v1/admin/apps/{app}/settings/environment, validated
     against the new version;
  5. publish the same sources again: the build and release are reused and
     a revision snapshots the settings (sessions run a revision's settings,
     never the live record).

One line per app: "<app>  v<N>  <server>/ui/apps/<app>". Diagnostics go to
stderr. A failing app is reported and the run moves on to the next; the
exit code is non-zero when any failed. --only takes a directory name
(06-team) or an app name (seed-team). --prompts puts the store prompts and
does nothing else.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl := cfg.operatorClient(cmd)
			opts.UIBase = cl.server
			return runSeed(cmd.Context(), cl, opts, os.Stdout, os.Stderr)
		},
	}
	c.Flags().StringVar(&opts.Dir, "dir", filepath.Join("examples", "seed"), "the directory of NN-name app directories")
	c.Flags().StringVar(&opts.Only, "only", "", "seed just this app: a directory name (06-team) or an app name (seed-team)")
	c.Flags().BoolVar(&opts.Reset, "reset", false, "terminate the app's running sessions first")
	c.Flags().BoolVar(&opts.PromptsOnly, "prompts", false, "put the store prompts (prompts.yaml) only: no build, no settings")
	return c
}

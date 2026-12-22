package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/ui"
	"github.com/loaapp/arbor/usecase"
)

// newDevCmd is `arbor dev`: the project's local node
// (docs/2026-10-10-design-application.md §7), disposable and the project's npm
// registry.
func newDevCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "dev",
		Short: "The project's local node: watch (build and publish on every change), reset (wipe it), token (a participant's token on a --dev node)",
		Long: `The local environment is a node of the project's own: SQLite under
~/.arbor/projects/<name>/, the local authenticator (this machine needs no
token), an in-memory ephemeral store, the console at /ui/ and the npm
registry at /npm/, on the project's port (dev watch's --port, ARBOR_DEV_PORT
or arbor.yaml's dev.port, default 8787, recorded in .arbor/port; every other
command reads ARBOR_DEV_PORT, then .arbor/port, then dev.port, then 8787).
Its revisions are disposable: arbor dev reset
wipes it and .arbor/port.`,
	}
	c.AddCommand(newDevWatchCmd(cfg), newDevResetCmd(), newDevCloneCmd(), newDevTokenCmd(cfg))
	return c
}

// devBuild is one build arbor dev watch published, as it prints it.
type devBuild struct {
	OK       bool   `json:"ok"`
	App      string `json:"app,omitempty"`
	Version  string `json:"version,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Revision int    `json:"revision,omitempty"`
	// Reused: the sources built the newest dev build's digest, so its
	// release was reused (and its revision, unless the settings moved).
	Reused      bool                 `json:"reused"`
	Label       string               `json:"label,omitempty"`
	Package     string               `json:"package,omitempty"`
	AppURL      string               `json:"app_url,omitempty"`
	Registry    string               `json:"registry,omitempty"`
	NpmrcOK     bool                 `json:"npmrc_ok"`
	DurationMS  int64                `json:"duration_ms"`
	Diagnostics []buildDiagnosticOut `json:"diagnostics"`
	// Warnings are the revision's publish warnings (catalog.Revision's
	// Requirements, what `arbor revision get` shows), read after a publish.
	Warnings []domain.Detail `json:"warnings"`
}

// buildDiagnosticOut is a build diagnostic as the CLI prints it.
type buildDiagnosticOut struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Code     string `json:"code,omitempty"`
}

func (d buildDiagnosticOut) String() string {
	return fmt.Sprintf("%s:%d:%d: %s: %s", d.File, d.Line, d.Col, d.Severity, d.Message)
}

func newDevWatchCmd(cfg *cliConfig) *cobra.Command {
	var port int
	var once, asJSON, verbose bool
	c := &cobra.Command{
		Use:   "watch [--once] [--port <n>]",
		Short: "Start the local node if it is not running, build and publish a prerelease on every change, print the app and package URLs",
		Long: `Starts the project's local node in this process when nothing answers
/healthz on its port (--port, else ARBOR_DEV_PORT, else arbor.yaml's dev.port,
else 8787; .arbor/port records it for the other commands on every start),
then builds the project from its sources and publishes a dev prerelease
(<package.json version>-dev.N) under latest, and prints the app's console
page, its package and the registry. Then it polls the project's files every
500ms and rebuilds on a change, printing the diagnostics of a build that
fails and the version of one that lands. When a node already answers on the
port, it builds there (POST /v1/admin/build) instead.

The node it starts runs in development mode (as arbor serve --dev: an
operator may fork a session, act as a participant and mint a participant's
token with arbor dev token), since the project's own node is never
production. It warns when the project's .npmrc does not map the package's
scope to this node's registry (arbor npm setup writes it), and when
package.json's version is already released as a plain version on the node
(its dev builds sort below that release, and arbor deploy of it is refused:
bump package.json). Sources that build the newest dev build again reuse it,
and the line says "unchanged: rN". Each revision's publish warnings (a model
role no setting maps, say) print under its line, the unchanged one's too.
arbor.yaml's dev: block is read at the start only: when it changes while the
watch runs, one line names the changed keys and says to restart. --once builds and publishes once and
exits. Ctrl-C stops the node when this process started it.

--ui-dev (or dev.ui) proxies the console (/ui/) of the node this process
starts to a Vite dev server (make web-dev in Arbor's checkout); a node that
already answers on the port serves its own console.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			// the port is the flag, ARBOR_DEV_PORT, dev.port, then 8787;
			// never .arbor/port, which records it for the other commands
			if err := applyDevBlock(cmd, p.Dev); err != nil {
				return err
			}
			if port <= 0 || port > 65535 {
				return domain.Invalid("not a port", domain.FieldDetail("port", "range", strconv.Itoa(port)))
			}
			if err := p.recordLocalPort(port); err != nil {
				return err
			}
			host := localHost(port)
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()

			publish := func(ctx context.Context, cmdb usecase.BuildCmd) (devBuild, error) {
				return publishOverHTTP(ctx, &client{server: host, http: http.DefaultClient}, cmdb)
			}
			answer := probeNode(ctx, host)
			if answer == probeForeign {
				return domain.New(codeNotArbor, fmt.Sprintf("port %d is held by something that is not an Arbor node (%s%s answers 200 without Server: %s…): stop it, or choose another port (--port, dev.port in arbor.yaml)",
					port, host, httpapi.HealthPath, httpapi.ServerHeaderPrefix))
			}
			if answer == probeNone {
				a, stop, err := cfg.startLocalNode(ctx, cmd, p, port, verbose)
				if err != nil {
					return err
				}
				defer stop()
				fmt.Fprintf(cmd.ErrOrStderr(), "local node: %s (data in %s)\n", host, a.Cfg.DataDir)
				if line := typecheckLine(a.Node.Reflection().Typecheck, a.Install); line != "" {
					fmt.Fprintln(cmd.ErrOrStderr(), line)
				}
				if a.Cfg.UIDev != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "Console: %s%s (proxied to %s)\n", host, ui.Prefix, a.Cfg.UIDev)
				}
				svc := domain.WithIdentity(ctx, domain.ServiceIdentity("arbor-dev"))
				publish = func(_ context.Context, cmdb usecase.BuildCmd) (devBuild, error) {
					res, err := a.Build.Do(svc, cmdb)
					if err != nil {
						return devBuild{}, err
					}
					return devBuildOf(res), nil
				}
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "local node: %s (already running)\n", host)
			}

			build := func() (devBuild, error) {
				src, err := usecase.CollectBundleSources(p.Dir, "")
				if err != nil {
					return devBuild{}, err
				}
				b, err := publish(ctx, usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Release: true, Dev: true,
					Label: "latest", Defaults: src.Defaults, Scope: src.Scope})
				if err != nil {
					return b, err
				}
				b.Label = "latest"
				if b.App != "" {
					b.AppURL = host + ui.Prefix + "apps/" + b.App
				}
				b.Registry = host + httpapi.RegistryPrefix
				b.NpmrcOK = npmrcMaps(p, host)
				b.Warnings = revisionWarnings(ctx, &client{server: host, http: http.DefaultClient}, b, cmd.ErrOrStderr())
				if w := releasedBaseWarning(ctx, &client{server: host, http: http.DefaultClient}, b); w != "" {
					fmt.Fprintln(cmd.ErrOrStderr(), w)
				}
				return b, nil
			}
			report := func(b devBuild, err error) error {
				for _, d := range b.Diagnostics {
					fmt.Fprintln(cmd.ErrOrStderr(), d.String())
				}
				if err == nil && !b.OK {
					err = domain.Invalid("the build failed; nothing was published", domain.FieldDetail("app", "build", fmt.Sprintf("%d diagnostics", len(b.Diagnostics))))
				}
				if err != nil {
					return err
				}
				if !b.NpmrcOK {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: .npmrc does not map %s to this node (%s:registry=%s): run arbor npm setup\n", p.scope(), p.scope(), b.Registry)
				}
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), b)
				}
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Building: %s@%s (%s) - OK, %dms\n", b.App, b.Version, shortDigest(b.Digest), b.DurationMS)
				// an unchanged build prints the warnings too: the revision it
				// points at still has them, and the builder has not fixed them
				if b.Reused {
					fmt.Fprintf(out, "Deploying to local:\n- unchanged: r%d (the sources build %s again)\n", b.Revision, b.Version)
				} else {
					fmt.Fprintf(out, "Deploying to local:\n- revision %d - OK\n", b.Revision)
				}
				for _, w := range b.Warnings {
					fmt.Fprintf(out, "  warning: %s: %s\n", w.Field, w.Message)
				}
				fmt.Fprintf(out, "- latest -> %d\n", b.Revision)
				fmt.Fprintf(out, "App: %s\n", b.AppURL)
				if b.Package != "" {
					fmt.Fprintf(out, "Package: %s@%s\n", b.Package, b.Version)
				}
				fmt.Fprintf(out, "Registry: %s\n", b.Registry)
				return nil
			}

			if once {
				b, err := build()
				return report(b, err)
			}
			last := ""
			tick := cfg.devTick
			if tick == nil {
				t := time.NewTicker(500 * time.Millisecond)
				defer t.Stop()
				tick = t.C
			}
			devSeen := p.Dev
			for {
				devSeen = noteDevChange(cmd.ErrOrStderr(), p.Dir, devSeen)
				fp, err := projectFingerprint(p.Dir)
				if err == nil && fp != last {
					last = fp
					b, err := build()
					if err := report(b, err); err != nil {
						printError(cmd.ErrOrStderr(), err, asJSON)
					} else if !asJSON {
						fmt.Fprintln(cmd.OutOrStdout(), "Watching for changes...")
					}
				}
				select {
				case <-ctx.Done():
					return nil
				case <-tick:
				}
			}
		},
	}
	c.Flags().IntVar(&port, "port", defaultLocalPort, "the local node's port (env ARBOR_DEV_PORT, then arbor.yaml's dev.port; recorded in .arbor/port for the other commands)")
	c.Flags().BoolVar(&once, "once", false, "build and publish once, then exit")
	c.Flags().BoolVar(&asJSON, "json", false, "print each build as JSON")
	c.Flags().BoolVar(&verbose, "verbose", false, "the local node's logs on stderr")
	addUIDevFlag(c, cfg)
	addBootAppFlags(c, cfg)
	addModelFlags(c, cfg)
	return c
}

// revisionWarnings reads the publish warnings of the revision b published:
// one GET of the revision, since the build's answer does not carry them
// (the publish happens inside the build use case). A read that fails is a
// line on errOut, never a failed publish: the revision is there.
func revisionWarnings(ctx context.Context, cl *client, b devBuild, errOut io.Writer) []domain.Detail {
	if b.App == "" || b.Revision == 0 {
		return []domain.Detail{}
	}
	var rev struct {
		Revision struct {
			Requirements []domain.Detail `json:"requirements"`
		} `json:"revision"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(b.App)+"/revisions/"+strconv.Itoa(b.Revision), nil, &rev); err != nil {
		fmt.Fprintf(errOut, "warning: r%d's publish warnings could not be read: %s\n", b.Revision, err)
		return []domain.Detail{}
	}
	return orNone(rev.Revision.Requirements)
}

// devBlockPaths is arbor.yaml's dev block as the flat paths dev watch names its
// keys by ("model.name", "port"), each with its value as written.
func devBlockPaths(d devBlock) map[string]string {
	return map[string]string{
		"port":               strconv.Itoa(d.Port),
		"ui":                 d.UI,
		"model.name":         d.Model.Name,
		"model.api":          d.Model.API,
		"model.base_url":     d.Model.BaseURL,
		"model.idle_timeout": d.Model.IdleTimeout,
		"cors":               strings.Join(d.CORS, ","),
	}
}

// noteDevChange is the watch loop's look at arbor.yaml's dev block, which
// dev watch reads only at its start: when the block on disk differs from
// seen, one line on w names the keys that changed and says to restart, and
// the block on disk is the new seen (so it prints once per change, not on
// every rebuild). A file that does not load leaves seen as it was: the
// build reports it. Nothing is applied and nothing restarts.
func noteDevChange(w io.Writer, dir string, seen devBlock) devBlock {
	p, err := loadProject(dir)
	if err != nil {
		return seen
	}
	was, now := devBlockPaths(seen), devBlockPaths(p.Dev)
	var changed []string
	for _, k := range sortedMapKeys(now) {
		if was[k] != now[k] {
			changed = append(changed, k)
		}
	}
	if len(changed) > 0 {
		fmt.Fprintf(w, "dev: %s changed in %s; restart arbor dev watch to apply it\n", strings.Join(changed, ", "), usecase.ProjectFile)
	}
	return p.Dev
}

// typecheckLine is the one plain line dev watch prints at its start: whether
// builds will be type-checked, from the node's reflection (the one search
// the node made at boot, not another). The tsc's version is learned in the
// background, so a line printed first may name the tsc without it, and says
// so. Off, it gives the remedy that fits the install. Empty when the node
// reflected none.
func typecheckLine(tc *domain.NodeTypecheck, install build.Install) string {
	switch {
	case tc == nil:
		return ""
	case tc.TSC == nil:
		return "type check: off: no tsc found; run " + install.TSCRemedy()
	case !tc.Available:
		return fmt.Sprintf("type check: off: the tsc at %s did not run: %s", tc.TSC.Path, tc.Reason)
	case tc.TSC.Version == "":
		return fmt.Sprintf("type check: on (tsc found at %s; its version is not read yet)", tc.TSC.Path)
	}
	line := "type check: on (tsc " + strings.TrimPrefix(tc.TSC.Version, "Version ")
	if build.SDKTypeScriptMismatch(tc.TSC.Version) != "" {
		line += "; the SDK is checked against TypeScript " + build.SDKTypeScript + ", so type errors may differ"
	}
	return line + ")"
}

// localNodeConfig is the project's local node: SQLite under dataDir, the
// local authenticator, loopback on port, no TLS, and development mode
// (arbor.Config.Dev: forking, acting as a participant, a participant's
// token from POST /v1/dev/tokens; field report 10, 2026-10-28), since the
// project's own node is never production.
func (cfg *cliConfig) localNodeConfig(p *project, dataDir string, port int) arbor.Config {
	nodeCfg := cfg.bootConfig()
	nodeCfg.InMemory = false
	nodeCfg.Store = "sqlite"
	nodeCfg.DataDir = dataDir
	nodeCfg.ArtifactDir = ""
	nodeCfg.Ephemeral = "memory"
	nodeCfg.Auth = "local,jwt"
	nodeCfg.Listen = "127.0.0.1:" + strconv.Itoa(port)
	nodeCfg.TLS = "off"
	nodeCfg.TLSCert, nodeCfg.TLSKey = "", ""
	nodeCfg.UIDev = cfg.UIDev
	nodeCfg.Dev = true
	nodeCfg.Project = p.Name
	if nodeCfg.NodeID == "" {
		nodeCfg.NodeID = "dev-" + p.Name
	}
	return nodeCfg
}

// startLocalNode starts the project's local node in this process, as
// arbor serve would, with its data under ~/.arbor/projects/<name>/ on the
// project's port, and waits until it answers /healthz. stop ends it.
func (cfg *cliConfig) startLocalNode(ctx context.Context, cmd *cobra.Command, p *project, port int, verbose bool) (*arbor.App, func(), error) {
	hdrs, err := parseModelHeaders(cfg.modelHeaderPairs)
	if err != nil {
		return nil, nil, err
	}
	cfg.ModelHeaders = hdrs
	dataDir, err := localDataDir(p.Name)
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, nil, domain.Internal("create the local node's data directory", err)
	}
	nodeCfg := cfg.localNodeConfig(p, dataDir, port)
	nodeCfg.SetupOut = cmd.ErrOrStderr()
	if verbose {
		nodeCfg.LogWriter = os.Stderr
	}
	a, err := cfg.newNode(ctx, nodeCfg)
	if err != nil {
		return nil, nil, err
	}
	nodeCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- a.Run(nodeCtx) }()
	stop := func() {
		cancel()
		<-done
	}
	host := localHost(port)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(60 * time.Second)
	defer deadline.Stop()
	for !healthy(ctx, host) {
		select {
		case err := <-done:
			cancel()
			if err == nil {
				err = domain.New("unavailable.local_node", "the local node stopped before it answered")
			}
			return nil, nil, err
		case <-deadline.C:
			stop()
			return nil, nil, domain.New("unavailable.local_node", "the local node did not answer "+host+httpapi.HealthPath+" within a minute")
		case <-ctx.Done():
			stop()
			return nil, nil, ctx.Err()
		case <-tick.C:
		}
	}
	return a, stop, nil
}

// healthy reports whether an Arbor node answers /healthz at host.
func healthy(ctx context.Context, host string) bool {
	return probeNode(ctx, host) == probeArbor
}

// probe is what answers /healthz at a host.
type probe int

const (
	probeNone    probe = iota // nothing answers, or not a 200
	probeArbor                // a 200 with Server: arbor/<version>: an Arbor node
	probeForeign              // a 200 from something that is not an Arbor node
)

// probeNode asks host's /healthz who answers: an Arbor node says so in its
// Server header (httpapi.ServerHeaderPrefix).
func probeNode(ctx context.Context, host string) probe {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, host+httpapi.HealthPath, nil)
	if err != nil {
		return probeNone
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return probeNone
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	switch {
	case res.StatusCode != http.StatusOK:
		return probeNone
	case strings.HasPrefix(res.Header.Get("Server"), httpapi.ServerHeaderPrefix):
		return probeArbor
	default:
		return probeForeign
	}
}

// devBuildOf is a build result as dev watch prints it.
func devBuildOf(res usecase.BuildResult) devBuild {
	b := devBuild{OK: res.OK, DurationMS: res.Duration.Milliseconds(), Diagnostics: []buildDiagnosticOut{}}
	for _, d := range res.Diagnostics {
		b.Diagnostics = append(b.Diagnostics, buildDiagnosticOut{File: d.File, Line: d.Line, Col: d.Col, Message: d.Message, Severity: d.Severity, Code: d.Code})
	}
	if res.Build != nil {
		b.Digest = res.Build.Digest
	}
	if res.Release != nil {
		b.Version = res.Release.Version
		b.Package = res.Release.Package.Name
		b.Reused = res.Release.Reused
	}
	if res.Published != nil {
		b.App, b.Revision = res.Published.App, res.Published.Revision
	}
	return b
}

// publishOverHTTP is the dev build through a node that already runs
// (POST /v1/admin/build).
func publishOverHTTP(ctx context.Context, cl *client, cmd usecase.BuildCmd) (devBuild, error) {
	out, err := postBuild(ctx, cl, buildBody(cmd))
	if err != nil {
		return devBuild{}, err
	}
	b := devBuild{OK: out.OK, DurationMS: out.DurationMS, Diagnostics: out.Diagnostics, App: out.app()}
	if out.Build != nil {
		b.Digest = out.Build.Digest
	}
	if out.Release != nil {
		b.Version = out.Release.Version
		b.Reused = out.Release.Reused
		if out.Release.Package != nil {
			b.Package = out.Release.Package.Name
		}
	}
	if out.Published != nil {
		b.Revision = out.Published.Revision
	}
	return b, nil
}

// releasedBaseWarning is dev watch's warning when the dev build's base
// (package.json's version) is already released as a plain version on the
// node: every dev build of it sorts below that release, so the newest
// release is not the code being watched, and arbor deploy of the same
// version is conflict.version_taken. "" when there is nothing to say, or
// the releases cannot be read (the build itself succeeded).
func releasedBaseWarning(ctx context.Context, cl *client, b devBuild) string {
	base, _, ok := domain.IsDevVersion(b.Version)
	if !ok || b.App == "" {
		return ""
	}
	var got struct {
		Releases []struct {
			Version   string `json:"version"`
			Revisions []int  `json:"revisions"`
		} `json:"releases"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+url.PathEscape(b.App)+"/releases", nil, &got); err != nil {
		return ""
	}
	for _, r := range got.Releases {
		if r.Version != base {
			continue
		}
		where := "on this node"
		if n := len(r.Revisions); n > 0 {
			where = fmt.Sprintf("on this node (r%d)", r.Revisions[n-1])
		}
		return fmt.Sprintf("warning: %s is released %s; dev builds %s-dev.N sort below it and `arbor deploy` will refuse it: bump package.json", base, where, base)
	}
	return ""
}

// npmrcMaps reports whether the project's .npmrc maps its scope to the
// registry at host.
func npmrcMaps(p *project, host string) bool {
	f, err := os.Open(filepath.Join(p.Dir, ".npmrc"))
	if err != nil {
		return false
	}
	defer f.Close()
	want := p.scope() + ":registry=" + host + httpapi.RegistryPrefix
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == want {
			return true
		}
	}
	return false
}

// projectFingerprint is a hash of what a build of the project reads: the
// files that travel and arbor.yaml.
func projectFingerprint(dir string) (string, error) {
	src, err := usecase.CollectBundleSources(dir, "")
	if err != nil {
		// an unreadable project changes too: hash the error, so a fix rebuilds
		h := sha256.Sum256([]byte(err.Error()))
		return hex.EncodeToString(h[:]), nil
	}
	h := sha256.New()
	for _, p := range sortedMapKeys(src.Files) {
		fmt.Fprintf(h, "%s\x00%d\x00%s\x00", p, len(src.Files[p]), src.Files[p])
	}
	raw, _ := json.Marshal(src.Defaults)
	fmt.Fprintf(h, "defaults\x00%s\x00scope\x00%s", raw, src.Scope)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// shortDigest is a digest's first characters, as the scenario prints it.
func shortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 8 {
		return d[:8] + "…"
	}
	return d
}

func newDevResetCmd() *cobra.Command {
	var force, asJSON bool
	c := &cobra.Command{
		Use:   "reset --yes [--force]",
		Short: "Delete the local node's data (its database and blobs, ~/.arbor/projects/<name>/) and .arbor/port",
		Long: `Deletes ~/.arbor/projects/<name>/: the local node's SQLite database, its blobs
and everything it published, and .arbor/port, so a stale port cannot
outlive the node. The next arbor dev watch starts empty. A node
answering on the project's port is refused (conflict.node_running): stop it
first, or pass --force to delete under it anyway. --json prints what was
deleted as one object.

  arbor dev reset --yes
  arbor dev reset --yes --force --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			dir, err := localDataDir(p.Name)
			if err != nil {
				return err
			}
			host := localHost(p.localPort())
			if healthy(cmd.Context(), host) {
				if !force {
					return domain.Conflict("conflict.node_running", "a node answers on "+host+": stop arbor dev watch first, or pass --force").WithRetryable(false)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: a node answers on %s; deleting its data under it\n", host)
			}
			_, statErr := os.Stat(dir)
			if err := os.RemoveAll(dir); err != nil {
				return domain.Internal("delete "+dir, err)
			}
			if err := p.clearLocalPort(); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"deleted": dir, "existed": statErr == nil})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "local: deleted %s\n", dir)
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "delete even though a node answers on the port")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return destructive(c, func(*cobra.Command, []string) string {
		return "delete this project's local node data (its database and blobs under ~/.arbor/projects/<name>/) and .arbor/port"
	})
}

// newDevTokenCmd is `arbor dev token`: a participant's token minted by a
// development node (POST /v1/dev/tokens, field report 2026-10-28
// finding 10), so one person can be several participants.
func newDevTokenCmd(cfg *cliConfig) *cobra.Command {
	var subject, audience, name string
	var asJSON bool
	c := &cobra.Command{
		Use:   "token --subject <s> --audience <a> [--name <n>] [--json]",
		Short: "Mint a participant's token on a --dev node; prints the token alone on stdout",
		Long: `Asks the node for a participant's token (POST /v1/dev/tokens): subject
--subject, audience --audience (any but the reserved anonymous, service and
authenticated), holding sessions:create, sessions:read and sessions:write
and no admin scope (the node's audience map may add to them, as for any
token). With no --subject the subject is made of --name (dev-<name>). Only
a node running --dev mints one (auth.forbidden otherwise; arbor dev watch's
node always does; arbor serve needs --dev or ARBOR_DEV=1), and only for an
operator with admin:write. Then
join a session as that participant with the token (arbor session join
--token ...), or paste it into the console's token dialog. The token
alone is printed on stdout (TOKEN=$(arbor dev token ...)); --json prints
the route's body: {token, subject, audience}.

  arbor dev token --subject pat --audience customer
  arbor dev token --name "Sam Helper" --audience employee --json | jq -r .token`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]any{"audience": audience}
			for k, v := range map[string]string{"subject": subject, "name": name} {
				if v != "" {
					body[k] = v
				}
			}
			var out struct {
				Token    string `json:"token"`
				Subject  string `json:"subject"`
				Audience string `json:"audience"`
			}
			if err := cfg.operatorClient(cmd).do(cmd.Context(), "POST", "/v1/dev/tokens", body, &out); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintln(cmd.OutOrStdout(), out.Token)
			return nil
		},
	}
	c.Flags().StringVar(&subject, "subject", "", "the participant's subject (default: dev-<name>)")
	c.Flags().StringVar(&audience, "audience", "", "the participant's audience (required; not anonymous, service or authenticated)")
	c.Flags().StringVar(&name, "name", "", "a display name; makes the subject when --subject is absent")
	addJSONFlag(c, &asJSON, "print the route's body: {token, subject, audience}")
	_ = c.MarkFlagRequired("audience")
	return c
}

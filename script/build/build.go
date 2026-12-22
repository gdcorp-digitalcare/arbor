// Package build turns an app directory into a bundle: it bundles the
// TypeScript entry with the esbuild Go API into one IIFE defining the global
// __arbor_app, evaluates it in the Sobek sandbox to extract the manifest, and
// hashes the result, with an external source map beside it. It mirrors
// sdk/bin/arbor-build.mjs so a Go test (and `arbor build`, and every
// build the node runs: POST /v1/admin/build, --app at boot) need no node at
// all; tsc is run when it can be found.
package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/tsgen"
)

// Options select what to build.
type Options struct {
	Dir   string // app directory (holds tsconfig.json and the entry)
	Entry string // entry file relative to Dir; default app.ts
	// SDK, when set, aliases "@arbor/sdk" to this path (the sdk directory or
	// its src/index.ts) for apps that do not map it through tsconfig paths.
	// With Typecheck and no tsconfig.json in Dir it also lets tsc run, over
	// a generated tsconfig that maps the SDK the same way.
	SDK string
	// Typecheck runs tsc --noEmit when a tsc can be found (node_modules/.bin
	// walking up from Dir, then the SDK's, then BinDirs). Missing tsc is a
	// warning diagnostic (CodeTypecheckSkipped), not an error.
	Typecheck bool
	Stderr    io.Writer // tsc output; nil = discard
	// BinDirs are the directories looked in for tsc after the app's and the
	// SDK's node_modules; nil is DefaultBinDirs (PATH's, then Homebrew's).
	BinDirs func() []string
	// Install is how the node was installed, which words the remedy the
	// skipped check's message gives for a missing tsc; the zero value is any
	// other install (npm's).
	Install Install
}

// Severity of a Diagnostic.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// The codes of the stages that are not lint rules (a lint diagnostic's code
// is its rule, a tsc diagnostic's its "TS<n>").
const (
	CodeEsbuild  = "esbuild"  // esbuild could not bundle the sources
	CodeManifest = "manifest" // the bundle's manifest did not evaluate or validate
	CodeTSC      = "tsc"      // tsc failed without a located diagnostic
	// CodePromptFileName: a file under prompts/ whose name is not a prompt id.
	CodePromptFileName = "prompts/file-name"
	// CodeTypecheckSkipped: the type check was asked for and not made (no
	// tsc found, or no tsconfig.json and no SDK path to generate one over).
	// Always a warning: the build goes on, and the publish's own checks
	// still run.
	CodeTypecheckSkipped = "typecheck/skipped"
)

// Diagnostic is one message from a stage of the build, located in a source
// file when the stage knows where. Line and Col are 1-based; 0 means the
// stage had no position (a manifest that failed validation, say). File is
// relative to the app directory.
type Diagnostic struct {
	File     string
	Line     int
	Col      int
	Message  string
	Severity string
	Rule     string // the lint rule that emitted it (lint.go); "" for the other stages
	// Code names what emitted it: the lint rule, tsc's "TS<n>", or the stage
	// ("esbuild", "manifest").
	Code string
	// Fix is the text to write at the position instead of what is there,
	// when the rule knows it; "" otherwise.
	Fix string
}

// Result is a built bundle.
type Result struct {
	Manifest json.RawMessage
	Bundle   []byte
	Hash     string // domain.BundleHash(Manifest, Bundle): the one bundle hash, written to bundle.sha256
	// SourceMap is esbuild's external source map (JSON v3) from Bundle back
	// to the sources: the app's files by their path in the app directory,
	// the SDK's under "@arbor/sdk/"; no sourcesContent (the sources are
	// stored with the version). Not part of Hash.
	SourceMap []byte
	Warnings  []string
	// Diagnostics is every message the stages produced, errors and warnings,
	// in stage order (tsc, esbuild, lint, manifest, lint). When Build returns an error
	// the Result still carries them: a failed build's diagnostics are the
	// product for an editor.
	Diagnostics []Diagnostic
}

// Build runs the pipeline. The loader is used only to evaluate the bundle
// for its manifest. On failure the returned Result carries the diagnostics
// collected so far beside a req.invalid error.
func Build(ctx context.Context, l *script.Loader, opts Options) (Result, error) {
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return Result{}, err
	}
	// esbuild names files by their real path. A directory reached through a
	// symlink (macOS: /var and /tmp are links into /private) would otherwise
	// put its own files outside itself, and the source map would carry
	// absolute paths in place of "app.ts".
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if opts.Entry == "" {
		opts.Entry = "app.ts"
	}
	entry := filepath.Join(dir, opts.Entry)
	if _, err := os.Stat(entry); err != nil {
		return Result{}, domain.Invalid("app entry not found", domain.FieldDetail("entry", "io", err.Error()))
	}
	var res Result
	sdk := ""
	if opts.SDK != "" {
		if sdk, err = filepath.Abs(opts.SDK); err != nil {
			return Result{}, err
		}
		if real, err := filepath.EvalSymlinks(sdk); err == nil {
			sdk = real
		}
		if st, err := os.Stat(sdk); err == nil && st.IsDir() {
			sdk = filepath.Join(sdk, "src", "index.ts")
		}
	}
	if opts.Typecheck {
		if err := typecheck(ctx, dir, sdk, opts, &res); err != nil {
			return res, err
		}
	}

	alias := map[string]string{}
	if sdk != "" {
		alias["@arbor/sdk"] = sdk
	}
	out := api.Build(api.BuildOptions{
		EntryPoints: []string{entry},
		Bundle:      true,
		Write:       false,
		Format:      api.FormatIIFE,
		GlobalName:  script.GlobalName,
		Platform:    api.PlatformNeutral,
		Target:      api.ES2020,
		// The sandbox (Sobek) has no async iteration: esbuild lowers `for
		// await` and async generators to helpers over async functions, so an
		// actor reads its ledger with `for await` (sdk/src/actorRuntime.ts).
		Supported:     map[string]bool{"for-await": false, "async-generator": false},
		MainFields:    []string{"module", "main"},
		AbsWorkingDir: dir,
		// An external map needs an output path to be relative to; nothing
		// is written (Write is false), and "external" adds no
		// sourceMappingURL comment to the bundle.
		Outfile:        filepath.Join(dir, "bundle.js"),
		Sourcemap:      api.SourceMapExternal,
		SourcesContent: api.SourcesContentExclude,
		LogLevel:       api.LogLevelSilent,
		Alias:          alias,
		// arbor:* are host modules the sandbox resolves at import time
		// (typed by script/tsgen); they are never bundled.
		External: []string{"arbor:*"},
		Metafile: true, // the linter reads every import from it
	})
	for _, m := range out.Warnings {
		res.Diagnostics = append(res.Diagnostics, esbuildDiagnostic(dir, opts.Entry, m, SeverityWarning))
	}
	for _, w := range api.FormatMessages(out.Warnings, api.FormatMessagesOptions{Kind: api.WarningMessage}) {
		res.Warnings = append(res.Warnings, strings.TrimSpace(w))
	}
	if len(out.Errors) > 0 {
		msgs := api.FormatMessages(out.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		details := make([]domain.Detail, len(msgs))
		for i, m := range msgs {
			details[i] = domain.FieldDetail("bundle", "esbuild", strings.TrimSpace(m))
		}
		for _, m := range out.Errors {
			res.Diagnostics = append(res.Diagnostics, esbuildDiagnostic(dir, opts.Entry, m, SeverityError))
		}
		return res, domain.Invalid("bundle failed", details...)
	}
	for _, f := range out.OutputFiles {
		if strings.HasSuffix(f.Path, ".map") {
			res.SourceMap = f.Contents
		} else {
			res.Bundle = f.Contents
		}
	}
	if res.Bundle == nil {
		return res, errors.New("build: esbuild produced no output")
	}
	var renamed map[string]string
	if res.SourceMap, renamed, err = renameSources(res.SourceMap, dir, sdk); err != nil {
		return res, err
	}
	res.Bundle = renameModules(res.Bundle, renamed)
	facts, err := newLintFacts(dir, opts.Entry, out.Metafile, l.ModuleNames())
	if err != nil {
		return res, err
	}
	if err := lintStage(&res, facts, LintStageSource); err != nil {
		return res, err
	}
	manifest, err := script.ExtractManifest(ctx, l, res.Bundle)
	if err != nil {
		return res, manifestFailure(&res, opts.Entry, err)
	}
	// The bundle's host-module imports, for grants (imports.go).
	if manifest, err = withHostImports(manifest, out.Metafile); err != nil {
		return res, err
	}
	// The prompts the app ships as files (prompts.go).
	files, fileDiags, err := readPromptFiles(dir)
	if err != nil {
		return res, err
	}
	if len(fileDiags) > 0 {
		res.Diagnostics = append(res.Diagnostics, fileDiags...)
		details := make([]domain.Detail, len(fileDiags))
		for i, d := range fileDiags {
			details[i] = domain.FieldDetail("prompts", "format.prompt_id", d.Message)
		}
		return res, domain.Invalid("prompt files failed", details...)
	}
	if manifest, facts.implicitPromptFiles, err = withPromptFiles(manifest, files); err != nil {
		return res, err
	}
	// The reference files the app ships (docs.go).
	docs, err := readDocFiles(dir)
	if err != nil {
		return res, err
	}
	if manifest, err = withDocFiles(manifest, docs); err != nil {
		return res, err
	}
	if err := lintDeclared(&res, facts, manifest); err != nil {
		return res, err
	}
	// Validate now: a manifest the store would reject is a build error.
	parsed, err := domain.ParseManifest(manifest)
	if err != nil {
		return res, manifestFailure(&res, opts.Entry, err)
	}
	if err := lintManifest(ctx, l, &res, facts, parsed); err != nil {
		return res, err
	}
	var pretty json.RawMessage
	buf, err := json.MarshalIndent(json.RawMessage(manifest), "", "  ")
	if err != nil {
		return res, err
	}
	pretty = append(buf, '\n')
	res.Manifest = pretty
	res.Hash = domain.BundleHash(res.Manifest, res.Bundle)
	return res, nil
}

// renameSources rewrites the source map's sources (relative to the build
// directory, as esbuild writes them) so none climbs out of it: a file under
// the SDK package becomes "@arbor/sdk/<path in the package>", anything else
// outside the directory keeps only its absolute slash path. The app's own
// files are unchanged. It returns the renames (esbuild's name to the new
// one) for the bundle, which names its modules the same way (renameModules).
func renameSources(raw []byte, dir, sdk string) ([]byte, map[string]string, error) {
	if len(raw) == 0 {
		return raw, nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("build: source map: %w", err)
	}
	var sources []string
	if err := json.Unmarshal(m["sources"], &sources); err != nil {
		return nil, nil, fmt.Errorf("build: source map sources: %w", err)
	}
	renamed := map[string]string{}
	sdkRoot := ""
	if sdk != "" {
		sdkRoot = filepath.Dir(filepath.Dir(sdk)) // <pkg>/src/index.ts -> <pkg>
	}
	changed := false
	for i, s := range sources {
		if !strings.HasPrefix(s, "../") {
			continue
		}
		abs := filepath.Clean(filepath.Join(dir, filepath.FromSlash(s)))
		name := filepath.ToSlash(abs)
		if sdkRoot != "" {
			if rel, err := filepath.Rel(sdkRoot, abs); err == nil && !strings.HasPrefix(rel, "..") {
				name = "@arbor/sdk/" + filepath.ToSlash(rel)
			}
		}
		renamed[s] = name
		sources[i], changed = name, true
	}
	if !changed {
		return raw, nil, nil
	}
	enc, err := json.Marshal(sources)
	if err != nil {
		return nil, nil, err
	}
	m["sources"] = enc
	out, err := json.Marshal(m)
	return out, renamed, err
}

// renameModules gives the bundle's modules the names the source map gives
// them. esbuild names each module it bundles by its path from the build
// directory, in a comment line above the module and as the key of a lazy
// module's wrapper; for a file outside the directory (the SDK's) that is
// the path between the two directories, so the same sources built
// somewhere else would be a different bundle with a different hash. No
// line is added or removed, so the source map still points where it did.
func renameModules(bundle []byte, renamed map[string]string) []byte {
	if len(renamed) == 0 {
		return bundle
	}
	lines := strings.Split(string(bundle), "\n")
	for i, line := range lines {
		text := strings.TrimLeft(line, " \t")
		if name, ok := renamed[strings.TrimPrefix(text, "// ")]; ok && strings.HasPrefix(text, "// ") {
			lines[i] = line[:len(line)-len(text)] + "// " + name
			continue
		}
		if !strings.Contains(line, `"../`) {
			continue
		}
		for from, to := range renamed {
			line = strings.ReplaceAll(line, strconv.Quote(from), strconv.Quote(to))
		}
		lines[i] = line
	}
	return []byte(strings.Join(lines, "\n"))
}

// manifestFailure records an error from evaluating or validating the
// manifest as a diagnostic on the entry (the bundle has no better position)
// and returns it as a req.invalid error so callers classify it as a failed
// build, not a broken node.
func manifestFailure(res *Result, entry string, err error) error {
	msg := err.Error()
	if de := domain.As(err); de != nil {
		var parts []string
		for _, d := range de.Details {
			parts = append(parts, d.Message)
		}
		if len(parts) > 0 {
			msg = de.Reason + ": " + strings.Join(parts, "; ")
		} else {
			msg = de.Reason
		}
	}
	res.Diagnostics = append(res.Diagnostics, Diagnostic{File: entry, Message: msg, Severity: SeverityError, Code: CodeManifest})
	if domain.HasCode(err, "req.invalid") {
		return err
	}
	return domain.Invalid("manifest evaluation failed", domain.FieldDetail("manifest", "evaluate", msg)).WithCause(err)
}

// esbuildDiagnostic maps an esbuild message to a Diagnostic. esbuild's
// column is 0-based; ours is 1-based like tsc's.
func esbuildDiagnostic(dir, entry string, m api.Message, severity string) Diagnostic {
	d := Diagnostic{File: entry, Message: m.Text, Severity: severity, Code: CodeEsbuild}
	if m.Location != nil {
		d.File = relative(dir, m.Location.File)
		d.Line = m.Location.Line
		d.Col = m.Location.Column + 1
	}
	for _, n := range m.Notes {
		if n.Text != "" {
			d.Message += " (" + n.Text + ")"
		}
	}
	return d
}

func relative(dir, file string) string {
	if file == "" {
		return ""
	}
	if filepath.IsAbs(file) {
		if rel, err := filepath.Rel(dir, file); err == nil {
			file = rel
		}
	}
	return filepath.ToSlash(file)
}

// Write stores manifest.json, bundle.js, bundle.js.map and bundle.sha256 in
// dir, for inspection (`arbor build --out`): nothing reads them back,
// since Arbor builds every version itself from sources.
func Write(dir string, r Result) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := map[string][]byte{
		"manifest.json": r.Manifest,
		"bundle.js":     r.Bundle,
		"bundle.js.map": r.SourceMap,
		"bundle.sha256": []byte(r.Hash + "\n"),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// tscLine is one tsc diagnostic with --pretty false:
// app.ts(2,7): error TS2322: Type 'string' is not assignable to type 'number'.
// A diagnostic with no file (a config error) has no "file(l,c): " prefix.
var tscLine = regexp.MustCompile(`^(?:(.+?)\((\d+),(\d+)\): )?(error|warning) (TS\d+): (.*)$`)

// typecheck runs tsc over the app. With a tsconfig.json in the app directory
// that is the project; without one and with an SDK path known, a tsconfig is
// generated beside the build (the SDK's own compiler options, @arbor/sdk
// mapped to the SDK) so an editor's bare set of files still gets checked.
// Its diagnostics join res.Diagnostics; any error fails the build.
func typecheck(ctx context.Context, dir, sdk string, opts Options, res *Result) error {
	bins := opts.BinDirs
	if bins == nil {
		bins = DefaultBinDirs
	}
	found := FindTSC(dir, opts.SDK, bins())
	tsc := found.Path
	if tsc == "" {
		res.Diagnostics = append(res.Diagnostics, Diagnostic{File: opts.Entry, Severity: SeverityWarning, Code: CodeTypecheckSkipped,
			Message: noTSCMessage(opts.SDK, opts.Install)})
		return nil
	}
	tsconfig := filepath.Join(dir, "tsconfig.json")
	if _, err := os.Stat(tsconfig); err != nil {
		if sdk == "" {
			res.Diagnostics = append(res.Diagnostics, Diagnostic{File: opts.Entry, Severity: SeverityWarning, Code: CodeTypecheckSkipped,
				Message: CodeTypecheckSkipped + ": the type check was not made: the app directory has no tsconfig.json and the build has no SDK path to generate one over; " +
					"add a tsconfig.json that maps @arbor/sdk, or give the build the SDK (--sdk). The build went on without it, and the publish's own checks still ran"})
			return nil
		}
		tmp, err := os.MkdirTemp("", "arbor-tsconfig-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		tsconfig = filepath.Join(tmp, "tsconfig.json")
		if err := os.WriteFile(tsconfig, generatedTsconfig(dir, sdk, tmp), 0o644); err != nil {
			return err
		}
		// The host modules (arbor:*) the sandbox resolves at load have no
		// package to find: their declarations go beside the tsconfig.
		if err := os.WriteFile(filepath.Join(tmp, tsgen.HostModulesFile), []byte(tsgen.RenderHostModules(tsgen.HostModules())), 0o644); err != nil {
			return err
		}
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, tsc, "--noEmit", "-p", tsconfig, "--pretty", "false")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&out, stderr), io.MultiWriter(&out, stderr)
	runErr := cmd.Run()
	var details []domain.Detail
	for _, line := range strings.Split(out.String(), "\n") {
		m := tscLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		d := Diagnostic{File: relative(dir, m[1]), Message: m[5] + ": " + m[6], Severity: m[4], Code: m[5]}
		d.Line, _ = strconv.Atoi(m[2])
		d.Col, _ = strconv.Atoi(m[3])
		res.Diagnostics = append(res.Diagnostics, d)
		if d.Severity == SeverityError {
			details = append(details, domain.FieldDetail("typecheck", "tsc", strings.TrimSpace(line)))
		}
	}
	if runErr == nil {
		return nil
	}
	if len(details) == 0 {
		details = append(details, domain.FieldDetail("typecheck", "tsc", runErr.Error()))
		res.Diagnostics = append(res.Diagnostics, Diagnostic{File: opts.Entry, Message: "tsc: " + strings.TrimSpace(out.String()+" "+runErr.Error()), Severity: SeverityError, Code: CodeTSC})
	}
	return domain.Invalid("typecheck failed", details...)
}

// generatedTsconfig is the SDK's compiler options over every .ts under dir
// and the host-module declarations beside it (in tmp), with @arbor/sdk
// mapped to the SDK entry; paths are absolute because the file lives
// outside the app directory.
func generatedTsconfig(dir, sdk, tmp string) []byte {
	cfg := map[string]any{
		"compilerOptions": map[string]any{
			"target": "ES2020", "module": "ESNext", "moduleResolution": "bundler", "lib": []string{"ES2020"},
			"strict": true, "noEmit": true, "skipLibCheck": true, "types": []string{}, "noUncheckedIndexedAccess": true,
			"paths": map[string][]string{"@arbor/sdk": {sdk}},
		},
		"include": []string{filepath.ToSlash(filepath.Join(dir, "**", "*.ts")), filepath.ToSlash(filepath.Join(tmp, tsgen.HostModulesFile))},
		"exclude": []string{filepath.ToSlash(filepath.Join(dir, "node_modules")), filepath.ToSlash(filepath.Join(dir, "dist"))},
	}
	b, _ := json.Marshal(cfg)
	return b
}

// noTSCMessage is the skipped check's message when no tsc was found: the
// places looked in, in words, and what to do. It names no directory of the
// process (its PATH, the SDK's path): the message goes to a builder, and the
// node's own paths stay with its operator (the start log, the reflection's
// typecheck.looked). The remedy fits the install (Install.TSCRemedy).
func noTSCMessage(sdk string, install Install) string {
	beside := ""
	if sdk != "" {
		beside = " beside the node's SDK,"
	}
	return CodeTypecheckSkipped + ": the type check was not made: no tsc was found in node_modules/.bin (or sdk/node_modules/.bin) beside the app or above it," +
		beside + " on the node's PATH, or in /opt/homebrew/bin and /usr/local/bin. The publish's own checks still ran. " +
		"To have it made, install TypeScript where the node finds it: run " + install.TSCRemedy()
}

// TSCLookup is one search for tsc: what it found ("" for nothing), and the
// directories it looked in for one, in order (FindTSC).
type TSCLookup struct {
	Path   string
	Looked []string
}

// HomebrewBinDirs are Homebrew's binary directories (Apple silicon's, then
// Intel's), looked in after PATH: a process launchd starts has a minimal
// PATH without them.
func HomebrewBinDirs() []string { return []string{"/opt/homebrew/bin", "/usr/local/bin"} }

// BinDirs is the directories of a PATH value (filepath.SplitList, empty
// entries dropped), then extra's not already among them.
func BinDirs(path string, extra []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range append(filepath.SplitList(path), extra...) {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// DefaultBinDirs is where a build looks for tsc past the app's and the
// SDK's node_modules: the process's PATH, then Homebrew's directories.
func DefaultBinDirs() []string { return BinDirs(os.Getenv("PATH"), HomebrewBinDirs()) }

// sdkDir is the directory an SDK option names: itself, or the package
// directory of its src/index.ts (the directory holding src).
func sdkDir(sdk string) string {
	if st, err := os.Stat(sdk); err == nil && st.IsDir() {
		return sdk
	}
	d := filepath.Dir(sdk)
	if filepath.Base(d) == "src" {
		return filepath.Dir(d)
	}
	return d
}

// FindTSC looks for node_modules/.bin/tsc from dir upward (also under a
// sibling sdk/ directory, which is where this repo keeps it; "" looks
// nowhere: the node's own search, with no app), then from the SDK option's
// directory upward, then for tsc in each of bins.
func FindTSC(dir, sdk string, bins []string) TSCLookup {
	var l TSCLookup
	look := func(d, name string) bool {
		l.Looked = append(l.Looked, d)
		if p := filepath.Join(d, name); isExecutable(p) {
			l.Path = p
			return true
		}
		return false
	}
	walk := func(from string, sibling bool) bool {
		for d := from; ; d = filepath.Dir(d) {
			if look(filepath.Join(d, "node_modules", ".bin"), "tsc") {
				return true
			}
			if sibling && look(filepath.Join(d, "sdk", "node_modules", ".bin"), "tsc") {
				return true
			}
			if filepath.Dir(d) == d {
				return false
			}
		}
	}
	if dir != "" && walk(dir, true) {
		return l
	}
	if sdk != "" && walk(sdkDir(sdk), false) {
		return l
	}
	for _, d := range bins {
		if look(d, "tsc") {
			return l
		}
	}
	return l
}

// TSCVersion is what tsc --version prints at path ("Version 5.9.3"), its
// first line.
func TSCVersion(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	v := strings.TrimSpace(string(out))
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		v = v[:i]
	}
	if err != nil {
		return "", fmt.Errorf("%s --version: %w: %s", path, err, v)
	}
	return v, nil
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// Summary is a one-line description for CLI output.
func (r Result) Summary() string {
	var m struct {
		App string `json:"app"`
	}
	_ = json.Unmarshal(r.Manifest, &m)
	return fmt.Sprintf("built %s: bundle %d bytes, sha256 %s", m.App, len(r.Bundle), r.Hash[:12])
}

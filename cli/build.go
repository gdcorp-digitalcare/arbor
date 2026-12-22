package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
)

// newBuildCmd is `arbor build [app-dir]`: a local check that builds the
// app the way the node does (the Go twin of sdk/bin/arbor-build) and prints
// the diagnostics. It never publishes: a version only comes from the node
// building sources (`arbor deploy`, `arbor dev watch`, the editor, `--app` at
// boot). It needs no node; tsc runs when it can be found.
func newBuildCmd() *cobra.Command {
	var entry, out, sdk string
	var noTypecheck, asJSON bool
	c := &cobra.Command{
		Use:   "build [app-dir]",
		Short: "Check an app locally: build it as the node would and print the diagnostics (never publishes)",
		Long: `Bundles the app entry with esbuild into one script defining __arbor_app,
evaluates it in the sandbox to extract the manifest, lints it, and typechecks
with tsc when one is found near the app, the SDK, or on PATH. Diagnostics go to
stderr as file:line:col: severity: message; a failed build exits non-zero.
Nothing is published: to publish, send the sources to the node with
arbor deploy (or arbor dev watch) in the app's project. --out writes what was built (manifest.json,
bundle.js, bundle.js.map, bundle.sha256) for inspection only.

--json prints one object on stdout instead of the summary and the
diagnostics' lines (a failed build prints it too, then fails): {"ok", "app",
"hash", "bytes", "out", "warnings", "diagnostics": [{"file", "line",
"col", "severity", "message", "code"}]}.

  arbor build ./care --no-typecheck
  arbor build --json | jq '.diagnostics[] | select(.severity == "error")'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			// The SDK resolves as the node resolves it: the flag, else the
			// checkout's; made absolute so the generated tsconfig and tsc
			// lookup work for an app outside the repository.
			if sdk == "" {
				sdk = arbor.DefaultSDK()
			}
			if sdk != "" {
				abs, err := filepath.Abs(sdk)
				if err != nil {
					return err
				}
				sdk = abs
			}
			loader, err := script.NewLoader(script.Options{Clock: arbor.SystemClock{}, IDs: arbor.UUIDGen{}, Modules: arbor.BuildHostModules()})
			if err != nil {
				return err
			}
			res, err := build.Build(cmd.Context(), loader, build.Options{
				Dir: dir, Entry: entry, SDK: sdk, Typecheck: !noTypecheck, Stderr: os.Stderr,
			})
			if asJSON {
				return printBuildJSON(res, err, dir, out)
			}
			for _, d := range res.Diagnostics {
				fmt.Fprintf(os.Stderr, "%s:%d:%d: %s: %s\n", d.File, d.Line, d.Col, d.Severity, d.Message)
			}
			if err != nil {
				return err
			}
			for _, w := range res.Warnings {
				fmt.Fprintln(os.Stderr, "warning:", w)
			}
			if out != "" {
				outDir := out
				if !filepath.IsAbs(out) {
					outDir = filepath.Join(dir, out)
				}
				if err := build.Write(outDir, res); err != nil {
					return err
				}
				fmt.Printf("%s -> %s (for inspection; not publishable)\n", res.Summary(), outDir)
				return nil
			}
			fmt.Println(res.Summary())
			return nil
		},
	}
	c.Flags().StringVar(&entry, "entry", "app.ts", "entry file relative to the app directory")
	c.Flags().StringVar(&out, "out", "", "also write what was built to this directory, relative to the app directory unless absolute (inspection only)")
	c.Flags().StringVar(&sdk, "sdk", "", "path to the @arbor/sdk package for apps that do not map it in tsconfig paths (default: sdk/src/index.ts found upward from the working directory, as the node does)")
	c.Flags().BoolVar(&noTypecheck, "no-typecheck", false, "skip tsc")
	addJSONFlag(c, &asJSON, "print the build as one JSON object (ok, app, hash, bytes, out, warnings, diagnostics)")
	return c
}

// buildDiagnostic is one diagnostic as build --json prints it.
type buildDiagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Code     string `json:"code,omitempty"`
}

// printBuildJSON is build --json: the build as one object on stdout, then
// the build's error, if any, for the exit code and the envelope.
func printBuildJSON(res build.Result, buildErr error, dir, out string) error {
	diags := make([]buildDiagnostic, 0, len(res.Diagnostics))
	for _, d := range res.Diagnostics {
		diags = append(diags, buildDiagnostic{File: d.File, Line: d.Line, Col: d.Col, Severity: d.Severity, Message: d.Message, Code: d.Code})
	}
	var m struct {
		App string `json:"app"`
	}
	_ = json.Unmarshal(res.Manifest, &m)
	warnings := res.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	view := map[string]any{"ok": buildErr == nil, "app": m.App, "hash": res.Hash, "bytes": len(res.Bundle), "warnings": warnings, "diagnostics": diags}
	if buildErr == nil && out != "" {
		outDir := out
		if !filepath.IsAbs(out) {
			outDir = filepath.Join(dir, out)
		}
		if err := build.Write(outDir, res); err != nil {
			return err
		}
		view["out"] = outDir
	}
	if err := writeJSON(os.Stdout, view); err != nil {
		return err
	}
	return buildErr
}

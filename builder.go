package arbor

import (
	"context"
	"os"
	"path/filepath"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/usecase"
)

// scriptBuilder is usecase.Builder over script/build: the same pipeline as
// `arbor build` (esbuild, the manifest evaluated in the sandbox, tsc
// when one is found), with @arbor/sdk resolved to the SDK path the node
// knows, since an editor's files carry no node_modules.
type scriptBuilder struct {
	loader *script.Loader
	sdk    string // the SDK package or its src/index.ts; "" = apps must map it themselves
	// bins are the directories looked in for tsc after the app's and the
	// SDK's node_modules (WithTSCDirs); nil = build.DefaultBinDirs
	bins func() []string
	// install is how this node was installed (install.go), which fits the
	// remedy a build's skipped type check gives
	install build.Install
}

// newScriptBuilder makes a builder with its own loader (manifest evaluation
// needs only the clock and ids) and the SDK path from the config, or the
// one found beside the working directory.
func newScriptBuilder(cfg Config, clock domain.Clock, ids domain.IDGen) (scriptBuilder, error) {
	loader, err := script.NewLoader(script.Options{Clock: clock, IDs: ids, Modules: BuildHostModules()})
	if err != nil {
		return scriptBuilder{}, domain.Internal("build loader", err)
	}
	sdk := cfg.SDK
	if sdk == "" {
		sdk = DefaultSDK()
	}
	return scriptBuilder{loader: loader, sdk: sdk}, nil
}

// Build runs the pipeline on dir and maps its diagnostics. A failed build
// comes back with its diagnostics and a req.invalid error, which the use
// case turns into an ok=false result.
func (b scriptBuilder) Build(ctx context.Context, dir, entry string) (usecase.BuilderOutput, error) {
	res, err := build.Build(ctx, b.loader, build.Options{Dir: dir, Entry: entry, SDK: b.sdk, Typecheck: true, BinDirs: b.bins, Install: b.install})
	out := usecase.BuilderOutput{Manifest: res.Manifest, Bundle: res.Bundle, SourceMap: res.SourceMap}
	for _, d := range res.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, usecase.BuildDiagnostic{File: d.File, Line: d.Line, Col: d.Col, Message: d.Message, Severity: d.Severity,
			Code: d.Code, Fix: d.Fix})
	}
	return out, err
}

// DefaultSDK is the @arbor/sdk a build imports against when no flag names
// one: sdk/src/index.ts found from the working directory upward (the
// repository layout), else the SDK sources embedded in the binary,
// extracted to the user's cache directory (sdk.go). Empty only when even
// that fails. The node (--sdk) and `arbor build` share it, so a local
// check resolves the SDK the way the node will.
func DefaultSDK() string { return resolveSDK("", findSDK(), sdkCacheDir()) }

// findSDK looks for sdk/src/index.ts from the working directory upward: the
// repository layout, so a node started from the checkout builds its apps
// (--app) and the editor's bundles without a flag. Empty when there is none.
func findSDK() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for d := dir; ; d = filepath.Dir(d) {
		if p := filepath.Join(d, "sdk", "src", "index.ts"); fileExists(p) {
			return p
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

package arbor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build"
)

// typecheckProbe is whether the node's own builds can be type-checked
// (domain.NodeTypecheck): the node's own tsc, found at boot beside the SDK
// it builds against and in its bin directories (build.FindTSC with no app
// directory), then run for its version. The search is a few stats, made at
// once; the version is a process, run in the background so a boot never
// waits on it: until it answers the reflection carries the path alone.
// Each outcome is logged once, and a tsc of another major than the SDK's
// TypeScript (build.SDKTypeScript) is warned of once more: it refuses
// nothing.
type typecheckProbe struct {
	mu  sync.Mutex
	now domain.NodeTypecheck
}

// tscVersionTimeout bounds the version probe.
const tscVersionTimeout = 30 * time.Second

// newTypecheckProbe looks for the node's tsc and, when it finds one, asks
// it for its version in the background, until ctx ends.
func newTypecheckProbe(ctx context.Context, log *slog.Logger, sdk string, bins func() []string, install build.Install) *typecheckProbe {
	if bins == nil {
		bins = build.DefaultBinDirs
	}
	p := &typecheckProbe{}
	found := build.FindTSC("", sdk, bins())
	if found.Path == "" {
		p.now = domain.NodeTypecheck{Looked: found.Looked}
		log.WarnContext(ctx, "typecheck unavailable: the node found no tsc of its own (beside the SDK or in its bin directories); a build that finds none beside its app is published without a type check, and its result says so (typecheck/skipped)",
			slog.String("sdk", sdk), slog.Any("looked", found.Looked), slog.String("remedy", install.TSCRemedy()))
		return p
	}
	p.now = domain.NodeTypecheck{Available: true, TSC: &domain.NodeTSC{Path: found.Path}}
	go func() {
		vctx, cancel := context.WithTimeout(ctx, tscVersionTimeout)
		defer cancel()
		v, err := build.TSCVersion(vctx, found.Path)
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return // the node stopped first: nothing learned
			}
			p.now = domain.NodeTypecheck{TSC: &domain.NodeTSC{Path: found.Path}, Reason: err.Error()}
			log.WarnContext(ctx, "typecheck unavailable: the node's tsc did not run", slog.String("tsc.path", found.Path), slog.String("reason", err.Error()))
			return
		}
		p.now.TSC.Version = v
		if m := build.SDKTypeScriptMismatch(v); m != "" {
			log.WarnContext(ctx, "typecheck: "+m, slog.String("tsc.path", found.Path), slog.String("tsc.version", v), slog.String("sdk.typescript", build.SDKTypeScript))
		}
		log.InfoContext(ctx, "typecheck available: the node's own tsc", slog.String("tsc.path", found.Path), slog.String("tsc.version", v))
	}()
	return p
}

// Reflect is the reflection's typecheck (runtime.Deps.Typecheck): a copy.
func (p *typecheckProbe) Reflect() *domain.NodeTypecheck {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.now
	if out.TSC != nil {
		tsc := *out.TSC
		out.TSC = &tsc
	}
	out.Looked = append([]string(nil), out.Looked...)
	return &out
}

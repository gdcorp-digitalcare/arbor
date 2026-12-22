package arbor

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/agentcore"
)

// The AgentCore backend of workspaces on a host (docs/agentcore-workspaces.md): what the node's
// flags (--coding-agentcore-*) say, checked at the boot and turned into the provisioner and the
// signer of the requests to its sessions. A node given none of them has no AgentCore backend and
// builds none of this.

// agentCoreSet says any of the AgentCore flags was given.
func agentCoreSet(cfg Config) bool {
	return cfg.CodingAgentCoreRegion != "" || len(cfg.CodingAgentCoreRuntimes) > 0 || cfg.CodingAgentCoreScope != "" ||
		cfg.CodingAgentCoreMaxLifetime != 0 || cfg.CodingAgentCoreIdleTimeout != 0
}

// agentCoreSettings is the provisioner's configuration the flags describe, without a client, or the
// readable reason they do not describe one: a region and at least one runtime, each runtime
// "name=<ARN>,cpus=N,memory_mib=N" in that region, and bounds that are not negative.
func agentCoreSettings(cfg Config) (agentcore.Config, error) {
	bad := func(field, msg string) (agentcore.Config, error) {
		return agentcore.Config{}, domain.Invalid("the AgentCore backend is not configured completely: "+msg, domain.FieldDetail(field, "invalid", msg))
	}
	if len(cfg.CodingAgentCoreRuntimes) == 0 {
		return bad("coding_agentcore_runtime", "a flag of --coding-agentcore-* is set and no runtime is named: --coding-agentcore-runtime \"name=<runtime ARN>,cpus=N,memory_mib=N\" (repeat it for each size)")
	}
	if cfg.CodingAgentCoreRegion == "" {
		return bad("coding_agentcore_region", "--coding-agentcore-region is required with --coding-agentcore-runtime: requests to a session are signed for it")
	}
	if cfg.CodingAgentCoreMaxLifetime < 0 || cfg.CodingAgentCoreIdleTimeout < 0 {
		return bad("coding_agentcore_max_lifetime", "--coding-agentcore-max-lifetime and --coding-agentcore-idle-timeout are positive durations, or 0 for AgentCore's defaults")
	}
	out := agentcore.Config{Scope: cfg.CodingAgentCoreScope, MaxLifetime: cfg.CodingAgentCoreMaxLifetime, IdleEndsBy: cfg.CodingAgentCoreIdleTimeout}
	for _, flag := range cfg.CodingAgentCoreRuntimes {
		r, err := parseAgentCoreRuntime(flag)
		if err != nil {
			return bad("coding_agentcore_runtime", err.Error())
		}
		if parts := strings.Split(r.ARN, ":"); len(parts) > 3 && parts[3] != cfg.CodingAgentCoreRegion {
			return bad("coding_agentcore_runtime", "runtime "+r.Name+" is in region "+parts[3]+", and --coding-agentcore-region is "+cfg.CodingAgentCoreRegion)
		}
		out.Runtimes = append(out.Runtimes, r)
	}
	return out, nil
}

// parseAgentCoreRuntime reads one --coding-agentcore-runtime: "name=<ARN>,cpus=N,memory_mib=N".
func parseAgentCoreRuntime(flag string) (agentcore.Runtime, error) {
	var r agentcore.Runtime
	seen := map[string]bool{}
	for _, part := range strings.Split(flag, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || v == "" || seen[k] {
			return r, errBadRuntime(flag)
		}
		seen[k] = true
		switch k {
		case "name":
			r.Name = v
		case "arn":
			r.ARN = v
		case "epoch":
			e, err := strconv.Atoi(v)
			if err != nil || e < 1 {
				return r, errBadRuntime(flag)
			}
			r.Epoch = e
		case "cpus":
			c, err := strconv.ParseFloat(v, 64)
			if err != nil || c <= 0 {
				return r, errBadRuntime(flag)
			}
			r.CPUs = c
		case "memory_mib":
			m, err := strconv.ParseInt(v, 10, 64)
			if err != nil || m <= 0 {
				return r, errBadRuntime(flag)
			}
			r.MemoryBytes = m << 20
		default:
			return r, errBadRuntime(flag)
		}
	}
	if r.Epoch == 0 {
		r.Epoch = 1 // the bootstrap secret's first epoch
	}
	if r.Name == "" || r.ARN == "" || r.CPUs == 0 || r.MemoryBytes == 0 {
		return r, errBadRuntime(flag)
	}
	return r, nil
}

type badRuntime string

func (b badRuntime) Error() string {
	return "--coding-agentcore-runtime is \"name=<short name>,arn=<runtime ARN>,cpus=N,memory_mib=N[,epoch=N]\" (the first four, each once; epoch from 1, default 1), got \"" + string(b) + "\""
}

func errBadRuntime(flag string) error { return badRuntime(flag) }

// newAgentCore is the AgentCore provisioner and the signer of the requests to its sessions: over the
// SDK's default credential chain in the configured region. Nothing is asked of AWS here: the first call
// is the first host's.
func newAgentCore(ctx context.Context, cfg Config, clock domain.Clock, ids domain.IDGen, env *lazyEnvironment, logger *slog.Logger) (provision.Provisioner, provision.Signer, error) {
	ac, err := agentCoreSettings(cfg)
	if err != nil {
		return nil, nil, err
	}
	client, signer, err := agentcore.Connect(ctx, cfg.CodingAgentCoreRegion, clock)
	if err != nil {
		return nil, nil, domain.Invalid("the AgentCore backend's AWS configuration could not be loaded: "+err.Error(), domain.FieldDetail("coding_agentcore_region", "invalid", err.Error()))
	}
	ac.Client, ac.Clock, ac.IDs, ac.Environment, ac.Logger = client, clock, ids, env.get, logger
	p, err := agentcore.New(ac)
	if err != nil {
		return nil, nil, err
	}
	// the signer signs only to an address the provisioner's own rule says is a session of the runtimes' region,
	// whatever a row says
	signer.SetHostRule(p.HostRule())
	return p, signer, nil
}

// lazyEnvironment is the coding environment's id, read from the coding module once it exists: the
// provisioner is built before the module that keeps the id (the module takes the provisioners), and asks
// for it only when a host is made or a ref is read, never at the boot.
type lazyEnvironment struct {
	mu sync.Mutex
	fn func(context.Context) (string, error)
}

func (l *lazyEnvironment) set(fn func(context.Context) (string, error)) {
	l.mu.Lock()
	l.fn = fn
	l.mu.Unlock()
}

func (l *lazyEnvironment) get(ctx context.Context) (string, error) {
	l.mu.Lock()
	fn := l.fn
	l.mu.Unlock()
	if fn == nil {
		return "", domain.Internal("the coding environment's id was asked for before the coding module existed", nil)
	}
	return fn(ctx)
}

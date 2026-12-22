package arbor

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/nodemod"
	"github.com/loaapp/arbor/relaymod"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/httpmod"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// hostModules is the host modules (arbor:*) every loader of this node
// links: the built-ins, arbor:http (docs/2026-10-10-design-http.md) over cfg and
// arbor:node (docs/2026-10-11-design-node.md) over node. The node's loader and the
// build's (builder.go, `arbor build`) take their registry from here, so the
// lint and the manifest extraction know the modules the node runs.
func hostModules(cfg httpmod.Config, node nodemod.Config, relay relaymod.Config) (*script.Modules, error) {
	mod, err := httpmod.New(cfg)
	if err != nil {
		return nil, err
	}
	mods := script.NewModules()
	if err := mods.Register(httpmod.Name, mod.Build); err != nil {
		return nil, domain.Internal("register arbor:http", err)
	}
	if err := mods.Register(nodemod.Name, nodemod.New(node).Build); err != nil {
		return nil, domain.Internal("register arbor:node", err)
	}
	if err := mods.Register(relaymod.Name, relaymod.New(relay).Build); err != nil {
		return nil, domain.Internal("register arbor:relay", err)
	}
	return mods, nil
}

// BuildHostModules is the host modules a build evaluates a bundle with:
// the node's set, configured to reach nothing (a build runs no session,
// so arbor:http never sends and arbor:node never calls).
func BuildHostModules() *script.Modules {
	mods, err := hostModules(httpmod.Config{}, nodemod.Config{}, relaymod.Config{})
	if err != nil {
		// a zero config has nothing to refuse; failing here is a bug
		panic(err)
	}
	return mods
}

// nodeHostModules is the node's host modules: arbor:http over the node's
// flags, its artifact store (the exchanges), its tracer, and the secret
// resolver the model providers use (settings references resolve at use,
// docs/tasks.md §8a).
func nodeHostModules(cfg Config, deps Deps, stores Stores, tel *telemetry.Telemetry) (*script.Modules, error) {
	resolver := deps.Secrets
	var self []string
	if cfg.Listen != "" {
		self = append(self, cfg.Listen)
	}
	hc := httpmod.Config{
		Transport: deps.HTTPTransport, Artifacts: stores.Artifacts, Tracer: tel.Tracer("arbor.egress"),
		Secrets: func(ctx context.Context, in domain.SecretContext, v string) (string, error) {
			return secrets.ResolveRef(ctx, resolver, in, v)
		},
		Allow: cfg.HTTPAllow, Self: self, MaxTimeout: cfg.HTTPMaxTimeout,
		MaxRequestBytes: cfg.HTTPMaxRequestBytes, MaxResponseBytes: cfg.HTTPMaxResponseBytes,
		UserAgent: "Arbor/" + Version,
		// an endpoint naming a connection: the connections module's
		// token for the calling actor's holder (docs/2026-11-10-design-connections.md §5)
		Credentials: deps.credentials,
	}
	if deps.HTTPResolver != nil {
		hc.Resolver = deps.HTTPResolver
	}
	// arbor:node over the App's use cases (node_module.go), wrapped as
	// WithNodeAPI says
	nc := nodemod.Config{Node: deps.node, Artifacts: stores.Artifacts, Tracer: tel.Tracer("arbor.node")}
	// arbor:relay answers through the use case, read when a call runs
	// (relay_module.go)
	return hostModules(hc, nc, relaymod.Config{Answer: deps.relay})
}

// envProbe is the sheet's and the requirements read's look at this node's
// environment (usecase.EnvProbe): the "${NAME}" variables a settings value
// names that the process lacks, or a "secret:<ref>" the secret resolver
// cannot resolve. The value resolved is dropped; only what is missing is
// said.
//
// It is no oracle: a variable the node does not list, or reserves, is
// reported missing exactly as one the process lacks, and the process is
// never asked for it.
func envProbe(r domain.SecretResolver, policy domain.EnvRefPolicy, lookup func(string) (string, bool)) usecase.EnvProbe {
	return func(ctx context.Context, app, v string) []string {
		if ref, ok := strings.CutPrefix(v, domain.SecretRefPrefix); ok {
			if _, err := secrets.ResolveRef(ctx, r, domain.SecretContext{App: app}, v); err != nil {
				return []string{ref}
			}
			return nil
		}
		_, missing := domain.ExpandEnvRefs(v, func(name string) (string, bool) {
			if !policy.Allows(name) {
				return "", false
			}
			return lookup(name)
		})
		return missing
	}
}

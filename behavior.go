package arbor

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/loaapp/arbor/behavior/echo"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/exchange"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tools"
)

// Engine is the node's model path: the gateway every model call goes
// through and the loop engine that drives agents. Build exposes it so the
// CLI runner and tests can reach the same instances the node runs on.
type Engine struct {
	Gateway *gateway.Gateway
	Loop    *loop.Engine
	Breaker *breaker.Fleet
	Prices  *price.Live // the live sheet; a put on this node refreshes it at once
	// ProviderPrices is the prices operators typed on the fleet's
	// providers' models (docs/2026-10-08-design-providers.md §1): the last pricer, behind
	// the sheets, refreshed from the catalog every 30s.
	ProviderPrices *price.Live
	// Profiles is what the sheets say of the reasoning levels a model
	// accepts, the pricers' chain the gateway prices by: the gateway puts a
	// call's levels on its request from it, and a configuration's check
	// reads it (catalog.EffortsFunc).
	Profiles price.Profiler
	// Models is the node's model APIs, which also list a provider's models.
	Models *providers.Registry
	Close  func() error // releases the tool sources' connections
	Tools  ToolChain    // every tool source the loop resolves selectors against, in order
}

// newBehavior selects the agent execution engine: the script host over the
// loop engine (the default), or echo, a test double that answers every
// message with itself.
func newBehavior(ctx context.Context, cfg Config, deps Deps, baseModel domain.ModelConfig, stores Stores, clock domain.Clock, ids domain.IDGen, tel *telemetry.Telemetry, logger *slog.Logger, knob func(string) string) (domain.Behavior, *Engine, error) {
	coord, eph := stores.Coord, stores.Ephemeral
	switch cfg.Behavior {
	case "echo":
		return echo.Behavior{}, nil, nil
	case "", "script":
		eng, err := newEngine(ctx, cfg, deps, baseModel, stores, clock, ids, tel, logger, knob)
		if err != nil {
			return nil, nil, err
		}
		var resources script.Resources
		if deps.resources != nil {
			resources = deps.resources
		}
		mods, err := nodeHostModules(cfg, deps, stores, tel)
		if err != nil {
			return nil, nil, err
		}
		loader, err := script.NewLoader(script.Options{
			Clock: clock, IDs: ids, KV: eph, Loop: eng.Loop, Log: logger, Agents: coord,
			LLM: engineText(eng.Loop), Random: deps.Random, Resources: resources, Modules: mods, Credentials: deps.credentials,
			WithTimeout: timeoutOn(deps.Timers),
		})
		if err != nil {
			return nil, nil, domain.Internal("script loader", err)
		}
		// The handler runtime's one read of the catalog: code by the
		// session's pinned build digest (docs/2026-10-04-design-catalog.md 5b).
		return loader.Behavior(catalog.CodeOf(stores.Catalog)), eng, nil
	default:
		return nil, nil, domain.Invalid("unknown behavior", domain.FieldDetail("behavior", "enum", cfg.Behavior+" (script|echo)"))
	}
}

// newEngine composes the model gateway (providers on their SDKs, a
// node-local breaker, the built-in price sheet behind provider-returned
// cost) and the loop engine over it.
func newEngine(ctx context.Context, cfg Config, deps Deps, baseModel domain.ModelConfig, stores Stores, clock domain.Clock, ids domain.IDGen, tel *telemetry.Telemetry, logger *slog.Logger, knob func(string) string) (*Engine, error) {
	coord, eph, arts := stores.Coord, stores.Ephemeral, stores.Artifacts
	registry, closeTools, err := newToolSources(cfg, deps, stores, clock)
	if err != nil {
		return nil, err
	}
	var sources []loop.ToolSource
	if registry != nil {
		sources = append(sources, registry)
	}
	sources = append(sources, deps.ToolSources...)
	// the tools, window text and methods of the modules an app declares:
	// platform tools, beside the selectors' sources
	var modules loop.Modules
	if deps.resources != nil && len(deps.resources.reg.Names()) > 0 {
		modules = deps.resources
	}
	searcher := deps.ToolSearcher
	if searcher == nil {
		searcher = tools.Lexical{}
	}
	provs := deps.Providers
	if provs == nil {
		provs = providers.Default()
	}
	if deps.Secrets != nil {
		provs.Secrets = deps.Secrets
	}
	if deps.credentialSources != nil {
		provs.Credentials = deps.credentialSources
	}
	// The breaker is fleet-shared through the ephemeral store: one node's
	// open is every node's advisory (model.md §17.4). In the local profile
	// the store is this process, and it costs nothing.
	transitions, _ := tel.Meter("arbor.breaker").Int64Counter(telemetry.MetricBreakerTransitions, metric.WithDescription("circuit state changes"))
	brk := breaker.NewFleet(breaker.Config{Clock: clock, OnChange: func(key string, from, to breaker.State) {
		logger.Warn("model circuit changed", slog.String("circuit", key), slog.String("from", string(from)), slog.String("to", string(to)))
		if deps.circuits != nil {
			deps.circuits.changed(key, string(to))
		}
		if transitions != nil {
			transitions.Add(context.Background(), 1, metric.WithAttributes(telemetry.KeyBreakerCircuit.String(key), telemetry.KeyBreakerState.String(string(to))))
		}
	}}, eph)
	brk.OnError = func(err error) { logger.Warn("fleet breaker: shared store", slog.Any("error", err)) }
	// Prices: provider-returned cost first (in the gateway), then the live
	// sheet the operator put (refreshed from the store every 30s), then the
	// built-in rates, then unpriced.
	live := price.NewLive(storedSheet(stores.Catalog), clock, 30*time.Second)
	_ = live.Refresh(context.Background()) // no sheet yet is not an error worth stopping for
	builtIn := price.BuiltIn()
	// Last, the prices operators typed on a provider's models: a sheet names
	// a model first (docs/2026-10-08-design-providers.md §1).
	provPrices := price.NewLive(providerPrices(stores.Catalog), clock, 30*time.Second)
	_ = provPrices.Refresh(context.Background())
	// Retry jitter draws from the node's injected randomness (WithRandom)
	// when one is given, so a seeded node backs off reproducibly.
	jitter := rand.Float64
	if deps.Random != nil {
		r := deps.Random
		jitter = func() float64 { return domain.Float64(r) }
	}
	// The gateway's waits (backoff, the attempt's idle bound, the admission
	// queue) and the loop's watch of a call in flight (its heartbeat to the
	// turn and its deadline) are on the wall's timers, unless a test hands
	// the node its loops' timers (WithRuntimeTimers): then on those, so a
	// call is held and released by the test's clock. The loop's other waits
	// stay the wall's.
	var callTimers loop.Timers = SystemTimers{}
	switch {
	case deps.CallTimers != nil:
		callTimers = deps.CallTimers
	case deps.RuntimeTimers != nil:
		callTimers = deps.RuntimeTimers
	}
	pricer := price.Chain(deps.Pricer, live, builtIn, provPrices)
	gw := gateway.New(gateway.Config{
		Providers: provs, Breaker: brk, Pricer: pricer,
		Clock: clock, Timers: callTimers, Jitter: jitter, Tracer: tel.Tracer("arbor.llm"), Meter: tel.Meter("arbor.llm"),
	})
	otelMode, err := cfg.ExchangesOTelMode()
	if err != nil {
		return nil, err
	}
	exchanges, err := exchangeSinks(ctx, cfg, deps, arts, clock, logger, knob)
	if err != nil {
		_ = closeTools()
		return nil, err
	}
	eng, err := loop.New(loop.Config{
		Generator: gw, Steps: coord, ActorLedgers: coord, Agents: coord, Modules: modules, ContextCache: eph, Artifacts: arts, Sources: sources,
		ToolPricer:  price.ToolChain(deps.ToolPricer, live, builtIn),
		Definitions: &loop.PinnedDefinitions{},
		Clock:       clock, IDs: ids, Random: deps.Random, Timers: SystemTimers{}, CallTimers: callTimers, Tracer: tel.Tracer("arbor.loop"), Logger: logger, Metrics: tel.Instruments(),
		Base: baseModel, DemoTools: cfg.DemoTools, Exchanges: exchanges, ExchangeRecords: exchange.NewReader(arts), ExchangesOTel: otelMode, Ledger: coord, Knob: knob,
		Searcher: searcher,
	})
	if err != nil {
		_ = closeTools()
		return nil, domain.Internal("loop engine", err)
	}
	return &Engine{Gateway: gw, Loop: eng, Breaker: brk, Prices: live, ProviderPrices: provPrices, Profiles: pricer.(price.Profiler), Models: provs, Close: closeTools, Tools: ToolChain(sources)}, nil
}

// providerPrices is the prices typed on the fleet's providers' models as
// a sheet of exact entries, by the API each provider speaks.
func providerPrices(c catalog.Providers) price.Source {
	return price.SourceFunc(func(ctx context.Context) (*price.Sheet, error) {
		all, err := c.ListProviders(ctx)
		if err != nil {
			return nil, err
		}
		var entries []price.Entry
		for _, p := range all {
			for _, m := range p.Models {
				if m.Price != nil {
					entries = append(entries, price.Entry{Provider: p.API, Model: m.ID, Price: *m.Price})
				}
			}
		}
		return price.SheetOf("providers", entries), nil
	})
}

// storedSheet is the operator's price sheet as the catalog keeps it.
func storedSheet(c catalog.Config) price.StoredSource {
	return price.StoredSource{Read: func(ctx context.Context) ([]byte, bool, error) {
		p, err := c.GetPriceSheet(ctx)
		if domain.HasCode(err, "not_found") {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return p.Sheet, true, nil
	}}
}

// exchangeSinks is where the loop records every model call: the artifact
// record (unless Config.Exchanges is "off"), then the sinks WithExchangeSink
// added. Exchanges is the kill switch for every sink: "off" means no exchange
// is recorded anywhere, not just that the artifact copy is skipped. Langfuse
// is reached through the OTLP exporter, not a sink (README.md).
//
// Every sink, the ones WithExchangeSink added included, sits behind the
// live exchanges knob (domain.TunableExchanges, booting from
// Config.Exchanges): the fleet can turn recording off and on again without
// a restart.
func exchangeSinks(ctx context.Context, cfg Config, deps Deps, arts domain.ArtifactStore, clock domain.Clock, logger *slog.Logger, knob func(string) string) (domain.ExchangeSink, error) {
	switch cfg.Exchanges {
	case "", "artifacts":
	case "off":
		logger.InfoContext(ctx, "exchanges recording is off: no exchange sink runs")
	default:
		return nil, domain.Invalid("unknown exchanges mode", domain.FieldDetail("exchanges", "enum", cfg.Exchanges+" (artifacts|off)"))
	}

	sinks := []domain.ExchangeSink{exchange.NewArtifactSink(arts, clock)}
	sinks = append(sinks, deps.ExchangeSinks...)
	return switchedSink{sink: exchange.Tee(sinks...), off: func() bool { return knob(domain.TunableExchanges) == "off" }}, nil
}

// switchedSink records through sink unless off says the knob is off.
type switchedSink struct {
	sink domain.ExchangeSink
	off  func() bool
}

func (s switchedSink) Record(ctx context.Context, x *domain.Exchange) error {
	if s.off() {
		return nil
	}
	return s.sink.Record(ctx, x)
}

// engineText answers ctx.llm.text(prompt) from a hook through the loop
// engine (loop.Engine.Text): one user message under the node's base
// policy, no tools, no history. It is a model call (model.md §10.5): it
// returns what served it, what it cost and its exchange, recorded as the
// loop's calls are, and the script host op that drives this func
// (script/vm.go's llmText) records it on the step like any other call.
func engineText(eng *loop.Engine) script.LLM {
	return func(ctx context.Context, c script.LLMTextCall) (script.LLMTextResult, error) {
		res, err := eng.Text(ctx, loop.TextCall{Agent: c.Agent, Call: c.Call, Prompt: c.Prompt, Active: c.Active})
		if err != nil {
			return script.LLMTextResult{}, err
		}
		return script.LLMTextResult{Text: res.Text, Provider: res.Served.Provider, Model: res.Served.Model, Usage: res.Usage, Cost: res.Cost, Exchange: res.Exchange}, nil
	}
}

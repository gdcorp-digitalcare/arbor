package arbor

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	outmod "github.com/loaapp/arbor/module/outbound"
	outmem "github.com/loaapp/arbor/module/outbound/store/memory"
	outpg "github.com/loaapp/arbor/module/outbound/store/postgres"
	outsqlite "github.com/loaapp/arbor/module/outbound/store/sqlite"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/egress"
)

// The outbound module (docs/2026-10-04-design-resource.md §5) is one of the node's
// standard modules: an ingress's outbound target (ingresses.<name>.outbound,
// docs/2026-11-06-design-exposure.md D5) pushes the outbox of the root a session
// opened through it talks to to a webhook. Its cursors live beside the
// kernel's tables (OutboundStore); it reads the exposed roots' streams
// from the ephemeral store, asks the kernel's store only whether a closing
// root's stream is still owed entries (the pump's backlog) and whether a
// session exists, and sends through the node's egress: arbor:http's
// transport (WithHTTPTransport) and address guard (--http-allow, the
// node's own address), one policy for everything the node sends out.

// withOutboundModule adds the outbound module to mods and returns it (nil
// when a composer registered its own module of the name).
func withOutboundModule(ctx context.Context, mods []module.Module, cfg Config, deps Deps, stores Stores, clock domain.Clock, tel *telemetry.Telemetry, logger *slog.Logger) ([]module.Module, *outmod.Module, error) {
	for _, m := range mods {
		if m != nil && m.Name() == outmod.Name {
			return mods, nil, nil
		}
	}
	store := deps.OutboundStore
	if store == nil {
		var err error
		if store, err = OutboundStore(ctx, stores.Coord); err != nil {
			return nil, nil, err
		}
	}
	var self []string
	if cfg.Listen != "" {
		self = append(self, cfg.Listen)
	}
	guard, err := egress.New(cfg.HTTPAllow, self)
	if err != nil {
		return nil, nil, domain.Invalid("--http-allow takes CIDRs and host:port pairs", domain.FieldDetail("http_allow", "format", err.Error()))
	}
	resolver := deps.Secrets
	d := outmod.Deps{Tick: deps.ModuleAfter, Store: store, Streams: stores.Ephemeral, Backlog: streamBacklog{coord: stores.Coord}, Session: stores.Coord, Ledger: outboxLedger{coord: stores.Coord},
		Transport: deps.HTTPTransport, Guard: guard, Clock: clock, Logger: logger, Node: cfg.NodeID, LeaseTTL: cfg.LeaseTTL,
		Secrets: func(ctx context.Context, v string) (string, error) {
			return secrets.ResolveRef(ctx, resolver, domain.SecretContext{}, v)
		},
		Observer: newOutboundObserver(tel, cfg.NodeID), UserAgent: "Arbor/" + Version, MaxTimeout: cfg.HTTPMaxTimeout, Formats: outboundFormats(),
		WaitSessions: outboundWaitSessions(cfg.RedisReaders)}
	if deps.HTTPResolver != nil {
		d.Resolver = deps.HTTPResolver
	}
	m, err := outmod.New(d)
	if err != nil {
		return nil, nil, err
	}
	return append(append([]module.Module{}, mods...), m), m, nil
}

// outboundWaitSessions bounds the sessions the outbound loop waits on
// apart on a Redis cluster, each with a connection of the readers' pool: an
// eighth of the pool (32 of the default 256), so webhook waits never drain
// a small pool and the participants' tails keep their share.
func outboundWaitSessions(readers int) int {
	if readers <= 0 {
		readers = DefaultRedisReaders
	}
	return max(1, readers/8)
}

// OutboundStore is the outbound module's store for a coordination store:
// its tables in the same database (SQLite through the kernel store's
// handle, Postgres through its pool), each migrated here; in process for
// any other store (the in-memory profile, a test's wrapper).
func OutboundStore(ctx context.Context, coord domain.CoordinationStore) (outmod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := outsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "outbound"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := outpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "outbound"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return outmem.New(), nil
}

// streamBacklog is the kernel's answer to whether a root's stream is still
// owed entries it does not carry (outbound.Backlog).
type streamBacklog struct{ coord domain.Bindings }

func (b streamBacklog) Pending(ctx context.Context, session, actor string) (bool, error) {
	entries, err := b.coord.StreamBacklog(ctx, domain.StreamQuery{Session: session})
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Stream == actor {
			return true, nil
		}
	}
	return false, nil
}

// outboxLedger is a root's outbox read by position from the kernel's
// store (outbound.Ledger): the session's exchange with the outside
// (Bindings.OutsideSince), its entries the actor emitted, as its stream
// carries them. The module reads it only to catch up what the stream
// trimmed past a cursor.
type outboxLedger struct{ coord domain.Bindings }

func (l outboxLedger) Since(ctx context.Context, session, actor string, after int64, limit int) ([]domain.Entry, error) {
	var out []domain.Entry
	for len(out) < limit {
		page, err := l.coord.OutsideSince(ctx, session, after, 500)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			after = e.Pos
			if e.Entry != domain.OutsideEmitted || e.Agent != actor {
				continue
			}
			fields := domain.StreamFields(domain.StreamEntry{
				SessionID: session, Stream: actor, Pos: e.Pos, Kind: e.Kind, Payload: e.Payload, For: e.For, CreatedAt: e.At})
			delete(fields, domain.StreamFieldPrev) // the outside read does not say a row's previous one: not known
			out = append(out, domain.Entry{ID: domain.StreamEntryID(e.Pos), Fields: fields})
			if len(out) == limit {
				break
			}
		}
		if len(page) < 500 {
			break
		}
	}
	return out, nil
}

// outboundObserver is the module's telemetry: a span per attempt
// (arbor.outbound.deliver) linked to the entry's trace, the deliveries by
// outcome and their latency.
type outboundObserver struct {
	tracer     trace.Tracer
	deliveries metric.Int64Counter
	latency    metric.Float64Histogram
	node       string
}

func newOutboundObserver(tel *telemetry.Telemetry, node string) outboundObserver {
	meter := tel.Meter("arbor.outbound")
	deliveries, _ := meter.Int64Counter(telemetry.MetricOutboundDeliveries, metric.WithDescription("outbound target attempts by outcome"))
	latency, _ := meter.Float64Histogram(telemetry.MetricOutboundLatency, metric.WithUnit("s"), metric.WithDescription("outbound target attempt latency"))
	return outboundObserver{tracer: tel.Tracer("arbor.outbound"), deliveries: deliveries, latency: latency, node: node}
}

func (o outboundObserver) Deliver(ctx context.Context, a outmod.Delivery) (context.Context, func(string, error)) {
	f := telemetry.Facets{SessionID: a.Session, Ingress: a.Ingress, BundleApp: a.App, NodeID: o.node}
	opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(append(f.Attributes(), telemetry.KeyModule.String(outmod.Name), telemetry.KeyOutboundPos.Int64(a.Pos))...)}
	if a.TraceContext != "" {
		remote := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": a.TraceContext})
		if sc := trace.SpanContextFromContext(remote); sc.IsValid() {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc}))
		}
	}
	ctx, span := o.tracer.Start(ctx, telemetry.SpanOutboundDeliver, opts...)
	start := time.Now()
	return ctx, func(outcome string, err error) {
		attrs := metric.WithAttributes(telemetry.KeyOutboundOutcome.String(outcome), telemetry.KeyIngress.String(a.Ingress), telemetry.KeyBundleApp.String(a.App))
		o.deliveries.Add(ctx, 1, attrs)
		o.latency.Record(ctx, time.Since(start).Seconds(), attrs)
		span.SetAttributes(telemetry.KeyOutboundOutcome.String(outcome))
		if err != nil {
			span.RecordError(err)
			span.SetAttributes(telemetry.KeyErrorType.String(domain.CodeOf(err)))
			if outcome != outmod.OutcomeDelivered {
				span.SetStatus(codes.Error, err.Error())
			}
		}
		span.End()
	}
}

func (outboundObserver) Inject(ctx context.Context, h http.Header) {
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(h))
}

// outboundStatus is the module as the operator's read sees it
// (usecase.OutboundReader).
type outboundStatus struct{ m *outmod.Module }

func (o outboundStatus) Outbound(ctx context.Context, session string) ([]usecase.OutboundIngress, error) {
	cs, as, err := o.m.Status(ctx, session)
	if err != nil {
		return nil, err
	}
	out := make([]usecase.OutboundIngress, 0, len(cs))
	for _, c := range cs {
		g := usecase.OutboundIngress{Ingress: c.Ingress, Agent: c.Agent, Actor: c.Actor, Kind: c.Target.Kind, URL: c.Target.URL, Types: c.Target.Types,
			Position: c.Position, Delivered: c.Delivered, DeadLetters: c.DeadLetters, Attempts: c.Attempts, LastError: c.LastError,
			LastAttemptAt: timePtr(c.LastAttemptAt), NextAt: timePtr(c.NextAt), Closing: c.Closing, Done: c.Done, Owner: c.Owner,
			Failures: []usecase.OutboundFailure{}}
		for _, a := range as {
			if a.Ingress == c.Ingress {
				g.Failures = append(g.Failures, usecase.OutboundFailure{Pos: a.Pos, At: a.At, Status: a.Status, Error: a.Error, Dead: a.Dead})
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

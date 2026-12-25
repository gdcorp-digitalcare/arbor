package telemetry

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// Config selects where telemetry goes. Both sinks may be enabled: the store
// serves local queries, OTLP feeds an external collector.
type Config struct {
	ServiceName  string
	InMemory     bool   // retain spans/logs in-process for CLI queries
	OTLPEndpoint string // host:port of a plain-HTTP OTLP collector, or a base URL (signals at <url>/v1/<signal>); empty disables
	StoreMax     int    // per-signal retention for the in-memory store (0 = default)
	// MetricsRetention and MetricsMaxPoints bound the in-memory metric
	// store: how long a series' points are kept and how many at most
	// (zero = DefaultMetricsRetention, DefaultMetricsMaxPoints).
	MetricsRetention time.Duration
	MetricsMaxPoints int
	Stderr           io.Writer // also write logs here as text (nil disables); trace ids included
	Level            slog.Leveler
}

// Telemetry wires tracer, logger, and meter providers over the configured
// sinks.
type Telemetry struct {
	tp     *sdktrace.TracerProvider
	lp     *sdklog.LoggerProvider
	mp     *sdkmetric.MeterProvider
	reader *sdkmetric.ManualReader // the in-memory sink's view of the meters
	store  *Store
	// deferred is the slot of a shared trace store opened after boot
	// (ExportTraces)
	deferred *deferredLogs
	points   *MetricStore // the in-memory sink's points over time (Metrics.Sample)
	inst     *Metrics
	logger   *slog.Logger
	stdlog   *log.Logger // the standard library route into the same handler
}

// New builds providers, installs W3C trace-context propagation globally, and
// returns the handle used for Tracer/Logger access and shutdown.
func New(ctx context.Context, cfg Config) (*Telemetry, error) {
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(semconv.ServiceName(cfg.ServiceName)))
	if err != nil {
		return nil, err
	}

	t := &Telemetry{deferred: &deferredLogs{}}
	var traceOpts []sdktrace.TracerProviderOption
	var logOpts []sdklog.LoggerProviderOption
	var metricOpts []sdkmetric.Option
	traceOpts = append(traceOpts, sdktrace.WithResource(res))
	logOpts = append(logOpts, sdklog.WithResource(res), sdklog.WithProcessor(t.deferred))
	metricOpts = append(metricOpts, sdkmetric.WithResource(res))

	if cfg.InMemory {
		t.store = NewStore(cfg.StoreMax)
		traceOpts = append(traceOpts, sdktrace.WithSyncer(t.store))
		logOpts = append(logOpts, sdklog.WithProcessor(sdklog.NewSimpleProcessor(t.store)))
		t.reader = sdkmetric.NewManualReader()
		t.points = NewMetricStore(cfg.MetricsRetention, cfg.MetricsMaxPoints)
		metricOpts = append(metricOpts, sdkmetric.WithReader(t.reader))
	}
	if cfg.OTLPEndpoint != "" {
		// host:port is a plain-HTTP collector; a URL (https://cloud.langfuse.com/api/public/otel)
		// is a base each signal's /v1/<signal> path is joined to. Headers,
		// timeouts and the rest come from the standard OTEL_EXPORTER_OTLP_*
		// environment, which the exporters read themselves; a signal whose
		// OTEL_<SIGNAL>_EXPORTER is "none" is not exported (Langfuse takes
		// traces only).
		base, isURL := strings.TrimRight(cfg.OTLPEndpoint, "/"), strings.Contains(cfg.OTLPEndpoint, "://")
		if os.Getenv("OTEL_TRACES_EXPORTER") != "none" {
			opt := []otlptracehttp.Option{otlptracehttp.WithEndpoint(cfg.OTLPEndpoint), otlptracehttp.WithInsecure()}
			if isURL {
				opt = []otlptracehttp.Option{otlptracehttp.WithEndpointURL(base + "/v1/traces")}
			}
			te, err := otlptracehttp.New(ctx, opt...)
			if err != nil {
				return nil, err
			}
			traceOpts = append(traceOpts, sdktrace.WithBatcher(newAppService(te)))
		}
		if os.Getenv("OTEL_LOGS_EXPORTER") != "none" {
			opt := []otlploghttp.Option{otlploghttp.WithEndpoint(cfg.OTLPEndpoint), otlploghttp.WithInsecure()}
			if isURL {
				opt = []otlploghttp.Option{otlploghttp.WithEndpointURL(base + "/v1/logs")}
			}
			le, err := otlploghttp.New(ctx, opt...)
			if err != nil {
				return nil, err
			}
			logOpts = append(logOpts, sdklog.WithProcessor(sdklog.NewBatchProcessor(le)))
		}
		if os.Getenv("OTEL_METRICS_EXPORTER") != "none" {
			opt := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(cfg.OTLPEndpoint), otlpmetrichttp.WithInsecure()}
			if isURL {
				opt = []otlpmetrichttp.Option{otlpmetrichttp.WithEndpointURL(base + "/v1/metrics")}
			}
			me, err := otlpmetrichttp.New(ctx, opt...)
			if err != nil {
				return nil, err
			}
			metricOpts = append(metricOpts, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(me)))
		}
	}

	t.tp = sdktrace.NewTracerProvider(traceOpts...)
	t.lp = sdklog.NewLoggerProvider(logOpts...)
	t.mp = sdkmetric.NewMeterProvider(metricOpts...)
	t.inst = newMetrics(t.mp.Meter("arbor"), t.reader, t.points)
	otel.SetTracerProvider(t.tp)
	otel.SetMeterProvider(t.mp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{}))
	var h slog.Handler = otelslog.NewHandler(cfg.ServiceName, otelslog.WithLoggerProvider(t.lp))
	if cfg.Stderr != nil {
		level := cfg.Level
		if level == nil {
			level = slog.LevelInfo
		}
		h = &teeHandler{handlers: []slog.Handler{h, &traceIDHandler{Handler: slog.NewTextHandler(cfg.Stderr, &slog.HandlerOptions{Level: level})}}}
	}
	t.logger = slog.New(h)

	// Dependencies that log through the standard library (the OTel error
	// handler fallback, http.Server with a nil ErrorLog, SDK warnings) are
	// routed into the same handler so nothing reaches stderr as a raw line:
	// each line becomes one WARN record marked source=stdlog, subject to the
	// same level and sinks. Flags are cleared so the std logger's own
	// timestamp header does not end up inside the message.
	t.stdlog = slog.NewLogLogger(&stdlogHandler{Handler: h}, slog.LevelWarn)
	log.SetFlags(0)
	log.SetOutput(t.stdlog.Writer())
	return t, nil
}

// StdLogger returns a *log.Logger that writes through the slog handler at
// WARN with source=stdlog, for dependencies that take one rather than the
// global std logger (http.Server.ErrorLog, httputil.ReverseProxy.ErrorLog).
func (t *Telemetry) StdLogger() *log.Logger { return t.stdlog }

// Tracer returns a named tracer.
func (t *Telemetry) Tracer(name string) trace.Tracer { return t.tp.Tracer(name) }

// Meter returns a named meter. Instruments are named in facets.go.
func (t *Telemetry) Meter(name string) metric.Meter { return t.mp.Meter(name) }

// Instruments returns the typed instruments (metrics.go), created once
// with the providers.
func (t *Telemetry) Instruments() *Metrics { return t.inst }

// MetricStore returns the in-memory metric points, or nil when not enabled.
func (t *Telemetry) MetricStore() *MetricStore { return t.points }

// Metric is one time series as the in-memory sink reads it: a counter's or
// gauge's current value, a histogram's sum (Value) and count with its
// bounds and its count in each bucket since the node started
// (len(Bounds)+1, the last +Inf),
// with its attributes.
type Metric struct {
	Name       string            `json:"name"`
	Unit       string            `json:"unit,omitempty"`
	Attributes map[string]string `json:"attributes"`
	Value      float64           `json:"value"`
	Count      uint64            `json:"count,omitempty"`   // histograms
	Bounds     []float64         `json:"bounds,omitempty"`  // histograms
	Buckets    []uint64          `json:"buckets,omitempty"` // histograms
}

// Metrics reads every instrument's current value from the in-memory sink;
// nil when the sink is not enabled.
func (t *Telemetry) Metrics(ctx context.Context) ([]Metric, error) {
	if t.reader == nil {
		return nil, nil
	}
	var rm metricdata.ResourceMetrics
	if err := t.reader.Collect(ctx, &rm); err != nil {
		return nil, err
	}
	var out []Metric
	attrs := func(set attribute.Set) map[string]string {
		m := map[string]string{}
		for _, kv := range set.ToSlice() {
			m[string(kv.Key)] = kv.Value.Emit()
		}
		return m
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: float64(p.Value)})
				}
			case metricdata.Sum[float64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: p.Value})
				}
			case metricdata.Gauge[int64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: float64(p.Value)})
				}
			case metricdata.Gauge[float64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: p.Value})
				}
			case metricdata.Histogram[int64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: float64(p.Sum), Count: p.Count,
						Bounds: append([]float64(nil), p.Bounds...), Buckets: append([]uint64(nil), p.BucketCounts...)})
				}
			case metricdata.Histogram[float64]:
				for _, p := range d.DataPoints {
					out = append(out, Metric{Name: m.Name, Unit: m.Unit, Attributes: attrs(p.Attributes), Value: p.Sum, Count: p.Count,
						Bounds: append([]float64(nil), p.Bounds...), Buckets: append([]uint64(nil), p.BucketCounts...)})
				}
			}
		}
	}
	return out, nil
}

// Logger returns an slog logger whose records carry the active span's
// trace and span IDs when logged with a context.
func (t *Telemetry) Logger() *slog.Logger { return t.logger }

// Store returns the in-memory store, or nil when not enabled.
func (t *Telemetry) Store() *Store { return t.store }

// ForceFlush drains pending spans, logs, and metrics to the sinks.
func (t *Telemetry) ForceFlush(ctx context.Context) error {
	return errors.Join(t.tp.ForceFlush(ctx), t.lp.ForceFlush(ctx), t.mp.ForceFlush(ctx))
}

// Shutdown flushes and releases the providers.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	return errors.Join(t.tp.Shutdown(ctx), t.lp.Shutdown(ctx), t.mp.Shutdown(ctx))
}

// teeHandler fans a record out to several handlers.
type teeHandler struct{ handlers []slog.Handler }

func (t *teeHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range t.handlers {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (t *teeHandler) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, h := range t.handlers {
		if h.Enabled(ctx, r.Level) {
			errs = append(errs, h.Handle(ctx, r.Clone()))
		}
	}
	return errors.Join(errs...)
}

func (t *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		out[i] = h.WithAttrs(attrs)
	}
	return &teeHandler{handlers: out}
}

func (t *teeHandler) WithGroup(name string) slog.Handler {
	out := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		out[i] = h.WithGroup(name)
	}
	return &teeHandler{handlers: out}
}

// stdlogHandler marks records that arrived through the standard library
// logger, so a dependency's line is told apart from ours.
type stdlogHandler struct{ slog.Handler }

func (h *stdlogHandler) Handle(ctx context.Context, r slog.Record) error {
	r.AddAttrs(slog.String(string(KeyLogSource), LogSourceStdlog))
	return h.Handler.Handle(ctx, r)
}

func (h *stdlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &stdlogHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *stdlogHandler) WithGroup(name string) slog.Handler {
	return &stdlogHandler{Handler: h.Handler.WithGroup(name)}
}

// traceIDHandler stamps trace_id/span_id from the context onto text logs so
// a terminal line can be joined to the trace store.
type traceIDHandler struct{ slog.Handler }

func (h *traceIDHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

func (h *traceIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &traceIDHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *traceIDHandler) WithGroup(name string) slog.Handler {
	return &traceIDHandler{Handler: h.Handler.WithGroup(name)}
}

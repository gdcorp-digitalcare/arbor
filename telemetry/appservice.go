package telemetry

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// appService exports each span under the service of the app it is about: a
// span carrying bundle.app has that app as its service.name, so a backend
// that groups by service (Elastic APM, Tempo, Datadog) shows the apps a node
// runs and not one service named after the node. A span of no app (a claim, a
// store's maintenance) keeps the node's. Logs and metrics keep the node's
// service and carry bundle.app as an attribute.
type appService struct {
	sdktrace.SpanExporter

	mu  sync.Mutex
	res map[string]*resource.Resource // by app; every span of a node has the node's resource
}

func newAppService(next sdktrace.SpanExporter) *appService {
	return &appService{SpanExporter: next, res: map[string]*resource.Resource{}}
}

// ExportSpans implements sdktrace.SpanExporter.
func (e *appService) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	out := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, s := range spans {
		out[i] = s
		for _, kv := range s.Attributes() {
			if kv.Key == KeyBundleApp && kv.Value.AsString() != "" {
				out[i] = spanOfApp{ReadOnlySpan: s, res: e.resource(s.Resource(), kv.Value.AsString())}
				break
			}
		}
	}
	return e.SpanExporter.ExportSpans(ctx, out)
}

func (e *appService) resource(node *resource.Resource, app string) *resource.Resource {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r, ok := e.res[app]; ok {
		return r
	}
	r, err := resource.Merge(node, resource.NewSchemaless(semconv.ServiceName(app)))
	if err != nil {
		return node
	}
	e.res[app] = r
	return r
}

type spanOfApp struct {
	sdktrace.ReadOnlySpan
	res *resource.Resource
}

func (s spanOfApp) Resource() *resource.Resource { return s.res }

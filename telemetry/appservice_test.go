package telemetry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// A span about an app is exported as that app's service, one about none as
// the node's, and the rest of the resource stays.
func TestASpanIsExportedAsItsAppsService(t *testing.T) {
	ctx := context.Background()
	mem := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(newAppService(mem)),
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", "node"), attribute.String("deployment.environment", "dev"))))
	for _, app := range []string{"billing", "factory", "billing", ""} {
		_, s := tp.Tracer("t").Start(ctx, "s:"+app, trace.WithAttributes(Facets{BundleApp: app}.Attributes()...))
		s.End()
	}
	got := map[string]string{}
	for _, s := range mem.GetSpans() {
		set := s.Resource.Set()
		name, ok := set.Value("service.name")
		require.True(t, ok)
		env, _ := set.Value("deployment.environment")
		assert.Equal(t, "dev", env.AsString())
		got[s.Name] = name.AsString()
	}
	assert.Equal(t, map[string]string{"s:billing": "billing", "s:factory": "factory", "s:": "node"}, got)
}

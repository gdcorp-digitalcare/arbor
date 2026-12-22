package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// An OTLP endpoint given as a URL (Langfuse's /api/public/otel) is a base:
// each signal goes to <base>/v1/<signal>, with the standard
// OTEL_EXPORTER_OTLP_HEADERS, and OTEL_<SIGNAL>_EXPORTER=none keeps a
// signal the backend does not take (Langfuse takes traces only) at home.
func TestAnOTLPURLIsABaseAndHonorsTheStandardEnvironment(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Basic%20cGs6c2s=")
	t.Setenv("OTEL_LOGS_EXPORTER", "none")
	t.Setenv("OTEL_METRICS_EXPORTER", "none")

	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "arbor-test", OTLPEndpoint: srv.URL + "/api/public/otel"})
	require.NoError(t, err)
	_, span := tel.Tracer("t").Start(ctx, "arbor.test.span")
	span.End()
	tel.Logger().InfoContext(ctx, "a line")
	require.NoError(t, tel.ForceFlush(ctx))
	require.NoError(t, tel.Shutdown(ctx))

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[string]string{"/api/public/otel/v1/traces": "Basic cGs6c2s="}, got)
}

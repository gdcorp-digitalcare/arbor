package telemetry_test

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

// A dependency that logs through the standard library (the OTel error
// handler fallback, http.Server with a nil ErrorLog, SDK warnings) must land
// in slog like everything else: structured, at WARN, marked as such, and in
// the in-memory store. Nothing may reach stderr as a raw line.
func TestStdLogIsRoutedIntoSlog(t *testing.T) {
	var buf bytes.Buffer
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true, Stderr: &buf})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	// A padded line and a bare error, as the std logger would print them.
	log.Print(strings.Repeat(" ", 200) + "\ncontext deadline exceeded")
	log.Printf("dependency says %s", "hello")
	require.NoError(t, tel.ForceFlush(context.Background()))

	logs := tel.Store().Logs(telemetry.Query{Facet: telemetry.KeyLogSource, Value: telemetry.LogSourceStdlog})
	require.Len(t, logs, 2, "every std log line is a store record")
	for _, l := range logs {
		assert.Equal(t, "WARN", l.Severity)
	}
	assert.Equal(t, "dependency says hello", logs[1].Body)
	assert.Contains(t, logs[0].Body, "context deadline exceeded")

	// The text sink shows slog lines only: no std-log timestamp header, no
	// raw line, the multi-line message quoted into one record.
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		assert.True(t, strings.HasPrefix(line, "time="), "raw line reached stderr: %q", line)
		assert.Contains(t, line, "level=WARN")
		assert.Contains(t, line, string(telemetry.KeyLogSource)+"="+telemetry.LogSourceStdlog)
	}
	assert.Equal(t, 2, strings.Count(buf.String(), "\n"), "one text line per std log call")
}

// StdLogger is the *log.Logger to hand dependencies that take one
// (http.Server.ErrorLog, httputil.ReverseProxy.ErrorLog): same route.
func TestStdLoggerHandsDependenciesTheSameRoute(t *testing.T) {
	tel, err := telemetry.New(context.Background(), telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	tel.StdLogger().Printf("http: panic serving %s", "127.0.0.1:1")
	require.NoError(t, tel.ForceFlush(context.Background()))

	logs := tel.Store().Logs(telemetry.Query{NamePrefix: "http: panic serving"})
	require.Len(t, logs, 1)
	assert.Equal(t, "WARN", logs[0].Severity)
	assert.Equal(t, telemetry.LogSourceStdlog, logs[0].Attr(telemetry.KeyLogSource))
}

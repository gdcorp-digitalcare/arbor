package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor metrics series <metric>` reads GET /v1/admin/metrics/series, its
// --where filters passed as dimensions; `arbor metrics list` lists what is
// stored (GET /v1/admin/metrics's names alone). The route's body as JSON
// either way.
func TestMetricsCommands(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/admin/metrics" {
			_, _ = w.Write([]byte(`{"metrics":[{"name":"x","value":1}],"names":[{"name":"arbor.runtime.turns","kind":"counter","unit":"{turn}","dimensions":["node.id"]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"arbor.runtime.turns","kind":"counter","series":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) (string, error) {
		var err error
		out := capture(t, func() {
			c := newMetricsCmd(cfg)
			c.SetArgs(args)
			c.SetOut(io.Discard)
			c.SetErr(io.Discard)
			err = c.ExecuteContext(context.Background())
		})
		return out, err
	}
	out, err := run("series", "arbor.runtime.turns", "--window", "6h", "--step", "5m", "--agg", "sum", "--where", "node.id=n1", "--where", "turn.exit=final", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"kind": "counter"`)
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, `"names"`)
	assert.NotContains(t, out, `"metrics"`, "the listing alone")
	_, err = run("series", "arbor.runtime.turns", "--where", "nodeid")
	assert.Error(t, err, "a filter is dimension=value")
	assert.Equal(t, []string{
		"/v1/admin/metrics/series?agg=sum&name=arbor.runtime.turns&node.id=n1&step=5m&turn.exit=final&window=6h",
		"/v1/admin/metrics",
	}, got)
}

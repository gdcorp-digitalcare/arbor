package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type providerCall struct {
	Method, Path string
	Body         map[string]any
}

// providerServer answers GET with stored (404 when nil) and records every
// request.
func providerServer(t *testing.T, stored string) (*httptest.Server, *[]providerCall) {
	var calls []providerCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := providerCall{Method: r.Method, Path: r.URL.Path}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &c.Body))
		}
		calls = append(calls, c)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && stored == "" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found.provider","reason":"provider \"cf\" not found"}`))
			return
		}
		if r.Method == "GET" {
			_, _ = w.Write([]byte(stored))
			return
		}
		_, _ = w.Write([]byte(`{"name":"cf"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func runAdmin(t *testing.T, srv *httptest.Server, args ...string) error {
	admin := newAdminCmd(&cliConfig{Server: srv.URL, Token: "tok"})
	admin.SetArgs(args)
	admin.SetOut(io.Discard)
	admin.SetErr(io.Discard)
	return admin.ExecuteContext(context.Background())
}

// The play node's operator puts its providers exactly so
// (docs/2026-10-08-design-providers.md §3): a new provider is the flags' fields.
func TestProviderSetNew(t *testing.T) {
	srv, calls := providerServer(t, "")
	require.NoError(t, runAdmin(t, srv, "provider", "set", "cf", "--api", "chat", "--base-url", "https://gw.example/v1/${ACCOUNT}/compat",
		"--header", "cf-aig-authorization=Bearer ${CLOUDFLARE_GW_API_TOKEN}"))
	require.Len(t, *calls, 2)
	assert.Equal(t, providerCall{Method: "GET", Path: "/v1/admin/providers/cf"}, (*calls)[0])
	assert.Equal(t, providerCall{Method: "PUT", Path: "/v1/admin/providers/cf", Body: map[string]any{
		"api": "chat", "base_url": "https://gw.example/v1/${ACCOUNT}/compat",
		"headers": map[string]any{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}"},
	}}, (*calls)[1])
}

// A put on an existing provider changes what its flags give and keeps the
// rest: the models and their curation (without the read-only sheet
// price), the redacted key (which the node keeps), the other headers.
func TestProviderSetKeepsTheRest(t *testing.T) {
	stored := `{"name":"cf","api":"chat","base_url":"https://gw/v1","api_key":"[redacted]","headers":{"a":"[redacted]","b":"x"},
		"models":[{"id":"m","offered":true,"note":"n","sheet_price":{"input":1}}],"listed_at":"2026-10-08T00:00:00Z","updated_at":"2026-10-08T00:00:00Z","updated_by":"ops"}`
	srv, calls := providerServer(t, stored)
	require.NoError(t, runAdmin(t, srv, "provider", "set", "cf", "--note", "the gateway", "--header", "b=", "--header", "c=3"))
	require.Len(t, *calls, 2)
	assert.Equal(t, map[string]any{
		"api": "chat", "base_url": "https://gw/v1", "api_key": "[redacted]", "note": "the gateway",
		"headers": map[string]any{"a": "[redacted]", "c": "3"},
		"models":  []any{map[string]any{"id": "m", "offered": true, "note": "n"}},
	}, (*calls)[1].Body)

	assert.Error(t, runAdmin(t, srv, "provider", "set", "cf", "--header", "novalue"))
}

// get, list, refresh and rm are one request each.
func TestProviderReadsRefreshRemove(t *testing.T) {
	srv, calls := providerServer(t, `{"name":"cf"}`)
	require.NoError(t, runAdmin(t, srv, "provider", "list"))
	require.NoError(t, runAdmin(t, srv, "provider", "get", "cf"))
	require.NoError(t, runAdmin(t, srv, "provider", "refresh", "cf"))
	require.NoError(t, runAdmin(t, srv, "provider", "rm", "cf", "--yes"))
	var got []string
	for _, c := range *calls {
		got = append(got, c.Method+" "+c.Path)
	}
	assert.Equal(t, []string{
		"GET /v1/admin/providers", "GET /v1/admin/providers/cf",
		"POST /v1/admin/providers/cf/refresh", "DELETE /v1/admin/providers/cf",
	}, got)
}

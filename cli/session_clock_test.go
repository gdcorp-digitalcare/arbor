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

// `arbor admin session clock advance --session s1 --by 24h`: POST
// /v1/admin/sessions/s1/clock/advance {by: "24h"}, the route's body
// printed as JSON; --session and --by are required.
func TestAdminSessionClockAdvance(t *testing.T) {
	var paths []string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s1","clock_offset_ms":86400000,"due":1}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	stdout := capture(t, func() {
		admin := newAdminCmd(cfg)
		admin.SetArgs([]string{"session", "clock", "advance", "--session", "s1", "--by", "24h", "--json"})
		require.NoError(t, admin.ExecuteContext(context.Background()))
	})
	assert.Equal(t, []string{"POST /v1/admin/sessions/s1/clock/advance"}, paths)
	assert.Equal(t, map[string]any{"by": "24h"}, body)
	assert.Contains(t, stdout, `"clock_offset_ms": 86400000`)

	for _, args := range [][]string{{"session", "clock", "advance", "--by", "1h"}, {"session", "clock", "advance", "--session", "s1"}} {
		admin := newAdminCmd(cfg)
		admin.SetArgs(args)
		admin.SetOut(io.Discard)
		admin.SetErr(io.Discard)
		assert.Error(t, admin.ExecuteContext(context.Background()), "%v", args)
	}
	assert.Len(t, paths, 1, "nothing more reached the node")
}

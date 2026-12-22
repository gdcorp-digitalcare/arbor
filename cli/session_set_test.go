package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor session open --set key=value` sends the session level of the
// configuration as sessions.open's settings, a value read as JSON when it is.
func TestSessionOpenSetsTheSessionLevel(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = w.Write([]byte(`{"session_id":"s1","app":"care","release":"1.0.0","roots":{}}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	_, _, err := runSession(t, cfg, "open", "--app", "care",
		"--set", `app.caps=[{"counter":"steps","scope":"session","thresholds":[{"at":5,"action":"stop"}]}]`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"app.caps": []any{map[string]any{"counter": "steps", "scope": "session",
		"thresholds": []any{map[string]any{"at": float64(5), "action": "stop"}}}}}, gotBody["settings"])

	gotBody = nil
	_, _, err = runSession(t, cfg, "open", "--app", "care")
	require.NoError(t, err)
	assert.NotContains(t, gotBody, "settings", "none given, none sent")

	_, _, err = runSession(t, cfg, "open", "--app", "care", "--set", "app.caps")
	require.Error(t, err, "a --set without a value")
}

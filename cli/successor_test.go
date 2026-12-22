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

// The successor and the steps cap from the shell (docs/model.md §2.1 "The
// successor", §2.7): `arbor session open --steps-cap`, `arbor session
// get` naming the session it continues and the one that continues it with
// its steps against the cap, and a partition post that reached a successor
// saying so.
func TestSessionGetAndTheStepsCap(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/apps/care/ingress/latest/sessions":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			_, _ = w.Write([]byte(`{"session_id":"s1","app":"care","release":"1.0.0","roots":{}}`))
		case "GET /v1/apps/care/sessions/s2":
			_, _ = w.Write([]byte(`{"session":{"id":"s2","app":"care","release":"1.0.0","revision":3,"status":"closed","partition":"acme","partition_mode":"one",
				"successor":"s3","predecessor":"s1","meter":{"steps":207},"steps":{"cap":200,"grace":20}}}`))
		case "POST /v1/apps/care/ingress/latest/partitions/acme/roots/front/messages":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"session_id":"s3","opened":false,"app":"care","release":"1.0.0","partition":"acme","partition_mode":"one","predecessor":"s2","message_id":"m9","seq":1,"agent_id":"a3"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	_, _, err := runSession(t, cfg, "open", "--app", "care", "--steps-cap", "200", "--steps-grace", "20")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"cap": float64(200), "grace": float64(20)}, gotBody["steps"])
	gotBody = nil
	_, _, err = runSession(t, cfg, "open", "--app", "care")
	require.NoError(t, err)
	assert.NotContains(t, gotBody, "steps", "none given, none sent: the app's stands")

	out, _, err := runSession(t, cfg, "get", "--session", "s2", "--app", "care")
	require.NoError(t, err)
	assert.Contains(t, out, "session s2  care@1.0.0 r3  closed")
	assert.Contains(t, out, "partition: acme (mode one)")
	assert.Contains(t, out, "continued from: s1")
	assert.Contains(t, out, "continues as: s3")
	assert.Contains(t, out, "steps: 207 of a cap of 200 (+20 grace)")

	out, errOut, err := runSession(t, cfg, "send", "--app", "care", "--partition", "acme", "--root", "front", "hello")
	require.NoError(t, err)
	assert.Equal(t, "s3\n", out)
	assert.Contains(t, errOut, "session s3 continues s2")
}

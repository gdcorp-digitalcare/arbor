package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every command that posts a message or opens a session through the
// node's routes sends an Idempotency-Key, one per invocation, so a repeat
// of an invocation whose answer was lost lands once: --key names the key
// to repeat it under, and the key is printed (stderr; with --json, in the
// body, beside the node's repeated mark).
func TestSessionCommandsSendAnIdempotencyKey(t *testing.T) {
	var keys []string
	repeated := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"session":{"id":"s1","entry_agent":"a1","roots":{"front":"a1"}}}`))
			return
		}
		_, _ = io.ReadAll(r.Body)
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		rep := ""
		if repeated {
			rep = `,"repeated":true`
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/sessions"):
			_, _ = w.Write([]byte(`{"session_id":"s1","app":"care","roots":{"front":"a1"}}`))
		case strings.Contains(r.URL.Path, "/partitions/"):
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"session_id":"s1","opened":true,"app":"care","partition":"acme","message_id":"m1","seq":1,"agent_id":"a1"` + rep + `}`))
		default:
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"message_id":"m1","seq":1,"agent_id":"a1"` + rep + `}`))
		}
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	commands := map[string][]string{
		"open":      {"open", "--app", "care"},
		"send":      {"send", "--session", "s1", "--app", "care", "--root", "front", "hi"},
		"partition": {"send", "--partition", "acme", "--app", "care", "--root", "front", "hi"},
	}
	for name, args := range commands {
		t.Run(name, func(t *testing.T) {
			keys = nil
			repeated = false
			_, errOut, err := runSession(t, cfg, args...)
			require.NoError(t, err)
			_, _, err = runSession(t, cfg, args...)
			require.NoError(t, err)
			require.Len(t, keys, 2)
			assert.NotEmpty(t, keys[0])
			assert.NotEqual(t, keys[0], keys[1], "one key per invocation")
			assert.Contains(t, errOut, "key: "+keys[0], "the key is printed, to repeat the invocation under")

			// --key repeats an invocation under the key it names
			repeated = true
			out, errOut, err := runSession(t, cfg, append(append([]string(nil), args...), "--key", "k-lost", "--json")...)
			require.NoError(t, err)
			assert.Equal(t, "k-lost", keys[2])
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &body), out)
			assert.Equal(t, "k-lost", body["key"], "--json: the key beside the node's body")
			if name != "open" {
				assert.Equal(t, true, body["repeated"], "the node's repeat mark is the body's")
			}
			assert.NotContains(t, errOut, "no key")

			// a plain run names a repeat as one
			out, errOut, err = runSession(t, cfg, append(append([]string(nil), args...), "--key", "k-lost")...)
			require.NoError(t, err)
			if name != "open" {
				assert.Contains(t, errOut+out, "repeated", "told when the node had stored it already")
			}
		})
	}
}

// A failure that leaves it unknown whether the post applied says how to
// repeat it; a refusal does not.
func TestASendThatMayHaveAppliedSaysHowToRepeatIt(t *testing.T) {
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		code := "unavailable.store"
		if status == http.StatusConflict {
			code = "conflict.session_closing"
		}
		_, _ = w.Write([]byte(`{"code":"` + code + `","reason":"no","retryable":true}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	args := []string{"send", "--session", "s1", "--app", "care", "--root", "front", "--key", "k-9", "hi"}
	_, errOut, err := runSession(t, cfg, args...)
	require.Error(t, err)
	assert.Contains(t, errOut, "--key k-9", "repeat it under the same key")
	status = http.StatusConflict
	_, errOut, err = runSession(t, cfg, args...)
	require.Error(t, err)
	assert.NotContains(t, errOut, "--key k-9", "a refusal applied nothing")
}

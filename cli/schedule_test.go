package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runSchedules(t *testing.T, cfg *cliConfig, args ...string) (string, error) {
	t.Helper()
	c := newScheduleCmd(cfg)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.ExecuteContext(context.Background())
	return out.String(), err
}

const schedulesBody = `{"app":"brief","schedules":[
 {"name":"morning","description":"the morning brief","spec":"0 7 * * 1-5","partition":"acme","partition_source":"settings","overlap":"skip","paused":false,"armed":true,"kind":"user_msg",
  "next_run":"2026-10-12T07:00:00Z","last_run":{"tick":"2026-10-11T07:00:00Z","at":"2026-10-11T07:00:01Z","outcome":"fired","session_id":"s1","opened":true},
  "firings":[{"tick":"2026-10-11T07:00:00Z","at":"2026-10-11T07:00:01Z","outcome":"fired","session_id":"s1","opened":true}]},
 {"name":"tick","spec":"every 5m0s","overlap":"allow","paused":true,"armed":true,"kind":"client_event","next_run":"2026-10-11T09:05:00Z",
  "last_run":{"tick":"2026-10-11T09:00:00Z","at":"2026-10-11T09:00:00Z","outcome":"failed","error":"unavailable: down"},"attempts":2,"firings":[]},
 {"name":"idle","overlap":"skip","paused":false,"armed":false,"reason":"the environment gives it no spec (schedules.idle.spec)","kind":"user_msg","firings":[]}]}`

// `arbor schedule list` prints each schedule of the app: its spec, where it
// posts, its state, its next and last run.
func TestScheduleList(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(schedulesBody))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, err := runSchedules(t, cfg, "list", "--app", "brief")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/admin/apps/brief/schedules"}, paths)
	assert.Equal(t, `morning  0 7 * * 1-5 UTC  partition acme (settings)  skip  armed  next 2026-10-12T07:00:00Z
  last 2026-10-11T07:00:00Z fired  opened s1
tick  every 5m0s UTC  the app  allow  paused  next 2026-10-11T09:05:00Z  attempts 2
  last 2026-10-11T09:00:00Z failed  unavailable: down
idle  -  the app  skip  not armed: the environment gives it no spec (schedules.idle.spec)
`, out)

	out, err = runSchedules(t, cfg, "list", "--app", "brief", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"partition_source": "settings"`)
}

// pause and resume write the schedule's paused through the node and print
// it as it stands.
func TestSchedulePauseResume(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		paused := r.URL.Path == "/v1/admin/apps/brief/schedules/morning/pause"
		if paused {
			_, _ = w.Write([]byte(`{"name":"morning","spec":"0 7 * * 1-5","overlap":"skip","paused":true,"armed":true,"kind":"user_msg","next_run":"2026-10-12T07:00:00Z","firings":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"morning","spec":"0 7 * * 1-5","overlap":"skip","paused":false,"armed":true,"kind":"user_msg","next_run":"2026-10-12T07:00:00Z","firings":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, err := runSchedules(t, cfg, "pause", "morning", "--app", "brief")
	require.NoError(t, err)
	assert.Equal(t, "morning paused (next run 2026-10-12T07:00:00Z: it passes without firing)\n", out)
	out, err = runSchedules(t, cfg, "resume", "morning", "--app", "brief")
	require.NoError(t, err)
	assert.Equal(t, "morning resumed: next run 2026-10-12T07:00:00Z\n", out)
	assert.Equal(t, []string{"POST /v1/admin/apps/brief/schedules/morning/pause", "POST /v1/admin/apps/brief/schedules/morning/resume"}, paths)

	_, err = runSchedules(t, cfg, "pause", "--app", "brief")
	assert.Error(t, err, "a schedule's name is required")
}

// A resume that lifted the module's own hold while the overrides still pause
// the schedule says so, and what to change.
func TestScheduleResumeSaysTheOverridesStillPauseIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"morning","spec":"0 7 * * 1-5","overlap":"skip","paused":true,"armed":true,"kind":"user_msg","next_run":"2026-10-12T07:00:00Z","firings":[],"module_hold_cleared":true,"still_paused_by":"overrides"}`))
	}))
	defer srv.Close()
	out, err := runSchedules(t, &cliConfig{Server: srv.URL}, "resume", "morning", "--app", "brief")
	require.NoError(t, err)
	assert.Contains(t, out, "the module's own hold is cleared, but the overrides still pause it")
	assert.Contains(t, out, "schedule.morning.paused")
}

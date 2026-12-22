package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor admin partition erase <app> <partition>` (F5) erases the
// partition through POST /v1/admin/apps/{app}/partitions/{key}/erase and
// prints the route's body; it takes both arguments, escaped in the path.
func TestAdminPartitionErase(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"care","partition":"acme/1","sessions":["s1","s2"],"blobs":3,"complete":true}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	for _, args := range [][]string{{"partition", "erase", "care", "acme/1", "--yes"}, {"partition", "erase", "care", "acme/1", "--yes", "--json"}} {
		out := capture(t, func() {
			admin := newAdminCmd(cfg)
			admin.SetArgs(args)
			require.NoError(t, admin.ExecuteContext(context.Background()))
		})
		assert.Contains(t, out, `"sessions": [`)
		assert.Contains(t, out, `"blobs": 3`)
	}
	assert.Equal(t, []string{"POST /v1/admin/apps/care/partitions/acme%2F1/erase", "POST /v1/admin/apps/care/partitions/acme%2F1/erase"}, paths)

	for _, args := range [][]string{{"partition", "erase"}, {"partition", "erase", "care"}} {
		admin := newAdminCmd(cfg)
		admin.SetArgs(args)
		admin.SetOut(io.Discard)
		admin.SetErr(io.Discard)
		assert.Error(t, admin.ExecuteContext(context.Background()), "%v", args)
	}
	assert.Len(t, paths, 2, "nothing more reached the node")
}

// A refused erase reaches the operator with the schedules it paused: the
// node's error envelope carries them as details, and the command prints
// them on stderr, with the exit code of the conflict.
func TestAdminPartitionEraseRefusalNamesThePausedSchedules(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"conflict.partition_running","reason":"partition acme of care has 1 session(s) that have not ended; nothing was erased","retryable":true,"details":[` +
			`{"field":"sessions","code":"running","message":"session s9 is running: terminate it first","value":"s9"},` +
			`{"field":"schedules_paused","code":"paused","message":"schedule nightly of care is paused and stays paused until an operator resumes it: arbor schedule resume nightly --app care","value":"nightly"}]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	admin := newAdminCmd(cfg)
	admin.SetArgs([]string{"partition", "erase", "care", "acme", "--yes"})
	admin.SetOut(io.Discard)
	admin.SetErr(io.Discard)
	err := admin.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Equal(t, 5, ExitCode(err), "a conflict")
	var buf strings.Builder
	printError(&buf, err, false)
	assert.Contains(t, buf.String(), "arbor schedule resume nightly --app care")
	buf.Reset()
	printError(&buf, err, true)
	assert.Contains(t, buf.String(), `"value":"nightly"`)
}

// An erase whose purge calls did not all succeed prints its body and exits
// non-zero (6, unavailable): a script does not take it for a clean success.
// A body from a node that says complete (or nothing) exits 0.
func TestAdminPartitionEraseExitsNonZeroWhenIncomplete(t *testing.T) {
	body := `{"app":"care","partition":"acme","sessions":["s1"],"blobs":1,"module_failures":[{"session":"s1","module":"quality","error":"down"}],"complete":false}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	var err error
	out := capture(t, func() {
		admin := newAdminCmd(cfg)
		admin.SetArgs([]string{"partition", "erase", "care", "acme", "--yes", "--json"})
		admin.SetErr(io.Discard)
		err = admin.ExecuteContext(context.Background())
	})
	assert.Contains(t, out, `"module_failures"`, "the body is printed all the same")
	require.Error(t, err)
	assert.Equal(t, 6, ExitCode(err))
	assert.Contains(t, err.Error(), "sweep")
}

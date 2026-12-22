package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkServer answers every check route with body and records the requests.
func checkServer(t *testing.T, body string) (*httptest.Server, *[]string, *[]string) {
	t.Helper()
	var reqs, bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.RequestURI())
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs, &bodies
}

func runCheckAdmin(t *testing.T, cfg *cliConfig, stdin string, args ...string) (string, error) {
	t.Helper()
	var err error
	out := capture(t, func() {
		admin := newAdminCmd(cfg)
		admin.SetArgs(args)
		admin.SetIn(strings.NewReader(stdin))
		admin.SetErr(io.Discard)
		err = admin.ExecuteContext(context.Background())
	})
	return out, err
}

// `arbor admin check run` is one call of the sweep: GET /v1/admin/check with
// its flags as the query, the answer's findings printed, its cursor named
// when more is left; any error finding is exit 1, a warning alone is 0.
func TestAdminCheckRun(t *testing.T) {
	srv, reqs, _ := checkServer(t, `{"findings":[{"check":"counter","severity":"error","session":"s1","what":"counter.turns","detail":"the actor counts 3 turns"}],"skipped":[{"session":"s2","reason":"live"}],"read":9,"next":"CUR"}`)
	cfg := &cliConfig{Server: srv.URL}

	out, err := runCheckAdmin(t, cfg, "", "check", "run", "--app", "care", "--partition", "acme", "--check", "orphans", "--check", "stale", "--kind", "closed", "--limit", "50", "--after", "prev")
	require.Error(t, err)
	assert.Equal(t, 1, ExitCode(err), "an error finding is exit 1")
	assert.Equal(t, []string{"GET /v1/admin/check?after=prev&app=care&check=orphans%2Cstale&kind=closed&limit=50&partition=acme"}, *reqs)
	assert.Contains(t, out, "counter.turns")
	assert.Contains(t, out, "s2")
	assert.Contains(t, out, "--after CUR", "the human form says how to continue")

	out, err = runCheckAdmin(t, cfg, "", "check", "run", "--json")
	require.Error(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &body), out)
	assert.Equal(t, "CUR", body["next"], "--json prints the route's body")

	warn, _, _ := checkServer(t, `{"findings":[{"check":"blob","severity":"warn","session":"s1","what":"blob.state","detail":"x"}],"skipped":[],"read":1}`)
	out, err = runCheckAdmin(t, &cliConfig{Server: warn.URL}, "", "check", "run")
	require.NoError(t, err, "a warning alone is exit 0")
	assert.Contains(t, out, "blob.state")
	assert.NotContains(t, out, "--after")
}

// `arbor admin check residue` takes an erase's answer (--from a file or -)
// or names a purge's sessions and actors; it POSTs only what the check reads.
func TestAdminCheckResidue(t *testing.T) {
	srv, reqs, bodies := checkServer(t, `{"findings":[],"skipped":[],"read":3}`)
	cfg := &cliConfig{Server: srv.URL}

	erase := `{"app":"care","partition":"acme","sessions":["s1","s2"],"imported_sessions":["i1"],"blobs":3,"complete":true,"keys_kept":["s2"]}`
	out, err := runCheckAdmin(t, cfg, erase, "check", "residue", "--from", "-")
	require.NoError(t, err)
	assert.Equal(t, []string{"POST /v1/admin/check/residue"}, *reqs)
	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte((*bodies)[0]), &sent))
	assert.Equal(t, map[string]any{"app": "care", "partition": "acme", "sessions": []any{"s1", "s2"}, "imported_sessions": []any{"i1"}}, sent, "the fields the check reads, no others")
	assert.Contains(t, out, "no findings")

	_, err = runCheckAdmin(t, cfg, "", "check", "residue", "--app", "care", "--session", "s9", "--session", "s8", "--actor", "a1", "--json")
	require.NoError(t, err)
	sent = map[string]any{}
	require.NoError(t, json.Unmarshal([]byte((*bodies)[1]), &sent))
	assert.Equal(t, map[string]any{"app": "care", "partition": "", "sessions": []any{"s9", "s8"}, "actors": []any{"a1"}}, sent)

	// a purge's answer, from --from, names its actors
	purge := `{"session_id":"s7","purged":true,"blobs":1,"keys":5,"traces_erased":true,"actors":["a1","a2"]}`
	_, err = runCheckAdmin(t, cfg, purge, "check", "residue", "--from", "-", "--app", "care")
	require.NoError(t, err)
	sent = map[string]any{}
	require.NoError(t, json.Unmarshal([]byte((*bodies)[2]), &sent))
	assert.Equal(t, []any{"s7"}, sent["sessions"])
	assert.Equal(t, []any{"a1", "a2"}, sent["actors"])

	_, err = runCheckAdmin(t, cfg, "", "check", "residue")
	require.Error(t, err)
	assert.Equal(t, 2, ExitCode(err), "nothing to look for is a request error")

	found, _, _ := checkServer(t, `{"findings":[{"check":"residue","severity":"error","session":"s1","what":"residue.blob","detail":"1 blobs"}],"skipped":[],"read":1}`)
	_, err = runCheckAdmin(t, &cliConfig{Server: found.URL}, "", "check", "residue", "--session", "s1")
	require.Error(t, err)
	assert.Equal(t, 1, ExitCode(err), "residue is an error finding")
}

// A residue check is paged by the node: the command sends the same sessions
// again with the cursor each answer gave until there is none, and prints the
// findings of every page once (a skipped entry every page repeats, once).
func TestAdminCheckResiduePagesThroughTheNodesCursor(t *testing.T) {
	var bodies []string
	pages := []string{
		`{"findings":[{"check":"residue","severity":"error","session":"s1","what":"residue.blob","detail":"1 blobs"}],"skipped":[{"session":"","reason":"quality: not checked, the answer names no app"}],"read":4,"next":"C1"}`,
		`{"findings":[{"check":"residue","severity":"warn","session":"s2","what":"residue.key","detail":"k"}],"skipped":[{"session":"","reason":"quality: not checked, the answer names no app"}],"read":3}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pages[len(bodies)-1]))
	}))
	t.Cleanup(srv.Close)
	out, err := runCheckAdmin(t, &cliConfig{Server: srv.URL}, "", "check", "residue", "--session", "s1", "--session", "s2", "--limit", "5", "--json")
	require.Error(t, err)
	assert.Equal(t, 1, ExitCode(err), "an error finding on the first page is exit 1")
	require.Len(t, bodies, 2)
	var first, second map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &first))
	require.NoError(t, json.Unmarshal([]byte(bodies[1]), &second))
	assert.NotContains(t, first, "after")
	assert.Equal(t, "C1", second["after"])
	assert.Equal(t, float64(5), second["limit"])
	assert.Equal(t, first["sessions"], second["sessions"])
	var got checkAnswer
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	assert.Len(t, got.Findings, 2)
	assert.Len(t, got.Skipped, 1)
	assert.Equal(t, 7, got.Read)
	assert.Empty(t, got.Next)
}

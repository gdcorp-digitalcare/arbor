package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor session activity` prints the parts view/activity serves in the
// layout of docs/activity/*.txt. One golden per shape: the bodies under
// testdata/activity/*.json are what a node served for the root package's
// fixtures (activity_view_test.go, ARBOR_WRITE_ACTIVITY=1 rewrites them);
// ARBOR_WRITE_GOLDEN=1 rewrites the .txt beside each.
func TestSessionActivityGoldens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "activity", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.Path+"?"+r.URL.RawQuery)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			for _, mech := range []bool{false, true} {
				args := []string{"activity", "--session", "s-1", "--app", "care"}
				golden := filepath.Join("testdata", "activity", name+".txt")
				if mech {
					args = append(args, "--mechanics")
					golden = filepath.Join("testdata", "activity", name+".mechanics.txt")
				}
				out, _, err := runSession(t, &cliConfig{Server: srv.URL}, args...)
				require.NoError(t, err)
				if os.Getenv("ARBOR_WRITE_GOLDEN") != "" {
					require.NoError(t, os.WriteFile(golden, []byte(out), 0o644))
				}
				want, err := os.ReadFile(golden)
				require.NoError(t, err, "the golden (ARBOR_WRITE_GOLDEN=1 writes it)")
				assert.Equal(t, string(want), out)
			}
			require.NotEmpty(t, asked)
			assert.Equal(t, "/v1/apps/care/sessions/s-1/view/activity?limit=500", asked[0])
		})
	}
}

// --limit reads one page and says how to read the page before; --actor
// and --after pass through; --json prints the body.
func TestSessionActivityPagesAndFilters(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"head":{"id":"s-1","app":"a","state":"idle"},"actors":[],"activities":[],"next":{"before_activity":"x:2"}}`))
	}))
	defer srv.Close()
	_, errOut, err := runSession(t, &cliConfig{Server: srv.URL}, "activity", "--session", "s-1", "--app", "care", "--limit", "2", "--actor", "fixer", "--after", "x:5")
	require.NoError(t, err)
	assert.Equal(t, []string{"actor=fixer&before_activity=x%3A5&limit=2"}, asked)
	assert.Contains(t, errOut, "more activities (--after x:2)")
	out, _, err := runSession(t, &cliConfig{Server: srv.URL}, "activity", "--session", "s-1", "--app", "care", "--limit", "2", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"before_activity": "x:2"`)
}

// An activity a timer of its own began says which it continues: by its
// number when the page holds it, by its id when the page does not.
func TestSessionActivityContinuesAnActivityOffThePage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"head":{"id":"s-1","app":"a","state":"idle"},"actors":[],"activities":[
			{"id":"x:7","name":"ticker","n":4,"started_at":"2026-11-11T15:34:00Z","outcome":"replied","turns":[],"acts":[],"quiet":[],
			 "follows":{"activity":"x:5","step":12}}]}`))
	}))
	defer srv.Close()
	out, _, err := runSession(t, &cliConfig{Server: srv.URL}, "activity", "--session", "s-1", "--app", "care")
	require.NoError(t, err)
	assert.Contains(t, out, "continues activity x:5")
}

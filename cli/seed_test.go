package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// seedNode is a fake node recording the calls `arbor seed` makes. A build
// for an app in failBuild answers ok=false with one error diagnostic;
// running lists the running sessions per app (terminated ones drop out).
type seedNode struct {
	mu        sync.Mutex
	calls     []string // "METHOD /path"
	builds    map[string]map[string]any
	settings  map[string]map[string]any
	prompts   map[string]string // "app/id" -> text
	failBuild map[string]bool
	running   map[string][]string
	versions  map[string]int
	// warnings is a settings put's "warnings" array, as raw JSON, by app;
	// an app with none answers {} as ever.
	warnings map[string]string
}

func newSeedNode() *seedNode {
	return &seedNode{builds: map[string]map[string]any{}, settings: map[string]map[string]any{}, prompts: map[string]string{},
		failBuild: map[string]bool{}, running: map[string][]string{}, versions: map[string]int{}, warnings: map[string]string{}}
}

func (n *seedNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, r.Method+" "+r.URL.Path)
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/admin/build":
		app := body["app"].(string)
		n.builds[app] = body
		if n.failBuild[app] {
			_, _ = w.Write([]byte(`{"ok":false,"diagnostics":[{"file":"app.ts","line":2,"col":3,"message":"TS2322: nope","severity":"error"}],"published":null}`))
			return
		}
		n.versions[app]++
		_, _ = fmt.Fprintf(w, `{"ok":true,"diagnostics":[],"published":{"app":%q,"version":"0.1.0-dev.%d","label":"latest"}}`, app, n.versions[app])
	case r.Method == "PUT" && len(parts) == 5 && parts[3] == "settings" && parts[4] == "environment":
		n.settings[parts[2]] = body
		if warnJSON, ok := n.warnings[parts[2]]; ok {
			_, _ = fmt.Fprintf(w, `{"warnings":%s}`, warnJSON)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	case r.Method == "PUT" && len(parts) == 5 && parts[3] == "prompts":
		n.prompts[parts[2]+"/"+parts[4]] = body["text"].(string)
		_, _ = w.Write([]byte(`{"version":1,"reused":false}`))
	case r.Method == "GET" && r.URL.Path == "/v1/sessions":
		app := r.URL.Query().Get("app")
		out := []map[string]string{}
		for _, id := range n.running[app] {
			out = append(out, map[string]string{"id": id, "app": app})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"sessions": out})
	case r.Method == "DELETE" && len(parts) == 4 && parts[0] == "apps" && parts[2] == "sessions":
		for app, ids := range n.running {
			for i, id := range ids {
				if app == parts[1] && id == parts[3] {
					n.running[app] = append(ids[:i:i], ids[i+1:]...)
				}
			}
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"terminated":1}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found.route","reason":"no route"}`))
	}
}

// seedFixture writes two tiny seed apps (and a stray directory and file
// that are not apps) and returns the directory.
func seedFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"02-team/app.ts":            "export default 2;",
		"02-team/lib/util.ts":       "export const u = 1;",
		"02-team/settings.yaml":     "name: seed-team\nvar:\n  GREETING: hi\n",
		"02-team/README.md":         "# Team\n",
		"02-team/prompts.yaml":      "style: Be brief.\nzeal: Be keen.\n",
		"02-team/prompts/helper.md": "Help.\n",
		"02-team/notes.txt":         "not sent",
		"01-echo/app.ts":            "export default 1;",
		"01-echo/settings.yaml":     "name: seed-echo\n",
		"01-echo/README.md":         "# Echo\n",
		"scratch/app.ts":            "not a seed app",
		"README.md":                 "the seed index",
	}
	for p, src := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(src), 0o644))
	}
	return dir
}

func TestSeed(t *testing.T) {
	cases := []struct {
		name      string
		opts      seedOptions
		failBuild []string
		running   map[string][]string
		warnings  map[string]string // app -> settings put's "warnings" array, as raw JSON
		calls     []string
		lines     []string // stdout, after the server URL is replaced by URL
		fails     bool
		check     func(t *testing.T, n *seedNode, stderr string)
	}{
		{
			name: "every app in directory order: prompts, build, settings",
			calls: []string{
				"POST /v1/admin/build", "PUT /v1/admin/apps/seed-echo/settings/environment", "POST /v1/admin/build",
				"PUT /v1/admin/apps/seed-team/prompts/style", "PUT /v1/admin/apps/seed-team/prompts/zeal",
				"POST /v1/admin/build", "PUT /v1/admin/apps/seed-team/settings/environment", "POST /v1/admin/build",
			},
			lines: []string{"seed-echo  0.1.0-dev.1  URL/ui/apps/seed-echo", "seed-team  0.1.0-dev.1  URL/ui/apps/seed-team"},
			check: func(t *testing.T, n *seedNode, _ string) {
				b := n.builds["seed-team"]
				assert.Equal(t, true, b["publish"])
				assert.Equal(t, "latest", b["label"])
				assert.Equal(t, true, b["dev"], "no package.json: a dev build")
				assert.Equal(t, "app.ts", b["entry"])
				assert.Equal(t, map[string]any{
					"app.ts": "export default 2;", "lib/util.ts": "export const u = 1;",
					"README.md": "# Team\n", "prompts/helper.md": "Help.\n",
				}, b["files"], "the readme and prompt files travel; nothing else does")
				assert.Equal(t, map[string]string{"seed-team/style": "Be brief.", "seed-team/zeal": "Be keen."}, n.prompts)
				assert.Equal(t, "seed-team", n.settings["seed-team"]["name"])
				assert.Equal(t, map[string]any{"GREETING": "hi"}, n.settings["seed-team"]["var"], "settings.yaml goes as JSON")
			},
		},
		{
			name:  "--only by directory name",
			opts:  seedOptions{Only: "02-team"},
			calls: []string{"PUT /v1/admin/apps/seed-team/prompts/style", "PUT /v1/admin/apps/seed-team/prompts/zeal", "POST /v1/admin/build", "PUT /v1/admin/apps/seed-team/settings/environment", "POST /v1/admin/build"},
			lines: []string{"seed-team  0.1.0-dev.1  URL/ui/apps/seed-team"},
		},
		{
			name:  "--only by app name",
			opts:  seedOptions{Only: "seed-echo"},
			calls: []string{"POST /v1/admin/build", "PUT /v1/admin/apps/seed-echo/settings/environment", "POST /v1/admin/build"},
			lines: []string{"seed-echo  0.1.0-dev.1  URL/ui/apps/seed-echo"},
		},
		{
			name:      "a failed build is reported, its settings skipped, and the next app still seeds",
			failBuild: []string{"seed-echo"},
			calls: []string{
				"POST /v1/admin/build",
				"PUT /v1/admin/apps/seed-team/prompts/style", "PUT /v1/admin/apps/seed-team/prompts/zeal",
				"POST /v1/admin/build", "PUT /v1/admin/apps/seed-team/settings/environment", "POST /v1/admin/build",
			},
			lines: []string{"seed-echo  FAILED  req.invalid.params: the build failed (1 diagnostics); nothing was published", "seed-team  0.1.0-dev.1  URL/ui/apps/seed-team"},
			fails: true,
			check: func(t *testing.T, _ *seedNode, stderr string) {
				assert.Contains(t, stderr, "seed-echo: 01-echo/app.ts:2:3: error: TS2322: nope")
			},
		},
		{
			name:    "--reset terminates the app's running sessions first",
			opts:    seedOptions{Only: "01-echo", Reset: true},
			running: map[string][]string{"seed-echo": {"s1", "s2"}, "seed-team": {"s9"}},
			calls: []string{
				"GET /v1/sessions", "DELETE /v1/apps/seed-echo/sessions/s1", "DELETE /v1/apps/seed-echo/sessions/s2", "GET /v1/sessions",
				"POST /v1/admin/build", "PUT /v1/admin/apps/seed-echo/settings/environment", "POST /v1/admin/build",
			},
			lines: []string{"seed-echo  0.1.0-dev.1  URL/ui/apps/seed-echo"},
			check: func(t *testing.T, n *seedNode, stderr string) {
				assert.Equal(t, []string{"s9"}, n.running["seed-team"], "another app's sessions are left alone")
				assert.Contains(t, stderr, "seed-echo: terminated 2 running sessions")
			},
		},
		{
			name:     "settings warnings are printed, not failed",
			opts:     seedOptions{Only: "seed-echo"},
			warnings: map[string]string{"seed-echo": `[{"field":"var.FRONT_PROMPT","code":"required","message":"bundle requires var \"FRONT_PROMPT\", read by agent(s) front"}]`},
			calls:    []string{"POST /v1/admin/build", "PUT /v1/admin/apps/seed-echo/settings/environment", "POST /v1/admin/build"},
			lines:    []string{"seed-echo  0.1.0-dev.1  URL/ui/apps/seed-echo"},
			check: func(t *testing.T, _ *seedNode, stderr string) {
				assert.Contains(t, stderr, `seed-echo: settings warning: var.FRONT_PROMPT: bundle requires var "FRONT_PROMPT", read by agent(s) front`)
			},
		},
		{
			name:  "--prompts puts the store prompts only",
			opts:  seedOptions{PromptsOnly: true},
			calls: []string{"PUT /v1/admin/apps/seed-team/prompts/style", "PUT /v1/admin/apps/seed-team/prompts/zeal"},
			lines: []string{"seed-echo  0 store prompts", "seed-team  2 store prompts"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := newSeedNode()
			for _, app := range tc.failBuild {
				node.failBuild[app] = true
			}
			for app, ids := range tc.running {
				node.running[app] = append([]string(nil), ids...)
			}
			for app, w := range tc.warnings {
				node.warnings[app] = w
			}
			srv := httptest.NewServer(node)
			defer srv.Close()
			opts := tc.opts
			opts.Dir, opts.UIBase = seedFixture(t), srv.URL+"/"
			var out, errw bytes.Buffer
			err := runSeed(context.Background(), newClient(&cliConfig{Server: srv.URL}), opts, &out, &errw)
			if tc.fails {
				require.Error(t, err)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			} else {
				require.NoError(t, err, "stderr: %s", errw.String())
			}
			assert.Equal(t, tc.calls, node.calls)
			got := strings.Split(strings.TrimSpace(strings.ReplaceAll(out.String(), srv.URL, "URL")), "\n")
			assert.Equal(t, tc.lines, got)
			if tc.check != nil {
				tc.check(t, node, errw.String())
			}
		})
	}
}

func TestSeed_OnlyNamesNothing(t *testing.T) {
	err := runSeed(context.Background(), newClient(&cliConfig{Server: "http://127.0.0.1:1"}), seedOptions{Dir: seedFixture(t), Only: "99-nope"}, io.Discard, io.Discard)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// The node being unreachable stops the run rather than failing every app.
func TestSeed_UnreachableNodeStops(t *testing.T) {
	var out bytes.Buffer
	err := runSeed(context.Background(), newClient(&cliConfig{Server: "http://127.0.0.1:1"}), seedOptions{Dir: seedFixture(t)}, &out, io.Discard)
	assert.Equal(t, "unavailable", domain.Category(err), "%v", err)
	assert.Empty(t, out.String())
}

// `arbor seed` is registered on the root with its flags.
func TestSeed_Registered(t *testing.T) {
	c, _, err := newRoot().Find([]string{"seed"})
	require.NoError(t, err)
	assert.Equal(t, "seed", c.Name())
	for _, f := range []string{"dir", "only", "reset", "prompts"} {
		assert.NotNil(t, c.Flags().Lookup(f), f)
	}
	assert.Equal(t, filepath.Join("examples", "seed"), c.Flags().Lookup("dir").DefValue)
}

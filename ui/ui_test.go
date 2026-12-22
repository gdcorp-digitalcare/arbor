package ui_test

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/ui"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func body(rec *httptest.ResponseRecorder) string {
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

// built is what Vite leaves in ui/dist: the page, hashed assets, the icon.
func built() fs.FS {
	return fstest.MapFS{
		"README.md":         {Data: []byte("built by make web")},
		"index.html":        {Data: []byte(`<!doctype html><html><head><script type="module" src="/ui/assets/app-abc.js"></script></head><body><div id="root"></div></body></html>`)},
		"assets/app-abc.js": {Data: []byte("console.log('arbor')")},
		"icon.svg":          {Data: []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"/>")},
	}
}

// A binary built without the web step still answers /ui/: every path gets
// the page that says how to build the UI, and nothing 404s or panics.
func TestUnbuiltDistServesTheFallbackPage(t *testing.T) {
	h := ui.HandlerFor(fstest.MapFS{"README.md": {Data: []byte("built by make web")}})
	for _, p := range []string{"/ui/", "/ui/index.html", "/ui/sessions/abc/chat", "/ui/assets/app-abc.js"} {
		rec := get(t, h, p)
		assert.Equal(t, http.StatusOK, rec.Code, p)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/html", p)
		assert.Contains(t, body(rec), "make web", p)
	}
}

func TestBuiltDistServesThePageAndItsAssets(t *testing.T) {
	h := ui.HandlerFor(built())

	// the page, for its own path and for the app's client-side routes
	for _, p := range []string{"/ui/", "/ui/index.html", "/ui/sessions/x/chat", "/ui/sessions"} {
		rec := get(t, h, p)
		require.Equal(t, http.StatusOK, rec.Code, p)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/html", p)
		assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), p)
		assert.Contains(t, body(rec), `id="root"`, p)
	}

	// hashed assets are immutable
	rec := get(t, h, "/ui/assets/app-abc.js")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "javascript")
	assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "console.log('arbor')", body(rec))

	// other files are plain files
	rec = get(t, h, "/ui/icon.svg")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "svg")
	assert.NotContains(t, rec.Header().Get("Cache-Control"), "immutable")

	// a missing file under assets/ is a 404, never the page, so a broken
	// script reference does not quietly get HTML
	for _, p := range []string{"/ui/assets/missing-def.js", "/ui/assets/x.js", "/ui/assets/sub/y.css"} {
		rec = get(t, h, p)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
		assert.NotContains(t, body(rec), `id="root"`, p)
	}

	// any other path that is not a file in the build is one of the app's
	// routes, a dot in it or not (a session's id is <placement>.<uuid>)
	for _, p := range []string{
		"/ui/apps/support-desk/sessions/support-desk.d8fb696a-db8e-47f3-8e4e-2936d05ff88f",
		"/ui/apps/support-desk/sessions/support-desk.d8fb696a-db8e-47f3-8e4e-2936d05ff88f/ledger",
		"/ui/apps/support-desk/revisions/releases/0.1.2",
		"/ui/missing.png",
	} {
		rec = get(t, h, p)
		require.Equal(t, http.StatusOK, rec.Code, p)
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/html", p)
		assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), p)
		assert.Contains(t, body(rec), `id="root"`, p)
	}

	// only GET and HEAD are answered
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/ui/", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, post.Code)
}

// Handler serves whatever the binary embeds: the build when web/ was built,
// the fallback otherwise. Either way /ui/ is a page.
func TestHandlerServesTheEmbeddedTree(t *testing.T) {
	rec := get(t, ui.Handler(), "/ui/sessions/abc/chat")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
}

var (
	placeholder = regexp.MustCompile(`\$\{[^}]*\}`)                   // a template literal's ${expr}
	v1Literal   = regexp.MustCompile("[\"'`](/v1/[^\"'`\\s]*)[\"'`]") // a quoted /v1 path
	muxParam    = regexp.MustCompile(`\{[^}]*\}`)                     // a mux pattern's {name}
)

// The UI talks to the edge and nothing else: every /v1 path literal in the
// React sources is (a prefix of) a route the edge registers. The API lives
// at the root (httpapi.APIPrefix, /v1), so the web client writes the same
// paths the route table does and adds no base (web/src/infra/api.ts's
// API_BASE is empty).
// The sources are scanned rather than the build so the test holds where node
// is absent.
func TestTheUIReadsOnlyKnownRoutes(t *testing.T) {
	routes := map[string]bool{}
	for _, r := range httpapi.Routes() {
		if strings.HasPrefix(r.Pattern, httpapi.RegistryPrefix) {
			continue // the package registry is npm's, not the console's
		}
		require.True(t, strings.HasPrefix(r.Pattern, httpapi.APIPrefix+"/"), "%s is not under %s", r.Pattern, httpapi.APIPrefix)
		routes[muxParam.ReplaceAllString(r.Pattern, "{x}")] = true
	}
	require.NotEmpty(t, routes)

	src := filepath.Join("..", "web", "src")
	apiTS, err := os.ReadFile(filepath.Join(src, "infra", "api.ts"))
	require.NoError(t, err)
	assert.Contains(t, string(apiTS), "export const API_BASE = '';", "the API is at the root: the web client adds no base")

	found := 0
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || (!strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".tsx")) {
			return nil
		}
		code, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		normalized := placeholder.ReplaceAllString(string(code), "{x}")
		for _, m := range v1Literal.FindAllStringSubmatch(normalized, -1) {
			found++
			lit, _, _ := strings.Cut(m[1], "?")
			assert.True(t, matchesRoute(lit, routes), "%s calls %s, which the edge does not serve", path, m[1])
		}
		return nil
	})
	require.NoError(t, err, "the React sources must be present at web/src")
	require.Greater(t, found, 0, "no /v1 literals found in web/src: the scan is broken")
}

// operatorRoute: a route the console reaches through its own fetch layer
// (web/src/infra/api.ts): an operator's (class Operators), or the
// journal's (a participant route whose one action is ledger.read: the
// ledger, its logs, costs and exchanges, open to operators, services and
// a role granted ledger.read; @arbor/client never reads it). Every other
// route (a session's participant routes, anyone's, the public ones, the
// resource modules') is a participant's, and the console reaches it
// through @arbor/client, which is the proof the client is complete
// (docs/2026-10-10-design-application.md §9).
func operatorRoute(r httpapi.Route) bool {
	switch r.Access.Class {
	case httpapi.Operators:
		return true
	case httpapi.Participants:
		return len(r.Access.Actions) == 1 && r.Access.Actions[0] == domain.ActionLedgerRead
	}
	return false
}

// Participant routes go through the client: every /v1 literal in web/src
// names only operator routes (operatorRoute). A literal that is exactly a
// route's path names every route of that path (GET and DELETE
// /v1/apps/{app}/sessions/{id} alike); a prefix names every route it begins. The
// client's own literals are checked by client_routes_test.go.
func TestTheConsoleNamesParticipantRoutesOnlyThroughTheClient(t *testing.T) {
	routes := map[string][]httpapi.Route{}
	for _, r := range httpapi.Routes() {
		p := muxParam.ReplaceAllString(r.Pattern, "{x}")
		routes[p] = append(routes[p], r)
	}
	src := filepath.Join("..", "web", "src")
	found := 0
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || (!strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".tsx")) {
			return nil
		}
		code, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		normalized := placeholder.ReplaceAllString(string(code), "{x}")
		for _, m := range v1Literal.FindAllStringSubmatch(normalized, -1) {
			found++
			lit, _, _ := strings.Cut(m[1], "?")
			named := routes[lit]
			if len(named) == 0 {
				for p, rs := range routes {
					if strings.HasPrefix(p, lit) && (strings.HasSuffix(lit, "/") || p[len(lit)] == '/') {
						named = append(named, rs...)
					}
				}
			}
			for _, r := range named {
				assert.True(t, operatorRoute(r), "%s names %s: %s %s is a participant's route (%s); reach it through @arbor/client (web/src/infra/client.ts)", path, m[1], r.Method, r.Pattern, r.Access)
			}
		}
		return nil
	})
	require.NoError(t, err, "the React sources must be present at web/src")
	require.Greater(t, found, 0, "no /v1 literals found in web/src: the scan is broken")
}

// The console is built for where the node serves it: Vite's base is
// ui.Prefix, so the page's asset URLs and the --ui-dev proxy line up.
func TestTheUIIsBuiltForItsPrefix(t *testing.T) {
	assert.Equal(t, "/ui/", ui.Prefix)
	cfg, err := os.ReadFile(filepath.Join("..", "web", "vite.config.ts"))
	require.NoError(t, err)
	assert.Contains(t, string(cfg), "base: '"+ui.Prefix+"'")
}

// matchesRoute: lit equals a route or is a prefix of one at a segment
// boundary ("/v1/apps/" concatenated with the app is a call to
// /v1/apps/{x}/sessions).
func matchesRoute(lit string, routes map[string]bool) bool {
	for r := range routes {
		if r == lit || strings.HasPrefix(r, lit) && (strings.HasSuffix(lit, "/") || r[len(lit)] == '/') {
			return true
		}
	}
	return false
}

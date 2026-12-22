// Package ui serves the embedded operator UI (model.md §16) at /ui/
// from the same origin as the API (/v1, model.md §16a "URL layout").
// The app itself is the React project in web/; `make web` builds it into
// ui/dist, which this package embeds, so the binary carries the UI and reads
// only the API routes beside it. A binary built without the web step still
// serves /ui/: a page saying how to build it.
//
// On the local profile the UI needs no token (the loopback caller is the
// operator); elsewhere it asks for one and keeps it in the browser.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/httpapi"
)

// dist is the built app. README.md is committed so the pattern always
// matches; everything else appears when web/ is built.
//
//go:embed dist/*
var dist embed.FS

// Prefix is where the UI is mounted (httpapi.ConsolePrefix: /ui/).
// Vite builds the app with this base, so its asset URLs already carry it.
const Prefix = httpapi.ConsolePrefix

// Handler serves the embedded build under Prefix.
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return handlerFor(sub)
}

// handlerFor serves a built single-page app (Vite's output: index.html,
// hashed files under assets/) from fsys at Prefix. A path that is a file in
// fsys is served as is; a file under assets/ carries its content hash in its
// name and is cached forever, and a missing one 404s. Every other path,
// Prefix and index.html among them, answers the page (the app's own
// client-side routes reload cleanly, a dot in them or not), never cached.
// Only GET and HEAD are
// answered (405 otherwise). Without an index.html in fsys (a binary built
// without its web step) every path gets the page saying how to build it.
func handlerFor(fsys fs.FS) http.Handler {
	page, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed(w, r) {
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte(unbuiltPage))
		})
	}
	files := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r) {
			return
		}
		p := strings.TrimPrefix(r.URL.Path, Prefix)
		info, err := fs.Stat(fsys, p)
		isFile := p != "" && p != "index.html" && err == nil && !info.IsDir()
		if !isFile && strings.HasPrefix(p, "assets/") {
			// a missing asset is a 404, never the page: a broken script
			// reference must not quietly get HTML
			http.NotFound(w, r)
			return
		}
		if !isFile {
			// the page itself, for its own path and for every client-side
			// route, a dot in it or not (a session's id is
			// <placement>.<uuid>); never through the file server's
			// canonical redirects
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(page)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + p
		files.ServeHTTP(w, r2)
	})
}

// allowed answers 405 to anything but GET and HEAD.
func allowed(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

// unbuiltPage is what /ui/ shows when the binary was built without the web
// step. Self-contained: no assets to fetch.
const unbuiltPage = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Arbor</title>
<style>
body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#222;background:#fff}
code,pre{font-family:ui-monospace,monospace;background:#f4f4f4;border-radius:4px}
code{padding:.1em .3em}pre{padding:.75em 1em;overflow:auto}
</style>
</head>
<body>
<h1>Arbor</h1>
<p>The operator UI was not built into this binary. The API is up: <a href="/healthz">/healthz</a>, <code>/v1/…</code>.</p>
<p>To include the UI, build the web app and then the binary:</p>
<pre>make web    # pnpm install &amp;&amp; pnpm -C web build → ui/dist
make build  # embeds ui/dist</pre>
<p>Or run it in development against this node: <code>make web-dev</code> serves it on <a href="http://localhost:5173/ui/">localhost:5173/ui/</a> and proxies <code>/v1</code> here.</p>
</body>
</html>
`

package ui

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
)

// DevProxy serves the UI from a running Vite dev server instead of the
// embedded build: the node stays the one origin (the token, the SSE follow
// and the API all work unchanged) while the page hot-reloads. Vite is
// configured with base "/ui/" (Prefix), so paths pass through
// untouched; its HMR websocket rides the same prefix and the reverse proxy
// upgrades it.
func DevProxy(target string, errorLog *log.Logger) (http.Handler, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	proxy.ErrorLog = errorLog // the body-copy and upgrade errors the proxy logs itself, through slog
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		director(r)
		r.Host = u.Host // Vite checks the host header against its allowed hosts
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<!doctype html><title>Arbor</title><body style=\"font:14px system-ui;padding:2em\"><h1>UI dev server unreachable</h1><p>The node proxies <code>" + Prefix + "</code> to <code>" + target + "</code> (--ui-dev). Start it with <code>make web-dev</code>.</p><p><code>" + err.Error() + "</code></p></body>"))
	}
	return proxy, nil
}

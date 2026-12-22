package arbor

import (
	"net/http"

	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/ui"
)

// newMux is the node's listener (httpapi's paths.go is the layout): the
// operator console at /ui/, Arbor's API at /v1/, the package registry at
// /npm/ and /healthz (all three the API handler's), a redirect of exactly /
// to the console, and the API's 404 envelope for every other path.
func newMux(api, console http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle(ui.Prefix, console)
	mux.Handle(httpapi.APIPrefix+"/", api)
	mux.Handle(httpapi.RegistryPrefix, api)
	mux.Handle(httpapi.HealthPath, api)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, ui.Prefix, http.StatusFound) })
	mux.Handle("/", api) // nothing else claims it: the API's envelope 404
	return mux
}

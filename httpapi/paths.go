package httpapi

import "strings"

// The node's URL layout (model.md §16a "URL layout", 2026-10-10-design-application.md
// §9 "One API at the root"), one fixed shape:
//
//	/v1/…      Arbor's API (the route table below writes these paths as is);
//	           a session's routes under its app, /v1/apps/{app}/sessions/{id}/…
//	/ui/…      the operator console (package ui)
//	/npm/…     the package registry (registry.go)
//	/healthz   the health probe
//	/          exactly / redirects to the console and any other path is the
//	           API's 404 envelope
const (
	// APIPrefix is Arbor's API: every route in Routes starts with it.
	APIPrefix = "/v1"
	// ConsolePrefix is where the operator console is mounted.
	ConsolePrefix = "/ui/"
	// SessionRoutes begins every route that names one session: a session
	// is a child of its app, and its routes say so, so an edge in front of
	// the node can refuse another app's session by its path alone. The
	// caller of each is resolved against the session in its app
	// (Callers.SessionIn): another app's session is not_found.session.
	SessionRoutes = APIPrefix + "/apps/{app}/sessions/{id}"
	// RegistryPrefix is the package registry (docs/2026-10-10-design-application.md §8).
	RegistryPrefix = "/npm/"
	// HealthPath is the health probe.
	HealthPath = "/healthz"
	// ServerHeaderPrefix begins the Server header of every response the
	// edge writes (Server: arbor/<version>): what tells a client, and
	// arbor dev watch, that an Arbor node answers.
	ServerHeaderPrefix = "arbor/"
	// ProjectHeader names the project a node was started for (a dev watch's),
	// on every response beside Server: a project command that reaches a node
	// naming another project refuses it. A node started for none sends none.
	ProjectHeader = "X-Arbor-Project"
)

// ConsoleURL is the operator console on a server's base URL
// ("https://h:8080" → "https://h:8080/ui/").
func ConsoleURL(base string) string {
	return strings.TrimRight(base, "/") + ConsolePrefix
}

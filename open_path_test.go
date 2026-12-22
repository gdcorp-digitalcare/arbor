package arbor_test

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
)

// openPath is the ingress path of an open of app through latest
// (docs/2026-11-06-design-exposure.md §3): naming no root in the body, a session
// talks to the first root the app's session declaration exposes.
func openPath(t *testing.T, _ *arbor.App, app string) string {
	t.Helper()
	return "/v1/apps/" + url.PathEscape(app) + "/ingress/latest/sessions"
}

// sessionAppOf is the app a session belongs to, read from the node's
// store, for a helper handed only the session's id: a session's routes
// sit under its own app (/v1/apps/{app}/sessions/{id}/…).
func sessionAppOf(t testing.TB, n *arbortest.Node, sid string) string {
	t.Helper()
	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	return s.App
}

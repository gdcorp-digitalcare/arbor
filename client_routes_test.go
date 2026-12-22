package arbor_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/httpapi"
)

var (
	clientPlaceholder = regexp.MustCompile(`\$\{[^}]*\}`)                   // a template literal's ${expr}
	clientV1Literal   = regexp.MustCompile("[\"'`](/v1/[^\"'`\\s]*)[\"'`]") // a quoted /v1 path
	clientMuxParam    = regexp.MustCompile(`\{[^}]*\}`)                     // a mux pattern's {name}
)

// @arbor/client is a participant's client (docs/2026-10-10-design-application.md §9):
// every /v1 path literal in client/src is a route the edge serves, and
// every route of that path admits a participant (a session's participant,
// anyone holding the scope, a module's action, or the public): never an
// operator's. The client names no /v1/admin/ path at all. The sources are
// scanned, as ui/ui_test.go scans the console's.
func TestTheClientCallsOnlyParticipantRoutes(t *testing.T) {
	routes := map[string][]httpapi.Route{}
	for _, r := range httpapi.Routes() {
		p := clientMuxParam.ReplaceAllString(r.Pattern, "{x}")
		routes[p] = append(routes[p], r)
	}

	src := filepath.Join("client", "src")
	found := 0
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".ts") {
			return nil
		}
		code, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		assert.NotContains(t, string(code), "/v1/admin/", "%s names an operator path", path)
		normalized := clientPlaceholder.ReplaceAllString(string(code), "{x}")
		for _, m := range clientV1Literal.FindAllStringSubmatch(normalized, -1) {
			found++
			lit, _, _ := strings.Cut(m[1], "?")
			rs, ok := routes[lit]
			if !assert.True(t, ok, "%s calls %s, which the edge does not serve", path, m[1]) {
				continue
			}
			for _, r := range rs {
				assert.NotEqual(t, httpapi.Operators, r.Access.Class, "%s calls %s, whose %s %s is an operator's route (%s)", path, lit, r.Method, r.Pattern, r.Access)
			}
		}
		return nil
	})
	require.NoError(t, err, "the client's sources must be present at client/src")
	require.Greater(t, found, 10, "too few /v1 literals found in client/src: the scan is broken")
}

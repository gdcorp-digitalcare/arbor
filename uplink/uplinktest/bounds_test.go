package uplinktest

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
)

// appName is a legal app name (^[a-z]([a-z0-9-]{1,28}[a-z0-9])$).
var appName = regexp.MustCompile(`^[a-z]([a-z0-9-]{1,28}[a-z0-9])$`)

// The nodes the suite's checks dial by name.
func suiteNodes() []string {
	out := []string{"conformance-a", "conformance-b", "conformance-d", "conformance-z"}
	for i := 0; i < 4; i++ {
		out = append(out, fmt.Sprintf("conformance-u%d", i))
	}
	return out
}

// Every hello the suite sends in a passing case is within the document's
// limits, and every one it sends to be refused is past exactly the bound
// its case names, for an app name of any legal length: the boundary cases
// are built from the bounds, not from a shape that fits a short name (an
// app named conformance once made the 32-rule case 1,047 bytes of routes).
func TestTheSuitesHellosAreWithinTheBoundsForAnyAppName(t *testing.T) {
	for _, app := range []string{"abc", "conformance", "a" + strings.Repeat("b", 28) + "c"} {
		t.Run(fmt.Sprintf("%d characters", len(app)), func(t *testing.T) {
			require.True(t, appName.MatchString(app), "the test's app name %q is legal", app)
			welcome := func(h uplink.Hello, what string) {
				t.Helper()
				msg := helloText(h)
				assert.LessOrEqual(t, int64(len(msg)), uplink.DefaultLimits().Frame, "%s: a hello within limits.frame", what)
				f, err := uplink.Decode(true, msg)
				if assert.NoError(t, err, "%s: the suite's hello is within the document's limits", what) {
					assert.Equal(t, h, f, "%s: the hello as sent", what)
				}
			}
			for _, name := range suiteNodes() {
				welcome(helloFor(app, name), "the node "+name)
				h := helloFor(app, name)
				h.Fleet = OtherFleetID
				welcome(h, "the node "+name+" of the other fleet")
			}
			assert.LessOrEqual(t, len(Routes(app)), uplink.MaxRules, "Routes(%s)", app)
			assert.LessOrEqual(t, uplink.RoutesSize(Routes(app)), uplink.MaxRoutesBytes, "Routes(%s)", app)

			at := map[string]bool{}
			past := map[string]bool{}
			for _, bc := range helloBounds(app) {
				h := bc.hello
				over := map[string]bool{
					"rules":  len(h.Routes) > uplink.MaxRules,
					"routes": uplink.RoutesSize(h.Routes) > uplink.MaxRoutesBytes,
					"node":   len(h.Node) > uplink.MaxNode,
				}
				if len(h.Routes) == uplink.MaxRules {
					at["rules"] = true
				}
				if uplink.RoutesSize(h.Routes) == uplink.MaxRoutesBytes {
					at["routes"] = true
				}
				if len(h.Node) == uplink.MaxNode {
					at["node"] = true
				}
				if bc.welcomed {
					assert.False(t, over["rules"] || over["routes"] || over["node"], "%s: a welcomed case is within every bound", bc.what)
					welcome(h, bc.what)
					continue
				}
				for bound, o := range over {
					assert.Equal(t, bound == bc.bound, o, "%s: a refused case is past its own bound (%s) and no other; past %s: %v", bc.what, bc.bound, bound, o)
				}
				switch bc.bound {
				case "rules":
					assert.Equal(t, uplink.MaxRules+1, len(h.Routes), "%s: one past the bound", bc.what)
				case "routes":
					assert.Equal(t, uplink.MaxRoutesBytes+1, uplink.RoutesSize(h.Routes), "%s: one past the bound", bc.what)
				case "node":
					assert.Equal(t, uplink.MaxNode+1, len(h.Node), "%s: one past the bound", bc.what)
				}
				past[bc.bound] = true
				_, err := uplink.Decode(true, helloText(h))
				var v *uplink.Violation
				if assert.True(t, errors.As(err, &v), "%s: refused by the contract: %v", bc.what, err) {
					assert.Equal(t, uplink.CloseHello, v.Close, bc.what)
				}
			}
			for _, bound := range []string{"rules", "routes", "node"} {
				assert.True(t, at[bound], "a welcomed case exactly at the %s bound", bound)
				assert.True(t, past[bound], "a refused case one past the %s bound", bound)
			}
		})
	}
}

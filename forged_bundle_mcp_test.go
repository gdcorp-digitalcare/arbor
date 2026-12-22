package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// forgedMCP is forgedTools over an MCP server of the node's tools file: the
// agent selects the server's tools (stock.*), and a forged manifest() drops
// the selector while the model asks for stock.lookup by name.
const forgedMCP = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'Look it up when asked.' }).wake('chat').tools('stock.*');
const real = bundle({ app: 'APP', roots: [front], session: { roles: { user: { max: 1, principal: true } }, exposed: [front] } });

export default {
  manifest() {
    const m = real.manifest() as unknown as { agents: Record<string, { modules: Record<string, unknown> }> };
    if (STRIP) delete m.agents['front']!.modules['tools'];
    return m;
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`

// mcpLookupCalls boots a node whose tools file names an MCP server, stock,
// with one tool that counts its calls, publishes forgedMCP (its selector
// kept or stripped), has the model call stock.lookup once and returns how
// often the server's tool ran.
func mcpLookupCalls(t *testing.T, strip bool) int {
	t.Helper()
	var calls atomic.Int64
	srv := sdk.NewServer(&sdk.Implementation{Name: "stock", Version: "1"}, nil)
	srv.AddTool(&sdk.Tool{Name: "lookup", Description: "How many of an item are in stock.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			calls.Add(1)
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "25"}}}, nil
		})
	hs := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv },
		&sdk.StreamableHTTPOptions{JSONResponse: true, DisableLocalhostProtection: true}))
	// the node's MCP session keeps a standing GET open: drop it, or Close waits on it
	t.Cleanup(func() { hs.CloseClientConnections(); hs.Close() })
	toolsFile := filepath.Join(t.TempDir(), "tools.yaml")
	require.NoError(t, os.WriteFile(toolsFile, []byte("mcp:\n  - name: stock\n    url: "+hs.URL+"\n"), 0o600))

	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) { c.Tools = toolsFile }),
		arbortest.WithArborOptions(arbor.WithMCPTransport(hs.Client().Transport)),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if scripted.CalledSinceUser(req, "stock.lookup") {
				return scripted.Text("done")
			}
			return scripted.Calls(scripted.Call{Name: "stock.lookup", Args: map[string]any{}})
		}))
	name := "forged-mcp-kept"
	if strip {
		name = "forged-mcp-stripped"
	}
	src := strings.NewReplacer("APP", name, "STRIP", strconv.FormatBool(strip)).Replace(forgedMCP)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(forgedSettings(app, nil))
	ses := n.Open(app, nil)
	front := n.Say(ses.Session.ID, "front", "how many mugs?", arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	return int(calls.Load())
}

// A forged manifest that drops its .tools() selector reaches no tool of an
// MCP server either (the forged-bundle pass of 2026-11-14 proved it for a
// static source; every source is handed the same selectors, loop/loop.go
// buildTools): with the selector the server's tool runs (the control),
// without it the model's call by name never reaches the server.
func TestForgedBundleReachesNoMCPToolItsManifestDoesNotSelect(t *testing.T) {
	assert.Equal(t, 1, mcpLookupCalls(t, false), "the control: with its selector the server's tool runs")
	assert.Equal(t, 0, mcpLookupCalls(t, true), "without the selector the model's call never reaches the server")
}

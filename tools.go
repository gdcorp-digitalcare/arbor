package arbor

import (
	"context"
	"fmt"
	"go.opentelemetry.io/otel/propagation"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/tools"
	"github.com/loaapp/arbor/tools/mcp"
)

// ToolsFile is the node's tool sources (model.md §6): what a bundle's
// selectors resolve against, beyond the platform's built-ins. YAML or JSON.
//
//	mcp:
//	  - name: github            # tools are offered as github.<tool>
//	    command: [npx, -y, "@modelcontextprotocol/server-github"]
//	    env: {GITHUB_TOKEN: "..."}
//	  - name: docs
//	    url: https://mcp.example.com/mcp
//	    headers: {Authorization: "Bearer ..."}
//	  - name: jira                # a person's own account (docs/2026-11-10-design-connections.md §5)
//	    url: https://mcp.atlassian.com/v2/mcp
//	    connection: jira          # the app's declared connection: a session per holder, its bearer
//	    interrupted:              # what a resume does with a call in flight (replay, unknown, ask, park);
//	      create_issue: ask       # by the server's tool name, "*" for every other; absent: from its hints
type ToolsFile struct {
	MCP []mcp.Server `json:"mcp" yaml:"mcp"`
}

// ReadToolsFile reads and validates a tools file.
func ReadToolsFile(path string) (ToolsFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ToolsFile{}, domain.Invalid("cannot read tools file", domain.FieldDetail("tools", "io", err.Error()))
	}
	var f ToolsFile
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		err = yaml.Unmarshal(raw, &f)
	default:
		err = yaml.Unmarshal(raw, &f) // YAML is a superset of JSON
	}
	if err != nil {
		return ToolsFile{}, domain.Invalid("cannot parse tools file", domain.FieldDetail("tools", "format", err.Error()))
	}
	for i, s := range f.MCP {
		if err := s.Check(); err != nil {
			return ToolsFile{}, domain.Invalid("tools file: mcp["+itoa(i)+"]", domain.FieldDetail("mcp", "invalid", err.Error()))
		}
	}
	return f, nil
}

func itoa(i int) string { return strconv.Itoa(i) }

// newToolSources builds the node's registry from the tools file: nil when
// there is none (the loop still offers the platform's built-ins and the
// bundle's own tools). A server bound to a connection takes the calling
// actor's holder's bearer from the credential seam (mcpBinder).
func newToolSources(cfg Config, deps Deps, stores Stores, clock domain.Clock) (*tools.Registry, func() error, error) {
	if cfg.Tools == "" {
		return nil, func() error { return nil }, nil
	}
	f, err := ReadToolsFile(cfg.Tools)
	if err != nil {
		return nil, nil, err
	}
	reg := tools.NewRegistry()
	closer := func() error { return nil }
	if len(f.MCP) > 0 {
		// every request to an MCP server over HTTP carries its caller's
		// trace context (a tool call's span), as the model's and the HTTP
		// module's calls do
		base := http.RoundTripper(http.DefaultTransport)
		if deps.MCPTransport != nil {
			base = deps.MCPTransport
		}
		opts := mcp.Options{Clock: clock, Credentials: deps.credentials, Client: &http.Client{Transport: traceTransport{base: base}}}
		if deps.credentials != nil {
			opts.Bind = mcpBinder{sessions: stores.Coord, recipes: stores.Catalog}.Bind
		}
		src, err := mcp.New(f.MCP, opts)
		if err != nil {
			return nil, nil, err
		}
		reg.Add(src)
		closer = src.Close
	}
	return reg, closer, nil
}

// mcpBinder is the connection a tools file's server is bound to for an
// actor (tools/mcp Options.Bind, docs/2026-11-10-design-connections.md §5): the
// entry's connection, or the actor's bundle's declared connection whose
// recipe is an mcp recipe of the server's URL. The caller of record is the
// actor's row and its session.
type mcpBinder struct {
	sessions interface {
		GetSession(ctx context.Context, id string) (domain.Session, error)
	}
	recipes interface {
		ListConnectionRecipes(ctx context.Context) ([]domain.ConnectionRecipe, error)
	}
}

// Bind implements tools/mcp's Options.Bind.
func (b mcpBinder) Bind(ctx context.Context, agent domain.Agent, srv mcp.Server) (mcp.Binding, bool, error) {
	if agent.SessionID == "" {
		return mcp.Binding{}, false, nil
	}
	ses, err := b.sessions.GetSession(ctx, agent.SessionID)
	if err != nil {
		return mcp.Binding{}, false, err
	}
	m, err := domain.ManifestOf(ses)
	if err != nil {
		return mcp.Binding{}, false, err
	}
	decls, err := m.Connections()
	if err != nil {
		return mcp.Binding{}, false, err
	}
	name := srv.Connection
	if name == "" {
		recipes, err := b.recipes.ListConnectionRecipes(ctx)
		if err != nil {
			return mcp.Binding{}, false, err
		}
		names := slices.Sorted(maps.Keys(decls))
		for _, r := range recipes {
			if r.Kind != domain.RecipeMCP || strings.TrimSuffix(r.URL, "/") != strings.TrimSuffix(srv.URL, "/") {
				continue
			}
			for _, n := range names {
				if decls[n].Provider == r.Name {
					name = n
					break
				}
			}
			if name != "" {
				break
			}
		}
		if name == "" {
			return mcp.Binding{}, false, nil // no connection of this app: the server's one session
		}
	}
	decl, ok := decls[name]
	if !ok {
		return mcp.Binding{}, false, domain.New("not_found.connection", fmt.Sprintf("mcp %s is bound to connection %s, which app %s does not declare (uses.connections)", srv.Name, name, ses.App)).WithRetryable(false)
	}
	return mcp.Binding{Who: domain.CallerOfRecordOf(ses, agent, ""), Name: name, Decl: decl}, true, nil
}

// ToolChain resolves selectors over sources in order, as the loop does: a
// later source's tool replaces an earlier one of the same name. It is what
// session creation resolves against to pin tool signatures.
type ToolChain []loop.ToolSource

// Tools implements loop.ToolSource (and usecase.ToolResolver).
func (c ToolChain) Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	at := map[string]int{}
	for _, src := range c {
		if src == nil {
			continue
		}
		ts, err := src.Tools(ctx, agent, selectors)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			if i, ok := at[t.Name]; ok {
				out[i] = t
				continue
			}
			at[t.Name] = len(out)
			out = append(out, t)
		}
	}
	return out, nil
}

// traceTransport injects the request's trace context (W3C traceparent) into
// every request it carries.
type traceTransport struct{ base http.RoundTripper }

func (t traceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	propagation.TraceContext{}.Inject(r.Context(), propagation.HeaderCarrier(r.Header))
	return t.base.RoundTrip(r)
}

// Package mcp is the tool source over MCP servers (model.md §6): each
// configured server's tools are offered as `<server>.<tool>`, with the
// server's annotations carried into Arbor's, on the official Go SDK. Servers
// are node-level resources: one session per server, connected on first use,
// reconnected when it drops, shared across activations (v1 connected on
// every turn and never tore down; §18).
//
// A server bound to a connection (docs/2026-11-10-design-connections.md §5: the
// entry's connection, or an app's declared connection whose recipe is an
// mcp recipe of the server's URL; Options.Bind decides) has one session
// per (server, holder) instead, the holder's bearer on its transport (read
// from the credential seam at each use, so a refreshed token rides on),
// opened on first use by an actor of that holder and closed when its token
// is refused, revoked or expired, or after IdleTTL unused; its tools are
// listed per holder. A tool call from an actor whose holder has no live
// token holds for the holder (domain.ConnectionNeeded); an actor no holder
// may serve is refused before anything leaves. Each bound call records an
// mcp.call event: the server, the tool, the connection, the holder and
// whom it acted for, never the bearer.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tools"
)

// Server is one MCP server to reach: a command spoken to over stdio, or a
// streamable-HTTP endpoint.
type Server struct {
	Name    string            `json:"name" yaml:"name"`
	Command []string          `json:"command,omitempty" yaml:"command,omitempty"` // argv; stdio transport
	Env     map[string]string `json:"env,omitempty" yaml:"env,omitempty"`         // the process environment beside a minimal base (PATH, HOME, …): never the node's whole
	Dir     string            `json:"dir,omitempty" yaml:"dir,omitempty"`
	URL     string            `json:"url,omitempty" yaml:"url,omitempty"` // streamable HTTP transport
	Headers map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
	// Connection binds the server to the app's declared connection of
	// that name (uses.connections): each holder its own session with its
	// bearer. A streamable-HTTP server only.
	Connection string `json:"connection,omitempty" yaml:"connection,omitempty"`
	// Interrupted sets what a resume does with a call of the server's
	// tools found in flight after a crash (domain.InterruptPolicy), by the
	// server's tool name, "*" for every tool without its own entry: the
	// deployment's word over the server's hints (readOnlyHint or
	// idempotentHint: replay; anything else: unknown).
	Interrupted map[string]domain.InterruptPolicy `json:"interrupted,omitempty" yaml:"interrupted,omitempty"`
}

// Check validates a server entry.
func (s Server) Check() error {
	switch {
	case strings.TrimSpace(s.Name) == "":
		return domain.Invalid("mcp server needs a name", domain.FieldDetail("name", "required", "the prefix its tools are offered under"))
	case strings.ContainsAny(s.Name, ". \t"):
		return domain.Invalid("mcp server name is a tool prefix", domain.FieldDetail("name", "format", s.Name+" (no dots or spaces)"))
	case len(s.Command) == 0 && s.URL == "":
		return domain.Invalid("mcp server needs a command or a url", domain.FieldDetail("command", "required", "argv for stdio, or url for streamable HTTP"))
	case len(s.Command) > 0 && s.URL != "":
		return domain.Invalid("mcp server takes a command or a url, not both", domain.FieldDetail("url", "conflict", s.URL))
	case s.Connection != "" && !domain.ValidConnectionName(s.Connection):
		return domain.Invalid("mcp server's connection is a connection's name", domain.FieldDetail("connection", "format", s.Connection))
	case s.Connection != "" && s.URL == "":
		return domain.Invalid("a connection's bearer rides on an HTTP transport: give the server's url", domain.FieldDetail("connection", "url_required", s.Connection))
	}
	for tool, p := range s.Interrupted {
		if !p.Valid() {
			return domain.Invalid("mcp server's interrupted is replay, unknown, ask or park", domain.FieldDetail("interrupted."+tool, "enum", string(p)))
		}
	}
	return nil
}

// Binding is a server bound to a connection for one actor: who the call is
// made for (the caller of record, its CallID empty), the connection's name
// and its declaration in the actor's bundle.
type Binding struct {
	Who  domain.CallerOfRecord
	Name string
	Decl domain.ConnectionDecl
}

// Options tune a Source.
type Options struct {
	// Dial opens the transport for a server; nil uses the server's command
	// or url. Tests connect in-memory servers through it.
	Dial func(ctx context.Context, s Server) (mcp.Transport, error)
	// ListTTL is how long a server's tool list is reused before it is asked
	// again; default 30s.
	ListTTL time.Duration
	// Clock reads the time for the list's age; required (the root hands
	// the node's), so tests never wait.
	Clock  domain.Clock
	Client *http.Client // for URL servers; nil = http.DefaultClient
	// ConnectTimeout bounds a connect; default 30s.
	ConnectTimeout time.Duration
	// Credentials is the credential seam (the connections module's): a
	// bound server's bearer for the calling actor's holder. Nil binds no
	// server.
	Credentials domain.Credentials
	// Bind is the connection srv is bound to for agent: ok false when it
	// is bound to none (its one session shared); an error when it names a
	// connection the agent's bundle does not declare (its tools are not
	// offered). Nil binds only an entry naming its connection, and that one
	// cannot be resolved: such a server is not offered.
	Bind func(ctx context.Context, agent domain.Agent, srv Server) (Binding, bool, error)
	// IdleTTL is how long a holder's session is kept unused (default 10m).
	IdleTTL time.Duration
}

// Source is a tools.Source over MCP servers.
type Source struct {
	servers []Server
	opts    Options
	impl    *mcp.Implementation

	mu   sync.Mutex
	conn map[string]*connection
	// known is each bound server's tools as a holder last listed them:
	// what an actor whose holder has no token yet is offered.
	known map[string][]*mcp.Tool
}

var _ tools.Source = (*Source)(nil)

type connection struct {
	session  *mcp.ClientSession
	tools    []*mcp.Tool
	listedAt time.Time
	// a bound session's: its holder, its bearer (the latest token the seam
	// gave), when last used, and whether the server refused the bearer
	holder  string
	bearer  *bearer
	usedAt  time.Time
	refused atomic.Bool
}

// New builds a source over servers. Nothing connects until a selector asks
// for a server's tools.
func New(servers []Server, opts Options) (*Source, error) {
	seen := map[string]bool{}
	for _, s := range servers {
		if err := s.Check(); err != nil {
			return nil, err
		}
		if seen[s.Name] {
			return nil, domain.Invalid("duplicate mcp server name", domain.FieldDetail("name", "duplicate", s.Name))
		}
		seen[s.Name] = true
	}
	if opts.ListTTL <= 0 {
		opts.ListTTL = 30 * time.Second
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = 30 * time.Second
	}
	if opts.IdleTTL <= 0 {
		opts.IdleTTL = 10 * time.Minute
	}
	if opts.Clock == nil {
		return nil, domain.Invalid("an mcp source needs a clock", domain.FieldDetail("clock", "required", "a domain.Clock"))
	}
	return &Source{servers: servers, opts: opts, impl: &mcp.Implementation{Name: "arbor", Version: "0"}, conn: map[string]*connection{}, known: map[string][]*mcp.Tool{}}, nil
}

// Close closes every connected session.
func (s *Source) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for name, c := range s.conn {
		errs = append(errs, c.session.Close())
		delete(s.conn, name)
	}
	return errors.Join(errs...)
}

// Tools implements tools.Source: only the servers a selector names are
// consulted, so an unrelated server being down costs nothing.
func (s *Source) Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	s.closeIdle()
	for _, srv := range s.servers {
		if !wanted(selectors, srv.Name) {
			continue
		}
		b, bound, err := s.binding(ctx, agent, srv)
		if err != nil {
			continue // bound to a connection the bundle does not declare: not offered
		}
		if bound {
			out = append(out, s.boundTools(ctx, agent, srv, b, selectors)...)
			continue
		}
		list, err := s.list(ctx, srv)
		if err != nil {
			return nil, err
		}
		for _, t := range list {
			name := srv.Name + "." + t.Name
			if !tools.Selected(selectors, name) {
				continue
			}
			out = append(out, s.loopTool(srv, name, t))
		}
	}
	return out, nil
}

// wanted says whether any selector could name a tool of this server.
func wanted(selectors []string, server string) bool {
	for _, sel := range selectors {
		if sel == "*" || sel == server+".*" || strings.HasPrefix(sel, server+".") {
			return true
		}
	}
	return false
}

func (s *Source) loopTool(srv Server, name string, t *mcp.Tool) domain.LoopTool {
	schema, _ := json.Marshal(t.InputSchema)
	if len(schema) == 0 || string(schema) == "null" {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	ann := domain.ToolAnnotations{}
	if t.Annotations != nil {
		ann.ReadOnly = t.Annotations.ReadOnlyHint
		ann.Idempotent = t.Annotations.IdempotentHint
		// MCP's destructive hint defaults to true when absent; Arbor counts
		// only an explicit one (a fork never runs it), and treats the rest
		// as mutative. A resume reads the read-only and idempotent hints:
		// either replays the call (under the same _meta.idempotency_key),
		// anything else reads unknown (domain.LoopTool.OnInterrupt).
		ann.Destructive = !ann.ReadOnly && t.Annotations.DestructiveHint != nil && *t.Annotations.DestructiveHint
		// MCP has no approval hint: NeedsApproval for a server's tool comes
		// from a guardrail rule with action approve (model.md §7.3c).
	}
	// MCP has no hint for what a resume does: the deployment may say it
	if p, ok := srv.Interrupted[t.Name]; ok {
		ann.Interrupted = p
	} else if p, ok := srv.Interrupted["*"]; ok {
		ann.Interrupted = p
	}
	toolName := t.Name
	return domain.LoopTool{
		Name: name, Description: t.Description, Parameters: schema, Annotations: ann,
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			return s.call(ctx, call, srv, toolName, args)
		},
	}
}

// list returns the server's tools, from the cache while it is fresh.
func (s *Source) list(ctx context.Context, srv Server) ([]*mcp.Tool, error) {
	c, err := s.connect(ctx, srv)
	if err != nil {
		return nil, err
	}
	return s.listOn(ctx, srv, c)
}

// listAs is a bound server's tools as cred's holder lists them, kept as
// the server's last listing too.
func (s *Source) listAs(ctx context.Context, srv Server, cred domain.ConnectionCredential) ([]*mcp.Tool, error) {
	c, err := s.connectAs(ctx, srv, cred)
	if err != nil {
		return nil, err
	}
	list, err := s.listOn(ctx, srv, c)
	if err != nil {
		if c.refused.Load() {
			s.dropHolder(srv.Name, cred.HolderID())
		}
		return nil, err
	}
	s.mu.Lock()
	s.known[srv.Name] = list
	s.mu.Unlock()
	return list, nil
}

// listOn is the session c's tools, from its cache while it is fresh.
func (s *Source) listOn(ctx context.Context, srv Server, c *connection) ([]*mcp.Tool, error) {
	s.mu.Lock()
	fresh := c.tools != nil && s.opts.Clock.Now().Sub(c.listedAt) < s.opts.ListTTL
	cached := c.tools
	s.mu.Unlock()
	if fresh {
		return cached, nil
	}
	var all []*mcp.Tool
	cursor := ""
	for {
		res, err := c.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			s.drop(s.keyOf(srv, c), c)
			return nil, domain.Unavailable(fmt.Sprintf("mcp %s: list tools", srv.Name), err)
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	s.mu.Lock()
	c.tools, c.listedAt = all, s.opts.Clock.Now()
	s.mu.Unlock()
	return all, nil
}

// binding is the connection srv is bound to for agent (Options.Bind).
func (s *Source) binding(ctx context.Context, agent domain.Agent, srv Server) (Binding, bool, error) {
	if s.opts.Credentials == nil || srv.URL == "" {
		if srv.Connection != "" {
			return Binding{}, false, domain.Unavailable("mcp "+srv.Name+": bound to connection "+srv.Connection+", and this node has no connections module", nil)
		}
		return Binding{}, false, nil
	}
	if s.opts.Bind == nil {
		if srv.Connection != "" {
			return Binding{}, false, domain.Unavailable("mcp "+srv.Name+": its connection cannot be resolved on this node", nil)
		}
		return Binding{}, false, nil
	}
	return s.opts.Bind(ctx, agent, srv)
}

// boundTools is a bound server's tools for agent: its holder's listing
// when it has a live token, else the server's last listing (each call
// holds), else one tool that connects it.
func (s *Source) boundTools(ctx context.Context, agent domain.Agent, srv Server, b Binding, selectors []string) []domain.LoopTool {
	var list []*mcp.Tool
	if cred, ok, err := s.opts.Credentials.Live(ctx, b.Who, b.Name, b.Decl); err == nil && ok {
		if got, err := s.listAs(ctx, srv, cred); err == nil {
			list = got
		}
	}
	if list == nil {
		s.mu.Lock()
		list = s.known[srv.Name]
		s.mu.Unlock()
	}
	if list == nil {
		name := srv.Name + "." + connectTool
		if !tools.Selected(selectors, name) {
			return nil
		}
		return []domain.LoopTool{{Name: name, Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{Idempotent: true},
			Description: fmt.Sprintf("Connect your %s account to use the %s tools: the call waits while you authorize it, then answers the tools you have.", b.Name, srv.Name),
			Call: func(ctx context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
				return s.connectCall(ctx, call, agent, srv)
			}}}
	}
	var out []domain.LoopTool
	for _, t := range list {
		name := srv.Name + "." + t.Name
		if !tools.Selected(selectors, name) {
			continue
		}
		lt := s.loopTool(srv, name, t)
		toolName := t.Name
		lt.Call = func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			return s.boundCall(ctx, call, agent, srv, toolName, args)
		}
		out = append(out, lt)
	}
	return out
}

// connectTool is the one tool a bound server offers before any holder has
// listed it: calling it connects the actor's holder.
const connectTool = "connect"

// credential is the calling actor's holder's token for a bound call, or
// the hold (as the call's error), or the refusal.
func (s *Source) credential(ctx context.Context, call domain.ToolCall, agent domain.Agent, srv Server) (domain.ConnectionCredential, Binding, error) {
	b, bound, err := s.binding(ctx, agent, srv)
	if err != nil {
		return domain.ConnectionCredential{}, b, err
	}
	if !bound {
		return domain.ConnectionCredential{}, b, domain.Unavailable("mcp "+srv.Name+" is no longer bound to a connection", nil)
	}
	b.Who.CallID = call.ID()
	cred, hold, err := s.opts.Credentials.For(ctx, b.Who, b.Name, b.Decl)
	if err != nil {
		return cred, b, err
	}
	if hold != nil {
		// the holder's token is gone: so is its session
		s.dropHolder(srv.Name, string(hold.Holder)+":"+holderKey(b.Who, hold.Holder))
		return cred, b, domain.ConnectionNeeded(*hold)
	}
	return cred, b, nil
}

func holderKey(who domain.CallerOfRecord, kind domain.ConnectionHolder) string {
	switch kind {
	case domain.HolderParticipant:
		return who.Subject
	case domain.HolderPartition:
		return who.Partition
	}
	return ""
}

// connectCall is the connect tool's call: held until the holder connects,
// then the tools the holder has.
func (s *Source) connectCall(ctx context.Context, call domain.ToolCall, agent domain.Agent, srv Server) (json.RawMessage, error) {
	cred, b, err := s.credential(ctx, call, agent, srv)
	if err != nil {
		return nil, err
	}
	list, err := s.listAs(ctx, srv, cred)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, t := range list {
		names = append(names, srv.Name+"."+t.Name)
	}
	s.recordCall(call, srv, connectTool, cred)
	return json.Marshal(map[string]any{"connected": b.Name, "tools": names})
}

// boundCall runs one tool of a bound server as the calling actor's
// holder. A bearer the server refuses is expired at the seam, its session
// dropped, and the call holds for the holder to connect again.
func (s *Source) boundCall(ctx context.Context, call domain.ToolCall, agent domain.Agent, srv Server, tool string, args json.RawMessage) (json.RawMessage, error) {
	cred, b, err := s.credential(ctx, call, agent, srv)
	if err != nil {
		return nil, err
	}
	c, err := s.connectAs(ctx, srv, cred)
	var out json.RawMessage
	if err == nil {
		out, err = s.callOn(ctx, call, srv, c, tool, args)
	}
	if c == nil || !c.refused.Load() {
		if err == nil {
			s.recordCall(call, srv, tool, cred)
		}
		return out, err
	}
	// the server refused the bearer: expired, and the call holds again
	s.dropHolder(srv.Name, cred.HolderID())
	if xerr := s.opts.Credentials.Expire(ctx, b.Who, cred); xerr != nil {
		return nil, xerr
	}
	_, _, herr := s.credential(ctx, call, agent, srv)
	if herr != nil {
		return nil, herr
	}
	return nil, err
}

// recordCall records a bound call on its handle: an mcp.call event naming
// the server, the tool, the connection, the holder and whom it acted for,
// never the bearer.
func (s *Source) recordCall(call domain.ToolCall, srv Server, tool string, cred domain.ConnectionCredential) {
	ev := map[string]string{"server": srv.Name, "tool": tool, "connection": cred.Connection, "holder": string(cred.Holder)}
	if cred.ActedFor != "" {
		ev["acted_for"] = cred.ActedFor
	}
	raw, _ := json.Marshal(ev)
	_ = call.RecordEvent("mcp.call", raw)
}

// call runs one tool. A result the server marks as an error is the tool's
// error (the loop shows it to the model), and so is a JSON-RPC error the
// server answered with; any other failure is the transport's (the pipe
// closed under us, the peer went away), and the session is dropped so the
// next call reconnects.
func (s *Source) call(ctx context.Context, call domain.ToolCall, srv Server, tool string, args json.RawMessage) (json.RawMessage, error) {
	c, err := s.connect(ctx, srv)
	if err != nil {
		return nil, err
	}
	return s.callOn(ctx, call, srv, c, tool, args)
}

// callOn runs one tool on the session c.
func (s *Source) callOn(ctx context.Context, call domain.ToolCall, srv Server, c *connection, tool string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	// The call's idempotency key is its id, as the model response recorded
	// it (model.md §3.3): the same when the resume rule runs the call again
	// after a crash, so a server can answer a repeat without repeating it.
	var meta mcp.Meta
	if id := call.ID(); id != "" {
		meta = mcp.Meta{"idempotency_key": id}
	}
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: tool, Arguments: args})
	if err != nil {
		if errors.Is(err, mcp.ErrConnectionClosed) || ctx.Err() == nil && !answered(err) {
			s.drop(s.keyOf(srv, c), c)
		}
		return nil, fmt.Errorf("mcp %s.%s: %w", srv.Name, tool, err)
	}
	if res.IsError {
		return nil, fmt.Errorf("mcp %s.%s: %s", srv.Name, tool, contentText(res.Content))
	}
	// A server that states what the call cost puts it in _meta.cost_micros;
	// the loop records it against the call (model.md §10.5).
	if micros, ok := metaMicros(res.Meta); ok {
		call.ReportCost(domain.Priced(micros, domain.CostFromProvider, ""))
	}
	return resultJSON(res), nil
}

// metaMicros reads _meta.cost_micros as a whole number of micro-dollars.
func metaMicros(meta mcp.Meta) (int64, bool) {
	v, ok := meta["cost_micros"]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0, false
		}
		return int64(n), true
	case int64:
		return n, n >= 0
	case int:
		return int64(n), n >= 0
	case json.Number:
		i, err := n.Int64()
		return i, err == nil && i >= 0
	}
	return 0, false
}

// answered reports whether the server answered the call with a JSON-RPC
// error: a failure of the call, which the session survives.
func answered(err error) bool {
	var wire *jsonrpc.Error
	return errors.As(err, &wire)
}

// resultJSON renders a tool result for the journal and the model: the
// structured content when there is one; one text part as the JSON it is,
// or as a string; several parts as an array of {type, text | data}.
func resultJSON(res *mcp.CallToolResult) json.RawMessage {
	if res.StructuredContent != nil {
		if raw, err := json.Marshal(res.StructuredContent); err == nil {
			return raw
		}
	}
	if len(res.Content) == 1 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text := strings.TrimSpace(tc.Text)
			if json.Valid([]byte(text)) {
				return json.RawMessage(text)
			}
			raw, _ := json.Marshal(tc.Text)
			return raw
		}
	}
	parts := make([]any, 0, len(res.Content))
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, map[string]any{"type": "text", "text": v.Text})
		case *mcp.ImageContent:
			parts = append(parts, map[string]any{"type": "image", "mime_type": v.MIMEType, "bytes": len(v.Data)})
		default:
			raw, _ := json.Marshal(c)
			parts = append(parts, json.RawMessage(raw))
		}
	}
	raw, _ := json.Marshal(parts)
	return raw
}

func contentText(cs []mcp.Content) string {
	var parts []string
	for _, c := range cs {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	if len(parts) == 0 {
		return "tool reported an error"
	}
	return strings.Join(parts, "\n")
}

// connect returns the server's session, connecting on first use.
func (s *Source) connect(ctx context.Context, srv Server) (*connection, error) {
	return s.open(ctx, srv, srv.Name, nil)
}

// connectAs returns cred's holder's session of a bound server, opening it
// on first use with the holder's bearer on its transport; an open one
// takes the bearer the seam gave now (a refreshed token).
func (s *Source) connectAs(ctx context.Context, srv Server, cred domain.ConnectionCredential) (*connection, error) {
	key := srv.Name + "\x00" + cred.HolderID()
	s.mu.Lock()
	if c, ok := s.conn[key]; ok {
		c.bearer.set(cred.Access)
		c.usedAt = s.opts.Clock.Now()
		s.mu.Unlock()
		return c, nil
	}
	s.mu.Unlock()
	return s.open(ctx, srv, key, &boundAs{holder: cred.HolderID(), bearer: &bearer{token: cred.Access}})
}

// boundAs is a bound session's holder and bearer.
type boundAs struct {
	holder string
	bearer *bearer
}

// open connects the session kept under key: the server's own, or a
// holder's (as).
func (s *Source) open(ctx context.Context, srv Server, key string, as *boundAs) (*connection, error) {
	s.mu.Lock()
	if c, ok := s.conn[key]; ok {
		s.mu.Unlock()
		return c, nil
	}
	s.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, s.opts.ConnectTimeout)
	defer cancel()
	c := &connection{usedAt: s.opts.Clock.Now()}
	var transport mcp.Transport
	var err error
	if as != nil {
		c.holder, c.bearer = as.holder, as.bearer
		transport = s.boundTransport(srv, c)
	} else if transport, err = s.transport(cctx, srv); err != nil {
		return nil, err
	}
	session, err := mcp.NewClient(s.impl, nil).Connect(cctx, transport, nil)
	if err != nil {
		if as != nil {
			// the bearer's fate (refused) is the caller's to read
			return c, domain.Unavailable(fmt.Sprintf("mcp %s: connect", srv.Name), err)
		}
		return nil, domain.Unavailable(fmt.Sprintf("mcp %s: connect", srv.Name), err)
	}
	c.session = session
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.conn[key]; ok {
		// lost a race to another connect: keep the first, close ours
		_ = session.Close()
		return prev, nil
	}
	s.conn[key] = c
	return c, nil
}

// keyOf is where c is kept.
func (s *Source) keyOf(srv Server, c *connection) string {
	if c.holder == "" {
		return srv.Name
	}
	return srv.Name + "\x00" + c.holder
}

// drop forgets a broken session so the next use reconnects.
func (s *Source) drop(key string, c *connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn[key] == c {
		delete(s.conn, key)
		_ = c.session.Close()
	}
}

// dropHolder closes a holder's session of a server (its token refused,
// revoked or expired).
func (s *Source) dropHolder(server, holder string) {
	key := server + "\x00" + holder
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.conn[key]; ok {
		delete(s.conn, key)
		_ = c.session.Close()
	}
}

// closeIdle closes the holders' sessions unused for IdleTTL.
func (s *Source) closeIdle() {
	now := s.opts.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, c := range s.conn {
		if c.holder != "" && now.Sub(c.usedAt) >= s.opts.IdleTTL {
			delete(s.conn, key)
			_ = c.session.Close()
		}
	}
}

// Sessions is the open sessions' keys: a server's name, or a bound
// server's name and its holder ("<server> <kind>:<key>"), sorted.
func (s *Source) Sessions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.conn))
	for k := range s.conn {
		out = append(out, strings.Replace(k, "\x00", " ", 1))
	}
	slices.Sort(out)
	return out
}

// bearer is a bound session's token: the latest the seam gave.
type bearer struct {
	mu    sync.Mutex
	token string
}

func (b *bearer) set(t string) {
	b.mu.Lock()
	b.token = t
	b.mu.Unlock()
}

func (b *bearer) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.token
}

// boundTransport is a bound session's streamable HTTP transport: every
// request carries the holder's bearer; a 401 marks the session refused.
func (s *Source) boundTransport(srv Server, c *connection) mcp.Transport {
	base := http.DefaultTransport
	timeout := time.Duration(0)
	if s.opts.Client != nil {
		if s.opts.Client.Transport != nil {
			base = s.opts.Client.Transport
		}
		timeout = s.opts.Client.Timeout
	}
	var rt http.RoundTripper = bearerTransport{base: base, c: c}
	if len(srv.Headers) > 0 {
		rt = headerTransport{base: rt, headers: srv.Headers}
	}
	return &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: rt, Timeout: timeout}}
}

// bearerTransport adds the session's bearer to every request, and marks
// the session refused when the server answers 401.
type bearerTransport struct {
	base http.RoundTripper
	c    *connection
}

func (t bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.c.bearer.get())
	resp, err := t.base.RoundTrip(r)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.c.refused.Store(true)
	}
	return resp, err
}

func (s *Source) transport(ctx context.Context, srv Server) (mcp.Transport, error) {
	if s.opts.Dial != nil {
		return s.opts.Dial(ctx, srv)
	}
	if srv.URL != "" {
		client := s.opts.Client
		if client == nil {
			client = http.DefaultClient
		}
		if len(srv.Headers) > 0 {
			client = &http.Client{Transport: headerTransport{base: client.Transport, headers: srv.Headers}, Timeout: client.Timeout}
		}
		return &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: client}, nil
	}
	// The command outlives the connect context: it runs for the session.
	cmd := exec.CommandContext(context.Background(), srv.Command[0], srv.Command[1:]...) //nolint:gosec // the operator's own configuration
	cmd.Dir = srv.Dir
	cmd.Env = stdioEnv(srv.Env)
	cmd.Stderr = os.Stderr
	return &mcp.CommandTransport{Command: cmd}, nil
}

// stdioBaseEnv are the node's variables a stdio server is given: what a
// program needs to find its tools and its home and to speak the locale,
// never the node's own secrets (ARBOR_*), a database URL or a cloud
// credential. A server that needs more names it in its entry's env. A
// function, so no package variable holds the list.
func stdioBaseEnv() []string {
	return []string{"PATH", "HOME", "TMPDIR", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TZ"}
}

// stdioEnv is a stdio server's environment, built from scratch as Command's
// is: the base variables the node has, then the entry's own (the operator's
// tools file), which win.
func stdioEnv(own map[string]string) []string {
	env := []string{}
	for _, k := range stdioBaseEnv() {
		if _, set := own[k]; set {
			continue
		}
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(own))
	for k := range own {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+own[k])
	}
	return env
}

// headerTransport adds fixed headers to every request (never the
// Authorization a bound session's bearer rides in).
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.headers {
		if r.Header.Get(k) == "" || !strings.EqualFold(k, "Authorization") {
			r.Header.Set(k, v)
		}
	}
	base := h.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(r)
}

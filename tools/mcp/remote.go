package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/loaapp/arbor/domain"
)

// The caller of a Workspace daemon (the workspace module's workspace/1,
// docs/workspace-1.md there): one tool of one stateless MCP endpoint called
// at a time, with the call's own _meta and a bearer token, the structured
// result and the text kept apart. It is not a Source: no tool of it is
// offered to a model, and the coding module reaches it through its own
// interface (module/coding.Daemon), never importing this package.
//
// The daemon keeps no session a call relies on (workspace-1 §2), so a
// Remote holds one connection and makes it again when it fails; it never
// sends a call a second time by itself, since a call that was applied and
// lost its reply is the caller's to send again under the call id it gave
// (the _meta key run.loa.workspace/call, §3.7).
//
// Nothing here logs, and nothing puts a token or a part of a call's _meta
// (the git credential rides there) in an error: an error's text, reason and
// details come from what this package knows of the failure (a status, the
// daemon's code, the state it says it is in), and anything the daemon's
// reply or the transport's error said passes the scrub first, which
// replaces every secret the Remote holds, and the credential of the call.

// Codes of the caller's errors. The daemon's own refusals keep the daemon's
// codes (Refusal.Err); these are the failures before an answer.
const (
	// CodeHostUnavailable is a host that did not answer, or answered that it
	// is not ready, or lost the connection: the same call may succeed.
	CodeHostUnavailable = "unavailable.workspace_host"
	// CodeHostRefused is a host that refused the node's token (401) or the
	// request (403): sending it again changes nothing.
	CodeHostRefused = "auth.forbidden.workspace_host"
	// CodeHostProtocol is an answer the protocol itself refused (an unknown
	// tool, arguments that are not an object) or one no caller can act on (a
	// redirect, a 4xx of the front door): not retryable.
	CodeHostProtocol = "internal.workspace_host"

	// CredentialKey is the reserved _meta key a git credential rides in
	// (workspace-1 §3.7): the caller redacts it from every error.
	CredentialKey = "run.loa.workspace/credential"
	// EnvKey is the reserved _meta key the environment values of a shell call
	// ride in (workspace-1 §3.7): the caller redacts every value from every
	// error, as it does a credential.
	EnvKey = "run.loa.workspace/env"
)

// RemoteConfig is how to reach one daemon. It prints without its token (and
// without a password in its URL) under every verb, in JSON and in a log.
type RemoteConfig struct {
	// URL is the daemon's MCP endpoint (http or https).
	URL string
	// Token is the daemon's token, sent as Authorization: Bearer, or, when
	// TokenHeader is set, as that header's whole value (behind a platform
	// that signs Authorization itself).
	Token       string
	TokenHeader string
	// Client sends the requests; nil is a client of its own. Its transport
	// is used as it is (the root hands one that checks the address guard);
	// the caller adds the token to every request, never follows a redirect
	// and puts no timeout of its own: a call lasts as long as its context.
	// Nil reads no proxy from the environment.
	Client *http.Client
	// Clock dates a Retry-After; required.
	Clock domain.Clock
}

// redacted is the configuration as it is printed.
func (c RemoteConfig) redacted() string {
	u := c.URL
	if p, err := url.Parse(c.URL); err == nil {
		u = p.Redacted()
		if p.User != nil {
			p.User = url.User("redacted")
			u = p.String()
		}
	}
	header := "Authorization"
	if c.TokenHeader != "" {
		header = c.TokenHeader
	}
	return fmt.Sprintf("RemoteConfig{url=%s token=[redacted] in=%s}", u, header)
}

// String, GoString and Format keep every verb from printing the token; the
// Formatter covers a pointer and the verbs a log line uses.
func (c RemoteConfig) String() string   { return c.redacted() }
func (c RemoteConfig) GoString() string { return c.redacted() }
func (c RemoteConfig) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, c.redacted())
}

// MarshalJSON writes the configuration without its token.
func (c RemoteConfig) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		URL         string `json:"url"`
		Token       string `json:"token"`
		TokenHeader string `json:"token_header,omitempty"`
	}{c.redacted(), "[redacted]", c.TokenHeader})
}

// LogValue is the configuration in a structured log, without its token.
func (c RemoteConfig) LogValue() slog.Value { return slog.StringValue(c.redacted()) }

// wellFormedCode is the form of a code: a category and its parts, dot-separated.
var wellFormedCode = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)

func (c RemoteConfig) check() error {
	bad := func(field, code, msg string) error {
		return domain.Invalid("the workspace host's caller is misconfigured", domain.FieldDetail(field, code, msg))
	}
	u, err := url.Parse(c.URL)
	switch {
	case c.URL == "":
		return bad("url", "required", "the daemon's MCP endpoint")
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
		return bad("url", "format", "an http or https URL with a host")
	case u.User != nil:
		return bad("url", "userinfo", "no user or password in the URL: the token is the credential")
	case c.Token == "":
		return bad("token", "required", "the daemon's token")
	case strings.ContainsAny(c.Token, "\r\n\x00") || strings.TrimSpace(c.Token) != c.Token:
		return bad("token", "format", "one line, without spaces at its ends")
	case c.Clock == nil:
		return bad("clock", "required", "the node's clock")
	case c.TokenHeader != "" && domain.TokenHeaderRefusal(c.TokenHeader) != "":
		return bad("token_header", "format", domain.TokenHeaderRefusal(c.TokenHeader))
	}
	return nil
}

// RemoteResult is a tool's answer. A text-form tool (workspace-1 §3.4: read,
// shell, git_diff, grep) answers Text and no Structured; every other tool
// answers Structured and Text, the same JSON. A refusal is IsError, with the
// refusal in both.
type RemoteResult struct {
	Structured json.RawMessage
	Text       string
	IsError    bool
	// Meta is the result's _meta (run.loa.workspace/repeated, ...).
	Meta map[string]any
}

// Refusal is a daemon's refusal (workspace-1 §3.6), its six parts.
type Refusal struct {
	Code, Reason, Now, Next string
	// Retry is "no", "yes" or "after <seconds>".
	Retry   string
	Details json.RawMessage
}

// Refusal reads the result as a refusal: ok false for a result that is not
// an error, or an error in no form a refusal has.
func (r RemoteResult) Refusal() (Refusal, bool) {
	if !r.IsError {
		return Refusal{}, false
	}
	var s struct {
		Code, Reason, Now, Next, Retry string
		Details                        json.RawMessage
	}
	if len(r.Structured) > 0 && json.Unmarshal(r.Structured, &s) == nil && s.Code != "" {
		return Refusal{Code: s.Code, Reason: s.Reason, Now: s.Now, Next: s.Next, Retry: s.Retry, Details: s.Details}, true
	}
	// the text is the whole refusal in its form; read it where the
	// structured part is missing
	var out Refusal
	for _, line := range strings.Split(r.Text, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch k {
		case "refused":
			out.Code = v
		case "reason":
			out.Reason = v
		case "now":
			out.Now = v
		case "next":
			out.Next = v
		case "retry":
			out.Retry = v
		}
	}
	return out, out.Code != ""
}

// Err is the refusal as an error, the daemon's code and reason kept; it is
// retryable where the daemon says so (retry: yes, or after some seconds).
// The daemon's now and next ride as details.
func (f Refusal) Err() *domain.Error {
	if !wellFormedCode.MatchString(f.Code) {
		// a host that says a code no daemon has is not carried through to the
		// edge, which maps a code's category to a status
		return domain.New(CodeHostProtocol, "the workspace host refused with an answer that is not in a refusal's form").
			WithDetails(domain.Detail{Field: "said", Value: oneLine(f.Code, 100), Message: oneLine(f.Reason, 300)})
	}
	e := domain.New(f.Code, f.Reason).WithRetryable(f.Retry != "" && f.Retry != "no")
	if f.Now != "" {
		e = e.WithDetails(domain.Detail{Field: "now", Message: f.Now})
	}
	if f.Next != "" {
		e = e.WithDetails(domain.Detail{Field: "next", Message: f.Next})
	}
	return e
}

// Remote is a connection to one daemon. Safe for concurrent use. The daemon
// holds no session a call relies on, so a failed or cancelled call leaves the
// connection and every other call in flight alone; the connection is made
// again only when it is itself closed.
type Remote struct {
	cfg    RemoteConfig
	client *http.Client

	mu      sync.Mutex
	session *session
	open    map[*session]struct{} // the current session and every retired one with a call on it
	dialing chan struct{}         // closed when the connect in progress ends
	closed  bool
}

// session is one connection to the daemon and the calls on it. A session that
// failed is retired: no new call is put on it, and it is closed when the last
// call on it ends, never while one is.
type session struct {
	cs       *mcp.ClientSession
	inflight int
	retired  bool
}

// Dial connects to the daemon: the handshake is made now, so a daemon that
// is down, not ready (503) or does not know the token is told at once.
func Dial(ctx context.Context, cfg RemoteConfig) (*Remote, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	r := &Remote{cfg: cfg, client: remoteClient(cfg)}
	sess, err := r.get(ctx)
	if err != nil {
		return nil, err
	}
	r.done(sess)
	return r, nil
}

// Format keeps the configuration's token out of a print of the Remote.
func (r *Remote) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, "Remote{"+r.cfg.redacted()+"}")
}

// Close ends every connection and the idle connections under them; the
// Remote answers no further call.
func (r *Remote) Close() error {
	r.mu.Lock()
	r.closed = true
	var all []*session
	for x := range r.open {
		all = append(all, x)
	}
	r.session, r.open = nil, nil
	r.mu.Unlock()
	for _, x := range all {
		_ = x.cs.Close()
	}
	r.client.CloseIdleConnections()
	return nil
}

// get is the session for one call, made if there is none, with the call
// counted on it (done ends it). One connect runs at a time and no lock is held
// across it: a call that waits for it gives up with its own context, and a
// connect that failed is tried again by the next call.
func (r *Remote) get(ctx context.Context) (*session, error) {
	for {
		r.mu.Lock()
		switch {
		case r.closed:
			r.mu.Unlock()
			return nil, domain.Internal("the workspace host's caller is closed", nil)
		case r.session != nil:
			s := r.session
			s.inflight++
			r.mu.Unlock()
			return s, nil
		case r.dialing != nil:
			wait := r.dialing
			r.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, r.scrubbed(r.failure(ctx, ctx.Err(), &probe{}), nil)
			}
		}
		done := make(chan struct{})
		r.dialing = done
		r.mu.Unlock()

		cs, err := r.connect(ctx)

		r.mu.Lock()
		r.dialing = nil
		if err == nil && r.closed {
			err = domain.Internal("the workspace host's caller is closed", nil)
		}
		var s *session
		if err == nil {
			s = &session{cs: cs, inflight: 1}
			r.session = s
			if r.open == nil {
				r.open = map[*session]struct{}{}
			}
			r.open[s] = struct{}{}
		}
		r.mu.Unlock()
		close(done)
		if err != nil {
			if cs != nil {
				_ = cs.Close()
			}
			return nil, err
		}
		return s, nil
	}
}

// done ends one call's hold on s; a retired session with no call left on it
// is closed.
func (r *Remote) done(s *session) {
	r.mu.Lock()
	s.inflight--
	closeIt := s.retired && s.inflight == 0 && r.open != nil
	if closeIt {
		delete(r.open, s)
	}
	r.mu.Unlock()
	if closeIt {
		_ = s.cs.Close()
	}
}

// connect makes a session.
func (r *Remote) connect(ctx context.Context) (*mcp.ClientSession, error) {
	p := &probe{}
	cctx := context.WithValue(ctx, probeKey{}, p)
	s, err := mcp.NewClient(&mcp.Implementation{Name: "arbor", Version: "1"}, nil).Connect(cctx,
		&mcp.StreamableClientTransport{Endpoint: r.cfg.URL, HTTPClient: r.client, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		return nil, r.scrubbed(r.failure(ctx, err, p), nil)
	}
	return s, nil
}

// Call calls one tool of the daemon. args are the tool's arguments, a JSON
// object (nil for none); meta is the call's _meta (the call id, a git
// credential; a json.Number is written as it is). A refusal is a result
// (RemoteResult.Refusal); an error is a failure before an answer:
// CodeHostUnavailable (retryable: unreachable, not ready, cut off; not when
// the caller's own context ended), CodeHostRefused (the token), CodeHostProtocol.
//
// The call has no time limit but its context's: the caller sets a deadline
// for every call. The caller also owns the retry: a call whose reply was lost
// may have been done, and is sent again under the same call id
// (run.loa.workspace/call, workspace-1 §3.7), which this package never does
// by itself.
func (r *Remote) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]any) (RemoteResult, error) {
	var a any = map[string]any{}
	if len(bytes.TrimSpace(args)) > 0 && string(bytes.TrimSpace(args)) != "null" {
		if !json.Valid(args) || bytes.TrimSpace(args)[0] != '{' {
			return RemoteResult{}, domain.Invalid("a tool's arguments are a JSON object", domain.FieldDetail("arguments", "format", "a JSON object"))
		}
		a = args
	}
	s, err := r.get(ctx)
	if err != nil {
		return RemoteResult{}, r.scrubbed(err, meta)
	}
	defer r.done(s)
	p := &probe{}
	cctx := context.WithValue(ctx, probeKey{}, p)
	params := &mcp.CallToolParams{Name: tool, Arguments: a}
	if len(meta) > 0 {
		params.Meta = mcp.Meta(meta)
	}
	res, err := s.cs.CallTool(cctx, params)
	if err != nil {
		if r.transportFailed(ctx, err, p) {
			r.retire(s) // the connection itself failed; the next call makes another
		}
		return RemoteResult{}, r.scrubbed(r.failure(ctx, err, p), meta)
	}
	return r.result(res, meta), nil
}

// transportFailed says err is the connection's own failure (cut off, closed,
// refused), not one call's: not the caller's context ending, not an HTTP
// status the host answered, not the protocol's own error.
func (r *Remote) transportFailed(ctx context.Context, err error, p *probe) bool {
	p.mu.Lock()
	answered := p.status != 0 || p.tooLarge
	p.mu.Unlock()
	var rpc *jsonrpc.Error
	protocol := errors.As(err, &rpc) && protocolCode(rpc.Code)
	return !answered && !protocol && ctx.Err() == nil
}

// retire takes s out of use if it is still the current session: no new call
// is put on it, and it is closed when the last call on it ends (done), never
// while one is.
func (r *Remote) retire(s *session) {
	r.mu.Lock()
	if r.session == s {
		r.session = nil
	}
	s.retired = true
	closeIt := s.inflight == 0 && r.open != nil
	if closeIt {
		delete(r.open, s)
	}
	r.mu.Unlock()
	if closeIt {
		_ = s.cs.Close()
	}
}

func (r *Remote) result(res *mcp.CallToolResult, meta map[string]any) RemoteResult {
	out := RemoteResult{IsError: res.IsError}
	if len(res.Meta) > 0 {
		out.Meta = map[string]any(res.Meta)
	}
	var texts []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			texts = append(texts, t.Text)
		}
	}
	out.Text = strings.Join(texts, "\n")
	if res.StructuredContent != nil {
		out.Structured, _ = json.Marshal(res.StructuredContent)
		// the SDK decoded it into float64s; the daemon's text beside it is the
		// same JSON, written once (workspace-1 §3.4), and keeps every digit
		if !res.IsError && len(texts) == 1 && json.Valid([]byte(texts[0])) {
			out.Structured = json.RawMessage(texts[0])
		}
	}
	if res.IsError {
		// a refusal never carries a secret; a daemon at fault is not trusted
		// to have kept that
		sc := r.scrubber(meta)
		out.Text = sc(out.Text)
		out.Structured = json.RawMessage(sc(string(out.Structured)))
	}
	return out
}

// scrubber replaces every secret the Remote holds, and the credential of a
// call, in a string.
func (r *Remote) scrubber(meta map[string]any) func(string) string {
	secrets := []string{r.cfg.Token}
	if c, ok := meta[CredentialKey].(map[string]any); ok {
		if t, ok := c["token"].(string); ok && t != "" {
			secrets = append(secrets, t)
		}
	}
	if e, ok := meta[EnvKey].(map[string]any); ok {
		for _, v := range e {
			if t, ok := v.(string); ok && t != "" {
				secrets = append(secrets, t)
			}
		}
	}
	// raw, and as it is written inside a JSON string (with and without the
	// escaping of < > & that encoding/json adds)
	var forms []string
	for _, x := range secrets {
		forms = append(forms, x)
		if b, err := json.Marshal(x); err == nil {
			forms = append(forms, string(b[1:len(b)-1]))
		}
		var plain bytes.Buffer
		enc := json.NewEncoder(&plain)
		enc.SetEscapeHTML(false)
		if enc.Encode(x) == nil {
			if q := strings.TrimSuffix(plain.String(), "\n"); len(q) > 2 {
				forms = append(forms, q[1:len(q)-1])
			}
		}
	}
	return func(s string) string {
		for _, f := range forms {
			s = strings.ReplaceAll(s, f, "[redacted]")
		}
		return s
	}
}

// scrubbed is err with no secret in its text, reason or details.
func (r *Remote) scrubbed(err error, meta map[string]any) error {
	de := domain.As(err)
	if de == nil {
		return err
	}
	sc := r.scrubber(meta)
	out := *de
	out.Reason = sc(de.Reason)
	out.Details = nil
	for _, d := range de.Details {
		d.Message, d.Value = sc(d.Message), sc(d.Value)
		out.Details = append(out.Details, d)
	}
	if de.Cause != nil {
		// kept as it is (errors.Is still finds a context's error) unless it
		// says a secret
		if msg := de.Cause.Error(); sc(msg) != msg {
			out.Cause = errors.New(sc(msg))
		}
	}
	return &out
}

// probe is what the transport saw of the one answer that was not a success:
// the SDK's error says it in its own words, and a 503 or a 401 is the
// daemon's, in a form this package reads.
type probe struct {
	mu         sync.Mutex
	status     int
	retryAfter string
	body       []byte
	tooLarge   bool
	// wrote says a request made under this call's context was written to a connection in full (httptrace's WroteRequest
	// without an error): the one evidence that a request reached the host's side of a connection, and sticky for the call. A
	// request that was never made, a dial that failed, a write that broke before the body was whole, a signer that refused: not
	// written. Go's own transport retries a request that failed on a reused connection before any byte was written when its
	// body can be replayed (the signed transport gives every request a GetBody); this only watches.
	wrote bool
}

type probeKey struct{}

// failure is the error of a request that got no result.
func (r *Remote) failure(ctx context.Context, err error, p *probe) error {
	p.mu.Lock()
	status, retryAfter, body, tooLarge, wrote := p.status, p.retryAfter, p.body, p.tooLarge, p.wrote
	p.mu.Unlock()
	sent := domain.Detail{Field: DetailSent, Value: strconv.FormatBool(wrote), Message: "whether the request was fully written to a connection"}
	if tooLarge {
		return domain.New(CodeHostProtocol, "the workspace host's answer is larger than a call may carry").
			WithDetails(domain.Detail{Field: "limit", Value: strconv.Itoa(maxResponseBytes), Message: "bytes in one response"})
	}
	if status != 0 {
		return r.statusFailure(status, retryAfter, body)
	}
	var rpc *jsonrpc.Error
	// the SDK says a failed transport as a protocol error of its own (-32003 to
	// -32005); the daemon's are JSON-RPC's (-32700, -32600 to -32603)
	if errors.As(err, &rpc) && protocolCode(rpc.Code) {
		return domain.New(CodeHostProtocol, "the workspace host refused the call as a protocol error: "+oneLine(rpc.Message, 300)).
			WithDetails(domain.Detail{Field: "rpc_code", Value: strconv.FormatInt(rpc.Code, 10), Message: "the protocol's own error code"})
	}
	// the caller's own context ended: retrying is its to decide, and the
	// context's error is the cause
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return domain.New(CodeHostUnavailable, "the workspace host did not answer in time").WithDetails(sent).WithCause(ctx.Err())
	case ctx.Err() != nil:
		return domain.New(CodeHostUnavailable, "the call to the workspace host was cancelled").WithDetails(sent).WithCause(ctx.Err())
	}
	// unreachable, cut off: the call may succeed again
	reason := "the workspace host could not be reached"
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, mcp.ErrConnectionClosed):
		reason = "the connection to the workspace host was lost"
	}
	return domain.New(CodeHostUnavailable, reason).WithRetryable(true).WithDetails(sent).WithCause(errors.New(oneLine(err.Error(), 400)))
}

// DetailSent is the detail field of a failure with no answer: "true" when the request was fully written to a connection (it
// may have been run: no more is known), "false" when it never was (nothing of it reached the host).
const DetailSent = "sent"

// protocolCode says a JSON-RPC error code is one a server answers (parse
// error, invalid request, unknown method, invalid params, internal error).
func protocolCode(code int64) bool { return code >= -32700 && code <= -32600 }

// statusFailure is the error of an HTTP answer that was not a success.
func (r *Remote) statusFailure(status int, retryAfter string, body []byte) error {
	st := domain.Detail{Field: "status", Value: strconv.Itoa(status), Message: "the HTTP status the workspace host answered"}
	var daemon struct {
		Code, Reason, State string
	}
	_ = json.Unmarshal(body, &daemon)
	said := oneLine(daemon.Reason, 300)
	if said == "" && daemon.Code == "" {
		said = oneLine(string(body), 300)
	}
	details := []domain.Detail{st}
	if daemon.Code != "" {
		details = append(details, domain.Detail{Field: "daemon_code", Value: daemon.Code, Message: "the code the daemon refused with"})
	}
	if daemon.State != "" {
		details = append(details, domain.Detail{Field: "state", Value: daemon.State, Message: "the state the daemon says its workspace is in"})
	}
	if said != "" {
		details = append(details, domain.Detail{Field: "said", Message: said})
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return domain.New(CodeHostRefused, "the workspace host refused the node's token or the request ("+strconv.Itoa(status)+")").
			WithDetails(details...)
	case status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests || status >= 500:
		if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs >= 0 && r.cfg.Clock != nil {
			details = append(details, domain.Detail{Field: "retry_at", Value: r.cfg.Clock.Now().Add(time.Duration(secs) * time.Second).UTC().Format(time.RFC3339),
				Message: "when the workspace host asked to be tried again"})
		}
		reason := "the workspace host is not available (" + strconv.Itoa(status) + ")"
		if status == http.StatusServiceUnavailable {
			reason = "the workspace host is not ready (503)"
		}
		return domain.New(CodeHostUnavailable, reason).WithRetryable(true).WithDetails(details...)
	}
	return domain.New(CodeHostProtocol, "the workspace host answered "+strconv.Itoa(status)).WithDetails(details...)
}

// oneLine is s on one line, at most n runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// remoteClient is the client every request of a Remote goes through: the
// configured client's transport, or one that reads no proxy; the token added
// last; no redirect followed (a token goes where it was configured to go);
// the status and body of a non-success answer noted for the probe of its
// context.
func remoteClient(cfg RemoteConfig) *http.Client {
	var base http.RoundTripper
	if cfg.Client != nil && cfg.Client.Transport != nil {
		base = cfg.Client.Transport
	} else {
		base = defaultTransport()
	}
	return &http.Client{
		Transport: remoteTransport{base: base, token: cfg.Token, header: cfg.TokenHeader},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// defaultTransport reads no proxy from the environment.
func defaultTransport() *http.Transport {
	return &http.Transport{Proxy: nil, ForceAttemptHTTP2: true, MaxIdleConns: 16, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: time.Second}
}

type remoteTransport struct {
	base          http.RoundTripper
	token, header string
}

const maxProbeBody = 4 << 10

// maxResponseBytes is the most one response may carry, read from the host:
// a file read is at most 64 KiB of text in the contract (workspace-1 §3.5)
// and a held call's answer a few, so this is far above any answer and far
// below memory. A host (or a proxy before it) that sends more is refused,
// and the call fails CodeHostProtocol, not retryable.
const maxResponseBytes = 16 << 20

// CloseIdleConnections closes the connections the transport keeps.
func (t remoteTransport) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// boundedBody reads at most maxResponseBytes, then fails and says so to the
// call's probe.
type boundedBody struct {
	rc   io.ReadCloser
	read int
	p    *probe
}

func (b *boundedBody) Read(buf []byte) (int, error) {
	n, err := b.rc.Read(buf)
	b.read += n
	if b.read > maxResponseBytes {
		if b.p != nil {
			b.p.mu.Lock()
			b.p.tooLarge = true
			b.p.mu.Unlock()
		}
		return 0, errors.New("the response is larger than a call may carry")
	}
	return n, err
}

func (b *boundedBody) Close() error { return b.rc.Close() }

func (t remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if t.header != "" {
		req.Header.Del("Authorization")
		req.Header.Set(t.header, t.token)
	} else {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	p, _ := req.Context().Value(probeKey{}).(*probe)
	if p != nil {
		// sticky: once a request of this call was written in full the call has been sent, whatever follows it (a stream
		// reconnect that fails to dial, a request a signer refuses) does not take that back. A write that breaks and is
		// retried by net/http's transport on a new connection is a later attempt that is written, so it counts.
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				p.mu.Lock()
				p.wrote = true
				p.mu.Unlock()
			}
		}}))
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		resp.Body = &boundedBody{rc: resp.Body, p: p}
		return resp, nil
	}
	// a success is a stream the SDK reads; anything else is the end of the
	// request, and is read whole, bounded, and handed on as it was
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	if p != nil {
		p.mu.Lock()
		p.status, p.retryAfter, p.body = resp.StatusCode, resp.Header.Get("Retry-After"), raw
		p.mu.Unlock()
	}
	return resp, nil
}

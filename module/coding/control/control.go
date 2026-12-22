// Package control is the client of a Workspace daemon's control routes
// (docs/2026-12-15-design-remote-workspaces.md §3, §4, §7; the Workspace
// repository's docs/serve.md, "Setup at first use" and "Control routes"): the
// three routes an embedder calls beside the daemon's tools, on the listener
// the tools are on and behind the same bearer token.
//
//	PUT  /control/setup   place the workspace (the remote, the branch, the author, a credential)
//	GET  /control/status  where the placement is, long-polled with ?wait=
//	POST /control/save    commit and push the workspace's branch
//
// They are plain HTTP and JSON, so this package needs nothing of the
// Workspace module. It imports domain alone, reads no clock and makes no id.
//
// A daemon's refusal crosses as a domain.Error with the daemon's own code,
// reason and retry hint (conflict.setup_differs, needs.credential,
// unavailable.workspace_not_ready, ...). A host that cannot be reached, or
// whose front door answers 5xx with no refusal in it, is
// unavailable.workspace_host, retryable. A token the daemon refuses or a
// route it does not have is a fault of ours (internal.workspace_host_token,
// internal.workspace_host_response), never a retry. A credential is never
// said back: not in a printed value, a log line, an error or a refusal.
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Codes of this package's own errors.
const (
	// CodeHostUnavailable is a host that cannot be reached or not carried
	// the call; retryable. The same code the provisioner's errors have.
	CodeHostUnavailable = "unavailable.workspace_host"
	// CodeHostToken is a daemon that refused the node's token (401), or its
	// Host (403): a fault of the node's configuration or of a host that was
	// replaced, never retried.
	CodeHostToken = "internal.workspace_host_token"
	// CodeHostResponse is an answer that is not the daemon's: a body that is
	// not its JSON, or a status no route of it gives.
	CodeHostResponse = "internal.workspace_host_response"
)

// MaxWait is the longest long poll the daemon takes (docs/workspace-1.md §3.9).
const MaxWait = 25 * time.Second

// MaxReason is the longest reason a save is given, in bytes.
const MaxReason = 200

// SpecVersion is the version of the setup spec this client sends.
const SpecVersion = 1

// What a credential may be used for.
const (
	OpFetch = "git_fetch"
	OpPush  = "git_push"
)

// ExistingBranch instructions.
const (
	ExistingBranchRefuse = "refuse"
	ExistingBranchOpen   = "open"
)

// Push modes of the spec.
const (
	PushBranch = "branch"
	PushNone   = "none"
)

// State is where a daemon's placement is.
type State string

const (
	StateUnplaced State = "unplaced"
	StatePlacing  State = "placing"
	StateProving  State = "proving"
	StateReady    State = "ready"
	StateFailed   State = "failed"
)

// Config is a client's configuration.
type Config struct {
	// Endpoint is the daemon's base URL ("http://127.0.0.1:49153"): no path,
	// no query. Plain HTTP only to the loopback unless AllowPlainHTTP,
	// since the token and the git credential cross it.
	Endpoint string
	// Token is the bearer token Arbor made for the host. It is never
	// logged or said in an error.
	Token string
	// TokenHeader is the header the token rides in, as the whole value: set
	// where a platform in front of the daemon signs or reads Authorization
	// itself. Empty: "Authorization: Bearer <token>".
	TokenHeader string
	// AllowPlainHTTP lets Endpoint be an http URL that is not the
	// loopback. The daemon has no TLS of its own (design §10 question 1):
	// set it only for a network that is private.
	AllowPlainHTTP bool
	// HTTP is the transport. Nil is a client that follows no redirect.
	HTTP *http.Client
}

// String is the configuration without its token.
func (c Config) String() string {
	return fmt.Sprintf("control.Config{endpoint=%s plain_http=%v token=[redacted]}", c.Endpoint, c.AllowPlainHTTP)
}

// GoString is String, so %#v does not say the token either.
func (c Config) GoString() string { return c.String() }

// LogValue keeps the token out of a structured log line.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(slog.String("endpoint", c.Endpoint), slog.Bool("plain_http", c.AllowPlainHTTP), slog.String("token", "[redacted]"))
}

// Client calls one daemon's control routes. It is safe for concurrent use.
// It holds the token it was made with: after a setup that rotates the token
// (SetupSpec.TokenSHA256) the caller makes a new client with the new token;
// the old one is refused as CodeHostToken.
type Client struct {
	base   string
	token  string
	header string
	http   *http.Client
	scrubs []string
}

// New is a client of the daemon at cfg.Endpoint.
func New(cfg Config) (*Client, error) {
	if cfg.Token == "" {
		return nil, domain.Invalid("a client needs the host's token", domain.FieldDetail("token", "required", "the bearer token of the host"))
	}
	if cfg.TokenHeader != "" {
		if why := domain.TokenHeaderRefusal(cfg.TokenHeader); why != "" {
			return nil, domain.Invalid("the token's header does not fit: "+why, domain.FieldDetail("token_header", "invalid", why))
		}
	}
	u, err := url.Parse(cfg.Endpoint)
	bad := func(msg string) error {
		return domain.Invalid("the host's endpoint does not fit: "+msg, domain.FieldDetail("endpoint", "invalid", msg))
	}
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return nil, bad("a base URL such as http://127.0.0.1:8000, with no path, query or user")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !cfg.AllowPlainHTTP && !isLoopback(u.Hostname()) {
			return nil, bad("plain http is for the loopback: the token and the git credential would cross the network in the clear")
		}
	default:
		return nil, bad("the scheme is http or https")
	}
	c := &Client{base: u.Scheme + "://" + u.Host, token: cfg.Token, header: cfg.TokenHeader, http: cfg.HTTP, scrubs: []string{cfg.Token}}
	if c.http != nil {
		// a client handed in is used as it is made but for one thing: no redirect is followed, whatever it
		// says, since a custom token header and the body (which may carry the git credential) would go
		// with it to wherever it points
		own := *c.http
		own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		c.http = &own
	}
	if c.http == nil {
		// its own transport, never one that reads HTTP_PROXY: the token and the git credential go to the host and nowhere else
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		c.http = &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return c, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Endpoint is the base URL the client calls.
func (c *Client) Endpoint() string { return c.base }

// Credential is a short-lived, repository-scoped token for the workspace's
// remote (docs/workspace-1.md §3.7). It prints, formats and logs without its
// token.
type Credential struct {
	// Remote is the workspace's own remote.
	Remote string
	// Token is bare.
	Token string
	// Operations are what it may be used for: OpFetch, OpPush.
	Operations []string
	// ExpiresAt is at most two hours off (the daemon's
	// git.caller_credential_max_life); it is sent in UTC.
	ExpiresAt time.Time
}

// String is the credential without its token.
func (c Credential) String() string {
	return fmt.Sprintf("credential{remote=%s operations=%v expires_at=%s token=[redacted]}", c.Remote, c.Operations, c.ExpiresAt.UTC().Format(time.RFC3339))
}

// GoString is String, so %#v does not say the token either.
func (c Credential) GoString() string { return c.String() }

// LogValue keeps the token out of a structured log line.
func (c Credential) LogValue() slog.Value {
	return slog.GroupValue(slog.String("remote", c.Remote), slog.Any("operations", c.Operations),
		slog.Time("expires_at", c.ExpiresAt), slog.String("token", "[redacted]"))
}

func (c Credential) wire() map[string]any {
	return map[string]any{"remote": c.Remote, "token": c.Token, "operations": c.Operations, "expires_at": c.ExpiresAt.UTC().Format(time.RFC3339)}
}

func (c *Credential) check(field string) []domain.Detail {
	var d []domain.Detail
	bad := func(f, msg string) { d = append(d, domain.FieldDetail(field+"."+f, "invalid", msg)) }
	if c.Remote == "" {
		bad("remote", "the workspace's own remote")
	}
	if c.Token == "" {
		bad("token", "a bare token")
	}
	if len(c.Operations) == 0 {
		bad("operations", "git_fetch, git_push, or both")
	}
	for _, op := range c.Operations {
		if op != OpFetch && op != OpPush {
			bad("operations", "an operation is git_fetch or git_push")
			break
		}
	}
	if c.ExpiresAt.IsZero() {
		bad("expires_at", "when the credential ends")
	}
	return d
}

// Author is who the workspace's commits are by.
type Author struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ShellLimits are the shell's limits a spec may set.
type ShellLimits struct {
	KillAfter  string `json:"kill_after,omitempty"`
	MaxTimeout string `json:"max_timeout,omitempty"`
}

// Limits are the limits a spec may set.
type Limits struct {
	QuotaBytes int64        `json:"quota_bytes,omitempty"`
	Shell      *ShellLimits `json:"shell,omitempty"`
}

// SetupSpec is the spec of PUT /control/setup. What a spec cannot set (the
// confinement) is not a field here.
type SetupSpec struct {
	// Remote is the one remote: an https URL with no user in it.
	Remote string
	// Ref is where the branch begins when the remote has none of its name;
	// empty is the remote's default branch.
	Ref string
	// Branch is the workspace's own branch, the one a save pushes.
	Branch string
	// SaveBranch, where set, is the ref a save pushes to instead of Branch (Workspace v0.13.4): only an approved
	// push writes Branch. A rebuild (ExistingBranch open) begins the tree from it where the remote has it. It is part
	// of the spec's identity, so it is the same on every send.
	SaveBranch string
	Author     Author
	// Allow are the hosts commands may reach through the proxy. Nil leaves
	// it to the daemon's configuration; an empty non-nil list is sent and
	// kept as a list.
	Allow []string
	// DenyRead are patterns of paths the host's tools and commands never read
	// and no commit or push carries, and Protect names of files and
	// directories none writes: added to what the host's own configuration
	// holds, never removing any (Workspace v0.13.3). The same policy in
	// another order is the same setup: each list is sorted and made once.
	DenyRead       []string
	Protect        []string
	Limits         *Limits
	Push           string
	ExistingBranch string
	// TokenSHA256 rotates the token callers present from the answer on.
	TokenSHA256 string
	// Credential is for the clone; it is never stored by the daemon.
	Credential *Credential
}

type setupWire struct {
	Version        int            `json:"version"`
	Remote         string         `json:"remote"`
	Ref            string         `json:"ref,omitempty"`
	Branch         string         `json:"branch"`
	SaveBranch     string         `json:"save_branch,omitempty"`
	Author         Author         `json:"author"`
	Allow          *[]string      `json:"allow,omitempty"`
	DenyRead       []string       `json:"deny_read,omitempty"`
	Protect        []string       `json:"protect,omitempty"`
	Limits         *Limits        `json:"limits,omitempty"`
	Push           string         `json:"push,omitempty"`
	ExistingBranch string         `json:"existing_branch,omitempty"`
	TokenSHA256    string         `json:"token_sha256,omitempty"`
	Credential     map[string]any `json:"credential,omitempty"`
}

// Validate says whether the spec fits, as req.invalid.params naming the
// fields that do not. The daemon checks the rest.
func (s SetupSpec) Validate() error {
	var d []domain.Detail
	bad := func(f, msg string) { d = append(d, domain.FieldDetail(f, "invalid", msg)) }
	if s.Remote == "" {
		bad("remote", "the workspace's remote")
	}
	if s.Branch == "" {
		bad("branch", "the workspace's own branch")
	}
	if s.SaveBranch != "" && s.SaveBranch == s.Branch {
		bad("save_branch", "a ref of its own, never the workspace's branch")
	}
	if s.Author.Name == "" || s.Author.Email == "" {
		bad("author", "who the commits are by: a name and an email")
	}
	if s.TokenSHA256 != "" && !isHex64(s.TokenSHA256) {
		bad("token_sha256", "64 hexadecimal characters")
	}
	switch s.ExistingBranch {
	case "", ExistingBranchRefuse, ExistingBranchOpen:
	default:
		bad("existing_branch", "refuse or open")
	}
	switch s.Push {
	case "", PushBranch, PushNone:
	default:
		bad("push", "branch or none")
	}
	for _, l := range []struct {
		field string
		in    []string
	}{{"deny_read", s.DenyRead}, {"protect", s.Protect}} {
		for _, x := range l.in {
			if strings.TrimSpace(x) == "" {
				bad(l.field, "an empty entry names nothing")
				break
			}
		}
	}
	if s.Credential != nil {
		d = append(d, s.Credential.check("credential")...)
	}
	if len(d) == 0 {
		return nil
	}
	return domain.Invalid("the setup spec does not fit", d...)
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// Refusal is a daemon's refusal in the contract's fields.
type Refusal struct {
	Code    string         `json:"code"`
	Reason  string         `json:"reason"`
	Now     string         `json:"now"`
	Next    string         `json:"next"`
	Retry   string         `json:"retry"`
	Details map[string]any `json:"details,omitempty"`
}

// Status is the answer of GET /control/status, and of a setup.
type Status struct {
	// EngineVersion is the daemon build's own version: the tag of a release ("v0.13.0"), "dev" for
	// one that was not stamped. Workspace v0.13.0 added it; an older daemon has none ("").
	EngineVersion string `json:"engine_version,omitempty"`
	State         State  `json:"state"`
	Branch        string `json:"branch,omitempty"`
	OpenedFrom    string `json:"opened_from,omitempty"`
	// Need is "credential" where the daemon waits for the spec to be sent
	// again with one (after a restart).
	Need string `json:"need,omitempty"`
	// ExistingBranch is, while a placement is in flight, the instruction it
	// began with.
	ExistingBranch string   `json:"existing_branch,omitempty"`
	Refusal        *Refusal `json:"refusal,omitempty"`
	// Policy is the shape of the policy the workspace is placed under, once a
	// spec is taken: counts, never a pattern or a name. Nil from a daemon
	// that does not say (before Workspace v0.13.3).
	Policy *Policy `json:"policy,omitempty"`
	// Restored is, of a tree that began from a branch of the remote's (existing_branch open), the ref it began from
	// and that ref's head: the save ref where the remote had one, else the branch. Nil where the tree began at its
	// ref, and from a daemon that does not say (before Workspace v0.13.4).
	Restored *Restored `json:"restored,omitempty"`
}

// Restored is the status's account of the ref a rebuilt tree began from.
type Restored struct {
	From string `json:"from"`
	At   string `json:"at"`
}

// Policy is the status's account of the policy in force.
type Policy struct {
	DenyRead Count `json:"deny_read"`
	Protect  Count `json:"protect"`
}

// Count is how many entries of a list are the daemon's configuration's and
// how many the spec added.
type Count struct {
	Configured int `json:"configured"`
	Spec       int `json:"spec"`
}

// sortedOnce is a list sorted with each entry once: the same policy in
// another order is the same setup.
func sortedOnce(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// Err is the failure a failed status carries, as the daemon's own error; nil
// for any other state.
func (s Status) Err() error {
	if s.State != StateFailed || s.Refusal == nil {
		return nil
	}
	return s.Refusal.err(nil)
}

// SetupResult is the answer of a setup.
type SetupResult struct {
	Status Status
	// Began is that the placement began now (202); false is the same spec
	// again, answered with the status as it is (200).
	Began bool
}

// LeftOut is a path a save did not carry.
type LeftOut struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Why    string `json:"why"`
}

// SaveRequest is the body of POST /control/save.
type SaveRequest struct {
	// Reason is one line of at most MaxReason bytes; empty is the daemon's
	// default.
	Reason string
	// Credential is for the push; the daemon takes it where it takes the
	// caller's credential.
	Credential *Credential
}

// SaveResult is what a save did. `Saved` is the whole of it: the branch is
// at head, nothing was left out and nothing changed during the save.
// BranchSaved is that the remote's branch is at Head, which is less: read
// LeftOut and NotSaved before a host is destroyed.
type SaveResult struct {
	Saved       bool   `json:"saved"`
	BranchSaved bool   `json:"branch_saved"`
	Branch      string `json:"branch"`
	// SaveBranch is the ref the save went to where the workspace has one (the spec's save_branch): BranchSaved then
	// says that ref is at Head, and Branch, the workspace's own, was not written. Empty where the save went to Branch.
	SaveBranch string `json:"save_branch,omitempty"`
	Head       string `json:"head"`
	Checkpoint bool   `json:"checkpoint"`
	Pushed     bool   `json:"pushed"`
	// LeftOut holds the protected paths a save left out (at most the daemon's
	// naming limit); LeftOutHidden counts the paths the owner hides from reading
	// that it left out, which no answer names; LeftOutTotal counts both and
	// more (Workspace v0.13.0).
	LeftOut       []LeftOut `json:"left_out"`
	LeftOutHidden int       `json:"left_out_hidden"`
	LeftOutTotal  int       `json:"left_out_total"`
	NotSaved      []string  `json:"not_saved"`
	ChangedDuring int       `json:"changed_during,omitempty"`
}

// Setup places the workspace: PUT /control/setup. It returns when the daemon
// has taken the spec (202), not when the placement is done; the caller
// long-polls Status. A spec the daemon already has is answered with its
// status and Began false.
func (c *Client) Setup(ctx context.Context, spec SetupSpec) (SetupResult, error) {
	if err := spec.Validate(); err != nil {
		return SetupResult{}, err
	}
	w := setupWire{Version: SpecVersion, Remote: spec.Remote, Ref: spec.Ref, Branch: spec.Branch, SaveBranch: spec.SaveBranch, Author: spec.Author, Limits: spec.Limits,
		Push: spec.Push, ExistingBranch: spec.ExistingBranch, TokenSHA256: spec.TokenSHA256,
		DenyRead: sortedOnce(spec.DenyRead), Protect: sortedOnce(spec.Protect)}
	if spec.Allow != nil {
		w.Allow = &spec.Allow
	}
	var secrets []string
	if spec.Credential != nil {
		w.Credential = spec.Credential.wire()
		secrets = append(secrets, spec.Credential.Token)
	}
	var st Status
	code, _, err := c.do(ctx, http.MethodPut, "/control/setup", "", w, &st, secrets)
	if err != nil {
		return SetupResult{}, err
	}
	return SetupResult{Status: st, Began: code == http.StatusAccepted}, nil
}

// Status is GET /control/status. A wait over zero long-polls: the answer is
// made when the state changes or the daemon's time is up (at most MaxWait).
// ready and failed are answered at once.
func (c *Client) Status(ctx context.Context, wait time.Duration) (Status, error) {
	query := ""
	if wait < 0 || wait > MaxWait {
		return Status{}, domain.Invalid("the wait does not fit", domain.FieldDetail("wait", "invalid", fmt.Sprintf("zero to %s", MaxWait)))
	}
	if wait > 0 {
		query = "wait=" + wait.String()
		// the daemon answers at its bound; the margin is for the network
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wait+10*time.Second)
		defer cancel()
	}
	var st Status
	if _, _, err := c.do(ctx, http.MethodGet, "/control/status", query, nil, &st, nil); err != nil {
		return Status{}, err
	}
	return st, nil
}

// Save is POST /control/save. A refusal comes back with what the save had
// done before it was refused (the result may be set beside the error).
func (c *Client) Save(ctx context.Context, req SaveRequest) (SaveResult, error) {
	var d []domain.Detail
	if len(req.Reason) > MaxReason || strings.ContainsAny(req.Reason, "\r\n") {
		d = append(d, domain.FieldDetail("reason", "invalid", fmt.Sprintf("one line of at most %d bytes", MaxReason)))
	}
	if req.Credential != nil {
		d = append(d, req.Credential.check("credential")...)
	}
	if len(d) > 0 {
		return SaveResult{}, domain.Invalid("the save does not fit", d...)
	}
	body := map[string]any{}
	if req.Reason != "" {
		body["reason"] = req.Reason
	}
	var secrets []string
	if req.Credential != nil {
		body["credential"] = req.Credential.wire()
		secrets = append(secrets, req.Credential.Token)
	}
	var res SaveResult
	_, partial, err := c.do(ctx, http.MethodPost, "/control/save", "", body, &res, secrets)
	if err != nil {
		var r struct {
			Result *SaveResult `json:"result"`
		}
		if json.Unmarshal(partial, &r) == nil && r.Result != nil {
			return *r.Result, err
		}
		return SaveResult{}, err
	}
	return res, nil
}

// do makes one request. It returns the status and, for a refusal, the body
// (scrubbed) so a caller can read what the refusal carries beside its fields.
func (c *Client) do(ctx context.Context, method, path, query string, in, out any, secrets []string) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, domain.Internal("the request could not be written", err)
		}
		body = bytes.NewReader(raw)
	}
	u := c.base + path
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, nil, domain.Internal("the request could not be made", err)
	}
	if c.header != "" {
		req.Header.Set(c.header, c.token)
	} else {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	scrubs := append(append([]string(nil), c.scrubs...), secrets...)
	resp, err := c.http.Do(req)
	if err != nil {
		// the transport's error names the URL, which holds no secret, and
		// never the body; the cause is kept without any of ours
		return 0, nil, unavailable("the workspace host could not be reached: "+scrub(transportWords(err), scrubs), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, unavailable("the workspace host's answer was cut off", err)
	}
	raw = []byte(scrub(string(raw), scrubs))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, nil, domain.New(CodeHostResponse, fmt.Sprintf("the workspace host answered %d with a body that is not its JSON", resp.StatusCode))
		}
		return resp.StatusCode, nil, nil
	}
	return resp.StatusCode, raw, refusalOf(resp.StatusCode, raw, scrubs)
}

func transportWords(err error) string { return err.Error() }

func unavailable(reason string, cause error) *domain.Error {
	return domain.New(CodeHostUnavailable, reason).WithRetryable(true).WithCause(causeWithoutBody(cause))
}

// causeWithoutBody keeps the kind of the cause (a done context stays one) and
// drops its text, which only the transport wrote.
func causeWithoutBody(cause error) error {
	switch {
	case errors.Is(cause, context.Canceled):
		return context.Canceled
	case errors.Is(cause, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	return nil
}

// refusalOf is the error of an answer that is not a success.
func refusalOf(status int, raw []byte, scrubs []string) error {
	var r Refusal
	if json.Unmarshal(raw, &r) == nil && r.Code != "" {
		return r.err(scrubs)
	}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return domain.New(CodeHostToken, fmt.Sprintf("the workspace host refused this node's token or Host (status %d)", status))
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests, status >= 500:
		return unavailable(fmt.Sprintf("the workspace host's front door answered %d", status), nil)
	}
	return domain.New(CodeHostResponse, fmt.Sprintf("the workspace host answered %d with no refusal in it", status))
}

// err is the refusal as a domain error: the daemon's own code, reason and
// retry hint, with what it said it did and what to do next as details.
func (r Refusal) err(scrubs []string) error {
	e := domain.New(r.Code, scrub(r.Reason, scrubs))
	e.Retryable = r.Retry == "yes" || (r.Retry == "" && strings.HasPrefix(r.Code, "unavailable."))
	if r.Now != "" {
		e.Details = append(e.Details, domain.Detail{Code: "now", Message: scrub(r.Now, scrubs)})
	}
	if r.Next != "" {
		e.Details = append(e.Details, domain.Detail{Code: "next", Message: scrub(r.Next, scrubs)})
	}
	keys := make([]string, 0, len(r.Details))
	for k := range r.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := r.Details[k]
		switch {
		case k == "field":
			e.Details = append(e.Details, domain.Detail{Field: fmt.Sprint(v), Code: "field", Message: "the part the refusal is about"})
		case k == "kind":
			e.Details = append(e.Details, domain.Detail{Code: "kind", Message: scrub(fmt.Sprint(v), scrubs)})
		default:
			msg := fmt.Sprint(v)
			if raw, err := json.Marshal(v); err == nil {
				msg = string(raw)
			}
			e.Details = append(e.Details, domain.Detail{Code: k, Message: scrub(msg, scrubs)})
		}
	}
	return e
}

// scrub removes every secret from s.
func scrub(s string, secrets []string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[credential]")
		}
	}
	return s
}

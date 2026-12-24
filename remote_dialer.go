package arbor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/workspace/egress"
)

// newRemoteReach is the coding module's Deps.Dial and Deps.HostClient: a caller of a Workspace
// daemon over tools/mcp, which the module takes as its own interface
// (codingmod.Daemon) and never imports. The node's outbound addresses go
// through its address guard (--http-allow, the node's own address refused,
// the resolver of arbor:http): the endpoint is checked before anything is
// sent and again at every connect. The one exception is the loopback
// address a provisioner of this node published for a host it started,
// which the module says so (DaemonAddress.Provisioned) and which must be a
// loopback address literal, or it is the guard's like any other. No
// environment proxy is read, and no redirect followed.
func newRemoteReach(cfg Config, deps Deps, clock domain.Clock, node ...map[provision.SignerKind]provision.Signer) (*remoteReach, error) {
	var self []string
	if cfg.Listen != "" {
		self = append(self, cfg.Listen)
	}
	guard, err := egress.New(cfg.HTTPAllow, self)
	if err != nil {
		return nil, domain.Invalid("--http-allow takes CIDRs and host:port pairs", domain.FieldDetail("http_allow", "format", err.Error()))
	}
	var resolver egress.Resolver
	if deps.HTTPResolver != nil {
		resolver = deps.HTTPResolver
	}
	// the signers of a composer (WithCodingHosts) and of the node's own backends, which the root builds
	signers := map[provision.SignerKind]provision.Signer{}
	if deps.CodingHosts != nil {
		for k, s := range deps.CodingHosts.Signers {
			signers[k] = s
		}
	}
	for _, m := range node {
		for k, s := range m {
			signers[k] = s
		}
	}
	reach := &remoteReach{guard: guard, resolver: resolver, signers: signers}
	reach.dial = func(ctx context.Context, to codingmod.DaemonAddress) (codingmod.Daemon, error) {
		client, err := reach.client(ctx, to)
		if err != nil {
			return nil, err
		}
		r, err := mcp.Dial(ctx, mcp.RemoteConfig{URL: to.Endpoint, Token: to.Token, TokenHeader: to.TokenHeader, Client: client, Clock: clock})
		if err != nil {
			return nil, err
		}
		return daemonOf{r}, nil
	}
	return reach, nil
}

// newRemoteDialer is the MCP caller of newRemoteReach alone.
func newRemoteDialer(cfg Config, deps Deps, clock domain.Clock) (func(context.Context, codingmod.DaemonAddress) (codingmod.Daemon, error), error) {
	r, err := newRemoteReach(cfg, deps, clock)
	if err != nil {
		return nil, err
	}
	return r.dial, nil
}

// remoteReach is how the node reaches a host: the MCP caller (Deps.Dial) and
// the HTTP client of the control routes (Deps.HostClient) are one path, so a
// host is judged by the address guard and signed by its signer the same way
// whichever it is called by.
type remoteReach struct {
	guard    *egress.Guard
	resolver egress.Resolver
	// signers are the node's signers by kind, none unless a composer gave
	// them: the root implements a backend's, never an application.
	signers map[provision.SignerKind]provision.Signer
	dial    func(context.Context, codingmod.DaemonAddress) (codingmod.Daemon, error)
}

// client is the HTTP client for one host's address: the loopback client of a
// local backend's published literal, else the guard's; wrapped by the host's
// signer when the address names one. A signer the node does not have is
// refused before anything is sent: the request is never sent unsigned.
func (r *remoteReach) client(ctx context.Context, to codingmod.DaemonAddress) (*http.Client, error) {
	var signer provision.Signer
	if to.Signer != provision.SignNone {
		if !to.Signer.Valid() {
			return nil, domain.Invalid("the workspace host names a signer this node does not know", domain.FieldDetail("signer", "invalid", string(to.Signer)))
		}
		if signer = r.signers[to.Signer]; signer == nil {
			return nil, domain.New(codingmod.CodeRemote, "this node has no signer for the workspace host's backend: its requests cannot be signed, so none is sent").WithRetryable(false).
				WithDetails(domain.FieldDetail("signer", "unavailable", string(to.Signer)))
		}
	}
	client, err := workspaceHostClient(ctx, r.guard, r.resolver, to)
	if err != nil {
		return nil, err
	}
	if signer != nil {
		// the signer wraps the guard's transport, never the other way round: the guard sees every dial
		client.Transport = provision.SignedTransport(client.Transport, signer)
	}
	return client, nil
}

// workspaceHostClient is the client for one daemon's address: loopback
// where a provisioner published one, else the guard's.
func workspaceHostClient(ctx context.Context, guard *egress.Guard, resolver egress.Resolver, to codingmod.DaemonAddress) (*http.Client, error) {
	u, err := url.Parse(to.Endpoint)
	if err != nil || u.Host == "" {
		return nil, domain.Invalid("the workspace host's endpoint is not a URL", domain.FieldDetail("endpoint", "format", "an http or https URL with a host"))
	}
	if to.Provisioned && loopbackLiteral(u.Hostname()) {
		return &http.Client{Transport: &http.Transport{Proxy: nil, DialContext: loopbackDialer, IdleConnTimeout: 90 * time.Second, MaxIdleConns: 4}, CheckRedirect: noRedirect}, nil
	}
	if _, err := guard.Check(ctx, u, resolver); err != nil {
		var refused *egress.Refused
		var unresolved *egress.Unresolved
		var bad *egress.BadTarget
		switch {
		case errors.As(err, &refused):
			return nil, domain.New(domain.CodeHTTPHost, "the node's address guard refuses the workspace host's address: "+refused.Reason).
				WithDetails(domain.Detail{Field: "guard", Code: "refused", Message: "an address the operator has not allowed (--http-allow)"})
		case errors.As(err, &unresolved):
			return nil, domain.New(mcp.CodeHostUnavailable, "the workspace host's name does not resolve").WithRetryable(true)
		case errors.As(err, &bad):
			return nil, domain.Invalid("the workspace host's endpoint cannot be reached: "+bad.Reason, domain.FieldDetail("endpoint", "format", bad.Reason))
		}
		return nil, domain.Internal("the address guard could not judge the workspace host's address", err)
	}
	// every connect is checked again at the dial, with no proxy
	return &http.Client{Transport: guard.Transport(), CheckRedirect: noRedirect}, nil
}

// noRedirect refuses every redirect: the token's header and a body that may carry a
// credential go to the host configured and nowhere else, and the redirect is the answer.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// loopbackLiteral says host is a loopback address written as one (never a
// name, which resolves to what it will).
func loopbackLiteral(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// loopbackDialer connects to a loopback address and refuses any other, at
// the connect.
func loopbackDialer(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !ap.Addr().IsLoopback() {
			return errors.New("not a loopback address")
		}
		return nil
	}}
	return d.DialContext(ctx, network, addr)
}

// daemonOf is a tools/mcp Remote as the module's Daemon.
type daemonOf struct{ r *mcp.Remote }

func (d daemonOf) Close() error { return d.r.Close() }

func (d daemonOf) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (codingmod.DaemonResult, error) {
	var m map[string]any
	if len(meta) > 0 {
		m = make(map[string]any, len(meta))
		for k, raw := range meta {
			// a number is kept as written, not as a float
			var v any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return codingmod.DaemonResult{}, domain.Invalid("a call's _meta is JSON", domain.FieldDetail("meta."+k, "format", "a JSON value"))
			}
			m[k] = v
		}
	}
	res, err := d.r.Call(ctx, tool, args, m)
	if err != nil {
		return codingmod.DaemonResult{}, err
	}
	out := codingmod.DaemonResult{Structured: res.Structured, Text: res.Text, IsError: res.IsError}
	if len(res.Meta) > 0 {
		out.Meta = make(map[string]json.RawMessage, len(res.Meta))
		for k, v := range res.Meta {
			raw, err := json.Marshal(v)
			if err != nil {
				return codingmod.DaemonResult{}, domain.Internal("the workspace host's result _meta is not JSON", nil)
			}
			out.Meta[k] = raw
		}
	}
	return out, nil
}

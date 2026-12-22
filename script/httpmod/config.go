// Package httpmod is arbor:http, the host module for recorded outbound HTTP
// from actor code (docs/2026-10-10-design-http.md). A bundle declares the endpoints
// it calls (bundle({ http })); the app's settings give their environment's
// values; a session pins both. Each call is checked (the endpoint, its
// methods and hosts, the headers, the address it resolves to), sent,
// redacted, recorded (script.HostCalls) and answered as plain JSON; a
// resumed turn gets the recorded answer back without sending anything.
//
// It imports domain, telemetry and script only: the root injects what
// reaches the node's environment (the secret resolver, the transport, the
// DNS resolver) through Config.
package httpmod

import (
	"context"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/egress"
)

// Name is the module's specifier.
const Name = domain.HTTPModule

// Defaults (docs/2026-10-10-design-http.md §3 "Sizes", §1 "Timeouts", §4).
const (
	DefaultTimeout          = 10 * time.Second
	DefaultMaxTimeout       = 60 * time.Second
	DefaultMaxRequestBytes  = 1 << 20
	DefaultMaxResponseBytes = 5 << 20
	// InlineBytes is the most body text a record and an exchange carry
	// inline; a larger or binary body is an artifact of its own.
	InlineBytes = 8 << 10
	// MaxRedirects is the most redirects a call follows; past it the last
	// response is the answer.
	MaxRedirects = 3
	// DefaultMaxInFlight is the node-wide bound on calls in flight;
	// MaxInFlightPerActivation one activation's (as MaxParallelTools).
	DefaultMaxInFlight       = 64
	MaxInFlightPerActivation = 8
	// minSecretLen is the shortest resolved secret scrubbed wherever it
	// appears (a shorter value would scrub ordinary text).
	minSecretLen = 8
)

// Resolver resolves a host name to its addresses; net.DefaultResolver is
// one.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// Config is the node's side of the module.
type Config struct {
	// Transport sends a request; nil is a transport whose dialer re-checks
	// the address it connects to (which defeats DNS rebinding) and that
	// reads no proxy from the environment.
	Transport http.RoundTripper
	// Resolver resolves a call's host before it is sent, for the address
	// guard; nil is net.DefaultResolver.
	Resolver Resolver
	// Secrets resolves a settings value at use in the call's context (the
	// session's app and partition: the node's chain finds the most
	// specific scope's record): a literal unchanged, a reference
	// ("secret:<ref>", "${NAME}") to its value. Nil takes literals only; a
	// reference is then unavailable.http_credential.
	Secrets func(ctx context.Context, in domain.SecretContext, value string) (string, error)
	// Artifacts keeps the exchanges and the bodies too large to inline;
	// nil records no exchange (tests, the build).
	Artifacts domain.ArtifactStore
	// Tracer starts each call's span (arbor.egress.request); nil is a
	// no-op.
	Tracer trace.Tracer
	// Allow is the operator's --http-allow: CIDRs and host:port pairs the
	// node may reach though they are private, loopback or plain http.
	Allow []string
	// Self is where the node serves (host:port): never a target, allowed or
	// not; the node's own API is arbor:node's, in process.
	Self []string
	// DefaultTimeout and MaxTimeout bound a call (the call's own, else the
	// endpoint's, else DefaultTimeout; never above MaxTimeout).
	DefaultTimeout, MaxTimeout time.Duration
	// MaxRequestBytes and MaxResponseBytes bound the bodies.
	MaxRequestBytes, MaxResponseBytes int64
	// MaxInFlight bounds the node's calls in flight together.
	MaxInFlight int
	// UserAgent is sent when the call sets none ("Arbor/<version>").
	UserAgent string
	// WithTimeout derives a call's deadline; nil is context.WithTimeout.
	// Tests inject one that ends at once.
	WithTimeout func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)
	// Credentials is the credential seam (the connections module's,
	// docs/2026-11-10-design-connections.md §5): an endpoint whose auth names a
	// connection gets the calling actor's holder's token from it at send
	// time. Nil refuses such a call (unavailable.http_credential).
	Credentials domain.Credentials
}

// Module is arbor:http configured for one node; Build is its
// script.HostModule.
type Module struct {
	cfg      Config
	guard    *egress.Guard
	inFlight chan struct{}
	client   *http.Client
}

// New checks cfg and applies its defaults. A bad --http-allow entry is
// req.invalid.
func New(cfg Config) (*Module, error) {
	guard, err := newGuard(cfg.Allow, cfg.Self)
	if err != nil {
		return nil, err
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if cfg.Tracer == nil {
		cfg.Tracer = noop.NewTracerProvider().Tracer("arbor.egress")
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = DefaultTimeout
	}
	if cfg.MaxTimeout <= 0 {
		cfg.MaxTimeout = DefaultMaxTimeout
	}
	if cfg.MaxRequestBytes <= 0 {
		cfg.MaxRequestBytes = DefaultMaxRequestBytes
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "Arbor"
	}
	if cfg.WithTimeout == nil {
		cfg.WithTimeout = context.WithTimeout
	}
	m := &Module{cfg: cfg, guard: guard, inFlight: make(chan struct{}, cfg.MaxInFlight)}
	rt := cfg.Transport
	if rt == nil {
		rt = m.guardedTransport()
	}
	m.client = &http.Client{Transport: rt}
	return m, nil
}

// guardedTransport is the default transport: no proxy from the
// environment, and a dialer that refuses an address the guard refuses, at
// connect time.
func (m *Module) guardedTransport() http.RoundTripper {
	return m.guard.Transport()
}

// timeoutFor is a call's deadline: its own, else the endpoint's, else the
// node's default, never above the node's maximum.
func (m *Module) timeoutFor(call time.Duration, pin domain.HTTPEndpointPin) time.Duration {
	d := m.cfg.DefaultTimeout
	if pin.Timeout != nil && pin.Timeout.D() > 0 {
		d = pin.Timeout.D()
	}
	if call > 0 {
		d = call
	}
	return min(d, m.cfg.MaxTimeout)
}

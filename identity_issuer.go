package arbor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/oidc"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/workspace/egress"
)

// OutsideIssuer is the one outside identity issuer a node trusts
// (--identity-issuer, docs/2026-11-11-design-identity.md §4): the checked file, the
// HTTP client every request to the issuer goes through (the node's
// egress guard, spans arbor.auth.jwks) and the provider over them, the
// chain's oidc link. The root builds it at boot and closes the provider at
// shutdown.
type OutsideIssuer struct {
	Config   oidc.Config
	Client   *http.Client
	Provider *oidc.Provider

	// guarded is the guarded client before its recorder: the token
	// source's client is built over it with a recorder of its own.
	guarded *http.Client
}

// authNameOIDC is the outside issuer's name in the advertised chain.
const authNameOIDC = "oidc"

// newOutsideIssuer reads, parses and checks the file Config.IdentityIssuer
// names (nil, nil when it names none) against the node's operator
// audiences and audience-scope rows, and builds the provider over the
// node's egress guard, clock and logger. It fetches nothing.
func newOutsideIssuer(ctx context.Context, cfg Config, deps Deps, operators []domain.Audience, clock domain.Clock, tel *telemetry.Telemetry, logger *slog.Logger) (*OutsideIssuer, error) {
	if err := checkIdentityClient(cfg); err != nil {
		return nil, err
	}
	path := cfg.IdentityIssuer
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		why := "cannot be read"
		if errors.Is(err, os.ErrNotExist) {
			why = "does not exist"
		}
		return nil, domain.Invalid(fmt.Sprintf("the identity issuer file %s %s", path, why),
			domain.FieldDetail("identity_issuer", "io", "the file --identity-issuer names"))
	}
	c, err := oidc.ParseConfig(raw)
	if err == nil {
		err = c.Check(operators, cfg.AudienceScopes)
	}
	if err != nil {
		e := *domain.As(err)
		e.Reason = fmt.Sprintf("%s (%s)", e.Reason, path)
		return nil, &e
	}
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
	guarded := oidc.GuardedClient(guard, resolver, 0)
	client := *guarded
	client.Transport = jwksTransport{next: guarded.Transport, tracer: tel.Tracer("arbor.auth")}
	host := c.Issuer
	if u, err := url.Parse(c.Issuer); err == nil {
		host = u.Host
	}
	// the host and the apps, never the file's contents (the path holds a
	// tenant id)
	logger.InfoContext(ctx, "outside identity issuer configured", slog.String("issuer.host", host), slog.Any("apps", c.Apps))
	return &OutsideIssuer{Config: c, Client: &client, Provider: oidc.New(c, clock, &client, logger), guarded: guarded}, nil
}

// liveWarnings is the issuer's warning as the node's reflection and
// /healthz read it, at every read (runtime.Deps.LiveWarnings,
// httpapi.Deps.LiveWarnings): identity_issuer_unreachable while the key
// set's last attempt failed, since that attempt, naming its class; none
// while the first fetch is pending (pending is not a failure) and none
// once a fetch succeeded. Provider.State is a read under the provider's
// mutex: no fetch, no store, nothing that blocks.
func (o *OutsideIssuer) liveWarnings() []domain.NodeWarning {
	st := o.Provider.State()
	if st.Failure == "" {
		return nil
	}
	return []domain.NodeWarning{{Code: domain.WarningIdentityIssuer, Since: st.FailedAt,
		Reason: "the outside identity issuer's key set could not be fetched (" + st.Failure + "): outside tokens under a key the node does not hold are refused unavailable until a fetch succeeds; check --identity-issuer and --http-allow"}}
}

// liveWarnings is what the node's live warnings read (the reflection's and
// /healthz's): the outside issuer's and the fleet key's, and the store's
// maintenance (store_maintenance.go), each a read of memory; nil (none)
// when the node trusts no outside issuer and has no maintenance holder.
func liveWarnings(o *OutsideIssuer, fk *fleetKey, sm *storeMaintenance) func() []domain.NodeWarning {
	if o == nil && sm == nil {
		return nil
	}
	return func() []domain.NodeWarning {
		var out []domain.NodeWarning
		if o != nil {
			out = append(o.liveWarnings(), fk.warnings()...)
		}
		return append(out, sm.warnings()...)
	}
}

// reflection is the issuer as the node's reflection shows it, with the
// fleet's active kid as the token source last read it (fk nil: none).
func (o *OutsideIssuer) reflection(fk *fleetKey) *domain.NodeIssuer {
	st := o.Provider.State()
	return &domain.NodeIssuer{URL: o.Config.Issuer, KeysFetchedAt: st.FetchedAt, LastFailure: st.Failure, LastFailureAt: st.FailedAt, ClientKid: fk.kid()}
}

// issuerReflection is what the node's reflection reads of o and fk; nil
// (none) when the node trusts no outside issuer.
func issuerReflection(o *OutsideIssuer, fk *fleetKey) func() *domain.NodeIssuer {
	if o == nil {
		return nil
	}
	return func() *domain.NodeIssuer { return o.reflection(fk) }
}

// jwksTransport makes each request to the issuer (its discovery document,
// its key set) an arbor.auth.jwks span with its outcome: ok, the status
// class or the error's class. The host alone is an attribute, never the
// path (the first issuer's holds a tenant id).
type jwksTransport struct {
	next   http.RoundTripper
	tracer trace.Tracer
}

func (t jwksTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, span := t.tracer.Start(req.Context(), telemetry.SpanAuthJWKS, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(telemetry.KeyServerAddress.String(req.URL.Hostname())))
	defer span.End()
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	outcome := "ok"
	switch {
	case err != nil:
		outcome = fetchErrorClass(err)
	case resp.StatusCode >= 300:
		outcome = fmt.Sprintf("%dxx", resp.StatusCode/100)
	}
	span.SetAttributes(telemetry.KeyAuthOutcome.String(outcome))
	if outcome != "ok" {
		span.SetStatus(codes.Error, outcome)
	}
	return resp, err
}

// fetchErrorClass is a transport error's class, bounded: refused (the
// address guard), unresolved, timeout, cancelled, unreachable.
func fetchErrorClass(err error) string {
	var refused *egress.Refused
	var unresolved *egress.Unresolved
	var bad *egress.BadTarget
	switch {
	case errors.As(err, &refused), errors.As(err, &bad):
		return "refused"
	case errors.As(err, &unresolved):
		return "unresolved"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "unreachable"
}

// authRecorder counts each judgement of a link of the chain
// (telemetry.MetricAuthVerify by auth.provider and auth.outcome): a
// handled credential, never one the link stepped aside from. It carries no
// subject, no token, no name.
type authRecorder struct {
	verify metric.Int64Counter
}

func newAuthRecorder(tel *telemetry.Telemetry) *authRecorder {
	c, _ := tel.Meter("arbor.auth").Int64Counter(telemetry.MetricAuthVerify,
		metric.WithDescription("authentication judgements by the chain's link and their outcome"))
	return &authRecorder{verify: c}
}

// wrap is a, its judgements counted under name. The root marks the
// wrapper (auth.Builtin outside it), so the chain still sees the node's
// own.
func (r *authRecorder) wrap(name string, a domain.Authenticator) domain.Authenticator {
	if r == nil || r.verify == nil {
		return a
	}
	return recorded{name: name, next: a, verify: r.verify}
}

type recorded struct {
	name   string
	next   domain.Authenticator
	verify metric.Int64Counter
}

func (r recorded) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, bool, error) {
	id, ok, err := r.next.Authenticate(ctx, c)
	if !ok && err == nil {
		return id, ok, err // stepped aside: not counted, to keep the series small
	}
	r.verify.Add(ctx, 1, metric.WithAttributes(telemetry.KeyAuthProvider.String(r.name), telemetry.KeyAuthOutcome.String(authOutcome(err))))
	return id, ok, err
}

// authOutcome is a judgement's outcome: ok, a refusal's class, unavailable
// or internal.
func authOutcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case domain.HasCode(err, domain.CodeUnauthenticated):
		return refusalClass(domain.As(err).Reason)
	case domain.HasCode(err, "unavailable"):
		return "unavailable"
	}
	return "internal"
}

// refusalClasses are the class words of a refusal, by the words its
// reason holds (the node's issuer, managed identities, the outside
// issuer, auth.Static), in order: the first that matches decides.
func refusalClasses() [][2]string {
	return [][2]string{
		{"expired", "expired"},
		{"not yet valid", "not_yet_valid"}, {"not valid yet", "not_yet_valid"}, {"issued in the future", "not_yet_valid"},
		{"algorithm", "algorithm"},
		{"signing key", "key"},
		{"signature", "signature"},
		{"token type", "type"},
		{"issuer not recognized", "issuer"},
		{"tenant", "tenant"},
		{"audience", "audience"},
		{"actor", "actor"},
		{"attribute", "attribute"},
		{"subject", "subject"},
		{"partition", "partition"},
		{"revoked", "revoked"}, {"replaced by a reissue", "revoked"}, {"does not exist", "revoked"},
		{"scheme not accepted", "scheme"},
		{"managed identity", "identity_token"},
		{"claim", "claim"}, {"no expiry", "claim"}, {"no issue time", "claim"}, {"has no id", "claim"},
		{"malformed", "malformed"}, {"missing token", "malformed"},
	}
}

// refusalClass is a refusal's class word, other for a reason none names.
func refusalClass(reason string) string {
	for _, c := range refusalClasses() {
		if strings.Contains(reason, c[0]) {
			return c[1]
		}
	}
	return "other"
}

// builtinRecorded is a node's own authenticator, counted under name and
// marked (auth.Builtin outside the recorder, so the chain's rule sees it).
func builtinRecorded(r *authRecorder, name string, a domain.Authenticator) domain.Authenticator {
	return auth.Builtin(r.wrap(name, a))
}

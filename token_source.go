package arbor

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tokens"
)

// The token source (docs/2026-11-11-design-identity.md §9): the node's own credential
// at the outside issuer, built when the node trusts one (--identity-issuer)
// and is told the principal it signs as (Config.IdentityClient). Its keys
// are the fleet's, in the secret plane at the environment scope; its
// requests go through the node's egress guard, each an arbor.tokens.fetch
// span.

// The fleet's keys' records in the secret plane (§9.2): one per key,
// fleet-key.<kid>, its value the key's PKCS #8 encoding in standard base64
// (the plane's values are text), and fleet-key.active naming the active
// kid. Every value is sealed by the node's cipher as every secret is, and
// each is a node record (secrets.KindNode, read and written only through
// the plane's Node operations): the secret chain reads secrets alone, so
// no reference an app's configuration carries reaches a key.
const (
	fleetKeyPrefix = "fleet-key." // one of domain.NodeSecretNames
	fleetKeyActive = fleetKeyPrefix + "active"
	// fleetKeysBy is who the plane records as a fleet key's writer.
	fleetKeysBy = "service:tokens"
)

// kidPattern is a fleet key's kid: a SHA-256 thumbprint in base64url, 43
// characters (never "active", the active record's name).
var kidPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// FleetKeys is tokens.Keys over the secret plane at the environment
// scope: what a node's token source reads, and what the fleet-key
// commands run on the machine manage. A put if absent and the first
// active key are written only if absent (secrets.Plane.PutIf at version
// 0), so of two writers exactly one wins; a rotation of the active key is
// written at the version read. On a node that stores secrets in clear
// (domain.IdentityCipher, or any cipher whose envelope is the identity's)
// every call is refused with domain.CodeTokenSource: a key in clear is a
// key anyone with the database holds.
func FleetKeys(plane *secrets.Plane) tokens.Keys {
	return &fleetKeys{plane: plane}
}

type fleetKeys struct {
	plane *secrets.Plane

	mu      sync.Mutex
	checked bool
	inClear bool
}

// sealed refuses on a node that stores in clear: probed once, by sealing a
// probe and asking whether the envelope is the identity cipher's.
func (k *fleetKeys) sealed(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("fleet keys: the caller's context is done", err)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.checked {
		clear, err := planeInClear(ctx, k.plane)
		if err != nil {
			return err
		}
		k.checked, k.inClear = true, clear
	}
	if k.inClear {
		return domain.New(domain.CodeTokenSource, "the node stores secrets in clear (no --master-key-ref): the fleet's key is never kept in clear, so the token source does not start").
			WithDetails(domain.FieldDetail("master_key_ref", "required", "a root key, so the fleet's key is sealed")).WithRetryable(false)
	}
	return nil
}

// planeInClear says the plane's cipher is the identity's: whatever it keeps
// is kept in clear. Probed by sealing a value and reading the envelope.
func planeInClear(ctx context.Context, plane *secrets.Plane) (bool, error) {
	c := plane.Cipher
	if c == nil {
		c = domain.IdentityCipher{}
	}
	env, err := c.Encrypt(ctx, domain.EnvScope(), secrets.RecordID(domain.EnvScope(), secrets.KindNode, fleetKeyPrefix+"probe"), []byte("probe"))
	if err != nil {
		return false, err
	}
	return domain.IsIdentityEnvelope(env), nil
}

func (k *fleetKeys) value(ctx context.Context, name string) (string, int, error) {
	v, ver, err := k.plane.NodeValue(ctx, name)
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		return "", 0, nil
	}
	return v, ver, err
}

// activeKid is the active record's kid and version ("", 0 when none).
func (k *fleetKeys) activeKid(ctx context.Context) (string, int, error) {
	return k.value(ctx, fleetKeyActive)
}

func (k *fleetKeys) read(ctx context.Context, kid, active string) (tokens.Key, error) {
	if !kidPattern.MatchString(kid) {
		return tokens.Key{}, tokens.KeyNotFound(kid)
	}
	v, _, err := k.value(ctx, fleetKeyPrefix+kid)
	if err != nil {
		return tokens.Key{}, err
	}
	if v == "" {
		return tokens.Key{}, tokens.KeyNotFound(kid)
	}
	key, err := tokens.DecodeKey(kid, v)
	if err != nil {
		return tokens.Key{}, err
	}
	key.Active = kid == active
	return key, nil
}

// Get implements tokens.Keys.
func (k *fleetKeys) Get(ctx context.Context, kid string) (tokens.Key, error) {
	if err := k.sealed(ctx); err != nil {
		return tokens.Key{}, err
	}
	active, _, err := k.activeKid(ctx)
	if err != nil {
		return tokens.Key{}, err
	}
	return k.read(ctx, kid, active)
}

// Put implements tokens.Keys.
func (k *fleetKeys) Put(ctx context.Context, key tokens.Key) error {
	stored, err := tokens.EncodeKey(key)
	if err != nil {
		return err
	}
	if err := k.sealed(ctx); err != nil {
		return err
	}
	_, err = k.plane.NodePutIf(ctx, fleetKeyPrefix+key.Kid, stored, fleetKeysBy, 0)
	if domain.HasCode(err, secrets.CodeVersion) {
		return tokens.KeyExists(key.Kid)
	}
	return err
}

// List implements tokens.Keys.
func (k *fleetKeys) List(ctx context.Context) ([]tokens.Key, error) {
	if err := k.sealed(ctx); err != nil {
		return nil, err
	}
	active, _, err := k.activeKid(ctx)
	if err != nil {
		return nil, err
	}
	recs, err := k.plane.NodeList(ctx)
	if err != nil {
		return nil, err
	}
	out := []tokens.Key{}
	for _, r := range recs {
		kid, ok := strings.CutPrefix(r.Name, fleetKeyPrefix)
		if !ok || !kidPattern.MatchString(kid) {
			continue
		}
		key, err := k.read(ctx, kid, active)
		if domain.HasCode(err, tokens.CodeKeyNotFound) {
			continue // deleted since the listing
		}
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, nil
}

// Active implements tokens.Keys.
func (k *fleetKeys) Active(ctx context.Context) (tokens.Key, error) {
	if err := k.sealed(ctx); err != nil {
		return tokens.Key{}, err
	}
	active, _, err := k.activeKid(ctx)
	if err != nil {
		return tokens.Key{}, err
	}
	if active == "" {
		return tokens.Key{}, tokens.KeyNotFound("active")
	}
	key, err := k.read(ctx, active, active)
	if domain.HasCode(err, tokens.CodeKeyNotFound) {
		return tokens.Key{}, tokens.KeyNotFound("active")
	}
	return key, err
}

// SetActive implements tokens.Keys.
func (k *fleetKeys) SetActive(ctx context.Context, kid, prev string) error {
	if err := k.sealed(ctx); err != nil {
		return err
	}
	if _, err := k.read(ctx, kid, ""); err != nil {
		return err
	}
	cur, ver, err := k.activeKid(ctx)
	if err != nil {
		return err
	}
	if cur != prev {
		return tokens.ActiveChanged("the active fleet key is not the one expected: another writer was first")
	}
	_, err = k.plane.NodePutIf(ctx, fleetKeyActive, kid, fleetKeysBy, ver)
	if domain.HasCode(err, secrets.CodeVersion) {
		return tokens.ActiveChanged("the active fleet key changed while it was set: another writer was first")
	}
	return err
}

// Delete implements tokens.Keys.
func (k *fleetKeys) Delete(ctx context.Context, kid string) (bool, error) {
	if err := k.sealed(ctx); err != nil {
		return false, err
	}
	if !kidPattern.MatchString(kid) {
		return false, nil
	}
	active, _, err := k.activeKid(ctx)
	if err != nil {
		return false, err
	}
	if kid == active {
		return false, tokens.ActiveChanged("the active fleet key is not deleted: make another active first")
	}
	return k.plane.NodeDelete(ctx, fleetKeyPrefix+kid)
}

// checkIdentityClient is --identity-client's check at boot: a principal
// needs an issuer (--identity-issuer), and the node does not judge its form
// beyond non-empty, no space and no control character (service:<uuid> at
// the first issuer).
func checkIdentityClient(cfg Config) error {
	subject := cfg.IdentityClient
	if subject == "" {
		return nil
	}
	if cfg.IdentityIssuer == "" {
		return domain.Invalid("--identity-client names the principal the fleet signs as at an outside issuer, and the node trusts none (--identity-issuer)",
			domain.FieldDetail("identity_client", "requires", "--identity-issuer"))
	}
	if strings.IndexFunc(subject, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return domain.Invalid("--identity-client is a subject with no space or control character (service:<uuid>)",
			domain.FieldDetail("identity_client", "format", "no space or control character"))
	}
	return nil
}

// newTokenSource is the node's token source over the outside issuer o and
// the fleet's keys in plane, and the state of its fleet key the node's
// reflection and live warnings read; nil, nil when the node trusts no
// outside issuer or is told no principal subject (Config.IdentityClient).
// Its client is the issuer's guarded client with a transport of its own
// (spans arbor.tokens.fetch), never OutsideIssuer.Client, whose spans are
// the key set's. It fetches nothing; the key is ensured by the node's
// service (fleetKey.run), never on the boot's path.
func newTokenSource(ctx context.Context, cfg Config, o *OutsideIssuer, plane *secrets.Plane, clock domain.Clock, timers runtime.TimerSource, ids domain.IDGen, random domain.Random, tel *telemetry.Telemetry, logger *slog.Logger) (*tokens.Source, *fleetKey) {
	subject := cfg.IdentityClient
	if o == nil || subject == "" {
		return nil, nil
	}
	client := *o.guarded
	client.Transport = tokensTransport{next: o.guarded.Transport, tracer: tel.Tracer("arbor.tokens")}
	keys := FleetKeys(plane)
	src := tokens.New(tokens.Config{Issuer: o.Config.Issuer, Subject: subject, Client: &client, Keys: keys,
		DriftLimit: o.Config.AssertionSkew, Clock: clock, IDs: ids, Random: random, Logger: logger})
	fk := &fleetKey{src: src, clock: clock, log: logger, wait: pause(timers, fleetKeyRetry)}
	if _, err := keys.List(ctx); domain.HasCode(err, domain.CodeTokenSource) {
		logger.WarnContext(ctx, domain.As(err).Reason, slog.String("warning", "token_source_in_clear"))
		fk.fail(err)
	}
	return src, fk
}

// fleetKeyRetry is how long the node waits before it ensures the fleet's
// key again after the store failed it.
const fleetKeyRetry = 30 * time.Second

// fleetKey is the node's account of the fleet's key (docs/2026-11-11-design-identity.md
// §9.2, §9.3): the kid the token source last read, which the reflection
// shows as issuer.client_kid, and why the key is not there, which is the
// live warning fleet_key_unavailable until the source has read it. Both
// reads are of memory: no store call per reflection.
type fleetKey struct {
	src   *tokens.Source
	clock domain.Clock
	log   *slog.Logger
	wait  func(context.Context) bool

	mu      sync.Mutex
	inClear bool      // the node stores secrets in clear: never kept, never retried
	failure string    // the class of the last failure: "secrets stored in clear" or "the store unavailable"
	since   time.Time // when it failed
}

// fail records err as why the key is not there.
func (f *fleetKey) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	class := "the store unavailable"
	if domain.HasCode(err, domain.CodeTokenSource) {
		class, f.inClear = "secrets stored in clear", true
	}
	if class != f.failure {
		f.since = f.clock.Now()
	}
	f.failure = class
}

// run is the node's service that ensures the fleet's key at boot
// (tokens.Source.Ensure, the path the first assertion takes; one winner
// of two nodes), so the operator sees it (arbor admin fleet-key list) and
// the reflection shows its kid before any token is asked for. A failure is
// a log line and the live warning, never a refused boot; the store's is
// tried again after fleetKeyRetry until the key is there or the node
// stops, a store in clear never.
func (f *fleetKey) run(ctx context.Context) {
	for {
		f.mu.Lock()
		inClear := f.inClear
		f.mu.Unlock()
		if inClear {
			return
		}
		k, err := f.src.Ensure(ctx)
		if err == nil {
			f.log.InfoContext(ctx, "the fleet's key is there", slog.String("kid", k.Kid))
			return
		}
		if ctx.Err() != nil {
			return
		}
		f.fail(err)
		f.log.WarnContext(ctx, "the fleet's key could not be ensured", slog.String("warning", domain.WarningFleetKey), slog.String("error", domain.CodeOf(err)))
		if domain.HasCode(err, domain.CodeTokenSource) || !f.wait(ctx) {
			return
		}
	}
}

// kid is the active key's kid as the source last read it ("" before).
func (f *fleetKey) kid() string {
	if f == nil {
		return ""
	}
	return f.src.Kid()
}

// warnings is fleet_key_unavailable while the key is not there and the
// node knows why: secrets stored in clear (from boot), or the store
// unavailable (since the failed attempt); none once the source has read
// the key.
func (f *fleetKey) warnings() []domain.NodeWarning {
	if f == nil || f.src.Kid() != "" {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch f.failure {
	case "":
		return nil
	case "secrets stored in clear":
		return []domain.NodeWarning{{Code: domain.WarningFleetKey, Since: f.since,
			Reason: "the fleet's key is not kept (secrets stored in clear): the node has no root key (--master-key-ref), so its token source (--identity-client) does not start"}}
	}
	return []domain.NodeWarning{{Code: domain.WarningFleetKey, Since: f.since,
		Reason: "the fleet's key could not be read or made (the store unavailable): the node tries again, and its token source at its next request; arbor admin fleet-key list shows the key once it is there"}}
}

// tokensTransport makes each request of the token source an
// arbor.tokens.fetch span: the host as server.address, the audience the
// form asks for as token.audience (read from a copy of the body; nothing
// else of it), and the outcome. Never the token, the assertion or the
// URL's path.
type tokensTransport struct {
	next   http.RoundTripper
	tracer trace.Tracer
}

func (t tokensTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	attrs := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(telemetry.KeyServerAddress.String(req.URL.Hostname()))}
	if aud := formAudience(req); aud != "" {
		attrs = append(attrs, trace.WithAttributes(telemetry.KeyTokenAudience.String(aud)))
	}
	ctx, span := t.tracer.Start(req.Context(), telemetry.SpanTokensFetch, attrs...)
	defer span.End()
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	outcome := "ok"
	switch {
	case err != nil:
		outcome = fetchErrorClass(err)
	case resp.StatusCode >= 300:
		outcome = fmt.Sprintf("%dxx", resp.StatusCode/100)
	}
	span.SetAttributes(telemetry.KeyTokenOutcome.String(outcome))
	if outcome != "ok" {
		span.SetStatus(codes.Error, outcome)
	}
	return resp, err
}

// formAudience is the audience a form POST names, read from a copy of its
// body ("" for any other request).
func formAudience(req *http.Request) string {
	if req.Method != http.MethodPost || req.GetBody == nil {
		return ""
	}
	body, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return ""
	}
	v, err := url.ParseQuery(string(raw))
	if err != nil {
		return ""
	}
	return v.Get("audience")
}

// warnRetiredFleetKeys says at boot, once, that the environment scope holds
// fleet-key.* records of the secret kind: the form an older node kept the
// fleet's key in, which a reference could read. Nothing reads them now (the
// resolver refuses the names, the token source reads the node's own kind),
// so the fleet's key is, or will be, made anew and must be registered at the
// issuer. Only names are logged, never a value.
func warnRetiredFleetKeys(ctx context.Context, plane *secrets.Plane, logger *slog.Logger) {
	recs, err := plane.List(ctx, domain.EnvScope(), false)
	if err != nil {
		return // a store that is down says so elsewhere
	}
	var names []string
	for _, r := range recs {
		if domain.NodeOwnedSecretName(r.Name) {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	logger.WarnContext(ctx, "the environment holds a secret under a name the node keeps for itself (the fleet's key, fleet-key.*), as a secret a reference could read: no reference reads it now, "+
		"the fleet's key is made anew (register the new public key at the issuer, then remove the old public key there), and the old private key is to be treated as possibly exposed; "+
		"remove the old records with: "+retiredFleetKeyRemoval(names),
		slog.String("warning", "fleet_key_retired_form"), slog.Any("records", names))
}

func retiredFleetKeyRemoval(names []string) string {
	cmds := make([]string, len(names))
	for i, n := range names {
		cmds[i] = "arbor admin secret rm env/" + n + " --yes"
	}
	return strings.Join(cmds, " ; ")
}

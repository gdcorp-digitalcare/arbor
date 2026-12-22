package arbor_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tokens"
	"github.com/loaapp/arbor/tokens/tokenstest"
)

// The token source wired into the node (docs/2026-11-11-design-identity.md §9,
// §11 ID6): the fleet's keys over the secret plane, the source built with
// an outside issuer and a principal subject, refused on a node that
// stores in clear, its requests arbor.tokens.fetch spans.

const fleetPrincipal = "service:3c2b1a0f-9e8d-4c7b-a6f5-e4d3c2b1a0f9"

// sealedPlane is a secret plane on the memory store under the envelope
// cipher (a real cipher: AES-256 keys per scope under a root).
func sealedPlane(t *testing.T) (*secrets.Plane, *secretsmem.Store) {
	t.Helper()
	store, clock := secretsmem.New(), memory.NewClock(time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
	c, err := secrets.NewEnvelopeCipher(store, bytes.Repeat([]byte{7}, 32), clock)
	require.NoError(t, err)
	return &secrets.Plane{Store: store, Cipher: c, Clock: clock}, store
}

func TestFleetKeysOverThePlaneKeepTheContract(t *testing.T) {
	tokenstest.RunKeys(t, func(t *testing.T) tokens.Keys {
		p, _ := sealedPlane(t)
		return arbor.FleetKeys(p)
	})
}

// The stored form: a record per key, fleet-key.<kid>, and fleet-key.active,
// every value sealed: the store never holds the PKCS #8 in clear.
func TestFleetKeysAreSealedInThePlane(t *testing.T) {
	ctx := context.Background()
	p, store := sealedPlane(t)
	ks := arbor.FleetKeys(p)
	k, err := tokens.NewKey()
	require.NoError(t, err)
	require.NoError(t, ks.Put(ctx, k))
	require.NoError(t, ks.SetActive(ctx, k.Kid, ""))

	recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindNode})
	require.NoError(t, err)
	plain, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Empty(t, plain, "the fleet's keys are the node's own kind, never a secret a reference reads")
	var names []string
	for _, r := range recs {
		names = append(names, r.Name)
	}
	assert.ElementsMatch(t, []string{"fleet-key." + k.Kid, "fleet-key.active"}, names)

	der, err := x509.MarshalPKCS8PrivateKey(k.Private)
	require.NoError(t, err)
	raw, err := store.Get(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key."+k.Kid)
	require.NoError(t, err)
	assert.False(t, domain.IsIdentityEnvelope(raw.Envelope), "sealed by the node's cipher")
	assert.False(t, bytes.Contains(raw.Envelope.Data, der), "never the PKCS #8 in clear")
	assert.False(t, bytes.Contains(raw.Envelope.Data, []byte(base64.StdEncoding.EncodeToString(der))), "nor its base64")
	active, err := store.Get(ctx, domain.EnvScope(), secrets.KindNode, "fleet-key.active")
	require.NoError(t, err)
	assert.False(t, bytes.Contains(active.Envelope.Data, []byte(k.Kid)), "the active record sealed too")

	v, _, err := p.NodeValue(ctx, "fleet-key."+k.Kid)
	require.NoError(t, err)
	assert.Equal(t, base64.StdEncoding.EncodeToString(der), v, "the value is the PKCS #8 in standard base64")
}

// On a node that stores secrets in clear, every call is refused and
// nothing is written.
func TestFleetKeysRefuseOnANodeThatStoresInClear(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]domain.Cipher{"nil": nil, "identity": domain.IdentityCipher{}, "a cipher in clear": fixedCipher{}} {
		t.Run(name, func(t *testing.T) {
			store := secretsmem.New()
			p := &secrets.Plane{Store: store, Cipher: c, Clock: memory.NewClock(time.Unix(0, 0))}
			ks := arbor.FleetKeys(p)
			k, err := tokens.NewKey()
			require.NoError(t, err)
			for op, err := range map[string]error{
				"put":        ks.Put(ctx, k),
				"set_active": ks.SetActive(ctx, k.Kid, ""),
				"get":        func() error { _, err := ks.Get(ctx, k.Kid); return err }(),
				"list":       func() error { _, err := ks.List(ctx); return err }(),
				"active":     func() error { _, err := ks.Active(ctx); return err }(),
				"delete":     func() error { _, err := ks.Delete(ctx, k.Kid); return err }(),
			} {
				require.Error(t, err, op)
				assert.Equal(t, domain.CodeTokenSource, domain.CodeOf(err), op)
				assert.False(t, domain.As(err).Retryable, op)
			}
			for _, kind := range []secrets.Kind{secrets.KindSecret, secrets.KindNode} {
				recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: kind})
				require.NoError(t, err)
				assert.Empty(t, recs, "nothing written as "+string(kind))
			}
		})
	}
}

func TestANodeHasNoTokenSourceWithoutAnIssuerAndASubject(t *testing.T) {
	plain := arbortest.New(t)
	assert.Nil(t, plain.App.TokenSource)
	iss := arbortest.ServeIssuer(t, issuerBody)
	noSubject := arbortest.New(t, arbortest.WithIssuer(iss))
	assert.Nil(t, noSubject.App.TokenSource, "an issuer and no principal subject")
	// a subject and no issuer refuses the boot since ID7
	// (TestTheIdentityClientIsCheckedAtBoot)
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, NodeID: "n", Behavior: "echo", Secret: "s", IdentityClient: fleetPrincipal})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a subject and no issuer: %v", err)
}

// No start on an identity cipher: the source answers every request with
// one clear error and sends nothing.
func TestTheTokenSourceDoesNotStartOnAnIdentityCipher(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	n := arbortest.New(t, arbortest.WithIssuer(iss), arbortest.WithConfig(func(c *arbor.Config) { c.IdentityClient = fleetPrincipal }))
	require.Equal(t, domain.IdentityCipher{}, n.App.Cipher)
	require.NotNil(t, n.App.TokenSource)
	for range 2 {
		_, err := n.App.TokenSource.Token(n.Ctx, domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk", Scope: "edge.uplink:connect"})
		require.Error(t, err)
		assert.Equal(t, domain.CodeTokenSource, domain.CodeOf(err))
		assert.Contains(t, domain.As(err).Reason, "in clear")
	}
	assert.Empty(t, iss.Fake.TokenRequests(), "nothing sent")
	recs, err := n.App.SecretPlane.List(n.Ctx, domain.EnvScope(), true)
	require.NoError(t, err)
	assert.Empty(t, recs, "no key kept")
}

// tokenNode is a node with a root key (the envelope cipher), trusting a
// served issuer, told the principal it signs as.
func tokenNode(t *testing.T) (*arbortest.Node, *arbortest.Issuer) {
	t.Helper()
	return tokenNodeWith(t, issuerBody)
}

// tokenNodeWith is tokenNode whose issuer file is body after its issuer
// line.
func tokenNodeWith(t *testing.T, body string) (*arbortest.Node, *arbortest.Issuer) {
	t.Helper()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	iss := arbortest.ServeIssuer(t, body)
	n := arbortest.New(t, arbortest.WithIssuer(iss),
		arbortest.WithConfig(func(c *arbor.Config) { c.IdentityClient, c.MasterKeyRef = fleetPrincipal, "secret:ROOT" }),
		arbortest.WithArborOptions(arbor.WithSecretResolver(staticSecrets{"ROOT": root})))
	iss.Fake.SetClock(n.Clock.Now)
	iss.Fake.Serve(fleetPrincipal, "helpdesk")
	return n, iss
}

// The node's source makes the fleet's key on first use, keeps it sealed
// in the plane, asks the token endpoint through the node's guard, and its
// requests are arbor.tokens.fetch spans by audience and outcome, never
// arbor.auth.jwks.
func TestTheNodesTokenSourceFetchesThroughTheGuardWithItsOwnSpans(t *testing.T) {
	n, iss := tokenNode(t)
	_, ok := n.App.Cipher.(*secrets.EnvelopeCipher)
	require.True(t, ok)
	require.NotNil(t, n.App.TokenSource)
	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
	jwksBefore := len(n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: telemetry.SpanAuthJWKS}))

	req := domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk", Scope: "edge.uplink:connect"}
	_, err := n.App.TokenSource.Token(n.Ctx, req)
	require.Error(t, err)
	require.Equal(t, domain.CodeTokenRefused, domain.CodeOf(err), "the new key is not registered: %v", err)
	assert.Equal(t, "invalid_client", domain.As(err).Details[0].Code)

	keys := arbor.FleetKeys(n.App.SecretPlane)
	made, err := keys.Active(n.Ctx)
	require.NoError(t, err, "the first node that needed a key made it")
	_, err = iss.Fake.Register(fleetPrincipal, &made.Private.PublicKey) // the operator registers it (§9.3)
	require.NoError(t, err)

	tok, err := n.App.TokenSource.Token(n.Ctx, req)
	require.NoError(t, err)
	assert.Equal(t, n.Clock.Now().Add(900*time.Second), tok.ExpiresAt)
	again, err := n.App.TokenSource.Token(n.Ctx, req)
	require.NoError(t, err)
	assert.Equal(t, tok, again, "cached")
	reqs := iss.Fake.TokenRequests()
	require.Len(t, reqs, 2)
	assert.Equal(t, made.Kid, reqs[1].Kid)
	assert.Equal(t, iss.URL+"/token", reqs[1].Claims["aud"])

	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
	spans := n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: telemetry.SpanTokensFetch})
	outcomes := map[string]int{}
	for _, s := range spans {
		assert.Equal(t, "127.0.0.1", s.Attr(telemetry.KeyServerAddress))
		outcomes[s.Attr(telemetry.KeyTokenAudience)+"/"+s.Attr(telemetry.KeyTokenOutcome)]++
		for k, v := range s.Attributes {
			assert.NotContains(t, v, arbortest.IssuerTenant, "no path on %s", k)
			assert.NotContains(t, v, tok.Value, "no token on %s", k)
			assert.False(t, strings.HasPrefix(v, "eyJ"), "no JWT on %s", k)
		}
	}
	assert.Equal(t, map[string]int{"/ok": 1, "edge:uplink/4xx": 1, "edge:uplink/ok": 1}, outcomes, "the discovery read, the refusal, the token")
	assert.Len(t, n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: telemetry.SpanAuthJWKS}), jwksBefore, "never the key set's spans")
}

// Two nodes of one fleet (one store): the second signs with the key the
// first made.
func TestASecondNodeOfTheFleetSignsWithTheFirstsKey(t *testing.T) {
	n, iss := tokenNode(t)
	req := domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk"}
	_, err := n.App.TokenSource.Token(n.Ctx, req)
	require.Equal(t, domain.CodeTokenRefused, domain.CodeOf(err))
	made, err := arbor.FleetKeys(n.App.SecretPlane).Active(n.Ctx)
	require.NoError(t, err)
	_, err = iss.Fake.Register(fleetPrincipal, &made.Private.PublicKey)
	require.NoError(t, err)

	// a second source over the same plane, as a second node's
	second := tokens.New(tokens.Config{Issuer: iss.URL, Subject: fleetPrincipal, Client: iss.Fake.Client(), Keys: arbor.FleetKeys(n.App.SecretPlane),
		Clock: n.Clock, IDs: memory.NewIDGen("second"), Random: domain.SeededRandom(3)})
	t.Cleanup(second.Close)
	_, err = second.Token(context.Background(), req)
	require.NoError(t, err)
	reqs := iss.Fake.TokenRequests()
	assert.Equal(t, made.Kid, reqs[len(reqs)-1].Kid)
	held, err := arbor.FleetKeys(n.App.SecretPlane).List(n.Ctx)
	require.NoError(t, err)
	assert.Len(t, held, 1, "one key for the fleet")
}

// The source's drift limit is the issuer file's assertion_skew (default 5
// seconds): an issuer 20 seconds ahead is past the default and within a
// file's 30s, and either way the refusal's line names the drift.
func TestTheNodesTokenSourceWarnsPastTheFilesAssertionSkew(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		warns int
	}{
		{"the default", issuerBody, 1},
		{"assertion_skew 30s", issuerBody + "assertion_skew: 30s\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, iss := tokenNodeWith(t, tc.body)
			iss.Fake.SetClock(func() time.Time { return n.Clock.Now().Add(20 * time.Second) })
			_, err := n.App.TokenSource.Token(n.Ctx, domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk"})
			require.Equal(t, domain.CodeTokenRefused, domain.CodeOf(err), "the new key is not registered: %v", err)
			require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
			logs := n.App.Telemetry.Store().Logs(telemetry.Query{})
			warned, refusal := 0, ""
			for _, l := range logs {
				if strings.Contains(l.Body, "clock differs") {
					warned++
				}
				if strings.Contains(l.Body, "refused the token request") {
					refusal = l.Attr("drift_seconds")
				}
			}
			assert.Equal(t, tc.warns, warned)
			assert.Equal(t, "20", refusal, "the refusal names the drift")
		})
	}
}

type lineKeeper struct {
	mu    *sync.Mutex
	lines *[]string
}

func (h lineKeeper) Enabled(context.Context, slog.Level) bool { return true }
func (h lineKeeper) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Level.String() + " " + r.Message)
	r.Attrs(func(a slog.Attr) bool { b.WriteString(" " + a.Key + "=" + a.Value.String()); return true })
	h.mu.Lock()
	*h.lines = append(*h.lines, b.String())
	h.mu.Unlock()
	return nil
}
func (h lineKeeper) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h lineKeeper) WithGroup(string) slog.Handler      { return h }

// A node that finds the fleet's key (or any name it reserves) as a secret
// record at the environment says so once at boot, in one line: the retired
// records' names, the command that removes each, and no value.
func TestBootWarnsOnceOfRetiredNodeSecretRecords(t *testing.T) {
	ctx := context.Background()
	plane, store := sealedPlane(t)
	var mu sync.Mutex
	var lines []string
	logger := slog.New(lineKeeper{mu: &mu, lines: &lines})

	arbor.WarnRetiredFleetKeys(ctx, plane, logger)
	assert.Empty(t, lines, "nothing retired, nothing said")

	const pem = "PKCS8-PRIVATE-KEY-VALUE"
	for _, name := range []string{"fleet-key.active", "fleet-key.kid-1", "coding-host-key"} {
		env, err := plane.Cipher.Encrypt(ctx, domain.EnvScope(), secrets.RecordID(domain.EnvScope(), secrets.KindSecret, name), []byte(pem))
		require.NoError(t, err)
		require.NoError(t, store.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: name, Envelope: env, Version: 1, CreatedAt: plane.Clock.Now()}, 0))
	}
	// the node's own kind is not retired
	_, err := plane.NodePutIf(ctx, "fleet-key.kid-2", pem, "service:tokens", 0)
	require.NoError(t, err)
	// an app's own secret is not
	_, err = plane.Put(ctx, domain.EnvScope(), "jira", "tok", "ops")
	require.NoError(t, err)

	arbor.WarnRetiredFleetKeys(ctx, plane, logger)
	require.Len(t, lines, 1, "one line for every record")
	line := lines[0]
	assert.True(t, strings.HasPrefix(line, "WARN "), line)
	for _, name := range []string{"fleet-key.active", "fleet-key.kid-1", "coding-host-key"} {
		assert.Contains(t, line, name)
		assert.Contains(t, line, "arbor admin secret rm env/"+name+" --yes")
	}
	assert.NotContains(t, line, "fleet-key.kid-2")
	assert.NotContains(t, line, "jira")
	assert.NotContains(t, line, pem, "never a value")
	assert.Contains(t, line, "register the new public key")
}

// The wiring, not the function: a node built over a secret store that holds
// a retired fleet-key.x secret record at the environment says so once, from
// the build, after the plane exists: one warn line naming the record and the
// command that removes it, and not the value.
func TestABuildWarnsOnceOfARetiredFleetKeyRecord(t *testing.T) {
	ctx := context.Background()
	store := secretsmem.New()
	const pem = "PKCS8-PRIVATE-KEY-VALUE"
	env, err := domain.IdentityCipher{}.Encrypt(ctx, domain.EnvScope(), secrets.RecordID(domain.EnvScope(), secrets.KindSecret, "fleet-key.x"), []byte(pem))
	require.NoError(t, err)
	require.NoError(t, store.Write(ctx, secrets.Record{Scope: domain.EnvScope(), Kind: secrets.KindSecret, Name: "fleet-key.x", Envelope: env, Version: 1, CreatedAt: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)}, 0))

	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithSecretStore(store)))
	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
	var lines []string
	for _, l := range n.App.Telemetry.Store().Logs(telemetry.Query{}) {
		if strings.Contains(l.Body, "a name the node keeps for itself") || l.Attr("warning") == "fleet_key_retired_form" {
			lines = append(lines, l.Body+" "+l.Attr("records"))
		}
	}
	require.Len(t, lines, 1, "exactly one warn line")
	assert.Contains(t, lines[0], "fleet-key.x")
	assert.Contains(t, lines[0], "arbor admin secret rm env/fleet-key.x --yes")
	assert.NotContains(t, lines[0], pem)
}

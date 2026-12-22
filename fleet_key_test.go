package arbor_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tokens"
)

// Enrolment (docs/2026-11-11-design-identity.md §9.3, §11 ID7): the node flag's
// checks, the fleet's key ensured at boot, the reflection's client_kid,
// the live warning fleet_key_unavailable, and a rotation with no token
// request refused across it.

// fleetStore is a secret store that counts the reads of the fleet's
// records and can hold or fail the write of the active record: the
// plane's store fault at the root.
type fleetStore struct {
	secrets.Store

	mu         sync.Mutex
	reads      int
	failActive int           // writes of fleet-key.active to fail
	gate       chan struct{} // closed once gateN writes of fleet-key.active have arrived
	gateN      int
}

func newFleetStore() *fleetStore { return &fleetStore{Store: secretsmem.New()} }

func fleetRecord(name string) bool { return strings.HasPrefix(name, "fleet-key.") }

func (s *fleetStore) Get(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (secrets.Record, error) {
	if fleetRecord(name) {
		s.mu.Lock()
		s.reads++
		s.mu.Unlock()
	}
	return s.Store.Get(ctx, scope, kind, name)
}

func (s *fleetStore) List(ctx context.Context, f secrets.Filter) ([]secrets.Record, error) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	return s.Store.List(ctx, f)
}

func (s *fleetStore) Write(ctx context.Context, r secrets.Record, prev int) error {
	if r.Name == "fleet-key.active" {
		s.mu.Lock()
		if s.failActive > 0 {
			s.failActive--
			s.mu.Unlock()
			return domain.Unavailable("secret store unavailable: Write (injected)", nil)
		}
		gate := s.gate
		if gate != nil {
			s.gateN--
			if s.gateN == 0 {
				close(gate)
				s.gate = nil
			}
		}
		s.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-time.After(20 * time.Second):
				return domain.Unavailable("the race's gate never opened", nil)
			}
		}
	}
	return s.Store.Write(ctx, r, prev)
}

func (s *fleetStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// race holds the next n writes of the active record until all n have
// arrived: two nodes that both read no active key before either writes.
func (s *fleetStore) race(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate, s.gateN = make(chan struct{}), n
}

func (s *fleetStore) failNextActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failActive++
}

// fleetRoot is the fleet's root key, as base64.
var fleetRoot = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))

// fleetNode is a node with a root key on the secret store given, trusting
// iss, told the principal it signs as.
func fleetNode(t testing.TB, iss *arbortest.Issuer, store secrets.Store, opts ...arbortest.Option) *arbortest.Node {
	t.Helper()
	base := []arbortest.Option{arbortest.WithIssuer(iss),
		arbortest.WithConfig(func(c *arbor.Config) { c.IdentityClient, c.MasterKeyRef = fleetPrincipal, "secret:ROOT" }),
		arbortest.WithArborOptions(arbor.WithSecretResolver(staticSecrets{"ROOT": fleetRoot}))}
	if store != nil {
		base = append(base, arbortest.WithArborOptions(arbor.WithSecretStore(store)))
	}
	n := arbortest.New(t, append(base, opts...)...)
	iss.Fake.SetClock(n.Clock.Now)
	iss.Fake.Serve(fleetPrincipal, "helpdesk")
	return n
}

// clientKid is the reflection's client_kid ("" when the node has no
// issuer on its reflection).
func clientKid(n *arbortest.Node) string {
	if st := n.App.Node.Reflection().Issuer; st != nil {
		return st.ClientKid
	}
	return ""
}

// awaitClientKid waits for the boot's ensure to land on the reflection.
func awaitClientKid(t *testing.T, n *arbortest.Node) string {
	t.Helper()
	require.Eventually(t, func() bool { return clientKid(n) != "" }, 20*time.Second, time.Millisecond, "the boot ensures the fleet's key")
	return clientKid(n)
}

// The node flag's checks at boot: a principal needs an issuer, and a
// subject holds no space or control character; each refusal is
// req.invalid on the field identity_client.
func TestTheIdentityClientIsCheckedAtBoot(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	for name, tc := range map[string]struct{ issuer, client string }{
		"no issuer":           {"", fleetPrincipal},
		"a space":             {iss.File, "service:3c2b1a0f 9e8d"},
		"a leading space":     {iss.File, " " + fleetPrincipal},
		"a control character": {iss.File, fleetPrincipal + "\x01"},
		"a newline":           {iss.File, fleetPrincipal + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := arbor.Config{InMemory: true, NodeID: "n", Behavior: "echo", Secret: "s", IdentityIssuer: tc.issuer, IdentityClient: tc.client, HTTPAllow: []string{iss.Host}}
			a, err := arbor.New(context.Background(), cfg)
			if a != nil {
				_ = a.Stores.Close(context.Background())
			}
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "req.invalid: %v", err)
			require.NotEmpty(t, domain.As(err).Details)
			assert.Equal(t, "identity_client", domain.As(err).Details[0].Field)
		})
	}
}

// The reflection's client_kid: absent with no token source; present once
// the boot has ensured the key, before any token is asked for; read with
// no store read per reflection; and a rotation on the store shows once
// the node signs again.
func TestTheReflectionShowsTheActiveKidTheNodeLastRead(t *testing.T) {
	plainIss := arbortest.ServeIssuer(t, issuerBody)
	plain := arbortest.New(t, arbortest.WithIssuer(plainIss))
	require.NotNil(t, plain.App.Node.Reflection().Issuer)
	assert.Empty(t, clientKid(plain), "no token source")

	iss := arbortest.ServeIssuer(t, issuerBody)
	store := newFleetStore()
	n := fleetNode(t, iss, store)
	kid := awaitClientKid(t, n)
	keys := arbor.FleetKeys(n.App.SecretPlane)
	active, err := keys.Active(n.Ctx)
	require.NoError(t, err)
	assert.Equal(t, active.Kid, kid, "the key the boot made")
	assert.Empty(t, iss.Fake.TokenRequests(), "before any token is asked for")
	assert.Empty(t, n.App.Node.Reflection().Warnings)

	before := store.readCount()
	for range 5 {
		assert.Equal(t, kid, clientKid(n))
	}
	assert.Equal(t, before, store.readCount(), "a reflection reads no store")

	// a rotation on the store, as a command on another machine makes it
	_, err = iss.Fake.Register(fleetPrincipal, &active.Private.PublicKey)
	require.NoError(t, err)
	next, err := tokens.AddKey(n.Ctx, keys)
	require.NoError(t, err)
	_, err = iss.Fake.Register(fleetPrincipal, &next.Private.PublicKey)
	require.NoError(t, err)
	_, err = tokens.ActivateKey(n.Ctx, keys, next.Kid)
	require.NoError(t, err)
	assert.Equal(t, kid, clientKid(n), "unchanged until the node signs again")
	_, err = n.App.TokenSource.Token(n.Ctx, domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk"})
	require.NoError(t, err)
	assert.Equal(t, next.Kid, clientKid(n))
}

// Two nodes starting at once on one empty store end with one key, the
// loser reading the winner's: both boots' ensures reach the active
// record's write before either lands.
func TestTwoNodesStartingAtOnceEndWithOneKey(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	store := newFleetStore()
	store.race(2)
	coord := memory.NewCoordinationStore()
	shared := func(id string) []arbortest.Option {
		return []arbortest.Option{arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)),
			arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = id })}
	}
	a := fleetNode(t, iss, store, shared("node-a")...)
	b := fleetNode(t, iss, store, shared("node-b")...)
	ka, kb := awaitClientKid(t, a), awaitClientKid(t, b)
	assert.Equal(t, ka, kb, "one key for the fleet")
	held, err := arbor.FleetKeys(a.App.SecretPlane).List(a.Ctx)
	require.NoError(t, err)
	require.Len(t, held, 1, "the loser deleted its own")
	assert.Equal(t, ka, held[0].Kid)
	assert.True(t, held[0].Active)
}

// A second node of the fleet signs with the key the first node's boot
// made.
func TestASecondNodeSignsWithTheKeyTheFirstsBootMade(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	store := newFleetStore()
	first := fleetNode(t, iss, store)
	kid := awaitClientKid(t, first)
	made, err := arbor.FleetKeys(first.App.SecretPlane).Active(first.Ctx)
	require.NoError(t, err)
	_, err = iss.Fake.Register(fleetPrincipal, &made.Private.PublicKey)
	require.NoError(t, err)

	second := fleetNode(t, iss, store)
	assert.Equal(t, kid, awaitClientKid(t, second))
	_, err = second.App.TokenSource.Token(second.Ctx, domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk"})
	require.NoError(t, err)
	reqs := iss.Fake.TokenRequests()
	require.Len(t, reqs, 1)
	assert.Equal(t, kid, reqs[0].Kid)
	held, err := arbor.FleetKeys(second.App.SecretPlane).List(second.Ctx)
	require.NoError(t, err)
	assert.Len(t, held, 1)
}

// A boot whose activation fails after its put: the warning names the
// store, the key it put is pending and never signs, the next assertion
// makes another active, and the pending one lists beside it and is
// removed; the warning is gone once the node has the key.
func TestABootWhoseActivationFailsLeavesAPendingKeyAndAWarning(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	store := newFleetStore()
	store.failNextActive()
	n := fleetNode(t, iss, store)
	require.Eventually(t, func() bool { return len(n.App.Node.Reflection().Warnings) > 0 }, 20*time.Second, time.Millisecond)
	ws := n.App.Node.Reflection().Warnings
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningFleetKey, ws[0].Code)
	assert.Contains(t, ws[0].Reason, "store unavailable")
	assert.Equal(t, domain.WarningFleetKey, healthWarnings(t, n)[0].Code, "on /healthz too")
	assert.Empty(t, clientKid(n))

	keys := arbor.FleetKeys(n.App.SecretPlane)
	held, err := keys.List(n.Ctx)
	require.NoError(t, err)
	require.Len(t, held, 1)
	orphan := held[0]
	assert.Equal(t, tokens.StatePending, orphan.State())

	_, err = n.App.TokenSource.Token(n.Ctx, domain.TokenRequest{Audience: "edge:uplink", App: "helpdesk"})
	require.Equal(t, domain.CodeTokenRefused, domain.CodeOf(err), "the new key is not registered: %v", err)
	active, err := keys.Active(n.Ctx)
	require.NoError(t, err)
	assert.NotEqual(t, orphan.Kid, active.Kid)
	assert.Equal(t, active.Kid, clientKid(n))
	assert.Empty(t, n.App.Node.Reflection().Warnings, "gone once the key is there")
	for _, q := range iss.Fake.TokenRequests() {
		assert.NotEqual(t, orphan.Kid, q.Kid, "the pending key never signs")
	}
	held, err = keys.List(n.Ctx)
	require.NoError(t, err)
	states := map[string]string{}
	for _, k := range held {
		states[k.Kid] = k.State()
	}
	assert.Equal(t, map[string]string{orphan.Kid: tokens.StatePending, active.Kid: tokens.StateActive}, states)
	require.NoError(t, tokens.RemoveKey(n.Ctx, keys, orphan.Kid))
	held, err = keys.List(n.Ctx)
	require.NoError(t, err)
	assert.Len(t, held, 1)
}

// logLines is a node's text log (Config.LogWriter), its lines about the
// fleet's key handed on one by one: the signal that the service finished
// an attempt, written after it.
type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "the fleet's key") {
		l <- string(p)
	}
	return len(p), nil
}

// await returns the next line containing want, failing the test on the
// hang guard.
func (l logLines) await(t *testing.T, want string) string {
	t.Helper()
	guard := time.After(20 * time.Second)
	for {
		select {
		case line := <-l:
			if strings.Contains(line, want) {
				return line
			}
		case <-guard:
			t.Fatalf("no log line %q", want)
			return ""
		}
	}
}

// The boot's ensure failed by the store is tried again by the node's
// service after fleetKeyRetry, on the node's timers: not before the timer
// fires, and at it the key is ensured and fleet_key_unavailable is gone,
// with no token asked for.
func TestTheFleetKeysBootServiceTriesAgainAfterTheRetryInterval(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	store := newFleetStore()
	store.failNextActive()
	logs := make(logLines, 16)
	n := fleetNode(t, iss, store, arbortest.WithFakeTimers(),
		arbortest.WithConfig(func(c *arbor.Config) { c.LogWriter = logs }))

	// the first attempt fails and the service waits on the node's timers
	logs.await(t, "the fleet's key could not be ensured")
	require.True(t, n.Timers.Await(1, 20*time.Second), "the retry is armed on the node's timers")
	ws := n.App.Node.Reflection().Warnings
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningFleetKey, ws[0].Code)
	assert.Contains(t, ws[0].Reason, "store unavailable")
	assert.Empty(t, clientKid(n))

	// not before the interval
	reads := store.readCount()
	n.Clock.Advance(29 * time.Second)
	assert.Zero(t, n.Timers.Fire(), "the retry waits the whole interval")
	assert.Equal(t, reads, store.readCount(), "no attempt before the timer fires")
	require.Len(t, n.App.Node.Reflection().Warnings, 1, "still unavailable")

	// at the interval: the key ensured, the warning gone, no token asked for
	n.Clock.Advance(time.Second)
	require.Equal(t, 1, n.Timers.Fire())
	logs.await(t, "the fleet's key is there")
	active, err := arbor.FleetKeys(n.App.SecretPlane).Active(n.Ctx)
	require.NoError(t, err)
	assert.Equal(t, active.Kid, clientKid(n), "the key the retry ensured")
	assert.Empty(t, n.App.Node.Reflection().Warnings, "gone at the retry")
	assert.Empty(t, healthWarnings(t, n), "gone from /healthz too")
	assert.Empty(t, iss.Fake.TokenRequests(), "no token was asked for")
	assert.Zero(t, n.Timers.Pending(), "nothing more to wait for")
}

// A node with a token source on a store in clear: the live warning names
// the class, from boot; nothing is kept.
func TestATokenSourceOnAStoreInClearIsAWarning(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	n := arbortest.New(t, arbortest.WithIssuer(iss), arbortest.WithConfig(func(c *arbor.Config) { c.IdentityClient = fleetPrincipal }))
	require.Equal(t, domain.IdentityCipher{}, n.App.Cipher)
	ws := n.App.Node.Reflection().Warnings
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningFleetKey, ws[0].Code)
	assert.Contains(t, ws[0].Reason, "secrets stored in clear")
	assert.Equal(t, ws, healthWarnings(t, n))
	assert.Empty(t, clientKid(n))
}

// fleetCLI runs `arbor admin fleet-key …` against the SQLite file at db
// with the fleet's root key, as an operator on the machine does: its
// stdout, and the run's error.
func fleetCLI(t *testing.T, ctx context.Context, db string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("ARBOR_TEST_FLEET_ROOT", fleetRoot)
	root := cli.NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(append(append([]string{"admin", "fleet-key"}, args...), "--store", "sqlite:"+db, "--master-key-ref", "secret:ARBOR_TEST_FLEET_ROOT"))
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

// A rotation end to end (§9.3) with the commands run on the machine
// against a node's SQLite store, the node asking for tokens throughout:
// add, register the new public half, set <kid> --active, the next
// assertion signed by the new key, the old tokens waited out, rm the old
// here and at the issuer; no token request was refused at any point.
func TestARotationRefusesNoTokenRequest(t *testing.T) {
	db := filepath.Join(t.TempDir(), "arbor.db")
	st := arbortest.OpenSQLite(t, db)
	iss := arbortest.ServeIssuer(t, issuerBody)
	n := fleetNode(t, iss, nil, arbortest.WithArborOptions(arbor.WithStores(st, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	oldKid := awaitClientKid(t, n)
	keys := arbor.FleetKeys(n.App.SecretPlane)
	old, err := keys.Active(n.Ctx)
	require.NoError(t, err)
	_, err = iss.Fake.Register(fleetPrincipal, &old.Private.PublicKey)
	require.NoError(t, err)

	reqs := []domain.TokenRequest{
		{Audience: "edge:uplink", App: "helpdesk", Scope: "edge.uplink:connect"},
		{Audience: "edge:blobs", App: "helpdesk", Scope: "edge.blobs:use"},
	}
	ask := func(step string) {
		t.Helper()
		for _, r := range reqs {
			_, err := n.App.TokenSource.Token(n.Ctx, r)
			require.NoError(t, err, "%s: %s", step, r.Audience)
		}
	}
	ask("before")

	out, err := fleetCLI(t, n.Ctx, db, "list", "--json")
	require.NoError(t, err, out)
	var listed struct {
		Keys []struct{ Kid, State string } `json:"keys"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &listed), out)
	require.Len(t, listed.Keys, 1)
	assert.Equal(t, oldKid, listed.Keys[0].Kid, "the key the boot made, seen on the machine")
	assert.Equal(t, tokens.StateActive, listed.Keys[0].State)

	out, err = fleetCLI(t, n.Ctx, db, "add", "--json")
	require.NoError(t, err, out)
	var added struct {
		Kid   string                             `json:"kid"`
		State string                             `json:"state"`
		JWK   struct{ Kty, Crv, X, Y, D string } `json:"jwk"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &added), out)
	assert.Equal(t, tokens.StatePending, added.State)
	ask("added, pending")
	// the public JWK the operator registers, read with the standard library
	require.Equal(t, []string{"EC", "P-256", ""}, []string{added.JWK.Kty, added.JWK.Crv, added.JWK.D}, "a public P-256 key")
	coord := func(s string) *big.Int {
		b, err := base64.RawURLEncoding.DecodeString(s)
		require.NoError(t, err)
		return new(big.Int).SetBytes(b)
	}
	kid, err := iss.Fake.Register(fleetPrincipal, &ecdsa.PublicKey{Curve: elliptic.P256(), X: coord(added.JWK.X), Y: coord(added.JWK.Y)})
	require.NoError(t, err)
	require.Equal(t, added.Kid, kid, "the issuer's thumbprint is the kid")
	ask("registered")

	out, err = fleetCLI(t, n.Ctx, db, "set", added.Kid, "--active")
	require.NoError(t, err, out)
	ask("active (cached tokens)")
	assert.Equal(t, oldKid, clientKid(n), "the node signed nothing since")

	n.Clock.Advance(14 * time.Minute) // under MinValid left: the next caller waits for a new token
	ask("refreshed")
	all := iss.Fake.TokenRequests()
	assert.Equal(t, added.Kid, all[len(all)-1].Kid, "the next assertion is signed by the new key")
	assert.Equal(t, added.Kid, clientKid(n))

	n.Clock.Advance(15 * time.Minute) // every token fetched with the old key has expired
	ask("waited out")
	out, err = fleetCLI(t, n.Ctx, db, "rm", oldKid, "--yes")
	require.NoError(t, err, out)
	iss.Fake.Unregister(fleetPrincipal, oldKid)
	ask("old removed")

	all = iss.Fake.TokenRequests()
	require.NotEmpty(t, all)
	for i, q := range all {
		assert.Equal(t, 200, q.Status, "request %d (%s) answered %d %s", i, q.Kid, q.Status, q.Error)
	}
	held, err := keys.List(n.Ctx)
	require.NoError(t, err)
	require.Len(t, held, 1)
	assert.Equal(t, added.Kid, held[0].Kid)
}

package arbor_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// What the node makes of the Workspace module it links, the token of each of
// its hosts, and the records of its own that no workspace may name.

// The version a host's daemon must be is the version go.mod pins, and the
// stand-in daemon of the tests says the same: a bump of the Workspace module
// moves the three together or fails here.
func TestTheStandInIsTheWorkspaceVersionTheNodeLinks(t *testing.T) {
	raw, err := os.ReadFile("go.mod")
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^\s*github\.com/loaapp/workspace\s+(v\S+)`).FindSubmatch(raw)
	require.NotNil(t, m, "go.mod requires the Workspace module")
	assert.Equal(t, string(m[1]), arbor.WorkspaceEngineVersion(), "the node reads its build's own information")
	assert.Equal(t, string(m[1]), daemontest.DefaultEngineVersion(), "the stand-in daemon answers as the version the node links")
}

func TestAHostsTokenIsDerivedNeverStoredAndTheSameOnEveryNode(t *testing.T) {
	ctx := context.Background()
	plane, store := sealedPlane(t)
	tok := arbor.CodingHostToken(plane)

	a, hashA, err := tok(ctx, "p.w1", 1)
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(a))
	assert.Equal(t, hex.EncodeToString(sum[:]), hashA, "the hash is the token's SHA-256, in hex")
	assert.True(t, strings.HasPrefix(a, "wst_"))

	// another node of the environment (its own memory of the key) derives the same
	other := arbor.CodingHostToken(plane)
	b, _, err := other(ctx, "p.w1", 1)
	require.NoError(t, err)
	assert.Equal(t, a, b)
	// and the same node again
	c, _, err := tok(ctx, "p.w1", 1)
	require.NoError(t, err)
	assert.Equal(t, a, c)

	// a token is per workspace and per generation
	d, _, _ := tok(ctx, "p.w2", 1)
	e, _, _ := tok(ctx, "p.w1", 2)
	assert.NotEqual(t, a, d)
	assert.NotEqual(t, a, e)
	assert.NotEqual(t, d, e)

	// one record of the plane holds the key, sealed; no token is stored anywhere
	recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindNode})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "coding-host-key", recs[0].Name)
	assert.False(t, domain.IsIdentityEnvelope(recs[0].Envelope), "sealed by the node's cipher")
	assert.False(t, bytes.Contains(recs[0].Envelope.Data, []byte(a)))
	for _, name := range []string{a, d, e} {
		assert.NotContains(t, name, "coding-host-key")
	}
}

// A runtime's bootstrap secret is derived from the same key by its ARN and its epoch, kept nowhere, and
// differs from every host's token; its hash is what the runtime's environment holds.
func TestARuntimesBootstrapSecretIsDerivedFromItsARNAndEpochAndStoredNowhere(t *testing.T) {
	ctx := context.Background()
	plane, store := sealedPlane(t)
	boot := arbor.CodingBootstrap(plane)
	const arnA = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"
	const arnB = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/large-GhIjKl"

	a, hashA, err := boot(ctx, arnA, 1)
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(a))
	assert.Equal(t, hex.EncodeToString(sum[:]), hashA)
	again, _, _ := arbor.CodingBootstrap(plane)(ctx, arnA, 1)
	assert.Equal(t, a, again, "another node derives the same")
	b, _, _ := boot(ctx, arnB, 1)
	e2, _, _ := boot(ctx, arnA, 2)
	assert.NotEqual(t, a, b, "per runtime")
	assert.NotEqual(t, a, e2, "per epoch: a new epoch is a new secret")
	host, _, _ := arbor.CodingHostToken(plane)(ctx, arnA, 1)
	assert.NotEqual(t, a, host, "never a host's token")

	recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindNode})
	require.NoError(t, err)
	require.Len(t, recs, 1, "only the host key is a record")
}

// Two nodes that find no key make one between them: one write wins and both
// derive from it.
func TestTwoNodesThatFindNoHostKeyMakeOneBetweenThem(t *testing.T) {
	ctx := context.Background()
	plane, store := sealedPlane(t)
	const nodes = 8
	tokens := make([]string, nodes)
	var wg sync.WaitGroup
	for i := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := arbor.CodingHostToken(plane)(ctx, "p.w1", 1)
			assert.NoError(t, err)
			tokens[i] = tok
		}()
	}
	wg.Wait()
	for _, tok := range tokens {
		assert.Equal(t, tokens[0], tok)
	}
	recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindNode})
	require.NoError(t, err)
	assert.Len(t, recs, 1)
}

// A node that stores secrets in clear makes no token and writes nothing.
func TestAHostsTokenIsRefusedOnANodeThatStoresInClear(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]domain.Cipher{"nil": nil, "identity": domain.IdentityCipher{}, "a cipher in clear": fixedCipher{}} {
		t.Run(name, func(t *testing.T) {
			store := secretsmem.New()
			p := &secrets.Plane{Store: store, Cipher: c, Clock: memory.NewClock(time.Unix(0, 0))}
			tok, hash, err := arbor.CodingHostToken(p)(ctx, "p.w1", 1)
			require.Error(t, err)
			assert.Empty(t, tok+hash)
			assert.Equal(t, domain.CodeTokenSource, domain.CodeOf(err))
			assert.Contains(t, domain.As(err).Reason, "--master-key-ref")
			assert.False(t, domain.As(err).Retryable)
			recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindNode})
			require.NoError(t, err)
			assert.Empty(t, recs, "nothing written")
		})
	}
}

// A node is given a Docker backend by flags and by nothing else: with none
// no provisioner is built and every workspace is local; the flags are checked
// together at the boot, and the client of a daemon that is not running makes
// no boot fail.
func TestTheFlagsGiveANodeItsHostBackends(t *testing.T) {
	ctx := context.Background()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	resolver := arbor.WithSecretResolver(staticSecrets{"ARBOR_ROOT": root, "env/root": root})
	profile := filepath.Join(t.TempDir(), "bwrap-seccomp.json")
	require.NoError(t, os.WriteFile(profile, []byte(`{"defaultAction":"SCMP_ACT_ERRNO"}`), 0o600))
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/docker.sock") // no daemon is contacted at the boot
	boot := func(name string, edit func(*arbor.Config)) (*arbor.App, error) {
		cfg := arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: name}
		edit(&cfg)
		return arbor.New(ctx, cfg, resolver)
	}

	t.Run("no flag: no backend", func(t *testing.T) {
		a, err := boot("none", func(c *arbor.Config) {})
		require.NoError(t, err)
		assert.Empty(t, a.Coding.Backends())
	})
	t.Run("an image and its profile: the Docker backend", func(t *testing.T) {
		var logs syncBuffer
		a, err := boot("docker", func(c *arbor.Config) {
			c.CodingDockerImage, c.CodingDockerSeccomp, c.CodingDockerScope = "workspace-docker", profile, "node-a"
			c.LogWriter = &logs
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"docker"}, a.Coding.Backends())
		assert.Contains(t, logs.String(), "no Docker daemon answers", "a node whose Docker does not answer says so at its boot")
	})
	t.Run("an image with no profile", func(t *testing.T) {
		_, err := boot("noprofile", func(c *arbor.Config) { c.CodingDockerImage = "workspace-docker" })
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		assert.Contains(t, err.Error(), "--coding-docker-seccomp")
	})
	t.Run("a profile with no image", func(t *testing.T) {
		_, err := boot("noimage", func(c *arbor.Config) { c.CodingDockerSeccomp = profile })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--coding-docker-image")
	})
	t.Run("a profile that cannot be read", func(t *testing.T) {
		_, err := boot("unreadable", func(c *arbor.Config) {
			c.CodingDockerImage, c.CodingDockerSeccomp = "workspace-docker", filepath.Join(t.TempDir(), "absent.json")
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--coding-docker-seccomp")
	})
	t.Run("a profile that is not JSON", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.json")
		require.NoError(t, os.WriteFile(bad, []byte("not json"), 0o600))
		_, err := boot("badprofile", func(c *arbor.Config) { c.CodingDockerImage, c.CodingDockerSeccomp = "workspace-docker", bad })
		require.Error(t, err)
	})
	t.Run("another machine's Docker", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "tcp://10.1.2.3:2375")
		_, err := boot("remote", func(c *arbor.Config) { c.CodingDockerImage, c.CodingDockerSeccomp = "workspace-docker", profile })
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "conflict.docker_remote_daemon"), "%v", err)
	})
	t.Run("a node that stores secrets in clear places no workspace on a host", func(t *testing.T) {
		_, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "clear",
			CodingDockerImage: "workspace-docker", CodingDockerSeccomp: profile})
		require.Error(t, err)
		assert.Equal(t, domain.CodeTokenSource, domain.CodeOf(err))
		assert.Contains(t, err.Error(), "--master-key-ref")
	})
}

// The key is read at each derivation: a rotation or an erase of it, by an operator or by another node,
// is seen at once, never an old key kept in a process.
func TestARotatedOrErasedHostKeyIsSeenAtOnce(t *testing.T) {
	ctx := context.Background()
	plane, _ := sealedPlane(t)
	tok := arbor.CodingHostToken(plane)
	a, _, err := tok(ctx, "p.w1", 1)
	require.NoError(t, err)

	_, v, err := plane.NodeValue(ctx, "coding-host-key")
	require.NoError(t, err)
	_, err = plane.NodePutIf(ctx, "coding-host-key", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)), "ops", v)
	require.NoError(t, err)
	b, _, err := tok(ctx, "p.w1", 1)
	require.NoError(t, err)
	assert.NotEqual(t, a, b, "a rotated key makes other tokens, with the same function")

	_, err = plane.NodeDelete(ctx, "coding-host-key")
	require.NoError(t, err)
	c, _, err := tok(ctx, "p.w1", 1)
	require.NoError(t, err)
	assert.NotEqual(t, b, c, "an erased key is made anew: every old token is another")
	d, _, _ := tok(ctx, "p.w1", 1)
	assert.Equal(t, c, d, "and then stays")
}

// countingStore is a secret store that says how often it was read.
type countingStore struct {
	secrets.Store
	mu   sync.Mutex
	gets int
}

func (c *countingStore) Get(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (secrets.Record, error) {
	c.mu.Lock()
	c.gets++
	c.mu.Unlock()
	return c.Store.Get(ctx, scope, kind, name)
}

func (c *countingStore) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.gets }

// countingFallback is the node's process environment as the chain's last link.
type countingFallback struct {
	mu    sync.Mutex
	asked []string
	boot  []string
}

func (f *countingFallback) reset() { f.mu.Lock(); f.asked, f.boot = nil, nil; f.mu.Unlock() }

func (f *countingFallback) askedRefs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append(append([]string(nil), f.asked...), f.boot...)
}

func (f *countingFallback) Resolve(_ context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, ref)
	return "from-process", nil
}

// The hosts' token key is the node's own kind of record: no reference of any consumer reads it, in any
// spelling, and neither the plane nor the process environment is asked in its place.
func TestTheHostKeyResolvesThroughNoReferenceOfAnyConsumer(t *testing.T) {
	ctx := context.Background()
	inner, _ := sealedPlane(t)
	store := &countingStore{Store: inner.Store}
	plane := &secrets.Plane{Store: store, Cipher: inner.Cipher, Clock: inner.Clock}
	fb := &countingFallback{}
	chain := secrets.NewChain(plane, fb, inner.Clock, time.Minute, nil)
	_, _, err := arbor.CodingHostToken(plane)(ctx, "p.w1", 1) // the key is made, through the node's path
	require.NoError(t, err)
	before := store.count()

	for _, in := range []domain.SecretContext{{}, {App: "fixer"}, {App: "fixer", Partition: "acme", Subject: "u_1"}} {
		for _, name := range []string{"coding-host-key", "Coding-Host-Key", "coding-host-key.v2"} {
			for _, spelling := range []string{name, "env/" + name, "app/" + name, "partition/" + name, "participant/" + name} {
				ref := "secret:" + spelling
				// every consumer: ResolveRef (an endpoint's credential, a provider's key and base url, an outbound
				// target, a recipe's client, coding.env, coding.repo.<a>.auth) and ResolveTemplate (a header's value)
				v, err := secrets.ResolveRef(ctx, chain, in, ref)
				require.Error(t, err, "%s resolved to %q", ref, v)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", ref, err)
				assert.Empty(t, v)
				v, err = secrets.ResolveTemplate(ctx, chain, in, "Bearer "+ref)
				if err == nil {
					assert.NotContains(t, v, "from-process", ref)
				}
				_, err = chain.ResolveIn(ctx, in, spelling)
				require.Error(t, err, spelling)
			}
		}
	}
	assert.Equal(t, before, store.count(), "the plane was not read for a name the node owns")
	assert.Empty(t, fb.asked, "nor the node's process environment")

	// a settings document that names it is refused at the write, at every place a reference is written
	err = domain.CheckNoNodeSecretRef("coding.env.X", "secret:coding-host-key")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	var doc domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"coding":{"env":{"X":"secret:coding-host-key"},"repo":{"a":{"url":"https://h/a.git","auth":"secret:env/Coding-Host-Key"}}},`+
		`"http":{"crm":{"url":"https://crm.example","headers":{"X-K":"secret:coding-host-key.v2"}}},`+
		`"model":{"m":{"provider":"openai","model":"x","api_key":"secret:coding-host-key"}}}`), &doc))
	var fields []string
	for _, d := range domain.As(domain.ValidateSettingsDocShape(doc)).Details {
		if d.Code == "node_owned" {
			fields = append(fields, d.Field)
		}
	}
	assert.ElementsMatch(t, []string{"coding.env.X", "coding.repo.a.auth", "http.crm.headers.X-K", "model.m.api_key"}, fields)

	// it is not a secret anyone can write either, at any scope
	_, err = plane.Put(ctx, domain.EnvScope(), "coding-host-key", "x", "ops")
	require.Error(t, err)
	assert.False(t, domain.IsRetryable(err))
}

// Two nodes that find no key make one between them through the node's path, and one wins.
func TestTwoNodesMakeOneHostKeyThroughTheNodePath(t *testing.T) {
	ctx := context.Background()
	plane, store := sealedPlane(t)
	var wg sync.WaitGroup
	got := make([]string, 6)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := arbor.CodingHostToken(plane)(ctx, "p.w1", 1)
			assert.NoError(t, err)
			got[i] = tok
		}()
	}
	wg.Wait()
	for _, g := range got {
		assert.Equal(t, got[0], g)
	}
	recs, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindNode})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, 1, recs[0].Version, "one write won")
	old, err := store.List(ctx, secrets.Filter{Scope: domain.EnvScope(), Under: true, Kind: secrets.KindSecret})
	require.NoError(t, err)
	assert.Empty(t, old, "nothing of the hosts' key is an ordinary secret")
}

// A workspace's references never name the environment's root key: the node's chain refuses it in every
// spelling (req.invalid, detail root_key) before the plane, the environment or the node's fallback
// resolver is asked, for coding.env and for a repository's auth alike (both resolve through
// secrets.ResolveRef with the node's chain, as the coding module's hook does).
func TestAWorkspacesReferencesNeverReachTheRootKeyThroughTheChain(t *testing.T) {
	ctx := context.Background()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	fb := &countingFallback{}
	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk", MasterKeyRef: "secret:ARBOR_ROOT_KEY"},
		arbor.WithSecretResolver(&rootKeyFallback{countingFallback: fb, root: root}))
	require.NoError(t, err)
	fb.reset() // the boot reads the root key itself

	for _, where := range []string{"coding.env.APP_TOKEN", "coding.repo.app.auth"} {
		for _, ref := range []string{"secret:ARBOR_ROOT_KEY", "secret:env/ARBOR_ROOT_KEY", "${ARBOR_ROOT_KEY}", "secret:arbor_root_key", "x-${ARBOR_ROOT_KEY}"} {
			for _, in := range []domain.SecretContext{{}, {App: "fixer", Partition: "acme"}} {
				v, err := secrets.ResolveRef(ctx, a.Secrets, in, ref)
				require.Error(t, err, "%s: %s resolved to %q", where, ref, v)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", ref, err)
				var rooted bool
				for _, d := range domain.As(err).Details {
					rooted = rooted || d.Code == "root_key" || d.Code == "env_ref"
				}
				assert.True(t, rooted, "%s: the refusal names the root key or its variable: %+v", ref, domain.As(err).Details)
				assert.Empty(t, v)
				// the bare body, which is what a "secret:" reference hands the chain
				_, err = a.Secrets.ResolveIn(ctx, in, "ARBOR_ROOT_KEY")
				require.Error(t, err, where)
				assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			}
		}
	}
	assert.Empty(t, fb.askedRefs(), "the node's resolver was not asked for the root key")
}

// rootKeyFallback is the node's resolver: it holds the root key under its reference and counts what it is asked.
type rootKeyFallback struct {
	*countingFallback
	root string
}

func (r *rootKeyFallback) Resolve(ctx context.Context, ref string) (string, error) {
	if ref == "ARBOR_ROOT_KEY" || ref == "env/root" {
		r.countingFallback.mu.Lock()
		r.countingFallback.boot = append(r.countingFallback.boot, ref)
		r.countingFallback.mu.Unlock()
		return r.root, nil
	}
	return r.countingFallback.Resolve(ctx, ref)
}

// GET /v1/admin/hosts/bootstrap on a node booted with the AgentCore backend (its provisioner makes no AWS call
// until a host is made): an operator reads the hash, which is the hash of the secret the node derives for that
// runtime at that epoch; an app participant is refused; a node without the backend says so; and the answer holds
// the hash and no secret.
func TestTheBootstrapHashRouteAnswersAnOperatorWithTheNodesOwnDerivation(t *testing.T) {
	const small = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"
	rootKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithEnvLookup(func(name string) (string, bool) { return rootKey, name == "ROOTKEY_TEST" })), arbortest.WithConfig(func(c *arbor.Config) {
		c.MasterKeyRef = "${ROOTKEY_TEST}"
		c.CodingHome = t.TempDir()
		c.CodingAgentCoreRegion = "us-east-1"
		c.CodingAgentCoreIdleTimeout = 90 * time.Minute
		c.CodingAgentCoreRuntimes = []string{"name=small,arn=" + small + ",cpus=2,memory_mib=8192,epoch=3"}
	}))
	ops := n.Identity("ops", domain.AudienceEmployee)
	player := n.Identity("ana", "player")

	code, raw := arbortest.HTTP(t, n, "GET", "/v1/admin/hosts/bootstrap?runtime=small", ops.Token, nil)
	require.Equal(t, 200, code, string(raw))
	var got struct {
		Runtime, ARN, SHA256 string
		Epoch                int
	}
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	got.Runtime, got.ARN, got.SHA256 = m["runtime"].(string), m["arn"].(string), m["sha256"].(string)
	got.Epoch = int(m["epoch"].(float64))
	secret, want, err := arbor.CodingBootstrap(n.App.SecretPlane)(context.Background(), small, 3)
	require.NoError(t, err)
	assert.Equal(t, want, got.SHA256, "the hash of what the node derives for the runtime at its epoch")
	assert.Equal(t, 3, got.Epoch)
	assert.Equal(t, small, got.ARN)
	assert.Len(t, m, 4, "the runtime, its ARN, its epoch and the hash")
	assert.NotContains(t, string(raw), secret, "never the secret")

	code, raw = arbortest.HTTP(t, n, "GET", "/v1/admin/hosts/bootstrap?runtime=small", player.Token, nil)
	assert.Equal(t, 403, code, string(raw))
	assert.Contains(t, string(raw), "auth.forbidden")
	code, raw = arbortest.HTTP(t, n, "GET", "/v1/admin/hosts/bootstrap?runtime=small", "", nil)
	assert.Equal(t, 401, code, string(raw))

	code, raw = arbortest.HTTP(t, n, "GET", "/v1/admin/hosts/bootstrap?runtime=nope", ops.Token, nil)
	assert.Equal(t, 404, code, string(raw))
	assert.Contains(t, string(raw), "small", "it names the runtimes the node has")
	code, raw = arbortest.HTTP(t, n, "GET", "/v1/admin/hosts/bootstrap", ops.Token, nil)
	assert.Equal(t, 400, code, string(raw))

	// a node without the backend answers readably
	bare := arbortest.New(t)
	code, raw = arbortest.HTTP(t, bare, "GET", "/v1/admin/hosts/bootstrap?runtime=small", bare.Identity("ops", domain.AudienceEmployee).Token, nil)
	assert.Equal(t, 503, code, string(raw))
	assert.Contains(t, string(raw), "unavailable.host_bootstrap")
}

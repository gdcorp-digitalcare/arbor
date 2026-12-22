package arbor_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/usecase"
)

// countingResolver is an embedder's resolver (WithSecretResolver) that says
// what it was asked.
type countingResolver struct {
	mu   sync.Mutex
	vars map[string]string
	asks []string
}

func (r *countingResolver) Resolve(_ context.Context, ref string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asks = append(r.asks, ref)
	v, ok := r.vars[ref]
	if !ok {
		return "", domain.NotFound("secret", ref)
	}
	return v, nil
}

func (r *countingResolver) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asks = nil
}

// rootKeySetup is a node whose root key is read one way, with what to count.
type rootKeySetup struct {
	name     string
	masterRf string
	// the spellings an app could write, as a whole value
	values []string
	// the spellings as a bare reference body (the chain's own door)
	bodies []string
}

func rootKeySetups() []rootKeySetup {
	return []rootKeySetup{
		{
			name:     "custom resolver",
			masterRf: "secret:kv/data/root",
			values:   []string{"secret:kv/data/root", "secret: kv/data/root ", "secret:KV/Data/Root", "secret:kv//data/root", "secret:kv/data/root/", "secret:secret:kv/data/root"},
			bodies:   []string{"kv/data/root", " kv/data/root ", "KV/DATA/ROOT", "kv//data/root", "kv/data/root/"},
		},
		{
			name:     "environment",
			masterRf: "${ROOTKEY_TEST}",
			values:   []string{"${ROOTKEY_TEST}", "Bearer ${ROOTKEY_TEST}", "x-${ROOTKEY_TEST}-y", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST", "secret: ROOTKEY_TEST ", "secret:rootkey_test", "${rootkey_test}", "secret:ENV/RootKey_Test"},
			bodies:   []string{"ROOTKEY_TEST", " ROOTKEY_TEST ", "rootkey_test", "env/ROOTKEY_TEST", "${ROOTKEY_TEST}"},
		},
		{
			name:     "environment, bare secret form",
			masterRf: "secret:ROOTKEY_TEST",
			values:   []string{"${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST"},
			bodies:   []string{"ROOTKEY_TEST", "env/ROOTKEY_TEST"},
		},
	}
}

// bootRootKeyNode boots a node under the setup. The resolver and the process
// environment are counting fakes, each holding the root key; their counts are
// reset after the boot, which reads the root key once.
func bootRootKeyNode(t *testing.T, s rootKeySetup) (*arbor.App, *countingResolver, *processEnv) {
	t.Helper()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	res := &countingResolver{vars: map[string]string{"kv/data/root": root, "env/root": root, "ROOTKEY_TEST": root}}
	env := &processEnv{vars: map[string]string{"ROOTKEY_TEST": root, "LISTED_KEY": "listed-value"}}
	a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk", MasterKeyRef: s.masterRf, EnvRefs: "LISTED_KEY"},
		arbor.WithSecretResolver(res), arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err, s.name)
	_, ok := a.Cipher.(*secrets.EnvelopeCipher)
	require.True(t, ok, "%s: the root key was read and the envelope cipher is on: %T", s.name, a.Cipher)
	res.reset()
	env.reads = nil
	return a, res, env
}

// The node reads the root key by its own door in every spelling it is given
// (a custom resolver's path, a variable, the bare secret form).
func TestTheNodeStillBootsOnEachSpellingOfItsRootKey(t *testing.T) {
	for _, s := range rootKeySetups() {
		bootRootKeyNode(t, s)
	}
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	env := &processEnv{vars: map[string]string{"ROOTKEY_TEST": root}}
	for _, ref := range []string{"${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", " ${ROOTKEY_TEST} "} {
		a, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk2", MasterKeyRef: ref}, arbor.WithEnvLookup(env.lookup))
		require.NoError(t, err, ref)
		_, ok := a.Cipher.(*secrets.EnvelopeCipher)
		assert.True(t, ok, "%q: %T", ref, a.Cipher)
	}
}

func requireRootKeyRefused(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", what, err)
	assert.NotContains(t, err.Error(), base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	for _, d := range domain.As(err).Details {
		// a root_key refusal names the flag, never the reference; an env_ref one (the variable is reserved,
		// PR 936) names only the variable the writer wrote, never its value
		if d.Code == "root_key" {
			assert.NotContains(t, d.Message, "ROOTKEY_TEST", what)
			assert.NotContains(t, d.Message, "kv/data", what)
		}
		assert.NotContains(t, d.Value, "ROOTKEY_TEST", what)
	}
}

// At use: every door a reference is resolved through refuses the root key's
// reference, in every context an app resolves in (app, partition,
// participant, none), and neither the embedder's resolver nor the process
// environment is asked.
func TestNoReferenceReadsTheRootKeyAtUse(t *testing.T) {
	ctx := context.Background()
	contexts := []domain.SecretContext{{}, {App: "shop"}, {App: "shop", Partition: "acme"}, {App: "shop", Partition: "acme", Subject: "alice"}}
	for _, s := range rootKeySetups() {
		a, res, env := bootRootKeyNode(t, s)
		for _, in := range contexts {
			for _, v := range s.values {
				_, err := secrets.ResolveRef(ctx, a.Secrets, in, v)
				requireRootKeyRefused(t, err, s.name+" ResolveRef "+v)
				// a header value: the http module, a provider's header, an outbound target
				header := "Bearer " + v
				if strings.HasPrefix(v, domain.SecretRefPrefix) {
					header = v // a "secret:" value is a reference only as a whole value
				}
				_, err = secrets.ResolveTemplate(ctx, a.Secrets, in, header)
				requireRootKeyRefused(t, err, s.name+" ResolveTemplate "+v)
			}
			for _, b := range s.bodies {
				_, err := a.Secrets.ResolveIn(ctx, in, b)
				requireRootKeyRefused(t, err, s.name+" ResolveIn "+b)
			}
		}
		_, err := a.Secrets.Resolve(ctx, s.bodies[0])
		requireRootKeyRefused(t, err, s.name+" Resolve")
		assert.Empty(t, res.asks, "%s: the embedder's resolver was asked: %v", s.name, res.asks)
		assert.Empty(t, env.reads, "%s: the process was asked: %v", s.name, env.reads)
	}
}

// A listed variable and a plain path still resolve: only the root key is
// held back.
func TestTheRootKeyRefusalLeavesOtherReferencesAlone(t *testing.T) {
	ctx := context.Background()
	a, res, env := bootRootKeyNode(t, rootKeySetups()[0])
	res.vars["kv/data/jira"] = "jira-token"
	v, err := secrets.ResolveRef(ctx, a.Secrets, domain.SecretContext{App: "shop"}, "secret:kv/data/jira")
	require.NoError(t, err)
	assert.Equal(t, "jira-token", v)
	v, err = secrets.ResolveRef(ctx, a.Secrets, domain.SecretContext{App: "shop"}, "Bearer ${LISTED_KEY}")
	require.NoError(t, err)
	assert.Equal(t, "Bearer listed-value", v)
	assert.Equal(t, []string{"LISTED_KEY"}, env.reads)
}

// Every writer refuses a value naming the root key, at the key it was
// written, naming the flag and never the reference; neither the resolver nor
// the process is asked.
func TestEveryWriterRefusesTheRootKeyReference(t *testing.T) {
	for _, s := range rootKeySetups() {
		res := &countingResolver{vars: map[string]string{}}
		env := newProcessEnv()
		env.vars["ROOTKEY_TEST"] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
		res.vars["kv/data/root"] = env.vars["ROOTKEY_TEST"]
		res.vars["env/root"] = env.vars["ROOTKEY_TEST"]
		res.vars["ROOTKEY_TEST"] = env.vars["ROOTKEY_TEST"] // the bare secret form, which a custom resolver serves
		n := arbortest.New(t,
			arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "LISTED_KEY"; c.MasterKeyRef = s.masterRf }),
			arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup), arbor.WithSecretResolver(res)))
		ctx := n.Ctx
		res.reset()
		env.reads = nil
		v := s.values[0]
		at := func(err error, field string) {
			t.Helper()
			requireRootKeyRefused(t, err, s.name+" "+field)
			var found bool
			for _, d := range domain.As(err).Details {
				if d.Field == field && d.Code == "root_key" {
					found = true
					assert.Contains(t, d.Message, domain.RootKeyFlag)
				}
			}
			assert.True(t, found, "%s: no root_key detail at %s: %+v", s.name, field, domain.As(err).Details)
		}
		for _, kind := range []catalog.SettingsKind{catalog.SettingsEnvironment, catalog.SettingsOverrides} {
			_, err := n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, domain.AppSettings{App: "shop", Model: &domain.ModelConfig{APIKey: v}}))
			at(err, "app.model.api_key")
			_, err = n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, domain.AppSettings{App: "shop", HTTP: map[string]domain.HTTPEndpointSettings{"x": {Credential: v, Headers: map[string]string{"x-k": "Bearer " + s.values[len(s.values)-1]}}}}))
			at(err, "http.x.credential")
			coding := domain.AppSettings{App: "shop", Sections: map[string]json.RawMessage{"coding": json.RawMessage(`{"env":{"K":` + jsonString(v) + `},"repo":{"r":{"url":"https://git.example/r.git","auth":` + jsonString(v) + `}}}`)}}
			_, err = n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, coding))
			require.Error(t, err)
			var fields []string
			for _, d := range domain.As(err).Details {
				if d.Code == "root_key" {
					fields = append(fields, d.Field)
				}
			}
			assert.Len(t, fields, 2, "%s: coding.env and coding.repo.<a>.auth: %+v", s.name, domain.As(err).Details)
		}
		_, err := n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: "shop", Settings: domain.AppSettings{App: "shop", Model: &domain.ModelConfig{APIKey: v}}})
		at(err, "app.model.api_key")
		_, err = n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: "shop", Settings: domain.AppSettings{App: "shop", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}, Ingresses: map[string]*catalog.Ingress{
			"hook": {Name: "hook", App: "shop", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example/x", Auth: domain.OutboundAuthBearer, Credential: v, Headers: map[string]string{"x-t": v}}},
		}})
		at(err, "ingresses.hook.outbound.credential")
		at(err, "ingresses.hook.outbound.headers.x-t")
		_, err = n.App.PutProvider.Do(ctx, "gw", catalog.Provider{Name: "gw", API: "chat", BaseURL: "https://gw.example/x", APIKey: v, Headers: map[string]string{"x-a": v}})
		at(err, "api_key")
		at(err, "headers.x-a")
		_, err = n.App.PutRecipe.Do(ctx, "gh", catalog.ConnectionRecipe{Name: "gh", Kind: "oauth2", AuthorizeURL: "https://x.example/a", TokenURL: "https://x.example/t", ClientID: "id", ClientSecret: v})
		at(err, "client_secret")
		assert.Empty(t, res.asks, "%s: resolver asked %v", s.name, res.asks)
		for _, r := range env.reads {
			assert.NotEqual(t, "ROOTKEY_TEST", r, "%s: the root key's variable was read by a write", s.name)
		}
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// With no --master-key-ref the node reads the convention (secret:env/root)
// through the embedder's resolver; no app reference names it, and the
// resolver is not asked (review B1).
func TestTheRootKeyConventionIsNoAppsToRead(t *testing.T) {
	ctx := context.Background()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	res := &countingResolver{vars: map[string]string{"env/root": root}}
	env := newProcessEnv()
	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk3", EnvRefs: "LISTED_KEY"},
		arbor.WithSecretResolver(res), arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	_, ok := a.Cipher.(*secrets.EnvelopeCipher)
	require.True(t, ok, "the convention's root key was read: %T", a.Cipher)
	res.reset()
	for _, v := range []string{"secret:env/root", "secret:root", "secret:ROOT", "secret: env/root ", "secret:env//root", "secret:env/root/"} {
		for _, in := range []domain.SecretContext{{}, {App: "shop"}, {App: "shop", Partition: "acme", Subject: "alice"}} {
			_, err := secrets.ResolveRef(ctx, a.Secrets, in, v)
			requireRootKeyRefused(t, err, "convention "+v)
		}
	}
	assert.Empty(t, res.asks, "the embedder's resolver was asked: %v", res.asks)
}

// --master-key-ref=secret:env/X reserves X: listing it is a boot error, and
// an app's ${X} reads nothing (review S1).
func TestThePinnedSpellingOfTheRootKeyReservesItsVariable(t *testing.T) {
	ctx := context.Background()
	root := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))
	env := &processEnv{vars: map[string]string{"ROOTKEY_TEST": root}}
	res := &countingResolver{vars: map[string]string{"env/ROOTKEY_TEST": root}}
	for _, list := range []string{"ROOTKEY_TEST", "ROOTKEY_*", "LISTED_KEY,ROOTKEY_TEST"} {
		_, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk4", MasterKeyRef: "secret:env/ROOTKEY_TEST", EnvRefs: list},
			arbor.WithSecretResolver(res), arbor.WithEnvLookup(env.lookup))
		require.Error(t, err, list)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", list, err)
	}
	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "rk5", MasterKeyRef: "secret:env/ROOTKEY_TEST", EnvRefs: "LISTED_KEY"},
		arbor.WithSecretResolver(res), arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	env.reads = nil
	res.reset()
	for _, v := range []string{"${ROOTKEY_TEST}", "Bearer ${ROOTKEY_TEST}", "secret:ROOTKEY_TEST", "secret:env/ROOTKEY_TEST"} {
		_, err := secrets.ResolveRef(ctx, a.Secrets, domain.SecretContext{App: "shop"}, v)
		requireRootKeyRefused(t, err, "pinned "+v)
	}
	assert.Empty(t, env.reads, "the process was asked: %v", env.reads)
	assert.Empty(t, res.asks, "the embedder's resolver was asked: %v", res.asks)
}

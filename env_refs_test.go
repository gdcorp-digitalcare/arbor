package arbor_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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

// processEnv is the process environment handed to a node: it says what was
// read.
type processEnv struct {
	vars  map[string]string
	reads []string
}

func (e *processEnv) lookup(name string) (string, bool) {
	e.reads = append(e.reads, name)
	v, ok := e.vars[name]
	return v, ok
}

func newProcessEnv() *processEnv {
	return &processEnv{vars: map[string]string{
		"LISTED_KEY": "listed-value", "UNLISTED_KEY": "unlisted-value", "ARBOR_SECRET": "token-secret", "HOME": "/home/x",
		"AWS_SECRET_ACCESS_KEY": "aws-value",
	}}
}

func envRefsNode(t *testing.T, list string, env *processEnv, more ...func(*arbor.Config)) *arbortest.Node {
	t.Helper()
	return arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.EnvRefs = list
			for _, f := range more {
				f(c)
			}
		}),
		arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup)))
}

// A list that names or covers what the node keeps for itself is a boot
// error that names it, never silently dropped.
func TestEnvRefsAReservedNameInTheListRefusesTheBoot(t *testing.T) {
	ctx := context.Background()
	for _, list := range []string{"ARBOR_SECRET", "ARBOR_*", "AWS_ACCESS_KEY_ID", "GOOGLE_*", "GCP_X", "AZURE_*", "A*", "OK,ROOTVAR"} {
		_, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "n", EnvRefs: list, MasterKeyRef: "${ROOTVAR}"})
		require.Error(t, err, list)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", list, err)
		assert.Contains(t, err.Error(), "--env-refs")
	}
}

// The node's own reads go by a door no setting reaches: a root key named by
// "${ARBOR_MASTER_KEY}" boots a node whose list is empty.
func TestEnvRefsTheRootKeyIsReadByTheNodeNotByTheList(t *testing.T) {
	ctx := context.Background()
	env := newProcessEnv()
	env.vars["ARBOR_MASTER_KEY"] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	a, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "n", MasterKeyRef: "${ARBOR_MASTER_KEY}"}, arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	_, ok := a.Cipher.(*secrets.EnvelopeCipher)
	require.True(t, ok, "the envelope cipher: %T", a.Cipher)
	assert.Contains(t, env.reads, "ARBOR_MASTER_KEY")
	// and no app's reference reads it back
	_, err = secrets.ResolveRef(ctx, a.Secrets, domain.SecretContext{App: "x"}, "${ARBOR_MASTER_KEY}")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = secrets.ResolveRef(ctx, a.Secrets, domain.SecretContext{App: "x"}, "secret:ARBOR_MASTER_KEY")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// A --dev node lists what its .env files filled, less what the node
// reserves; any other node lists nothing but --env-refs.
func TestEnvRefsADevNodeListsWhatItsEnvFilesFilled(t *testing.T) {
	ctx := context.Background()
	env := newProcessEnv()
	names := arbor.WithDevEnvRefs([]string{"LISTED_KEY", "ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY", "bad name"})
	dev, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "dev", Dev: true}, names, arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	v, err := secrets.ResolveRef(ctx, dev.Secrets, domain.SecretContext{}, "${LISTED_KEY}")
	require.NoError(t, err)
	assert.Equal(t, "listed-value", v)
	for _, n := range []string{"ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY", "UNLISTED_KEY", "HOME"} {
		_, err = secrets.ResolveRef(ctx, dev.Secrets, domain.SecretContext{}, "${"+n+"}")
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", n, err)
	}
	assert.NotContains(t, env.reads, "UNLISTED_KEY")
	assert.NotContains(t, env.reads, "ARBOR_SECRET")
	assert.Contains(t, env.reads, "LISTED_KEY")

	// an explicit list is the operator's word: the files' names are not added
	env = newProcessEnv()
	explicit, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "dev2", Dev: true, EnvRefs: "UNLISTED_KEY"}, names, arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	_, err = secrets.ResolveRef(ctx, explicit.Secrets, domain.SecretContext{}, "${LISTED_KEY}")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	// not a dev node: the files' names mean nothing
	prod, err := arbor.New(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "prod"}, names, arbor.WithEnvLookup(env.lookup))
	require.NoError(t, err)
	_, err = secrets.ResolveRef(ctx, prod.Secrets, domain.SecretContext{}, "${LISTED_KEY}")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func requireRefusedAt(t *testing.T, err error, field, variable string) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	var found bool
	for _, d := range domain.As(err).Details {
		if d.Field == field && d.Code == "env_ref" {
			found = true
			assert.Contains(t, d.Message, variable)
			assert.Contains(t, d.Message, "--env-refs")
		}
	}
	assert.True(t, found, "no env_ref detail at %s: %+v", field, domain.As(err).Details)
	for _, v := range []string{"listed-value", "unlisted-value", "token-secret", "/home/x", "aws-value"} {
		assert.NotContains(t, err.Error(), v)
		assert.NotContains(t, domain.As(err).Reason, v)
	}
}

// Every writer of a configuration refuses a value naming a variable the
// node does not list, at the key it was written, naming the variable and
// the flag and never a value; the process is not asked.
func TestEnvRefsEveryWriterRefusesAnUnlistedReference(t *testing.T) {
	env := newProcessEnv()
	n := envRefsNode(t, "LISTED_KEY", env)
	ctx := n.Ctx

	// the environment document and the overrides
	for _, kind := range []catalog.SettingsKind{catalog.SettingsEnvironment, catalog.SettingsOverrides} {
		bad := domain.AppSettings{App: "shop", Model: &domain.ModelConfig{BaseURL: "https://gw/${HOME}"}}
		_, err := n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, bad))
		requireRefusedAt(t, err, "app.model.base_url", "HOME")
		bad = domain.AppSettings{App: "shop", Model: &domain.ModelConfig{APIKey: "${ARBOR_SECRET}"}}
		_, err = n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, bad))
		requireRefusedAt(t, err, "app.model.api_key", "ARBOR_SECRET")
		bad = domain.AppSettings{App: "shop", HTTP: map[string]domain.HTTPEndpointSettings{"x": {Credential: "Bearer ${UNLISTED_KEY}", Headers: map[string]string{"x-k": "${AWS_SECRET_ACCESS_KEY}"}}}}
		_, err = n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(kind, bad))
		requireRefusedAt(t, err, "http.x.credential", "UNLISTED_KEY")
		requireRefusedAt(t, err, "http.x.headers.x-k", "AWS_SECRET_ACCESS_KEY")
	}
	// the coding module's env and a repository's credential (a component's section)
	coding := domain.AppSettings{App: "shop", Sections: map[string]json.RawMessage{"coding": json.RawMessage(`{"env":{"K":"${HOME}"},"repo":{"r":{"url":"https://git.example/r.git","auth":"${ARBOR_SECRET}"}}}`)}}
	_, err := n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(catalog.SettingsEnvironment, coding))
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		if d.Code == "env_ref" {
			fields = append(fields, d.Field)
		}
	}
	assert.Len(t, fields, 2, "coding.env and coding.repo.<a>.auth are each refused: %+v", domain.As(err).Details)
	for _, f := range fields {
		assert.Contains(t, f, "coding.")
	}
	// a listed name passes
	ok := domain.AppSettings{App: "shop", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, Model: &domain.ModelConfig{BaseURL: "https://gw/${LISTED_KEY}"}}
	_, err = n.App.PutAppSettings.Do(ctx, usecase.PutSettingsOf(catalog.SettingsEnvironment, ok))
	require.NoError(t, err)

	// the draft, staged whole and patched
	_, err = n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: "shop", Settings: domain.AppSettings{App: "shop", Model: &domain.ModelConfig{APIKey: "${HOME}"}}})
	requireRefusedAt(t, err, "app.model.api_key", "HOME")

	// an ingress's outbound target
	_, err = n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: "shop", Settings: ok, Ingresses: map[string]*catalog.Ingress{
		"hook": {Name: "hook", App: "shop", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example/x", Auth: domain.OutboundAuthBearer, Credential: "${HOME}", Headers: map[string]string{"x-t": "${ARBOR_SECRET}"}}},
	}})
	requireRefusedAt(t, err, "ingresses.hook.outbound.credential", "HOME")
	requireRefusedAt(t, err, "ingresses.hook.outbound.headers.x-t", "ARBOR_SECRET")

	// a connection recipe's client secret
	// a provider record
	_, err = n.App.PutProvider.Do(ctx, "gw", catalog.Provider{Name: "gw", API: "chat", BaseURL: "https://gw.example/${HOME}", APIKey: "${ARBOR_SECRET}", Headers: map[string]string{"x-a": "${UNLISTED_KEY}"}})
	requireRefusedAt(t, err, "base_url", "HOME")
	requireRefusedAt(t, err, "api_key", "ARBOR_SECRET")
	requireRefusedAt(t, err, "headers.x-a", "UNLISTED_KEY")
	_, err = n.App.PutProvider.Do(ctx, "gw", catalog.Provider{Name: "gw", API: "chat", BaseURL: "https://gw.example/${LISTED_KEY}", APIKey: "secret:anything"})
	require.NoError(t, err)

	_, err = n.App.PutRecipe.Do(ctx, "gh", catalog.ConnectionRecipe{Name: "gh", Kind: "oauth2", AuthorizeURL: "https://x.example/a", TokenURL: "https://x.example/t", ClientID: "id", ClientSecret: "${ARBOR_SECRET}"})
	requireRefusedAt(t, err, "client_secret", "ARBOR_SECRET")
	_, err = n.App.PutRecipe.Do(ctx, "gh", catalog.ConnectionRecipe{Name: "gh", Kind: "oauth2", AuthorizeURL: "https://x.example/a", TokenURL: "https://x.example/t", ClientID: "id", ClientSecret: "${LISTED_KEY}"})
	require.NoError(t, err)

	for _, r := range env.reads {
		assert.Equal(t, "env/root", r, "no write read the process environment")
	}
}

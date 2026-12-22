package cli

import (
	"bytes"
	"context"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/usecase"
)

// A loaded dotenv variable is visible by the time newRoot() registers its
// flags, because Main loads it first (see dotenv.go's package comment): an
// envOr(...) default computed inside newRoot() must see what the file set.
// This fails if the loading ever moves to after newRoot(), or into a RunE.
func TestEnvFileLoadsBeforeRootFlagDefaults(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "custom.env")
	require.NoError(t, os.WriteFile(envPath, []byte("ARBOR_MODEL_BASE_URL=https://gateway.example/v1\n"), 0o600))
	t.Setenv("ARBOR_MODEL_BASE_URL", "")
	os.Unsetenv("ARBOR_MODEL_BASE_URL")

	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	require.NoError(t, loadDotEnvFiles([]string{"node", "--env-file", envPath}, logger))

	root := newRoot()
	cmd, _, err := root.Find([]string{"node"})
	require.NoError(t, err)
	flag := cmd.Flags().Lookup("model-base-url")
	require.NotNil(t, flag)
	assert.Equal(t, "https://gateway.example/v1", flag.Value.String(), "the flag's default, computed by envOr at newRoot() time, sees the dotenv value")
}

type fakeEndpointProvider struct{ ep model.Endpoint }

func (fakeEndpointProvider) Name() string                     { return "anthropic" }
func (fakeEndpointProvider) Capabilities() model.Capabilities { return model.Capabilities{} }
func (fakeEndpointProvider) Generate(context.Context, model.Request) iter.Seq2[model.Event, error] {
	return func(func(model.Event, error) bool) {}
}

// End to end, in process: a --env-file value (the Cloudflare account id and
// gateway name, the owner's motivating case) reaches a "${VAR}" in
// settings.model.base_url. Settings accept the reference without trying to
// parse it as a URL, GetAppSettings shows it verbatim (not a secret, so
// never redacted), and the registry resolves it from the same environment
// the dotenv file populated, at provider construction.
func TestEnvFileValueReachesSettingsBaseURLInProcess(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	require.NoError(t, os.WriteFile(envPath, []byte(
		"CF_ACCOUNT_ID=acct-999\nCF_AIG_GATEWAY=my-gw\nCF_AIG_TOKEN=tok-xyz\n",
	), 0o600))
	for _, k := range []string{"CF_ACCOUNT_ID", "CF_AIG_GATEWAY", "CF_AIG_TOKEN"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}

	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	require.NoError(t, loadDotEnvFiles([]string{"serve", "--env-file", envPath}, logger))
	require.Equal(t, "acct-999", os.Getenv("CF_ACCOUNT_ID"), "the file reached the process environment")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// a dev node lists the names the .env file defines
	a, err := arbor.BuildWith(ctx, arbor.Config{InMemory: true, Behavior: "echo", Secret: "test-secret", NodeID: "env-file-test", LeaseTTL: 5 * time.Second, Dev: true},
		arbor.Deps{DevEnvRefs: dotEnvNames([]string{"serve", "--env-file", envPath})})
	require.NoError(t, err)

	svc := domain.WithIdentity(ctx, domain.ServiceIdentity("ci"))
	wanted := domain.AppSettings{
		App:   "gwapp",
		Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous)}},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{
			Model: "claude-sonnet-5", API: "anthropic",
			BaseURL: "https://gateway.ai.cloudflare.com/v1/${CF_ACCOUNT_ID}/${CF_AIG_GATEWAY}/anthropic",
			APIKey:  "${CF_AIG_TOKEN}",
		}}}
	stored, err := a.PutAppSettings.Do(svc, usecase.PutSettingsOf(catalog.SettingsEnvironment, wanted))
	require.NoError(t, err, "a ${VAR} base_url is accepted: ValidateSettings never parses it as a URL")

	got, err := a.GetAppSettings.Do(svc, "gwapp")
	require.NoError(t, err)
	require.NotNil(t, got.Model)
	assert.Equal(t, wanted.Model.BaseURL, got.Model.BaseURL, "a base_url reference is not a secret: round-trips verbatim, never redacted")
	assert.Equal(t, wanted.Model.APIKey, got.Model.APIKey, "an api_key reference round-trips verbatim too")

	// Provider construction resolves both references from the node's own
	// environment — the one the --env-file load populated.
	reg := providers.New()
	reg.Secrets = a.Secrets
	var built model.Endpoint
	reg.Register("anthropic", func(ep model.Endpoint) (model.Provider, error) {
		built = ep
		return fakeEndpointProvider{ep}, nil
	})
	_, err = reg.For(ctx, *stored.Model)
	require.NoError(t, err)
	assert.Equal(t, "https://gateway.ai.cloudflare.com/v1/acct-999/my-gw/anthropic", built.BaseURL)
	assert.Equal(t, "tok-xyz", built.APIKey)
}

package httpmod_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/httpmod"
	"github.com/loaapp/arbor/secrets"
)

// An endpoint's credential resolves in the call's context, the session's
// app and partition (docs/configuration-model.md §7): the same reference
// finds the app's or the tenant's record.
func TestTheCredentialResolvesInTheSessionsContext(t *testing.T) {
	var mu sync.Mutex
	var asked []domain.SecretContext
	f := newFixture(t, func(c *httpmod.Config) {
		next := c.Secrets
		c.Secrets = func(ctx context.Context, in domain.SecretContext, v string) (string, error) {
			mu.Lock()
			asked = append(asked, in)
			mu.Unlock()
			return next(ctx, in, v)
		}
	})
	ses := f.session()
	ses.Partition = "acme"
	tr := f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	require.NotEmpty(t, asked)
	for _, in := range asked {
		assert.Equal(t, domain.SecretContext{App: "net", Partition: "acme"}, in)
	}
}

// arbor:http expands no placeholder: a session's partition (end-user input)
// or app never reaches a header as a reference. A header that names
// {partition} is sent as it was written, and the resolver is asked only for
// the endpoint's own references.
func TestAPartitionNeverBecomesAReferenceInAnEndpointHeader(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	f := newAppFixture(t, netApp, map[string]domain.HTTPEndpointSettings{
		"billing": {Credential: "secret:billing", Headers: map[string]string{"X-P": "{partition}", "X-A": "{app}:HOME"}},
		"news":    {Credential: "${NEWS_KEY}"},
	}, func(c *httpmod.Config) {
		next := c.Secrets
		c.Secrets = func(ctx context.Context, in domain.SecretContext, v string) (string, error) {
			mu.Lock()
			asked = append(asked, v)
			mu.Unlock()
			return next(ctx, in, v)
		}
	}, nil)
	for _, partition := range []string{"secret:HOME", "secret:fleet-key.active"} {
		asked = nil
		ses := f.session()
		ses.Partition = partition
		tr := f.run(domain.Activation{Session: ses, Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
		require.NoError(t, tr.err)
		for _, v := range asked {
			assert.Equal(t, "secret:billing", v, "the resolver is asked only for the endpoint's own reference")
		}
		got := f.tr.last().Header
		assert.Equal(t, "{partition}", got.Get("X-P"), "sent as written, never expanded")
		assert.Equal(t, "{app}:HOME", got.Get("X-A"))
	}
}

// An endpoint's credential, URL and headers read a process variable only
// when the node lists it (secrets.Env, the node's list): an unlisted or a
// reserved name is refused before the process is asked and nothing is sent;
// a listed one is sent.
func TestAnEndpointReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	vars := map[string]string{"NEWS_KEY": "news-key-0123456789", "UNLISTED_KEY": "unlisted-value-1", "ARBOR_SECRET": "token-secret-1", "AWS_SECRET_ACCESS_KEY": "aws-value-1"}
	var reads []string
	pol, err := domain.NewEnvRefPolicy("NEWS_KEY", "")
	require.NoError(t, err)
	env := secrets.Env{Policy: pol, Lookup: func(n string) (string, bool) { reads = append(reads, n); v, ok := vars[n]; return v, ok }}
	run := func(settings domain.HTTPEndpointSettings) (*fixture, error) {
		f := newAppFixture(t, netApp, map[string]domain.HTTPEndpointSettings{"billing": settings}, func(c *httpmod.Config) {
			c.Secrets = func(ctx context.Context, in domain.SecretContext, v string) (string, error) {
				return secrets.ResolveRef(ctx, env, in, v)
			}
		}, nil)
		tr := f.run(domain.Activation{Session: f.session(), Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
		return f, tr.err
	}

	f, err := run(domain.HTTPEndpointSettings{Credential: "${NEWS_KEY}"})
	require.NoError(t, err)
	assert.Equal(t, 1, f.tr.calls(), "a listed variable is sent")
	for _, name := range []string{"UNLISTED_KEY", "ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY"} {
		for _, s := range []domain.HTTPEndpointSettings{
			{Credential: "${" + name + "}"},
			{Credential: "secret:" + name},
			{Credential: "secret:billing", Headers: map[string]string{"X-K": "k-${" + name + "}"}},
			{URL: "https://api.example/${" + name + "}"},
		} {
			reads = nil
			f, _ = run(s)
			assert.Equal(t, 0, f.tr.calls(), "%+v sent a call", s)
			assert.Empty(t, reads, "%+v read the process environment", s)
		}
	}
}

package secrets_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretsmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// countingEnv is the process environment handed to the node: it says how
// often it was read, and by which names.
type countingEnv struct {
	vars  map[string]string
	reads []string
}

func (e *countingEnv) Lookup(name string) (string, bool) {
	e.reads = append(e.reads, name)
	v, ok := e.vars[name]
	return v, ok
}

func envFixture(t *testing.T, list string) (*secrets.Chain, *countingEnv, *secrets.Plane) {
	t.Helper()
	pol, err := domain.NewEnvRefPolicy(list, "${ARBOR_MASTER_KEY}")
	require.NoError(t, err)
	env := &countingEnv{vars: map[string]string{
		"LISTED_KEY": "listed-value", "STRIPE_KEY": "stripe-value", "UNLISTED_KEY": "unlisted-value",
		"ARBOR_SECRET": "token-secret", "AWS_SECRET_ACCESS_KEY": "aws-value", "ARBOR_MASTER_KEY": "root-key", "HOME": "/home/x",
	}}
	clock := memory.NewClock(t0())
	p := &secrets.Plane{Store: secretsmem.New(), Cipher: &sealer{}, Clock: clock}
	c := secrets.NewChain(p, nil, clock, time.Minute, nil)
	c.SetEnv(secrets.Env{Policy: pol, Lookup: env.Lookup})
	return c, env, p
}

func TestAnEnvReferenceReadsOnlyWhatTheOperatorListed(t *testing.T) {
	ctx := context.Background()
	c, env, _ := envFixture(t, "LISTED_KEY,STRIPE_*")
	for _, form := range []func(string) string{
		func(n string) string { return "${" + n + "}" },
		func(n string) string { return "Bearer ${" + n + "}/x" },
		func(n string) string { return "secret:" + n },
	} {
		for name, want := range map[string]string{"LISTED_KEY": "listed-value", "STRIPE_KEY": "stripe-value"} {
			env.reads = nil
			out, err := secrets.ResolveRef(ctx, c, domain.SecretContext{App: "a"}, form(name))
			require.NoError(t, err, form(name))
			assert.Contains(t, out, want)
			assert.Equal(t, []string{name}, env.reads)
		}
		for _, name := range []string{"UNLISTED_KEY", "HOME", "ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY", "ARBOR_MASTER_KEY", "ABSENT_NAME"} {
			env.reads = nil
			out, err := secrets.ResolveRef(ctx, c, domain.SecretContext{App: "a"}, form(name))
			require.Error(t, err, form(name))
			assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", form(name), err)
			assert.Empty(t, out)
			assert.Empty(t, env.reads, "%s read the environment", form(name))
			assert.Contains(t, err.Error(), "--env-refs", "the refusal names the flag")
			for _, v := range []string{"unlisted-value", "token-secret", "aws-value", "root-key", "/home/x"} {
				assert.NotContains(t, err.Error(), v)
			}
		}
	}
}

func TestANodeWithNoListReadsNoVariable(t *testing.T) {
	ctx := context.Background()
	c, env, _ := envFixture(t, "")
	for _, v := range []string{"${LISTED_KEY}", "secret:LISTED_KEY", "${HOME}", "secret:HOME"} {
		_, err := secrets.ResolveRef(ctx, c, domain.SecretContext{}, v)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", v, err)
	}
	assert.Empty(t, env.reads)
	// the zero Env and a nil resolver read nothing either
	for _, r := range []domain.SecretResolver{secrets.Env{}, nil} {
		for _, v := range []string{"${LISTED_KEY}", "secret:LISTED_KEY"} {
			_, err := secrets.ResolveRef(ctx, r, domain.SecretContext{}, v)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v %s: %v", r, v, err)
		}
	}
}

func TestAPlaneRecordAnswersEvenWhereTheNameIsAReservedFamily(t *testing.T) {
	ctx := context.Background()
	c, env, p := envFixture(t, "")
	_, err := p.Put(ctx, domain.EnvScope(), "AWS_KEY_FOR_APP", "from-plane", "ops")
	require.NoError(t, err)
	out, err := secrets.ResolveRef(ctx, c, domain.SecretContext{}, "secret:AWS_KEY_FOR_APP")
	require.NoError(t, err)
	assert.Equal(t, "from-plane", out)
	assert.Empty(t, env.reads)
}

// A custom resolver is the embedder's: the node cannot bound what it reads.
// What the node does hold is the reserved set: no bare name of it reaches
// any fallback, so a resolver that falls through to the environment still
// cannot be asked for the node's own variables.
func TestAReservedNameNeverReachesACustomFallback(t *testing.T) {
	ctx := context.Background()
	pol, err := domain.NewEnvRefPolicy("", "${ROOT}")
	require.NoError(t, err)
	fb := &countingFallback{}
	clock := memory.NewClock(t0())
	p := &secrets.Plane{Store: secretsmem.New(), Cipher: &sealer{}, Clock: clock}
	c := secrets.NewChain(p, fb, clock, time.Minute, nil)
	c.SetEnv(secrets.Env{Policy: pol, Lookup: func(string) (string, bool) { return "", false }})
	for _, ref := range []string{"ARBOR_SECRET", "AWS_X", "GOOGLE_APPLICATION_CREDENTIALS", "ROOT", "arbor_secret"} {
		_, err := c.ResolveIn(ctx, domain.SecretContext{}, ref)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", ref, err)
	}
	assert.Empty(t, fb.asked)
	out, err := c.ResolveIn(ctx, domain.SecretContext{}, "kv/data/jira")
	require.NoError(t, err)
	assert.Equal(t, "from-process", out)
	out, err = c.ResolveIn(ctx, domain.SecretContext{}, "jira")
	require.NoError(t, err)
	assert.Equal(t, "from-process", out)
}

// What an app, a partition or a participant spells never reaches the
// environment: the placeholder's text is data after the references.
func TestAnEndUserValueReachesNoEnvironmentRead(t *testing.T) {
	ctx := context.Background()
	c, env, _ := envFixture(t, "LISTED_KEY,UNLISTED_KEY,HOME")
	for _, tc := range []struct{ value, partition string }{
		{"x-{partition}", "${UNLISTED_KEY}"},
		{"x-{partition}", "secret:UNLISTED_KEY"},
		{"{partition}", "${ARBOR_SECRET}"},
		{"${LISTED_KEY}-{partition}", "${ARBOR_SECRET}${HOME}"},
	} {
		env.reads = nil
		out, err := secrets.ResolveTemplate(ctx, c, domain.SecretContext{App: "a", Partition: tc.partition}, tc.value)
		require.NoError(t, err, tc.value)
		for _, v := range []string{"unlisted-value", "token-secret", "/home/x"} {
			assert.NotContains(t, out, v, "%q read a value", tc.value)
		}
		for _, n := range env.reads {
			assert.Equal(t, "LISTED_KEY", n, "%q read %s", tc.value, n)
		}
	}
}

// The node's own reads go by a door no settings value reaches.
func TestTheNodesOwnReadOfItsRootKeyIsNotBoundByTheList(t *testing.T) {
	ctx := context.Background()
	env := &countingEnv{vars: map[string]string{"ARBOR_MASTER_KEY": "root-key", "X": "x"}}
	for ref, want := range map[string]string{"${ARBOR_MASTER_KEY}": "root-key", "secret:ARBOR_MASTER_KEY": "root-key", "literal": "literal", "": ""} {
		out, err := secrets.ResolveRootRef(ctx, nil, env.Lookup, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, want, out)
	}
	_, err := secrets.ResolveRootRef(ctx, nil, env.Lookup, "${NOPE}")
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	_, err = secrets.ResolveRootRef(ctx, nil, env.Lookup, "secret:NOPE")
	assert.True(t, domain.HasCode(err, "not_found.secret"), "%v", err)
	// a composer's resolver answers its own refs
	out, err := secrets.ResolveRootRef(ctx, &countingFallback{}, env.Lookup, "secret:kv/root")
	require.NoError(t, err)
	assert.Equal(t, "from-process", out)
}

// The reference's refusal never carries a value, and says the same of a
// name the process has and a name it lacks.
func TestTheRefusalSaysTheSameOfAPresentAndAnAbsentVariable(t *testing.T) {
	ctx := context.Background()
	c, _, _ := envFixture(t, "")
	_, e1 := secrets.ResolveRef(ctx, c, domain.SecretContext{}, "${HOME}")
	_, e2 := secrets.ResolveRef(ctx, c, domain.SecretContext{}, "${NO_SUCH_THING}")
	require.Error(t, e1)
	require.Error(t, e2)
	assert.Equal(t, strings.ReplaceAll(e1.Error(), "HOME", "X"), strings.ReplaceAll(e2.Error(), "NO_SUCH_THING", "X"))
}

package coding_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/workspace/engine/sandbox"
)

type countedEnv struct{ reads []string }

func (e *countedEnv) lookup(n string) (string, bool) {
	e.reads = append(e.reads, n)
	return "value-of-" + n, true
}

// A repository's auth names a process variable only when the node lists it:
// an unlisted or a reserved name is refused at the open, before the process
// is asked, and no workspace is made; a listed one is resolved.
func TestARepositoryAuthReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	env := &countedEnv{}
	pol, err := domain.NewEnvRefPolicy("LISTED_TOKEN", "")
	require.NoError(t, err)
	resolver := secrets.Env{Policy: pol, Lookup: env.lookup}
	n := 0
	open := func(auth string) error {
		n++
		f.set.s = coding.Config{
			Repos:   map[string]coding.Repo{"app": {URL: f.remote, Ref: "main", Auth: auth, Push: coding.PushNone}},
			Sandbox: coding.SandboxSeatbelt,
		}
		m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
			Secrets: func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
				return secrets.ResolveRef(ctx, resolver, in, ref)
			},
			Sandbox: sandbox.NewNode(nil, []string{sandbox.Seatbelt, sandbox.Bubblewrap}, nil)})
		require.NoError(t, err)
		_, err = m.Open(ctx, f.ref, fmt.Sprintf("p.a%d", n), coding.OpenInput{Repo: "app", Name: "repo"})
		return err
	}
	require.NoError(t, open("${LISTED_TOKEN}"))
	assert.Equal(t, []string{"LISTED_TOKEN"}, env.reads)
	env.reads = nil
	for _, auth := range []string{"${UNLISTED_TOKEN}", "${ARBOR_SECRET}", "${AWS_SECRET_ACCESS_KEY}", "secret:UNLISTED_TOKEN", "secret:ARBOR_SECRET"} {
		err := open(auth)
		require.Error(t, err, auth)
		assert.NotContains(t, err.Error(), "value-of-")
	}
	assert.Empty(t, env.reads, "the process was never asked")
}

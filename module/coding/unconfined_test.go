package coding_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine/sandbox"
)

// A repository's credential is never handed to git beside commands under
// no sandbox: git's hold on where a push and a fetch go, and on the token
// they carry, is that a command cannot write the repository's git
// directory or its mirror's configuration, and under coding.sandbox none
// one can. The open is refused before the credential is resolved or
// anything is placed, and the refusal says why and what to change.
func TestACredentialedOpenIsRefusedUnderNoSandbox(t *testing.T) {
	// no secret resolves here: a credential resolved first would answer
	// the credential's own refusal
	f := newShellFixture(t, secretsMap{}, hosts{})
	repo := f.set.s.Repos["app"]
	repo.Auth = "secret:gh"
	f.set.s.Repos["app"] = repo
	f.set.s.Sandbox = coding.SandboxNone

	open := f.call(t, "p.u1", "open", map[string]any{"repo": "app", "name": "u1"})
	require.NotNil(t, open.Error)
	assert.Equal(t, coding.CodeUnconfined, open.Error.Code)
	assert.Contains(t, open.Error.Reason, "redirect the push or the mirror's fetch and obtain the token")
	assert.Contains(t, open.Error.Reason, "Give the environment a sandbox")
	_, err := f.store.Get(context.Background(), "p.u1")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was placed or recorded: %v", err)
}

// A repository with no credential works under none as it did: it opens,
// and its push goes (there is no token to take).
func TestARepositoryWithNoCredentialWorksUnderNoSandbox(t *testing.T) {
	f := newShellFixture(t, nil, hosts{})
	openShell(t, f, "p.u2", coding.SandboxNone)
	write := f.call(t, "p.u2", "write", map[string]any{"path": "note.txt", "content": "x\n"})
	require.Nil(t, write.Error, "%+v", write.Error)
	commit := f.call(t, "p.u2", "commit", map[string]any{"message": "a note"})
	require.Nil(t, commit.Error, "%+v", commit.Error)
	push := f.call(t, "p.u2", "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	assert.Equal(t, "coding.push", push.Fact.Kind)
}

// A push is refused the same way whatever the row says: a workspace whose
// policy holds a credential and no sandbox (no open writes one) never
// pushes.
func TestAPushIsRefusedUnderNoSandboxWithACredential(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, secretsMap{"gh": "tok-1234"}, hosts{})
	openShell(t, f, "p.u3", coding.SandboxNone)
	w, err := f.store.Get(ctx, "p.u3")
	require.NoError(t, err)
	p := coding.PolicyOf(w)
	p.Repo.Auth = "secret:gh"
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	w.Policy = raw
	require.NoError(t, f.store.Delete(ctx, "p.u3"))
	_, _, err = f.store.Create(ctx, w)
	require.NoError(t, err)

	push := f.call(t, "p.u3", "push", nil)
	require.NotNil(t, push.Error)
	assert.Equal(t, coding.CodeUnconfined, push.Error.Code)
	assert.Contains(t, push.Error.Reason, "coding.sandbox is none")
}

// The settings' check refuses the pair at the write, on both keys; a
// credential under a sandbox, and no credential under none, pass.
func TestSettingsRefuseACredentialWithNoSandbox(t *testing.T) {
	repos := func(auth string) map[string]coding.Repo {
		return map[string]coding.Repo{"app": {URL: "https://github.com/acme/app.git", Auth: auth}}
	}
	assert.Equal(t, []string{"coding.repo.app.auth:unconfined", "coding.sandbox:unconfined"},
		codingShape(t, &coding.Config{Repos: repos("secret:gh"), Sandbox: coding.SandboxNone}))
	assert.Empty(t, codingShape(t, &coding.Config{Repos: repos("secret:gh"), Sandbox: coding.SandboxAuto}))
	assert.Empty(t, codingShape(t, &coding.Config{Repos: repos("secret:gh")}))
	assert.Empty(t, codingShape(t, &coding.Config{Repos: repos(""), Sandbox: coding.SandboxNone}))
}

// A node whose --coding-sandbox allows none holds no repository credential:
// an unconfined command of any workspace there could write the git
// configuration of a credentialed one (mirrors are shared per remote) and
// redirect its push. The open is refused before anything is placed, even
// for a workspace that is itself confined.
func TestACredentialedOpenIsRefusedOnANodeThatAllowsNoSandbox(t *testing.T) {
	f := newShellFixture(t, secretsMap{"gh": "tok-1234"}, hosts{}) // allows none
	repo := f.set.s.Repos["app"]
	repo.Auth = "secret:gh"
	f.set.s.Repos["app"] = repo
	f.set.s.Sandbox = coding.SandboxAuto

	open := f.call(t, "p.n1", "open", map[string]any{"repo": "app", "name": "n1"})
	require.NotNil(t, open.Error)
	assert.Equal(t, coding.CodeNodeUnconfined, open.Error.Code)
	assert.Contains(t, open.Error.Reason, "--coding-sandbox allows none")
	assert.Contains(t, open.Error.Reason, "Remove none from --coding-sandbox")
	_, err := f.store.Get(context.Background(), "p.n1")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was placed or recorded: %v", err)
}

// An uncredentialed workspace opens on the same node.
func TestAnUncredentialedOpenWorksOnANodeThatAllowsNoSandbox(t *testing.T) {
	f := newShellFixture(t, nil, hosts{})
	f.set.s.Sandbox = coding.SandboxAuto
	open := f.call(t, "p.n2", "open", map[string]any{"repo": "app", "name": "n2"})
	require.Nil(t, open.Error, "%+v", open.Error)
}

// A node that does not allow none opens a credentialed confined workspace
// and pushes from it, as before.
func TestACredentialedOpenWorksOnANodeThatDoesNotAllowNoSandbox(t *testing.T) {
	f := newShellFixtureAllowing(t, secretsMap{"gh": "tok-1234"}, hosts{}, sandbox.Seatbelt, sandbox.Bubblewrap)
	repo := f.set.s.Repos["app"]
	repo.Auth = "secret:gh"
	f.set.s.Repos["app"] = repo
	f.set.s.Sandbox = coding.SandboxAuto
	open := f.call(t, "p.n3", "open", map[string]any{"repo": "app", "name": "n3"})
	require.Nil(t, open.Error, "%+v", open.Error)
}

// A push is refused on a node that allows none for a credentialed
// workspace opened before the flag changed (the row is built directly).
func TestAPushIsRefusedOnANodeThatAllowsNoSandboxWithACredential(t *testing.T) {
	ctx := context.Background()
	f := newShellFixture(t, secretsMap{"gh": "tok-1234"}, hosts{})
	openShell(t, f, "p.n4", coding.SandboxAuto)
	w, err := f.store.Get(ctx, "p.n4")
	require.NoError(t, err)
	p := coding.PolicyOf(w)
	p.Repo.Auth = "secret:gh"
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	w.Policy = raw
	require.NoError(t, f.store.Delete(ctx, "p.n4"))
	_, _, err = f.store.Create(ctx, w)
	require.NoError(t, err)

	push := f.call(t, "p.n4", "push", nil)
	require.NotNil(t, push.Error)
	assert.Equal(t, coding.CodeNodeUnconfined, push.Error.Code)
}

// coding.env's secret references are resolved into a command's environment,
// readable by any process of the node's user: on a node that allows none a
// workspace holding one is refused as a credentialed one is, with no repo auth.
func TestAnEnvSecretReferenceIsRefusedOnANodeThatAllowsNoSandbox(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"secret": {"NPM_TOKEN": "secret:npm"},
		"${}":    {"TOKEN": "${NPM_TOKEN}"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newShellFixture(t, secretsMap{"npm": "tok-1"}, hosts{})
			f.set.s.Sandbox = coding.SandboxAuto
			f.set.s.Env = env
			open := f.call(t, "p.e1", "open", map[string]any{"repo": "app", "name": "e1"})
			require.NotNil(t, open.Error)
			assert.Equal(t, coding.CodeNodeUnconfined, open.Error.Code)
			assert.Contains(t, open.Error.Reason, "coding.env")
			_, err := f.store.Get(context.Background(), "p.e1")
			assert.True(t, domain.HasCode(err, "not_found"), "nothing was placed or recorded: %v", err)
		})
	}
}

// coding.env holding only literals is no credential.
func TestEnvLiteralsOpenOnANodeThatAllowsNoSandbox(t *testing.T) {
	f := newShellFixture(t, nil, hosts{})
	f.set.s.Sandbox = coding.SandboxAuto
	f.set.s.Env = map[string]string{"MODE": "test"}
	open := f.call(t, "p.e2", "open", map[string]any{"repo": "app", "name": "e2"})
	require.Nil(t, open.Error, "%+v", open.Error)
}

// A node whose sandboxes are unknown (none handed in) fails closed.
func TestACredentialedOpenAndPushAreRefusedOnANodeWithUnknownSandboxes(t *testing.T) {
	f := newShellFixtureAllowing(t, secretsMap{"gh": "tok"}, hosts{}) // no sandbox node
	repo := f.set.s.Repos["app"]
	repo.Auth = "secret:gh"
	f.set.s.Repos["app"] = repo
	open := f.call(t, "p.u1", "open", map[string]any{"repo": "app", "name": "u1"})
	require.NotNil(t, open.Error)
	assert.Equal(t, coding.CodeNodeUnconfined, open.Error.Code)
	assert.Contains(t, open.Error.Reason, "sandboxes are unknown")

	// and a row that holds a credential never pushes
	ctx := context.Background()
	f2 := newShellFixtureAllowing(t, secretsMap{"gh": "tok"}, hosts{})
	f2.set.s.Sandbox = coding.SandboxAuto
	o := f2.call(t, "p.u2", "open", map[string]any{"repo": "app", "name": "u2"})
	require.Nil(t, o.Error, "%+v", o.Error)
	w, err := f2.store.Get(ctx, "p.u2")
	require.NoError(t, err)
	p := coding.PolicyOf(w)
	p.Repo.Auth = "secret:gh"
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	w.Policy = raw
	require.NoError(t, f2.store.Delete(ctx, "p.u2"))
	_, _, err = f2.store.Create(ctx, w)
	require.NoError(t, err)
	push := f2.call(t, "p.u2", "push", nil)
	require.NotNil(t, push.Error)
	assert.Equal(t, coding.CodeNodeUnconfined, push.Error.Code)
}

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// arbor run over the example app with the echo engine: the task is
// answered, the boot greeting is not mistaken for the answer, streamed text
// is not printed twice, and the run exits 0.
func TestRunAnswersTheTaskAndExitsByIt(t *testing.T) {
	var out bytes.Buffer
	r := &runner{cfg: &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-test", LeaseTTL: 5 * time.Second}}, out: &out, errOut: &bytes.Buffer{}}
	res, err := r.run(context.Background(), runSpec{
		path: "../examples/care-ts", settings: "../examples/care.settings.yaml", task: "hello there",
		identity: domain.Anonymous(), until: "reply", timeout: 20 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.exit)
	assert.Equal(t, "echo: hello there", res.Reply)
	assert.Equal(t, "care", res.App)
	assert.NotEmpty(t, res.SessionID)
	assert.NotEmpty(t, res.Entry)
	assert.Equal(t, "hello from care:front:0.1.0-dev.1\necho: hello there\n", out.String(), "the greeting, then the answer, each once")
}

func TestRunUntilClosedTimesOut(t *testing.T) {
	var out bytes.Buffer
	r := &runner{cfg: &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-test", LeaseTTL: 5 * time.Second}}, out: &out, errOut: &bytes.Buffer{}, quiet: true}
	res, err := r.run(context.Background(), runSpec{
		path: "../examples/care-ts", settings: "../examples/care.settings.yaml", task: "hi",
		identity: domain.Anonymous(), until: "closed", timeout: 700 * time.Millisecond,
	})
	require.NoError(t, err)
	assert.True(t, res.TimedOut, "a chat app never closes on its own")
	assert.Equal(t, exitTimeout, res.exit)
	assert.Equal(t, "echo: hi", res.Reply, "what was answered is still reported")
	assert.Equal(t, "echo: hi\n", out.String(), "--quiet prints the final reply alone")
}

func TestRunBuildsATypeScriptAppInProcess(t *testing.T) {
	var out bytes.Buffer
	r := &runner{cfg: &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-test", LeaseTTL: 5 * time.Second}}, out: &out, errOut: &bytes.Buffer{}, quiet: true}
	res, err := r.run(context.Background(), runSpec{
		path: "../examples/care-ts", entry: "app.ts", settings: "../examples/care.settings.yaml", task: "ping",
		identity: domain.Anonymous(), until: "reply", timeout: 40 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.exit)
	assert.True(t, strings.HasPrefix(res.Reply, "echo: "), res.Reply)
}

// arbor run takes sources only: a manifest file (or any non-.ts file) is
// refused before anything is built. (It used to read examples/care.json or a
// build directory as a prebuilt bundle.)
func TestRunTakesSourcesOnly(t *testing.T) {
	r := &runner{cfg: &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Behavior: "echo", Secret: "test", NodeID: "run-test"}}, out: &bytes.Buffer{}, errOut: &bytes.Buffer{}}
	_, err := r.run(context.Background(), runSpec{path: "../examples/care.settings.yaml", identity: domain.Anonymous(), until: "reply", timeout: time.Second})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// The audience set is open (model.md §4): --as takes any well-formed
// audience, with what the default scope table gives it; a malformed one is
// refused.
func TestRunTakesAnyWellFormedAudience(t *testing.T) {
	_, err := runIdentity("Robot!")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	id, err := runIdentity("employee")
	require.NoError(t, err)
	assert.Equal(t, domain.AudienceEmployee, id.Audience)
	assert.Equal(t, domain.CallerOperator, domain.KindOf(id, false), "employee is a default operator audience")
	dm, err := runIdentity("dm")
	require.NoError(t, err)
	assert.Equal(t, domain.Audience("dm"), dm.Audience)
	assert.ElementsMatch(t, auth.UserScopes(), dm.Scopes, "an unmapped audience holds the user scopes only")
	anon, err := runIdentity("anonymous")
	require.NoError(t, err)
	assert.Equal(t, domain.Anonymous(), anon)
}

// --input values are the session's inputs: the params object the node
// reads them from is the inputs themselves (usecase.CreateSession), not a
// wrapper. A required input missing refuses the session, so a wrapped
// object would fail this run.
func TestRunPassesInputsAsTheSessionsParams(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(`import { actor, bundle, isMessage } from '@arbor/sdk';
const front = actor('front').wake('chat').receive((ctx, batch) => {
  for (const m of batch) if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'hi ' + String(ctx.session.inputs.name) });
});
export default bundle({ app: 'greeter', roots: [front], session: { exposed: [front] }, inputs: { name: { type: 'string', required: true } } });
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("name: greeter\nrole: {user: [anonymous]}\n"), 0o644))
	var out bytes.Buffer
	r := &runner{cfg: &cliConfig{Config: arbor.Config{SDK: buildtest.SDK(t), Behavior: "script", Secret: "test", NodeID: "run-test", LeaseTTL: 5 * time.Second}}, out: &out, errOut: &bytes.Buffer{}, quiet: true}
	res, err := r.run(context.Background(), runSpec{
		path: dir, entry: "app.ts", settings: filepath.Join(dir, "settings.yaml"), task: "hello",
		inputs: map[string]string{"name": "Ana"}, identity: domain.Anonymous(), until: "reply", timeout: 40 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.exit)
	assert.Equal(t, "hi Ana", res.Reply)
}

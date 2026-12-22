package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// runArbor runs the arbor binary's command tree on args with stdin, and
// returns what it printed on stdout and stderr and its error.
func runArbor(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	root := newRoot()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// mustArbor is runArbor that fails the test on an error.
func mustArbor(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := runArbor(t, "", args...)
	require.NoError(t, err, "arbor %s\nstdout: %s\nstderr: %s", strings.Join(args, " "), out, errOut)
	return out
}

// newProject points HOME at a temporary directory (so nothing reads or
// writes the real ~/.arbor), runs arbor init --name name in another, and
// makes the project the working directory. It returns the project's
// directory and the home.
func newProject(t *testing.T, name string) (dir, home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	parent := t.TempDir()
	t.Chdir(parent)
	mustArbor(t, "init", "--name", name)
	dir = filepath.Join(parent, name)
	t.Chdir(dir)
	return dir, home
}

// operatorToken is a token an arbortest node takes from an operator who
// may publish and talk to sessions.
func operatorToken(n *arbortest.Node) string {
	return n.Identity("dev", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeSessionsCreate,
		domain.ScopeSessionsRead, domain.ScopeSessionsWrite).Token
}

// addEnv adds environment name at node n to the project and stores an
// operator token for it, as a builder does once per environment.
func addEnv(t *testing.T, name string, n *arbortest.Node) {
	t.Helper()
	mustArbor(t, "env", "set", "--name", name, "--host", n.URL())
	_, errOut, err := runArbor(t, operatorToken(n), "env", "login", "--env", name, "--token-stdin")
	require.NoError(t, err, errOut)
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}

// kick wakes n's claim loop until the test ends: the harness's clock does
// not move by itself, and a CLI command that waits on a reply needs the
// node to claim the actor.
func kick(t *testing.T, n *arbortest.Node) {
	ctx, stop := context.WithCancel(n.Ctx)
	t.Cleanup(stop)
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				n.Kick()
			}
		}
	}()
}

// freePort is a port nothing listens on, for a command that binds it
// itself and for a test that runs such a command more than once on the
// same number. It is chosen below the kernel's ephemeral range (32768 and
// up on Linux, 49152 and up on macOS), never by binding :0: a port the
// kernel handed out and took back is one it may hand to a neighbour's :0
// listener (every httptest server of the packages running beside this
// one) between two of the test's runs, and the second bind then fails
// with "address already in use". The probe starts at a different place in
// each process and never gives the same port twice in one.
func freePort(t *testing.T) int {
	t.Helper()
	const lo, span = 20000, 10000
	start := (os.Getpid()*7919 + int(freePorts.next.Add(1))*131) % span
	for i := 0; i < span; i++ {
		port := lo + (start+i)%span
		if _, taken := freePorts.given.LoadOrStore(port, true); taken {
			continue
		}
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			continue
		}
		require.NoError(t, ln.Close())
		return port
	}
	t.Fatalf("no port between %d and %d is free", lo, lo+span)
	return 0
}

// freePorts is what freePort has handed out in this process.
var freePorts struct {
	next  atomic.Int64
	given sync.Map
}

// ---- init ------------------------------------------------------------------

func TestInitWritesAProjectThatBuildsOnTheNode(t *testing.T) {
	dir, _ := newProject(t, "hello")

	var project map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(readFile(t, filepath.Join(dir, "arbor.yaml"))), &project))
	assert.Equal(t, "hello", project["name"])
	assert.Equal(t, "@arbor", project["scope"])
	assert.Contains(t, project, "defaults")

	var pkg map[string]any
	require.NoError(t, json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "package.json"))), &pkg))
	assert.Equal(t, "0.1.0", pkg["version"])
	assert.Equal(t, true, pkg["private"])
	assert.NotContains(t, pkg, "devDependencies", "the SDK is the node's: nothing to install")
	assert.NotContains(t, pkg, "dependencies")

	assert.FileExists(t, filepath.Join(dir, "app.ts"))
	assert.FileExists(t, filepath.Join(dir, "prompts", ".gitkeep"))
	assert.FileExists(t, filepath.Join(dir, "README.md"))
	ignore := readFile(t, filepath.Join(dir, ".gitignore"))
	for _, want := range []string{".arbor/", ".npmrc.*", "node_modules/"} {
		assert.Contains(t, ignore, want)
	}

	// the scaffold is an app the node builds and runs: a plain actor replies
	n := arbortest.New(t)
	app := n.PublishDir(dir)
	assert.Equal(t, "hello", app)
	dev := n.Identity("dev", domain.AudienceEmployee)
	ses := n.OpenAs(dev, app, nil)
	n.Say(ses.Session.ID, "greeter", "hi", dev)
	r := n.WaitLedger(ses.Session.ID, func(r usecaseLedger) bool { return strings.Contains(arbortest.Dump(r), "hello: hi") })
	assert.Contains(t, arbortest.Dump(r), "hello: hi")

	// a directory that is not empty is refused, unless --force
	t.Chdir(filepath.Dir(dir))
	_, _, err := runArbor(t, "", "init", "--name", "hello")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict"), "%v", err)
	assert.Equal(t, 5, ExitCode(err))
	mustArbor(t, "init", "--name", "hello", "--force")

	// --dir . writes into the working directory; a name that cannot be an
	// app's is refused before anything is written
	here := t.TempDir()
	t.Chdir(here)
	out := mustArbor(t, "init", "--name", "other", "--dir", ".", "--json")
	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.Contains(t, res["files"], "arbor.yaml")
	assert.FileExists(t, filepath.Join(here, "app.ts"))
	_, _, err = runArbor(t, "", "init", "--name", "Not An App", "--dir", t.TempDir())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	// the one rule for every app's name (domain.CheckAppName), in its words
	for _, bad := range []string{"x", "ab", strings.Repeat("a", 31), "abc-", "ab--c", "a.bc", "a_bc", "9abc"} {
		empty := t.TempDir()
		_, _, err = runArbor(t, "", "init", "--name", bad, "--dir", empty)
		require.Error(t, err, bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", bad, err)
		assert.Equal(t, domain.AppNameRule, domain.As(err).Reason, bad)
		require.Len(t, domain.As(err).Details, 1, bad)
		assert.Equal(t, "app", domain.As(err).Details[0].Field, bad)
		entries, _ := os.ReadDir(empty)
		assert.Empty(t, entries, "%s: nothing written", bad)
	}
	mustArbor(t, "init", "--name", strings.Repeat("a", 30), "--dir", t.TempDir())
}

// ---- env -------------------------------------------------------------------

func TestEnvAddListLoginAndToken(t *testing.T) {
	dir, home := newProject(t, "hello")
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbortestConfig) { c.Auth = "users,jwt" }))

	mustArbor(t, "env", "set", "--name", "test", "--host", n.URL())
	assert.Contains(t, readFile(t, filepath.Join(dir, "arbor.yaml")), n.URL())
	_, _, err := runArbor(t, "", "env", "set", "--name", "local", "--host", "https://x.example")
	assert.True(t, domain.HasCode(err, "req.invalid"), "local is the dev node's, never listed: %v", err)

	// redeem an invite: the token lands under the home, never in the project
	inv, err := n.App.InviteIdentity.Do(domain.WithIdentity(n.Ctx, arbortest.Service), inviteCmd("ci", domain.AudienceEmployee))
	require.NoError(t, err)
	out := mustArbor(t, "env", "login", "--env", "test", "--code", inv.Code)
	assert.Contains(t, out, "ci")
	tokFile := filepath.Join(home, ".arbor", "envs", "hello", "test", "token")
	st, err := os.Stat(tokFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	token := strings.TrimSpace(readFile(t, tokFile))
	require.NotEmpty(t, token)
	assert.Equal(t, token, strings.TrimSpace(mustArbor(t, "env", "token", "--env", "test")))
	assertNoFileHolds(t, dir, token)

	var list []map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "env", "list", "--json")), &list))
	require.Len(t, list, 2)
	assert.Equal(t, "local", list[0]["name"])
	assert.Equal(t, "http://127.0.0.1:8787", list[0]["host"])
	assert.Equal(t, "test", list[1]["name"])
	assert.Equal(t, n.URL(), list[1]["host"])
	assert.Equal(t, true, list[1]["token"])

	// a pasted token is checked against the node and stored
	pasted := operatorToken(n)
	out, errOut, err := runArbor(t, pasted+"\n", "env", "login", "--env", "test", "--token-stdin", "--json")
	require.NoError(t, err, errOut)
	var me map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &me))
	assert.Equal(t, "dev", me["subject"])
	assert.Equal(t, pasted, strings.TrimSpace(readFile(t, tokFile)))

	// a token the node refuses is not stored
	_, _, err = runArbor(t, "not-a-token\n", "env", "login", "--env", "test", "--token-stdin")
	assert.True(t, domain.HasCode(err, "auth"), "%v", err)
	assert.Equal(t, pasted, strings.TrimSpace(readFile(t, tokFile)))

	_, _, err = runArbor(t, "", "env", "token", "--env", "prod")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// A token bound to a partition (the partition claim) says so when it logs
// in, so whoever stored it knows where it stands.
func TestEnvLoginShowsThePartitionClaim(t *testing.T) {
	newProject(t, "hello")
	n := arbortest.New(t)
	mustArbor(t, "env", "set", "--name", "test", "--host", n.URL())
	bound := n.IdentityIn("acme", "bff-1", domain.AudienceEmployee).Token

	out, errOut, err := runArbor(t, bound+"\n", "env", "login", "--env", "test", "--token-stdin", "--json")
	require.NoError(t, err, errOut)
	var me map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &me))
	assert.Equal(t, "acme", me["partition"])

	out, errOut, err = runArbor(t, bound+"\n", "env", "login", "--env", "test", "--token-stdin")
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "bound to partition acme")

	out, errOut, err = runArbor(t, n.Identity("free", domain.AudienceEmployee).Token+"\n", "env", "login", "--env", "test", "--token-stdin", "--json")
	require.NoError(t, err, errOut)
	assert.NotContains(t, out, "partition")
}

// A token the node reads as an outside identity (docs/2026-11-11-design-identity.md
// §8) says where it was signed in and who it is, with its name or without;
// --json carries the same fields.
func TestEnvLoginNamesAnOutsideIdentitysIssuer(t *testing.T) {
	newProject(t, "hello")
	iss := arbortest.ServeIssuer(t, "apps: [helpdesk]\nsubject:\n  kinds:\n    \"user:\": member\nname: name\n")
	n := arbortest.New(t, arbortest.WithIssuer(iss))
	n.AwaitIssuer()
	mustArbor(t, "env", "set", "--name", "test", "--host", n.URL())
	const sub = "user:95c9b1d2-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	named := iss.Token(t, iss.Claims(n.Clock.Now(), sub, "helpdesk", map[string]any{"name": "Ada Lovelace"}))
	bare := iss.Token(t, iss.Claims(n.Clock.Now(), sub, "helpdesk", nil))

	out, errOut, err := runArbor(t, named+"\n", "env", "login", "--env", "test", "--token-stdin")
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "signed in at "+iss.URL+" as Ada Lovelace ("+sub+")")
	assert.NotContains(t, out, "logged in as")

	out, errOut, err = runArbor(t, bare+"\n", "env", "login", "--env", "test", "--token-stdin")
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "signed in at "+iss.URL+" as "+sub)
	assert.NotContains(t, out, "(")

	out, errOut, err = runArbor(t, named+"\n", "env", "login", "--env", "test", "--token-stdin", "--json")
	require.NoError(t, err, errOut)
	var me map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &me))
	assert.Equal(t, iss.URL, me["issuer"])
	assert.Equal(t, "Ada Lovelace", me["name"])
	assert.Equal(t, sub, me["subject"])

	// the node's own token keeps its words, and its --json no issuer
	out, errOut, err = runArbor(t, operatorToken(n)+"\n", "env", "login", "--env", "test", "--token-stdin")
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "logged in as dev, audience employee")
	out, errOut, err = runArbor(t, operatorToken(n)+"\n", "env", "login", "--env", "test", "--token-stdin", "--json")
	require.NoError(t, err, errOut)
	assert.NotContains(t, out, "issuer")
}

// assertNoFileHolds fails when any file under dir contains s.
func assertNoFileHolds(t *testing.T, dir, s string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		assert.NotContains(t, string(raw), s, "%s holds a secret", p)
		return nil
	}))
}

// ---- dev ---------------------------------------------------------------------

func TestDevWatchOnceStartsTheLocalNodeAndPublishesAPrerelease(t *testing.T) {
	dir, home := newProject(t, "hello")
	port := freePort(t)
	t.Setenv(devPortEnv, "")

	out, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(port))
	require.NoError(t, err, "stdout: %s\nstderr: %s", out, errOut)
	host := "http://127.0.0.1:" + strconv.Itoa(port)
	assert.Contains(t, out, "hello@0.1.0-dev.1")
	assert.Contains(t, out, "App: "+host+"/ui/apps/hello")
	assert.Contains(t, out, "Package: @arbor/hello@0.1.0-dev.1")
	assert.Contains(t, out, "Registry: "+host+"/npm/")
	assert.Contains(t, errOut, ".npmrc", "the project's .npmrc does not map @arbor to this node yet")
	assert.Equal(t, strconv.Itoa(port), strings.TrimSpace(readFile(t, filepath.Join(dir, ".arbor", "port"))), "the port is remembered")
	assert.FileExists(t, filepath.Join(home, ".arbor", "projects", "hello", "arbor.db"), "the local node's data is the project's, under the home")

	// with the mapping in place there is nothing to warn about; the
	// second build of unchanged sources is the same prerelease
	// (dev watch never reads .arbor/port: ARBOR_DEV_PORT names the port again)
	mustArbor(t, "npm", "setup")
	t.Setenv(devPortEnv, strconv.Itoa(port))
	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--json")
	require.NoError(t, err, errOut)
	assert.NotContains(t, errOut, ".npmrc")
	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.Equal(t, "0.1.0-dev.1", res["version"])
	assert.Equal(t, host+"/ui/apps/hello", res["app_url"])

	// a build that fails prints its diagnostics and publishes nothing
	writeFile(t, filepath.Join(dir, "app.ts"), "export default nope(;\n")
	_, errOut, err = runArbor(t, "", "dev", "watch", "--once")
	require.Error(t, err)
	assert.Contains(t, errOut, "app.ts:")

	// reset deletes the local node's data
	mustArbor(t, "dev", "reset", "--yes")
	assert.NoDirExists(t, filepath.Join(home, ".arbor", "projects", "hello"))
	assert.NoFileExists(t, filepath.Join(dir, ".arbor", "port"), "reset removes the stale port")
}

// ---- deploy, release, settings -------------------------------------------------

func TestDeployReleasesThePackageVersionAndRefusesWhatTheRulesRefuse(t *testing.T) {
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)

	out := mustArbor(t, "deploy", "--env", "test")
	assert.Contains(t, out, "hello@0.1.0")
	assert.Contains(t, out, "revision 1")
	assert.Contains(t, out, "latest -> 1")
	assert.Contains(t, out, "@arbor/hello@0.1.0")

	// the same sources again reuse the release
	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "deploy", "--env", "test", "--json")), &res))
	assert.Equal(t, "0.1.0", res["version"])
	assert.Equal(t, true, res["reused"])

	// other sources under a released version are refused
	app := readFile(t, filepath.Join(dir, "app.ts"))
	writeFile(t, filepath.Join(dir, "app.ts"), strings.Replace(app, "hello: ", "hi there: ", 1))
	_, errOut, err := runArbor(t, "", "deploy", "--env", "test")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.version_taken"), "%v", err)
	assert.Equal(t, 5, ExitCode(err))
	assert.Contains(t, errOut+err.Error(), "0.1.0")
	assert.Contains(t, errOut, "Set package.json's version to 0.1.1", "the refusal names the next patch: the contract is unchanged")

	// other sources that also change the contract, under the taken version:
	// the one refusal names the next line
	changed := strings.Replace(strings.Replace(app,
		"export default bundle({ app: 'hello', roots: [greeter], session: { exposed: [greeter] }",
		"const second = actor('second', { state: {} }).wake('chat').receive(() => {});\nexport default bundle({ app: 'hello', roots: [greeter, second], session: { exposed: [greeter] }", 1),
		"hello: ", "hi there: ", 1)
	writeFile(t, filepath.Join(dir, "app.ts"), changed)
	_, errOut, err = runArbor(t, "", "deploy", "--env", "test")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.version_taken"), "%v", err)
	assert.Contains(t, errOut, "Set package.json's version to 0.2.0", "the contract changed: the next line, in the same refusal")
	assert.Contains(t, errOut, "second", "the declarations that changed")

	// a contract change within a version's line names the next line
	writeFile(t, filepath.Join(dir, "package.json"), `{"name": "hello", "version": "0.1.1", "private": true}`+"\n")
	writeFile(t, filepath.Join(dir, "app.ts"), strings.Replace(strings.Replace(app,
		"export default bundle({ app: 'hello', roots: [greeter], session: { exposed: [greeter] }",
		"const second = actor('second', { state: {} }).wake('chat').receive(() => {});\nexport default bundle({ app: 'hello', roots: [greeter, second], session: { exposed: [greeter] }", 1),
		"hello: ", "hi there: ", 1))
	_, errOut, err = runArbor(t, "", "deploy", "--env", "test")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.contract_changed"), "%v", err)
	assert.Contains(t, errOut, "0.2.0", "the version to release it as")
	assert.Contains(t, errOut, "second", "the declarations that changed")

	// a release whose revision the environment cannot satisfy yet: the
	// release lands, the revision waits for the environment's value
	writeFile(t, filepath.Join(dir, "package.json"), `{"name": "hello", "version": "0.2.0", "private": true}`+"\n")
	writeFile(t, filepath.Join(dir, "app.ts"), strings.Replace(readFile(t, filepath.Join(dir, "app.ts")),
		"session: { exposed: [greeter] }", "session: { exposed: [greeter] }, vars: { GREETING: 'string' }", 1))
	_, errOut, err = runArbor(t, "", "deploy", "--env", "test")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, 2, ExitCode(err))
	assert.Contains(t, errOut, "hello@0.2.0", "the release happened")
	assert.Contains(t, errOut, "Set it once for this environment: `arbor settings set var.GREETING=<value> --env test`, then `arbor draft publish --env test`")

	// the value is staged into the draft with the newest release, and the
	// review printed; nothing is published until arbor draft publish
	out = mustArbor(t, "settings", "set", "var.GREETING=hey", "--env", "test")
	assert.Contains(t, out, `var.GREETING: unset → "hey"`)
	assert.Contains(t, out, "release: 0.1.0 → 0.2.0", "the newest release staged with it")
	assert.Contains(t, out, "arbor draft review --env test", "the hint names the draft's own commands")
	assert.Contains(t, out, "arbor draft publish --env test")
	assert.NotContains(t, out, "revision 2")
	var draft map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "set", "var.GREETING=hey", "--env", "test", "--json")), &draft))
	assert.Equal(t, "0.2.0", draft["draft"].(map[string]any)["release"])
	assert.NotEmpty(t, draft["review"].(map[string]any)["changes"])
	for _, gone := range []string{"--publish", "--override"} {
		_, _, err = runArbor(t, "", "settings", "set", "var.GREETING=hey", "--env", "test", gone)
		assert.Error(t, err, "settings set %s is gone: a wider write is its own command", gone)
	}
	out = mustArbor(t, "draft", "review", "--env", "test")
	assert.Contains(t, out, `var.GREETING: unset → "hey"`, "the draft's review by key")
	var review map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "draft", "review", "--env", "test", "--json")), &review))
	assert.NotEmpty(t, review["changes"], "--json: the route's body")
	out = mustArbor(t, "draft", "publish", "--env", "test")
	assert.Contains(t, out, "revision 2 (bundle hello@0.2.0) - published")
	assert.Contains(t, out, "latest -> 2")
	var env map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "get", "--env", "test", "--kind", "overrides", "--json")), &env))
	assert.Equal(t, map[string]any{"GREETING": "hey"}, env["doc"].(map[string]any)["var"], "a published draft writes the overrides")
	assert.Equal(t, "hey\n", mustArbor(t, "settings", "get", "var.GREETING", "--env", "test"), "one key's value")
	_, _, err = runArbor(t, "", "draft", "get", "--env", "test")
	assert.True(t, domain.HasCode(err, "not_found"), "published: no draft pending: %v", err)

	// several keys at once; key= removes one, as --null does
	mustArbor(t, "settings", "set", "app.budget.session_micros=42", "var.GREETING=hi", "--env", "test", "--note", "two keys")
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "draft", "get", "--env", "test", "--json")), &got))
	assert.Equal(t, "two keys", got["note"], "--note is the draft's note")
	var pub map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "draft", "publish", "--env", "test", "--json")), &pub))
	assert.Equal(t, float64(3), pub["revision"].(map[string]any)["number"], "--json: the route's body")
	assert.Equal(t, "42\n", mustArbor(t, "settings", "get", "app.budget.session_micros", "--env", "test"))
	assert.JSONEq(t, `{"session_micros":42}`, mustArbor(t, "settings", "get", "app.budget", "--env", "test", "--json"), "a key's subtree")
	assert.Equal(t, "hi\n", mustArbor(t, "settings", "get", "var.GREETING", "--env", "test"))
	mustArbor(t, "settings", "set", "app.budget.session_micros=", "--env", "test")
	mustArbor(t, "draft", "publish", "--env", "test")
	_, _, err = runArbor(t, "", "settings", "get", "app.budget.session_micros", "--env", "test")
	assert.True(t, domain.HasCode(err, "not_found.setting"), "%v", err)
	out = mustArbor(t, "settings", "set", "--null", "var.GREETING", "--env", "test")
	assert.Contains(t, out, `var.GREETING: "hi" → unset`)
	out = mustArbor(t, "draft", "discard", "--env", "test", "--yes")
	assert.Contains(t, out, "discarded")
	var gone map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "draft", "discard", "--env", "test", "--yes", "--json")), &gone))
	assert.Equal(t, false, gone["discarded"], "nothing left to discard")
	_, _, err = runArbor(t, "", "settings", "set", "var.GREETING", "--env", "test")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a key without a value: %v", err)

	// an override, written directly without the draft, then removed again
	out = mustArbor(t, "settings", "override", "app.budget.session_micros=42", "--env", "test")
	assert.Contains(t, out, "an override")
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "get", "--env", "test", "--kind", "overrides", "--json")), &env))
	assert.Equal(t, map[string]any{"session_micros": float64(42)}, env["doc"].(map[string]any)["app"].(map[string]any)["budget"], "a value that parses as JSON is JSON")
	var ov map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "override", "--null", "app.budget.session_micros", "--env", "test", "--json")), &ov))
	assert.NotContains(t, ov["doc"], "app", "--json: the document as written; removing the last key removes the objects it leaves empty")
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "get", "--env", "test", "--kind", "overrides", "--json")), &env))
	assert.NotContains(t, env["doc"], "app", "removing the last key removes the objects it leaves empty")
	_, _, err = runArbor(t, "", "draft", "get", "--env", "test")
	assert.True(t, domain.HasCode(err, "not_found"), "an override stages nothing: %v", err)
	var eff map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "get", "--env", "test", "--json")), &eff))
	assert.Equal(t, "hi", eff["var"].(map[string]any)["GREETING"], "effective: the three documents merged")
}

func TestDeployPromotesAReleaseByReference(t *testing.T) {
	_, _ = newProject(t, "hello")
	test, prod := arbortest.New(t), arbortest.New(t)
	addEnv(t, "test", test)
	addEnv(t, "prod", prod)
	mustArbor(t, "deploy", "--env", "test")

	out := mustArbor(t, "deploy", "--env", "prod", "--release", "0.1.0", "--from", "test")
	assert.Contains(t, out, "hello@0.1.0")
	assert.Contains(t, out, "revision 1")
	var origin, promoted map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "deploy", "--env", "test", "--json")), &origin))
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "deploy", "--env", "prod", "--release", "0.1.0", "--from", "test", "--json")), &promoted))
	assert.Equal(t, origin["digest"], promoted["digest"], "the same build on both nodes")
	assert.Equal(t, true, promoted["reused"])

	// --no-publish releases without a revision
	_, _, err := runArbor(t, "", "deploy", "--env", "prod", "--release", "9.9.9", "--from", "test")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// arbor label set moves a label, and arbor ingress set moves an ingress as
// a one-change draft it publishes (docs/2026-10-23-design-ingress.md §6): created when
// the app has none of the name, its target, kind and visibility as the
// flags say, what the flags leave out kept; refused while a draft is
// pending. arbor release moves nothing: it is the release's noun alone.
func TestLabelSetAndIngressSetMoveWhatNewSessionsGet(t *testing.T) {
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	mustArbor(t, "deploy", "--env", "test")
	writeFile(t, filepath.Join(dir, "package.json"), `{"name": "hello", "version": "0.1.1", "private": true}`+"\n")
	writeFile(t, filepath.Join(dir, "app.ts"), strings.Replace(readFile(t, filepath.Join(dir, "app.ts")), "hello: ", "hi: ", 1))
	out := mustArbor(t, "deploy", "--env", "test", "--no-label")
	assert.Contains(t, out, "revision 2")
	assert.NotContains(t, out, "latest -> 2")

	out = mustArbor(t, "label", "set", "canary", "--env", "test", "--revision", "2")
	assert.Contains(t, out, "test: canary -> revision 2")
	out = mustArbor(t, "ingress", "set", "prod", "--env", "test", "--split", "latest=90,canary=10", "--note", "ramp")
	assert.Contains(t, out, "test: ingress prod -> split latest=90, canary=10 · http · public")
	in, err := n.App.Stores.Catalog.GetIngress(n.Ctx, "hello", "prod")
	require.NoError(t, err)
	assert.Equal(t, catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Label: "latest", Weight: 90}, {Label: "canary", Weight: 10}}}, in.Target)
	assert.Equal(t, "ramp", in.Note)
	assert.True(t, in.Public, "a new ingress is public")

	var moved map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "ingress", "set", "prod", "--env", "test", "--revision", "1", "--private", "--json")), &moved))
	assert.Equal(t, map[string]any{"kind": "revision", "revision": float64(1)}, moved["target"])
	assert.Equal(t, false, moved["public"])
	assert.Equal(t, "ramp", moved["note"], "what the flags leave out is kept")
	assert.Contains(t, moved, "effective", "the ingress as an operator reads it")
	log, err := n.App.Stores.Catalog.IngressLog(n.Ctx, "hello", "prod")
	require.NoError(t, err)
	assert.Len(t, log, 2, "each set a move in the log")
	_, err = n.App.GetDraft.Do(domain.WithIdentity(n.Ctx, arbortest.Service), "hello")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "the one-change draft is published: %v", err)

	_, _, err = runArbor(t, "", "ingress", "set", "prod", "--env", "test", "--revision", "2", "--label", "canary")
	assert.True(t, domain.HasCode(err, "req.invalid"), "one target: %v", err)
	_, _, err = runArbor(t, "", "ingress", "set", "prod", "--env", "test", "--note", "no target")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a target: %v", err)
	_, _, err = runArbor(t, "", "ingress", "set", "latest", "--env", "test", "--revision", "1")
	assert.True(t, domain.HasCode(err, "req.invalid"), "latest follows the label latest: %v", err)
	_, err = n.App.GetDraft.Do(domain.WithIdentity(n.Ctx, arbortest.Service), "hello")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "a refused set leaves no draft behind: %v", err)

	_, _, err = runArbor(t, "", "label", "set", "--env", "test", "--revision", "2")
	assert.Error(t, err, "label set has no default label")
	_, _, err = runArbor(t, "", "release", "--env", "test", "--label", "latest", "--revision", "2")
	assert.Error(t, err, "release moves nothing: it has no flags of its own")
	out = mustArbor(t, "label", "set", "latest", "--env", "test", "--revision", "2")
	assert.Contains(t, out, "test: latest -> revision 2")
	assert.Contains(t, out, "New sessions through the ingress latest get it.")
}

// ---- pull --------------------------------------------------------------------

func TestPullTurnsOverridesIntoDefaultsAndNeverPullsTheEnvironments(t *testing.T) {
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	mustArbor(t, "deploy", "--env", "test")

	// an operator's overrides: a var, a prompt from the store, a model
	// (environment-only) and a credential
	svc := domain.WithIdentity(n.Ctx, arbortest.Service)
	putPromptVersion(t, n, svc, "hello", "greeting", "Greet like a pirate.", "stable")
	putOverrides(t, n, svc, "hello", `{"var": {"TONE": "warm"}, "prompt": {"greeting": "store:greeting@stable"},
		"app": {"budget": {"session_micros": 42}}, "model": {"smart": {"api": "scripted", "model": "scripted-1", "base_url": "http://scripted.invalid", "api_key": "sk-secret-literal"}}}`)

	out := mustArbor(t, "pull", "--env", "test", "--dry-run")
	assert.Contains(t, out, "prompts/greeting.md")
	assert.NotContains(t, readFile(t, filepath.Join(dir, "arbor.yaml")), "TONE", "--dry-run writes nothing")

	out = mustArbor(t, "pull", "--env", "test")
	assert.Contains(t, out, "arbor.yaml")
	assert.Contains(t, out, "+")
	var project struct {
		Defaults map[string]any `yaml:"defaults"`
	}
	raw := readFile(t, filepath.Join(dir, "arbor.yaml"))
	require.NoError(t, yaml.Unmarshal([]byte(raw), &project))
	assert.Equal(t, map[string]any{"TONE": "warm"}, project.Defaults["var"])
	assert.Equal(t, map[string]any{"budget": map[string]any{"session_micros": 42}}, project.Defaults["app"])
	assert.NotContains(t, project.Defaults, "model", "a model's configuration lives in the environment only")
	assert.NotContains(t, project.Defaults, "prompt", "a pulled prompt is the bundle's file, not an override")
	assert.NotContains(t, raw, "sk-secret")
	assert.NotContains(t, raw, domain.Redacted)
	assert.Contains(t, project.Defaults, "role", "what the defaults had stays")
	assert.Contains(t, raw, "# The project", "comments outside what changed stay")
	assert.Equal(t, "Greet like a pirate.\n", readFile(t, filepath.Join(dir, "prompts", "greeting.md")))

	// the pulled defaults deploy (nothing environment-only travels); the
	// prompt file is a source, so the build is a new version
	writeFile(t, filepath.Join(dir, "package.json"), `{"name": "hello", "version": "0.1.1", "private": true}`+"\n")
	mustArbor(t, "deploy", "--env", "test")
	out = mustArbor(t, "pull", "--env", "test")
	assert.Contains(t, out, "no changes")
}

// ---- npm ---------------------------------------------------------------------

func TestNpmSetupWritesARegistryPerEnvironmentAndNoToken(t *testing.T) {
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)

	out := mustArbor(t, "npm", "setup")
	assert.Contains(t, out, "export ARBOR_NPM_TOKEN=$(arbor env token --env test)")
	assert.Contains(t, out, "lockfile")
	local := readFile(t, filepath.Join(dir, ".npmrc"))
	assert.Contains(t, local, "@arbor:registry=http://127.0.0.1:8787/npm/")
	assert.NotContains(t, local, "_authToken", "the local node trusts this machine")
	test := readFile(t, filepath.Join(dir, ".npmrc.test"))
	assert.Contains(t, test, "@arbor:registry="+n.URL()+"/npm/")
	assert.Contains(t, test, "//"+strings.TrimPrefix(n.URL(), "http://")+"/npm/:_authToken=${ARBOR_NPM_TOKEN}")
	tok := strings.TrimSpace(mustArbor(t, "env", "token", "--env", "test"))
	assertNoFileHolds(t, dir, tok)
}

// ---- session -----------------------------------------------------------------

func TestSessionOpenSendFollowFromTheShell(t *testing.T) {
	_, _ = newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	mustArbor(t, "deploy", "--env", "test")
	kick(t, n)

	out := mustArbor(t, "session", "open", "--env", "test")
	sid := strings.TrimSpace(out)
	require.NotEmpty(t, sid, "the session id alone on stdout")
	require.NotContains(t, sid, "\n")

	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "session", "send", "--env", "test", "--session", sid, "hi", "--json")), &sent))
	assert.NotEmpty(t, sent["message_id"])
	n.WaitLedger(sid, func(r usecaseLedger) bool { return strings.Contains(arbortest.Dump(r), "hello: hi") })

	out = mustArbor(t, "session", "follow", "--env", "test", "--session", sid, "--for", "300ms")
	assert.Contains(t, out, "hello: hi")
	assert.Contains(t, out, "greeter")
	out = mustArbor(t, "session", "follow", "--env", "test", "--session", sid, "--root", "greeter", "--for", "300ms", "--json")
	assert.Contains(t, out, `"hello: hi"`)

	var calls map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "session", "call", "list", "--env", "test", "--session", sid, "--json")), &calls))
	assert.Empty(t, calls["calls"])
	_, _, err := runArbor(t, "", "session", "call", "answer", "--env", "test", "--session", sid, "--call", "nope", "--result", "{}")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// arbor session artifact add stores a file in the session and prints its
// ref; arbor session send --artifact references it (repeatable), and the
// message lands with the refs; a ref the session does not hold is refused.
func TestSessionSendReferencesAStoredArtifact(t *testing.T) {
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	mustArbor(t, "deploy", "--env", "test")
	kick(t, n)
	sid := strings.TrimSpace(mustArbor(t, "session", "open", "--env", "test"))

	file := filepath.Join(dir, "brief.md")
	writeFile(t, file, "# The brief\n")
	var put struct {
		Ref, Mime string
		Bytes     int64
	}
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "session", "artifact", "add", "--env", "test", "--session", sid, file, "--json")), &put))
	assert.True(t, strings.HasPrefix(put.Ref, "art_"), put.Ref)
	assert.Equal(t, "text/markdown", put.Mime, "the mime from the file's extension")
	assert.EqualValues(t, 12, put.Bytes)
	out := mustArbor(t, "session", "artifact", "add", "--env", "test", "--session", sid, file, "--mime", "text/plain")
	assert.Contains(t, out, "art_", "the ref on stdout")

	mustArbor(t, "session", "send", "--env", "test", "--session", sid, "--artifact", put.Ref, "read", "this")
	n.WaitLedger(sid, func(r usecaseLedger) bool { return strings.Contains(arbortest.Dump(r), "hello: read this") })
	assert.Contains(t, arbortest.Dump(n.Ledger(sid)), put.Ref, "the message landed with the ref")

	_, _, err := runArbor(t, "", "session", "send", "--env", "test", "--session", sid, "--artifact", "art_nope", "hi")
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "%v", err)
}

// ---- docs and help -----------------------------------------------------------

// The documents live in the docs package, which only the binary's main
// imports and hands over (arbor.WithDocs): a command tree given none says
// so. What the shipped documents hold is tests/shipped's.
func TestDocsWithoutTheShippedDocumentsAreUnavailable(t *testing.T) {
	for _, args := range [][]string{{"docs", "list"}, {"docs", "get", "agent.md"}, {"docs", "search", "the local node"}} {
		_, _, err := runArbor(t, "", args...)
		assert.True(t, domain.HasCode(err, "unavailable.docs"), "%v: %v", args, err)
	}
}

func TestHelpGroupsTheCommandsAndTheOldOnesAreGone(t *testing.T) {
	out := mustArbor(t, "--help")
	for _, want := range []string{"Project:", "Node:", "Operator:"} {
		assert.Contains(t, out, want)
	}
	project := out[strings.Index(out, "Project:"):strings.Index(out, "Node:")]
	for _, c := range []string{"init", "env", "dev", "deploy", "release", "settings", "draft", "pull", "npm", "session", "docs"} {
		assert.Regexp(t, `\n  `+c+` `, project)
	}
	_, _, err := runArbor(t, "", "client", "session")
	assert.Error(t, err, "client is gone: its commands are session's")
	admin := mustArbor(t, "admin", "--help")
	for _, gone := range []string{"publish", "release", "build", "stats", "draft"} {
		assert.NotRegexp(t, `\n  `+gone+` `, admin, "admin %s is gone", gone)
	}
	assert.NotRegexp(t, `\n  fork `, mustArbor(t, "admin", "session", "--help"), "fork moved to session fork, no alias")
	sessionHelp := mustArbor(t, "session", "--help")
	for _, c := range []string{"fork", "replay", "compare"} {
		assert.Regexp(t, `\n  `+c+` `, sessionHelp, "session %s is the operator's loop", c)
	}
}

type (
	usecaseLedger   = usecase.ReadLedgerResult
	arbortestConfig = arbor.Config
)

func inviteCmd(name string, aud domain.Audience) usecase.InviteIdentityCmd {
	return usecase.InviteIdentityCmd{Name: name, Audience: aud}
}

// putPromptVersion stores text as a new version of prompt id of app and
// tags it.
func putPromptVersion(t *testing.T, n *arbortest.Node, ctx context.Context, app, id, text, tag string) {
	t.Helper()
	res, err := n.App.PutPrompt.Do(ctx, usecase.PutPromptCmd{App: app, ID: id, Text: text})
	require.NoError(t, err)
	_, err = n.App.TagPrompt.Do(ctx, usecase.TagPromptCmd{App: app, ID: id, Tag: tag, Version: res.Prompt.Version})
	require.NoError(t, err)
}

// putOverrides stores app's overrides document as an operator does.
func putOverrides(t *testing.T, n *arbortest.Node, ctx context.Context, app, doc string) {
	t.Helper()
	_, err := n.App.PutAppSettings.Do(ctx, usecase.PutAppSettingsCmd{App: app, Kind: catalog.SettingsOverrides, Doc: json.RawMessage(doc)})
	require.NoError(t, err)
}

// init writes AGENTS.md: a pointer at the shipped page (docs/agent.md),
// and only what the project owns: the app's name, where environments and
// tokens come from, and the permission recipe ready to paste. --force
// rewrites it like the other files, and .gitignore leaves it tracked.
func TestInitWritesAnAgentsFileThatPointsAtTheShippedPage(t *testing.T) {
	dir, _ := newProject(t, "hello")
	agents := readFile(t, filepath.Join(dir, "AGENTS.md"))
	assert.Contains(t, agents, "# hello")
	assert.Contains(t, agents, "arbor docs get docs/agent.md")
	assert.Contains(t, agents, "arbor env set")
	assert.Contains(t, agents, "~/.arbor/envs/hello/")
	assert.Contains(t, agents, permissionRecipe())
	assert.Contains(t, agents, `"Bash(arbor settings set:*)"`)
	assert.Contains(t, agents, `"Bash(arbor draft publish:*)"`)
	assert.NotContains(t, readFile(t, filepath.Join(dir, ".gitignore")), "AGENTS")

	// --force overwrites it like the project's other files
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("stale\n"), 0o644))
	t.Chdir(filepath.Dir(dir))
	mustArbor(t, "init", "--name", "hello", "--force")
	assert.Equal(t, agents, readFile(t, filepath.Join(dir, "AGENTS.md")))

	// init's help lists the file
	assert.Contains(t, mustArbor(t, "init", "--help"), "AGENTS.md")
}

package coding_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/engine"
)

// A workspace on Docker, through the node as an operator configures it: the
// Docker provisioner the flags build, the environment's setting that puts its
// workspaces there, the real Workspace daemon in a real container, an agent
// working through the ws_ tools, from a bare repository served over TLS to the
// container from this machine and no other. It needs what the image's script
// makes (scripts/workspace-image.sh):
//
//	docker                          the executable, and a daemon that answers
//	ARBOR_WORKSPACE_IMAGE           the image (default arbor-workspace:<the version the node links>)
//	ARBOR_WORKSPACE_DOCKER_DIR      the directory of bwrap-seccomp.json (the script writes it)
//
// Where ARBOR_REQUIRE_TOOLS names docker, a missing daemon, image or profile
// fails the test and says what is missing; elsewhere it skips, saying so. The
// network is not used: the container reaches this machine's loopback by
// host.docker.internal (OrbStack; other Docker setups are not verified).

type dockerEnv struct{ image, profile string }

// dockerOut runs the docker executable and answers its standard output; a failure is the test's (Errorf, so that
// it may be made from the agent's model call, which is not the test's goroutine).
func dockerOut(t testing.TB, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Errorf("docker %s: %v\n%s", strings.Join(args, " "), err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

func needDockerWorkspace(t *testing.T) dockerEnv {
	t.Helper()
	var e dockerEnv
	tooltest.Need(t, tooltest.Docker, func() tooltest.Probe {
		p := tooltest.OnPath(tooltest.Docker)
		if !p.Present {
			return p
		}
		absent := func(format string, args ...any) tooltest.Probe {
			return tooltest.Probe{Path: p.Path, Answer: fmt.Sprintf(format, args...)}
		}
		if out, err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
			return absent("no Docker daemon answers: %v: %s", err, strings.TrimSpace(string(out)))
		}
		version := arbor.WorkspaceEngineVersion()
		image := os.Getenv("ARBOR_WORKSPACE_IMAGE")
		if image == "" {
			image = "arbor-workspace:" + version
		}
		out, err := exec.Command("docker", "image", "inspect", "--format", `{{index .Config.Labels "run.loa.arbor.workspace-version"}}`, image).CombinedOutput()
		if err != nil {
			return absent("the Workspace image %q is not on this daemon (%s): build it with scripts/workspace-image.sh, or name another in ARBOR_WORKSPACE_IMAGE", image, strings.TrimSpace(string(out)))
		}
		if got := strings.TrimSpace(string(out)); got != version {
			return absent("the image %q is Workspace %q and this node links %s: build it with scripts/workspace-image.sh", image, got, version)
		}
		dir := os.Getenv("ARBOR_WORKSPACE_DOCKER_DIR")
		if dir == "" {
			if home, err := os.UserHomeDir(); err == nil {
				dir = filepath.Join(home, ".arbor", "workspace-image", version)
			}
		}
		profile := filepath.Join(dir, "bwrap-seccomp.json")
		if _, err := os.Stat(profile); err != nil {
			return absent("the seccomp profile %s is not there: scripts/workspace-image.sh writes it, ARBOR_WORKSPACE_DOCKER_DIR names its directory", profile)
		}
		e = dockerEnv{image: image, profile: profile}
		return p
	})
	tooltest.Path(t, tooltest.Git)
	tooltest.Need(t, tooltest.GitHTTPBackend, tooltest.GitHTTPBackendProbe)
	return e
}

// testCA is a certificate authority made for one test, and a server certificate
// it signed for the names a container reaches this machine by.
type testCA struct {
	caPEM []byte
	cert  tls.Certificate
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "arbor test ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	srvTpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "host.docker.internal"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"host.docker.internal"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTpl, caCert, &srvKey.PublicKey, caKey)
	require.NoError(t, err)
	return testCA{caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), cert: tls.Certificate{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}}
}

// gitTLS serves a bare repository over https on this machine's loopback, by git's own
// HTTP backend, to whoever carries the token (HTTP basic, x-access-token): the remote
// a workspace on a host is placed from and pushes to.
type gitTLS struct {
	remote string // https://host.docker.internal:<port>/app.git
	bare   string
	mu     sync.Mutex
	seen   []string // method and path of each request, with whether it carried the token
}

func serveGitTLS(t *testing.T, ca testCA, token string) *gitTLS {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "app.git")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=seed", "GIT_AUTHOR_EMAIL=seed@example.invalid", "GIT_COMMITTER_NAME=seed", "GIT_COMMITTER_EMAIL=seed@example.invalid")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "--bare", "-q", "-b", "main", bare)
	git(bare, "config", "http.receivepack", "true")
	seed := filepath.Join(root, "seed")
	git(root, "clone", "-q", bare, seed)
	require.NoError(t, os.WriteFile(filepath.Join(seed, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a - b }\n"), 0o644))
	git(seed, "add", ".")
	git(seed, "commit", "-q", "-m", "the first commit")
	git(seed, "push", "-q", "origin", "main")

	exec, err := exec.Command("git", "--exec-path").Output()
	require.NoError(t, err)
	backend := filepath.Join(strings.TrimSpace(string(exec)), "git-http-backend")
	serve := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=" + root}}
	g := &gitTLS{bare: bare}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		ok := user == "x-access-token" && pass == token
		g.mu.Lock()
		g.seen = append(g.seen, fmt.Sprintf("%s %s authorized=%v", r.Method, r.URL.Path, ok))
		g.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "a credential is needed", http.StatusUnauthorized)
			return
		}
		serve.ServeHTTP(w, r)
	}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv.Listener = ln
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{ca.cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	g.remote = "https://host.docker.internal:" + port + "/app.git"
	return g
}

func (g *gitTLS) requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.seen...)
}

// branchHead is the head of a branch in the served repository, "" where it has none.
func (g *gitTLS) branchHead(t *testing.T, branch string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", g.bare, "rev-parse", "--verify", "-q", "refs/heads/"+branch)
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func (g *gitTLS) has(branch, path string) bool {
	return exec.Command("git", "-C", g.bare, "cat-file", "-e", "refs/heads/"+branch+":"+path).Run() == nil
}

func (g *gitTLS) show(t *testing.T, branch, path string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", g.bare, "show", "refs/heads/"+branch+":"+path).Output()
	require.NoError(t, err)
	return string(out)
}

// spinUntil makes step until it says it is done, in the caller's own goroutine and for at most a minute
// of the real clock (a hang guard, not a wait): a failure is Errorf, so that it may be called from the
// agent's model call too, and nothing is left running after it returns.
func spinUntil(t testing.TB, what string, step func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !step() {
		if time.Now().After(deadline) {
			t.Errorf("hung: %s", what)
			return
		}
	}
}

// sweepStale removes what an earlier run of this test left on the machine when it was killed before its
// cleanup: containers and volumes of a scope this test made (e2e-…), and its derived images, by label.
func sweepStale(t testing.TB) {
	t.Helper()
	for _, kind := range []struct{ list, name []string }{
		{[]string{"ps", "-a"}, []string{"{{.Names}}"}},
		{[]string{"volume", "ls"}, []string{"{{.Name}}"}},
		{[]string{"network", "ls"}, []string{"{{.Name}}"}},
	} {
		out, err := exec.Command("docker", append(kind.list, "--filter", "label=run.loa.arbor.scope", "--format", kind.name[0]+` {{.Label "run.loa.arbor.scope"}}`)...).Output()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && strings.HasPrefix(f[1], "e2e-") {
				rm := []string{"rm", "-f"}
				if kind.list[0] == "volume" {
					rm = []string{"volume", "rm", "-f"}
				} else if kind.list[0] == "network" {
					rm = []string{"network", "rm"}
				}
				_ = exec.Command("docker", append(rm, f[0])...).Run()
			}
		}
	}
	if ids, err := exec.Command("docker", "images", "-q", "--filter", "label=run.loa.arbor.e2e").Output(); err == nil {
		for _, id := range strings.Fields(string(ids)) {
			_ = exec.Command("docker", "rmi", "-f", id).Run()
		}
	}
}

type rootKey string

func (r rootKey) Resolve(_ context.Context, ref string) (string, error) {
	if ref == "ROOT" {
		return string(r), nil
	}
	return "", domain.NotFound("secret", ref)
}

// dockerStep is one ws_ call of the agent's script: its arguments may read what the
// earlier calls were answered, and before is made, with the agent's model call
// waiting on it, before the call is sent.
type dockerStep struct {
	tool   string
	args   func(answers []string) map[string]any
	before func()
}

func fixed(tool string, args map[string]any) dockerStep {
	return dockerStep{tool: tool, args: func([]string) map[string]any { return args }}
}

type dockerWorld struct {
	*relayWorld
	scope  string
	git    *gitTLS
	dsteps []dockerStep
	done   map[int]bool
}

func (w *dockerWorld) respond(req model.Request) scripted.Reply {
	w.mu.Lock()
	w.reqs = append(w.reqs, req)
	w.mu.Unlock()
	if !scripted.CalledSinceUser(req, "spawn") {
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
	}
	answered := w.answers()
	n := len(wsCalls(req))
	if n >= len(w.dsteps) {
		return scripted.Text("done")
	}
	s := w.dsteps[n]
	w.mu.Lock()
	first := !w.done[n]
	w.done[n] = true
	w.mu.Unlock()
	if first && s.before != nil {
		s.before()
	}
	return scripted.Calls(scripted.Call{Name: s.tool, Args: s.args(answered)})
}

// A scope no other run of these tests shares, so that what a run left behind is its own.
func scopeOfRun(t *testing.T) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return fmt.Sprintf("e2e-%x", b)
}

// This test is the whole life of a workspace on Docker: the node's flags and the
// environment's setting; the first call queued while the host is made; a file
// written, a command run with a secret in its environment, a commit, a push a person
// approved; a background process waited on; the idle host saved and stopped and
// started by the next call; its container removed from under it and the next call
// building a new host from the pushed branch; the session's close saving and
// destroying; and nothing of it left on the machine.
func TestAWorkspaceOnDockerLivesItsWholeLife(t *testing.T) {
	env := needDockerWorkspace(t)
	sweepStale(t)
	scope := scopeOfRun(t)
	const gitToken = "e2e-git-token-0451-never-in-a-record"
	const appToken = "e2e-app-token-7788-never-in-a-record"
	const planeToken = "e2e-plane-token-3141-never-in-a-record"
	t.Setenv("E2E_GIT_TOKEN", gitToken)
	t.Setenv("E2E_APP_TOKEN", appToken)

	// what the container needs of this machine: a remote it can reach and trusts
	ca := newTestCA(t)
	git := serveGitTLS(t, ca, gitToken)
	buildDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(buildDir, "ca.crt"), ca.caPEM, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(buildDir, "Dockerfile"), []byte("FROM "+env.image+"\nUSER root\nCOPY ca.crt /usr/local/share/ca-certificates/arbor-e2e-ca.crt\nRUN update-ca-certificates\n"), 0o644))
	image := "arbor-e2e-" + scope + ":ca"
	require.NotEmpty(t, dockerOut(t, "build", "-q", "--label", "run.loa.arbor.e2e="+scope, "-t", image, buildDir), "the image the container trusts this test's authority with")
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", image).Run() })
	// whatever this test leaves on the machine is removed by its scope, and then asserted gone
	t.Cleanup(func() {
		for _, kind := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
			ids := dockerOut(t, append(kind, "--filter", "label=run.loa.arbor.scope="+scope)...)
			for _, id := range strings.Fields(ids) {
				rm := []string{"rm", "-f"}
				if kind[0] == "volume" || kind[0] == "network" {
					rm = []string{kind[0], "rm"}
				}
				_ = exec.Command("docker", append(rm, id)...).Run()
			}
		}
	})

	rootBytes := make([]byte, 32)
	_, _ = rand.Read(rootBytes)
	w := &dockerWorld{scope: scope, git: git, done: map[int]bool{}}
	w.relayWorld = &relayWorld{}
	var logs lockedBuffer
	w.n = arbortest.New(t,
		arbortest.WithTimeout(4*time.Minute),
		arbortest.WithConfig(func(c *arbor.Config) {
			c.CodingDockerImage, c.CodingDockerSeccomp, c.CodingDockerScope = image, env.profile, scope
			c.MasterKeyRef = "secret:ROOT"
			c.EnvRefs = "E2E_GIT_TOKEN,E2E_APP_TOKEN" // the process variables the section reads (--env-refs)
			c.LogWriter = &logs
		}),
		arbortest.WithArborOptions(arbor.WithSecretResolver(rootKey(base64.StdEncoding.EncodeToString(rootBytes)))),
		arbortest.WithResponder(w.respond))
	require.Equal(t, []string{"docker"}, w.n.App.Coding.Backends(), "the flags built the Docker backend and nothing else")

	section := fmt.Sprintf(`{"repo":{"app":{"url":%q,"auth":"${E2E_GIT_TOKEN}"}},"env":{"APP_TOKEN":"${E2E_APP_TOKEN}","PLANE_TOKEN":"secret:e2e-plane-token"},`+
		`"workspace":{"provisioner":"docker","host":{"cpus":1,"memory_mib":1024,"pids":512}}}`, git.remote)
	// a secret of the plane, by a reference, beside the ones the process environment gives (put before the
	// settings that name it: the chain remembers for a while that a name was not found)
	_, err := w.n.App.SecretPlane.Put(context.Background(), domain.EnvScope(), "e2e-plane-token", planeToken, "e2e")
	require.NoError(t, err)
	w.app = w.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorApp)}})
	w.n.PutSettings(domain.AppSettings{App: w.app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(coding.Name, json.RawMessage(section)))
	w.cust = w.n.Identity("cust", domain.AudienceCustomer)
	ctx := context.Background()

	actor := func() string {
		rows, err := w.n.App.Coding.Store().List(ctx, w.ses.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0].Actor
	}
	row := func() coding.Workspace {
		rows, err := w.n.App.Coding.Store().List(ctx, w.ses.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	// drive makes the node's own sweep and polls until the agent has been answered n times; what it
	// waits on is the answer, and what keeps it from spinning is the daemon's own long poll
	drive := func(n int) []string {
		t.Helper()
		w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool {
			if len(w.answers()) >= n {
				return true
			}
			rows, _ := w.n.App.Coding.Store().List(ctx, w.ses.ID)
			if len(rows) == 1 {
				_ = w.n.App.Coding.MakeDue(ctx, rows[0].Actor)
			}
			require.NoError(t, w.n.App.Coding.Reconcile(ctx))
			w.n.App.Coding.PollDueNow()
			require.NoError(t, w.n.App.Coding.PollProcesses(ctx))
			if rows, _ := w.n.App.Coding.Store().List(ctx, w.ses.ID); len(rows) == 1 && rows[0].Host.Endpoint != "" && rows[0].Host.State == coding.HostProvisioning {
				if tok, _, err := arbor.CodingHostToken(w.n.App.SecretPlane)(ctx, rows[0].Actor, rows[0].Host.Generation); err == nil {
					if c, err := control.New(control.Config{Endpoint: rows[0].Host.Endpoint, Token: tok}); err == nil {
						step, cancel := context.WithTimeout(ctx, 4*time.Second)
						_, _ = c.Status(step, 2*time.Second)
						cancel()
					}
				}
			}
			return false
		})
		return w.answers()
	}
	containerState := func(id string) string {
		out, err := exec.Command("docker", "inspect", "--format", "{{.State.Status}}", id).Output()
		if err != nil {
			return "absent"
		}
		return strings.TrimSpace(string(out))
	}
	scoped := func(kind ...string) []string {
		return strings.Fields(dockerOut(t, append(kind, "--filter", "label=run.loa.arbor.scope="+scope)...))
	}

	// the agent's script
	var branch string
	var firstHost string
	w.dsteps = []dockerStep{
		fixed("ws_status", nil), // 1: queued while the host is made
		fixed("ws_write", map[string]any{"path": "notes/hello.txt", "content": "written on a host\n"}),                                     // 2
		fixed("ws_shell", map[string]any{"command": `printf 'token=%s length=%s plane=%s\n' "$APP_TOKEN" "${#APP_TOKEN}" "$PLANE_TOKEN"`}), // 3
		fixed("ws_commit", map[string]any{"message": "add a note"}),                                                                        // 4
		fixed("ws_push", map[string]any{}), // 5: held for a person
		fixed("ws_shell", map[string]any{"command": "sleep 4; echo ready-marker; sleep 1", "background": true}),                         // 6
		fixed("ws_process", map[string]any{"action": "wait", "id": "p2", "until": "output", "pattern": "ready-marker", "timeout": 120}), // 7: held, answered by the node's polls
		{tool: "ws_status", args: func([]string) map[string]any { return nil }, before: func() { // 8: after an idle stop
			// the process has ended (its output was waited on, and a host with a running process is not idle)
			spinUntil(t, "the process ends", func() bool {
				vs, err := w.n.App.Coding.ProcessTableOf(ctx, actor())
				if err != nil {
					t.Errorf("the process table: %v", err)
					return true
				}
				for _, v := range vs {
					if v.State == engine.ProcessRunning {
						return false
					}
				}
				return true
			})
			id := row().Host.ID
			assert.Equal(t, "running", containerState(id))
			w.n.Clock.Advance(coding.DefaultIdleStop + time.Minute)
			spinUntil(t, "the idle host is stopped", func() bool {
				if err := w.n.App.Coding.Reconcile(ctx); err != nil {
					t.Errorf("reconcile: %v", err)
					return true
				}
				return row().Host.State == coding.HostStopped
			})
			r := row()
			assert.False(t, r.Host.SavedAt.IsZero(), "the idle host was saved first")
			assert.Equal(t, "exited", containerState(id), "its container is stopped, not removed")
			assert.Equal(t, 2, len(scoped("volume", "ls", "-q")), "and its disk is kept")
			assert.NotEmpty(t, git.branchHead(t, branch), "the work is on the remote")
		}},
		{tool: "ws_read", args: func([]string) map[string]any { return map[string]any{"path": "notes/hello.txt"} }, before: func() { // 9: after the container is removed
			r := row()
			assert.Equal(t, coding.HostOpen, r.Host.State, "the call after the stop started the host again")
			assert.Equal(t, 1, r.Host.Generation, "the same host, started again")
			assert.Equal(t, firstHost, r.Host.ID)
			dockerOut(t, "rm", "-f", r.Host.ID) // the container is gone; its volumes stay
			assert.Equal(t, "absent", containerState(r.Host.ID))
			// the node sees the host is gone before the next call reaches it
			spinUntil(t, "the node sees the host is gone", func() bool {
				if err := w.n.App.Coding.MakeDue(ctx, r.Actor); err != nil {
					t.Errorf("make due: %v", err)
					return true
				}
				if err := w.n.App.Coding.Reconcile(ctx); err != nil {
					t.Errorf("reconcile: %v", err)
					return true
				}
				return row().Host.State == coding.HostLost
			})
		}},
		// 10: a change nobody committed or pushed: the close's save must carry it
		fixed("ws_write", map[string]any{"path": "notes/late.txt", "content": "written after the last push\n"}),
	}

	ses := w.n.OpenAs(w.cust, w.app, nil)
	w.ses = ses.Session
	w.n.Say(ses.Session.ID, "fixer", "work on the repository", w.cust)

	// 1: the first call waits for the host, which the node makes
	w.n.WaitLedger(w.ses.ID, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if strings.Contains(a.DefinitionURN, ":workspace:") && strings.Contains(string(domain.ShownOf(a.Projection)["arbor.coding.workspace"]), `"waiting":1`) {
				return true
			}
		}
		return false
	})
	r := row()
	assert.Equal(t, coding.HostProvisioning, r.Host.State)
	assert.Equal(t, "docker", r.Host.Backend)
	branch = r.Branch
	out := drive(1)
	require.Len(t, out, 1)
	r = row()
	require.Equal(t, coding.HostOpen, r.Host.State, "the host opened: %s", r.Host.Reason)
	firstHost = r.Host.ID
	assert.Equal(t, []string{firstHost}, scoped("ps", "-a", "--format", "{{.Names}}"), "one container of this node's scope")
	assert.Equal(t, "running", containerState(firstHost))
	inspect := dockerOut(t, "inspect", firstHost)
	token, _, err := arbor.CodingHostToken(w.n.App.SecretPlane)(ctx, r.Actor, 1)
	require.NoError(t, err)
	assert.NotContains(t, inspect, token, "the token is in no part of the container's configuration, only its hash")
	assert.Contains(t, inspect, `"HostIp": "127.0.0.1"`, "the daemon's port is published to the loopback only")
	assert.Contains(t, dockerOut(t, "inspect", "--format", "{{json .NetworkSettings.Networks}}", firstHost), "arbor-ws-net-"+scope, "the host is on its environment's own network")
	assert.NotContains(t, dockerOut(t, "inspect", "--format", "{{json .NetworkSettings.Networks}}", firstHost), `"bridge"`, "and not the default bridge")

	// 2 to 4: a file, a command with a secret in its environment, a commit
	out = drive(4)
	require.Len(t, out, 4)
	assert.Contains(t, out[2], "token=[APP_TOKEN]", "the command had the secret; what it printed is redacted")
	assert.Contains(t, out[2], "plane=[PLANE_TOKEN]", "a reference to the secret plane's record, too")
	assert.Contains(t, out[2], fmt.Sprintf("length=%d", len(appToken)))
	// the daemon's own log of what it did holds none of it either
	daemonLog, _ := exec.Command("docker", "logs", firstHost).CombinedOutput()
	assert.NotEmpty(t, daemonLog)
	assert.NotContains(t, string(daemonLog), appToken)
	assert.NotContains(t, string(daemonLog), planeToken)
	assert.Contains(t, out[3], "committed")

	// 5: the push is held for a person, then sent with the credential the node resolved
	w.approve(t, "ws_push", true)
	out = drive(5)
	require.Len(t, out, 5)
	head := git.branchHead(t, branch)
	require.NotEmpty(t, head, "the branch is on the remote: %s", out[4])
	assert.Equal(t, "written on a host\n", git.show(t, branch, "notes/hello.txt"))
	var pushed bool
	for _, q := range git.requests() {
		pushed = pushed || (strings.Contains(q, "git-receive-pack") && strings.HasSuffix(q, "authorized=true"))
	}
	assert.True(t, pushed, "the push carried the credential: %v", git.requests())

	// 6 and 7: a background process, and a wait on its output the node answers by polling
	out = drive(7)
	require.Len(t, out, 7)
	assert.Contains(t, out[6], "ready-marker")

	// 8: the idle host was saved and stopped (the step's hook), and this call started it again
	out = drive(8)
	require.Len(t, out, 8)
	// (that the call started the host again is asserted where the next step is about to be made, in its hook:
	// the agent's next call follows its answer at once, and the test reads the host only where it is not racing it)

	// 9: the container was removed from under the host; the next call builds another from the pushed branch
	out = drive(9)
	require.Len(t, out, 9)
	assert.Contains(t, out[8], "written on a host", "the file is back: the new host was built from the branch the save pushed")
	r = row()
	require.Equal(t, coding.HostOpen, r.Host.State, "%s", r.Host.Reason)
	assert.Equal(t, 2, r.Host.Generation, "the next generation")
	assert.Equal(t, []string{r.Host.ID}, scoped("ps", "-a", "--format", "{{.Names}}"))
	assert.Len(t, scoped("volume", "ls", "-q"), 2, "the old disk was destroyed with the host it belonged to: two volumes, the new host's")
	ledgerOf := func() string {
		raw, err := json.Marshal(w.n.WaitQuiet(w.ses.ID).Entries)
		require.NoError(t, err)
		return string(raw)
	}
	assert.Contains(t, ledgerOf(), "a new one was built", "the agent was told the host was rebuilt")

	// 10: a change made after the last push, uncommitted
	out = drive(10)
	require.Len(t, out, 10)
	assert.False(t, git.has(branch, "notes/late.txt"), "not on the remote yet: nobody pushed it")

	// the session's close: the host saves, and is destroyed
	arbortest.CloseAndWait(t, w.n, w.ses.ID, arbortest.Caller{Identity: arbortest.Service})
	spinUntil(t, "the close's save and the host's end", func() bool {
		if err := w.n.App.Coding.Reconcile(ctx); err != nil {
			t.Errorf("reconcile: %v", err)
			return true
		}
		return len(scoped("ps", "-aq")) == 0 && len(scoped("volume", "ls", "-q")) == 0
	})
	assert.Equal(t, 0, len(scoped("ps", "-aq")), "no container of the test remains")
	assert.Equal(t, 0, len(scoped("volume", "ls", "-q")), "no volume of the test remains")
	// the network the hosts shared goes with the last of them, at the node's orphan sweep
	assert.Equal(t, 1, len(scoped("network", "ls", "-q")), "the network waits for the sweep")
	require.NoError(t, w.n.App.Coding.SweepOrphans(ctx))
	assert.Equal(t, 0, len(scoped("network", "ls", "-q")), "no network of the test remains")
	final := row()
	assert.Equal(t, coding.StateClosed, final.State)
	assert.Equal(t, "written after the last push\n", git.show(t, branch, "notes/late.txt"), "the close's save committed and pushed what nobody had")

	// nothing the node keeps, shows or logged holds a value of the environment or a token: the ledger, the
	// rows, the node's log text, the stored log records and spans (with their attributes), the daemon's log
	finalRows, err := w.n.App.Coding.Store().List(ctx, w.ses.ID)
	require.NoError(t, err)
	store := w.n.App.Telemetry.Store()
	spans, err := json.Marshal(store.Spans(telemetry.Query{}))
	require.NoError(t, err)
	records, err := json.Marshal(store.Logs(telemetry.Query{}))
	require.NoError(t, err)
	for what, text := range map[string]string{
		"the ledger":      ledgerOf(),
		"the rows":        fmt.Sprintf("%+v", finalRows),
		"the log text":    logs.String(),
		"the log records": string(records),
		"the spans":       string(spans),
	} {
		assert.NotEmpty(t, text, what)
		for _, secret := range []string{appToken, gitToken, planeToken, token} {
			assert.NotContains(t, text, secret, what)
		}
	}
}

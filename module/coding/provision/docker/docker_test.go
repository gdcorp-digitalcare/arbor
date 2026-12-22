package docker_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/docker"
	"github.com/loaapp/arbor/module/coding/provision/provisiontest"
	"github.com/loaapp/arbor/tooltest"
)

// What a machine needs to run these tests (the docs of this package say how
// to get each):
//
//	docker                          the executable, and a daemon that answers
//	ARBOR_WORKSPACE_IMAGE           the Workspace image (default workspace-docker)
//	ARBOR_WORKSPACE_DOCKER_DIR      the Workspace repository's deploy/docker, for bwrap-seccomp.json
//
// Where ARBOR_REQUIRE_TOOLS names docker, a test that would skip for want of
// the daemon, the image or the profile fails and says what is missing.
const (
	envImage = "ARBOR_WORKSPACE_IMAGE"
	envDir   = "ARBOR_WORKSPACE_DOCKER_DIR"
)

var testRuns atomic.Int64

type env struct {
	api     *client.Client
	image   string
	profile []byte
}

// needDocker is tooltest's decision for the tests that use a daemon, the same as every other tool test: the probe says
// what is missing (the executable, a daemon that answers, the image, the profile), tooltest says run, skip or fail by
// ARBOR_REQUIRE_TOOLS, and this code never skips on its own.
func needDocker(t *testing.T) env {
	t.Helper()
	var e env
	tooltest.Need(t, tooltest.Docker, func() tooltest.Probe {
		p := tooltest.OnPath(tooltest.Docker)
		if !p.Present {
			return p
		}
		absent := func(format string, args ...any) tooltest.Probe {
			return tooltest.Probe{Path: p.Path, Answer: fmt.Sprintf(format, args...)}
		}
		api, err := client.New(client.FromEnv)
		if err != nil {
			return absent("the Docker client could not be made: %v", err)
		}
		t.Cleanup(func() { _ = api.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := api.Ping(ctx, client.PingOptions{}); err != nil {
			return absent("no Docker daemon answers: %v", err)
		}
		image := os.Getenv(envImage)
		if image == "" {
			image = "workspace-docker"
		}
		if _, err := api.ImageInspect(ctx, image); err != nil {
			return absent("the Workspace image %q is not on this daemon (%v): build it from the Workspace repository's deploy/docker (docker build -t workspace-docker -f deploy/docker/Dockerfile .) or name another in %s", image, err, envImage)
		}
		dir := os.Getenv(envDir)
		if dir == "" {
			return absent("%s is not set: it names the Workspace repository's deploy/docker, which holds bwrap-seccomp.json", envDir)
		}
		profile, err := os.ReadFile(filepath.Join(dir, "bwrap-seccomp.json"))
		if err != nil {
			return absent("the seccomp profile could not be read: %v", err)
		}
		e = env{api: api, image: image, profile: profile}
		return p
	})
	return e
}

// scopeOf is a scope no other run of these tests shares, so the sweep of one
// never reaches the hosts of another (or of a node on this machine).
func scopeOf(t *testing.T) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", t.Name(), t.TempDir(), os.Getpid(), testRuns.Add(1))))
	return "test-" + hex.EncodeToString(sum[:6])
}

// provisioner is a Docker backend in its own scope, with everything it makes
// removed when the test ends, also when it fails.
func provisioner(t *testing.T, e env, mutate ...func(*docker.Config)) (*docker.Provisioner, string) {
	t.Helper()
	scope := scopeOf(t)
	cfg := docker.Config{Client: e.api, Scope: scope, Image: e.image, SeccompProfile: e.profile, NamePrefix: scope + "-"}
	for _, m := range mutate {
		m(&cfg)
	}
	p, err := docker.New(cfg)
	if err != nil {
		t.Fatalf("docker.New: %v", err)
	}
	t.Cleanup(func() { sweep(t, e.api, scope); removeNetworks(t, e.api, scope) })
	return p, scope
}

// sweep removes by label whatever carries the scope, without the provisioner
// under test: a test that broke it still leaves nothing behind.
func sweep(t *testing.T, api *client.Client, scope string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f := client.Filters{}.Add("label", docker.LabelScope+"="+scope)
	cs, err := api.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		t.Errorf("cleanup: listing containers: %v", err)
		return
	}
	for _, c := range cs.Items {
		if _, err := api.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
			t.Errorf("cleanup: removing container %s: %v", c.ID, err)
		}
	}
	vs, err := api.VolumeList(ctx, client.VolumeListOptions{Filters: f})
	if err != nil {
		t.Errorf("cleanup: listing volumes: %v", err)
		return
	}
	for _, v := range vs.Items {
		if _, err := api.VolumeRemove(ctx, v.Name, client.VolumeRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
			t.Errorf("cleanup: removing volume %s: %v", v.Name, err)
		}
	}
}

// removeNetworks removes the networks of a scope, after its containers.
func removeNetworks(t *testing.T, api *client.Client, scope string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ns, err := api.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("label", docker.LabelScope+"="+scope)})
	if err != nil {
		t.Errorf("cleanup: listing networks: %v", err)
		return
	}
	for _, n := range ns.Items {
		if _, err := api.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
			t.Errorf("cleanup: removing network %s: %v", n.Name, err)
		}
	}
}

func leftovers(t *testing.T, api *client.Client, scope string) (containers, volumes int) {
	t.Helper()
	ctx := context.Background()
	f := client.Filters{}.Add("label", docker.LabelScope+"="+scope)
	cs, err := api.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := api.VolumeList(ctx, client.VolumeListOptions{Filters: f})
	if err != nil {
		t.Fatal(err)
	}
	return len(cs.Items), len(vs.Items)
}

func TestDockerHonoursTheContract(t *testing.T) {
	e := needDocker(t)
	provisiontest.Run(t, func(t *testing.T) provisiontest.Subject {
		p, _ := provisioner(t, e)
		other, _ := provisioner(t, e)
		return provisiontest.Subject{
			Provisioner: p,
			Other:       other,
			Crash: func(ctx context.Context, ref provision.HostRef) error {
				if _, err := e.api.ContainerKill(ctx, ref.ID, client.ContainerKillOptions{Signal: "SIGKILL"}); err != nil {
					return err
				}
				w := e.api.ContainerWait(ctx, ref.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
				select {
				case <-w.Result:
					return nil
				case err := <-w.Error:
					return err
				}
			},
			Lose: func(ctx context.Context, ref provision.HostRef) error {
				// the container removed outside the provisioner, its volumes left
				_, err := e.api.ContainerRemove(ctx, ref.ID, client.ContainerRemoveOptions{Force: true})
				return err
			},
			HasDisk: func(ctx context.Context, ref provision.HostRef) (bool, error) {
				tree, data := docker.VolumeNames(ref)
				for _, name := range []string{tree, data} {
					if _, err := e.api.VolumeInspect(ctx, name, client.VolumeInspectOptions{}); err != nil {
						if cerrdefs.IsNotFound(err) {
							return false, nil
						}
						return false, err
					}
				}
				return true, nil
			},
		}
	})
}

// awaitDaemon blocks until the container's log says the daemon serves (the
// daemon's own start-up proof passed), or the container ends: no polling and
// no sleep.
func awaitDaemon(t *testing.T, e env, ref provision.HostRef) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	logs, err := e.api.ContainerLogs(ctx, ref.ID, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Follow: true})
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	defer logs.Close()
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, logs)
		pw.CloseWithError(err)
	}()
	var seen bytes.Buffer
	sc := bufio.NewScanner(pr)
	for sc.Scan() {
		seen.WriteString(sc.Text() + "\n")
		if strings.Contains(sc.Text(), "serving") {
			awaitPublished(t, e, ref)
			return
		}
	}
	t.Fatalf("the daemon never said it serves:\n%s", seen.String())
}

// awaitPublished waits for the host's published loopback port to take connections: on a network of its
// own the engine's forwarding may follow the daemon's own word that it serves by a moment (a hang guard
// of the real clock, not a pause).
func awaitPublished(t *testing.T, e env, ref provision.HostRef) {
	t.Helper()
	in, err := e.api.ContainerInspect(context.Background(), ref.ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var addr string
	for _, bindings := range in.Container.NetworkSettings.Ports {
		for _, b := range bindings {
			addr = net.JoinHostPort(b.HostIP.String(), b.HostPort)
		}
	}
	if addr == "" {
		t.Fatalf("the host publishes no port")
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the published port %s takes no connection: %v", addr, err)
		}
	}
}

func newHost(t *testing.T, e env, p *docker.Provisioner, ws string, mutate ...func(*provision.Spec)) (provision.Host, string) {
	t.Helper()
	token := "wst_" + ws
	spec := provisiontest.Spec(ws)
	spec.TokenSHA256 = provisiontest.TokenHash(token)
	for _, m := range mutate {
		m(&spec)
	}
	h, err := p.Provision(context.Background(), spec)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	return h, token
}

func TestTheHostIsMadeTheWayTheWorkspaceDeploymentRuns(t *testing.T) {
	e := needDocker(t)
	p, scope := provisioner(t, e)
	h, _ := newHost(t, e, p, "ws-config", func(s *provision.Spec) {
		s.Size = provision.Size{CPUs: 1.5, MemoryBytes: 512 << 20, PIDs: 300}
	})
	in, err := e.api.ContainerInspect(context.Background(), h.Ref.ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c, hc := in.Container.Config, in.Container.HostConfig
	if c.User != "1000:1000" {
		t.Errorf("user = %q, want the unprivileged 1000:1000", c.User)
	}
	envs := strings.Join(c.Env, "\n")
	if !strings.Contains(envs, "WORKSPACE_SETUP=first_call") || !strings.Contains(envs, "WORKSPACE_TOKEN_HASH="+provisiontest.TokenHash("wst_ws-config")) {
		t.Errorf("env = %q: want first_call setup and the token's hash", envs)
	}
	if strings.Contains(envs, "wst_ws-config") {
		t.Error("the token itself is in the container's environment")
	}
	if hc.Privileged || len(hc.CapAdd) != 0 {
		t.Errorf("privileged=%v cap_add=%v: the deployment adds no capability", hc.Privileged, hc.CapAdd)
	}
	var seccomp bool
	for _, o := range hc.SecurityOpt {
		seccomp = seccomp || strings.HasPrefix(o, "seccomp=") && strings.Contains(o, "\"syscalls\"")
	}
	if !seccomp || len(hc.SecurityOpt) != 1 {
		t.Errorf("security opts = %.120v: want the deployment's seccomp profile alone", hc.SecurityOpt)
	}
	if len(hc.MaskedPaths) != 0 || len(hc.ReadonlyPaths) != 0 {
		t.Errorf("masked %v and read-only %v paths: systempaths=unconfined leaves neither", hc.MaskedPaths, hc.ReadonlyPaths)
	}
	if hc.NanoCPUs != 1_500_000_000 || hc.Memory != 512<<20 || hc.MemorySwap != 512<<20 || hc.PidsLimit == nil || *hc.PidsLimit != 300 {
		t.Errorf("limits: cpus=%d memory=%d swap=%d pids=%v", hc.NanoCPUs, hc.Memory, hc.MemorySwap, hc.PidsLimit)
	}
	bindings := hc.PortBindings
	if len(bindings) != 1 {
		t.Fatalf("port bindings = %v", bindings)
	}
	for port, bs := range bindings {
		if port.Num() != 8000 || len(bs) != 1 || bs[0].HostIP.String() != "127.0.0.1" {
			t.Errorf("published %v -> %v: want 8000 on 127.0.0.1 only", port, bs)
		}
	}
	if !strings.HasPrefix(h.Endpoint, "http://127.0.0.1:") {
		t.Errorf("endpoint = %q", h.Endpoint)
	}
	if hc.RestartPolicy.Name != "" && hc.RestartPolicy.Name != "no" {
		t.Errorf("restart policy = %v: Arbor decides when a host starts", hc.RestartPolicy)
	}
	tree, data := docker.VolumeNames(h.Ref)
	var mounts []string
	for _, m := range in.Container.Mounts {
		mounts = append(mounts, m.Name+":"+m.Destination)
	}
	if !contains(mounts, tree+":/srv/workspace") || !contains(mounts, data+":/var/lib/workspace") {
		t.Errorf("mounts = %v, want a named volume for the tree and one for the daemon's data", mounts)
	}
	for _, l := range []string{provision.LabelManaged + "=true", provision.LabelWorkspace + "=ws-config", docker.LabelScope + "=" + scope, provision.LabelPrefix + "label.team=contract"} {
		k, v, _ := strings.Cut(l, "=")
		if c.Labels[k] != v {
			t.Errorf("container label %s = %q, want %q", k, c.Labels[k], v)
		}
	}
	for _, name := range []string{tree, data} {
		v, err := e.api.VolumeInspect(context.Background(), name, client.VolumeInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if v.Volume.Labels[provision.LabelWorkspace] != "ws-config" || v.Volume.Labels[docker.LabelScope] != scope {
			t.Errorf("volume %s labels = %v: a sweep finds a volume by them", name, v.Volume.Labels)
		}
	}
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

func TestTheDaemonOnTheHostTakesTheTokenAndTheControlClientSpeaksToIt(t *testing.T) {
	e := needDocker(t)
	p, _ := provisioner(t, e)
	h, token := newHost(t, e, p, "ws-daemon")
	awaitDaemon(t, e, h.Ref)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	c, err := control.New(control.Config{Endpoint: h.Endpoint, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.Status(ctx, 0)
	if err != nil || st.State != control.StateUnplaced {
		t.Fatalf("status = %+v, %v, want the daemon unplaced (its confinement proved, nothing placed)", st, err)
	}
	_, err = c.Save(ctx, control.SaveRequest{})
	if e := domain.As(err); e == nil || e.Code != "unavailable.workspace_not_ready" || !e.Retryable {
		t.Fatalf("Save of a workspace not placed yet: %v, want the daemon's retryable unavailable.workspace_not_ready", err)
	}

	wrong, _ := control.New(control.Config{Endpoint: h.Endpoint, Token: "wst_another"})
	if _, err := wrong.Status(ctx, 0); !domain.HasCode(err, control.CodeHostToken) {
		t.Fatalf("a wrong token: %v, want %s", err, control.CodeHostToken)
	}

	// a setup the daemon takes whole, for a remote it cannot reach: the placement fails and
	// says why in the daemon's words, over the wire as the client reads it
	res, err := c.Setup(ctx, control.SetupSpec{
		Remote: "https://127.0.0.1:1/acme/app.git", Branch: "arbor/s_1/api",
		Author: control.Author{Name: "Arbor", Email: "arbor@example.invalid"}, ExistingBranch: control.ExistingBranchOpen,
	})
	if err != nil || !res.Began {
		t.Fatalf("Setup = %+v, %v: the daemon refused a spec the client sends", res, err)
	}
	for st.State != control.StateFailed {
		if st, err = c.Status(ctx, control.MaxWait); err != nil {
			t.Fatalf("Status: %v", err)
		}
		if st.State == control.StateReady {
			t.Fatal("a workspace was placed from a remote that is not there")
		}
	}
	if e := domain.As(st.Err()); e == nil || e.Code == "" || st.Refusal.Reason == "" {
		t.Fatalf("failed status = %+v", st)
	}
	// the daemon refuses a save of a workspace that is not ready, in its own code, as it does a failed one
	_, err = c.Save(ctx, control.SaveRequest{Reason: "a save before the workspace is placed"})
	if e := domain.As(err); e == nil || e.Code != "unavailable.workspace_not_ready" {
		t.Fatalf("Save of a workspace that failed to place: %v", err)
	}
	t.Logf("save of a failed workspace: %v (retryable=%v)", err, domain.IsRetryable(err))
}

func exec(t *testing.T, e env, ref provision.HostRef, script string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cr, err := e.api.ExecCreate(ctx, ref.ID, client.ExecCreateOptions{AttachStdout: true, AttachStderr: true, Cmd: []string{"bash", "-c", script}})
	if err != nil {
		t.Fatalf("exec create: %v", err)
	}
	at, err := e.api.ExecAttach(ctx, cr.ID, client.ExecAttachOptions{})
	if err != nil {
		t.Fatalf("exec attach: %v", err)
	}
	defer at.Close()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, at.Reader); err != nil {
		t.Fatalf("exec read: %v", err)
	}
	in, err := e.api.ExecInspect(ctx, cr.ID, client.ExecInspectOptions{})
	if err != nil || in.ExitCode != 0 {
		t.Fatalf("exec %q: exit %d, %v: %s", script, in.ExitCode, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func TestWhatTheWorkspaceWroteSurvivesAStopAndIsGoneWithTheHost(t *testing.T) {
	e := needDocker(t)
	p, scope := provisioner(t, e)
	ctx := context.Background()
	h, _ := newHost(t, e, p, "ws-disk")
	awaitDaemon(t, e, h.Ref)
	exec(t, e, h.Ref, "echo built > /srv/workspace/cache.txt")

	if err := p.Stop(ctx, h.Ref); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	again, err := p.Start(ctx, h.Ref)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.HasPrefix(again.Endpoint, "http://127.0.0.1:") {
		t.Fatalf("endpoint after Start = %q", again.Endpoint)
	}
	awaitDaemon(t, e, h.Ref)
	if got := exec(t, e, h.Ref, "cat /srv/workspace/cache.txt"); got != "built" {
		t.Fatalf("after a stop and a start the tree holds %q, want what was written", got)
	}
	st, err := p.Status(ctx, h.Ref)
	if err != nil || st.State != provision.StateRunning || st.Endpoint != again.Endpoint {
		t.Fatalf("status = %+v, %v; started %s", st, err, again.Endpoint)
	}

	if err := p.Destroy(ctx, h.Ref); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if c, v := leftovers(t, e.api, scope); c != 0 || v != 0 {
		t.Fatalf("after Destroy: %d containers and %d volumes remain", c, v)
	}
}

func TestAProvisionThatFailsLeavesNothing(t *testing.T) {
	e := needDocker(t)
	t.Run("an image the daemon does not have", func(t *testing.T) {
		p, scope := provisioner(t, e, func(c *docker.Config) { c.Image = "no-such-image-for-arbor-tests:never" })
		_, err := p.Provision(context.Background(), provisiontest.Spec("ws-noimage"))
		if !domain.HasCode(err, docker.CodeImageNotFound) || domain.IsRetryable(err) {
			t.Fatalf("err = %v, want non-retryable %s", err, docker.CodeImageNotFound)
		}
		if c, v := leftovers(t, e.api, scope); c != 0 || v != 0 {
			t.Fatalf("%d containers and %d volumes remain after a refused Provision", c, v)
		}
	})
	t.Run("a Docker daemon that cannot be reached", func(t *testing.T) {
		dead, err := client.New(client.WithHost("tcp://127.0.0.1:1"))
		if err != nil {
			t.Fatal(err)
		}
		defer dead.Close()
		p, err := docker.New(docker.Config{Client: dead, Scope: "dead", Image: e.image, SeccompProfile: e.profile})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_, err = p.Provision(ctx, provisiontest.Spec("ws-dead"))
		if !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
			t.Fatalf("Provision: %v, want retryable %s", err, provision.CodeUnavailable)
		}
		if _, err := p.Status(ctx, provision.HostRef{Backend: docker.Backend, ID: "x"}); !domain.HasCode(err, provision.CodeUnavailable) {
			t.Fatalf("Status: %v", err)
		}
		if _, err := p.List(ctx); !domain.HasCode(err, provision.CodeUnavailable) {
			t.Fatalf("List: %v", err)
		}
	})
}

func TestTheSweepSeesOnlyItsOwnScope(t *testing.T) {
	e := needDocker(t)
	a, _ := provisioner(t, e)
	b, _ := provisioner(t, e)
	ha, _ := newHost(t, e, a, "ws-a")
	hb, _ := newHost(t, e, b, "ws-b")
	la, err := a.List(context.Background())
	if err != nil || len(la) != 1 || la[0].Ref != ha.Ref {
		t.Fatalf("a lists %+v, %v", la, err)
	}
	lb, _ := b.List(context.Background())
	if len(lb) != 1 || lb[0].Ref != hb.Ref {
		t.Fatalf("b lists %+v", lb)
	}
	// a host of another scope is not this provisioner's to destroy
	if err := a.Destroy(context.Background(), hb.Ref); !domain.HasCode(err, provision.CodeNotFound) && err != nil {
		t.Fatalf("a's Destroy of b's host: %v", err)
	}
	if st, _ := b.Status(context.Background(), hb.Ref); st.State == provision.StateGone {
		t.Fatal("one scope destroyed another's host")
	}
}

func TestConfigThatDoesNotFit(t *testing.T) {
	api, err := client.New(client.WithHost("tcp://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	good := docker.Config{Client: api, Scope: "s", Image: "img", SeccompProfile: []byte(`{"defaultAction":"SCMP_ACT_ERRNO"}`)}
	if _, err := docker.New(good); err != nil {
		t.Fatalf("a good config: %v", err)
	}
	for name, mutate := range map[string]func(*docker.Config){
		"no client":  func(c *docker.Config) { c.Client = nil },
		"no scope":   func(c *docker.Config) { c.Scope = "" },
		"bad scope":  func(c *docker.Config) { c.Scope = "has space" },
		"no image":   func(c *docker.Config) { c.Image = "" },
		"no profile": func(c *docker.Config) { c.SeccompProfile = nil },
		"not json":   func(c *docker.Config) { c.SeccompProfile = []byte("seccomp") },
	} {
		c := good
		mutate(&c)
		if _, err := docker.New(c); !domain.HasCode(err, domain.CodeInvalidParams) {
			t.Errorf("%s: %v, want %s", name, err, domain.CodeInvalidParams)
		}
	}
}

// Two nodes (two provisioners over one Docker daemon, with no lock in common) racing for one workspace: Docker's
// name conflict picks the winner, the loser returns the winner's host, and removes nothing of the winner's.
func TestTwoProvisionersRacingForOneWorkspaceMakeOneHost(t *testing.T) {
	e := needDocker(t)
	a, scope := provisioner(t, e)
	b, err := docker.New(docker.Config{Client: e.api, Scope: scope, Image: e.image, SeccompProfile: e.profile, NamePrefix: scope + "-"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	start := make(chan struct{})
	refs := make([]provision.HostRef, 6)
	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			p := a
			if i%2 == 1 {
				p = b
			}
			h, err := p.Provision(ctx, provisiontest.Spec("ws-race"))
			refs[i], errs[i] = h.Ref, err
		}()
	}
	close(start)
	wg.Wait()
	for i := range refs {
		if errs[i] != nil || refs[i] != refs[0] {
			t.Fatalf("call %d = %+v, %v; call 0 = %+v", i, refs[i], errs[i], refs[0])
		}
	}
	if c, v := leftovers(t, e.api, scope); c != 1 || v != 2 {
		t.Fatalf("%d containers and %d volumes, want 1 and 2: the loser must remove nothing of the winner's", c, v)
	}
	if st, err := a.Status(ctx, refs[0]); err != nil || st.State != provision.StateRunning {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

// A Provision that fails (a request cut off, say) while another process holds the workspace's name removes
// nothing of the other's: cleanup is by the id this call's own create returned, never by name.
func TestAFailedProvisionRemovesNothingOfAnotherProcesssHost(t *testing.T) {
	e := needDocker(t)
	winner, scope := provisioner(t, e)
	var once sync.Once
	var winnerRef provision.HostRef
	hooked, err := client.New(client.FromEnv, client.WithHTTPRequestHook(func(r *http.Request) error {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create") {
			// the other process wins the name just before this request is carried, which then fails
			once.Do(func() {
				h, err := winner.Provision(context.Background(), provisiontest.Spec("ws-held"))
				if err != nil {
					t.Errorf("the winner: %v", err)
				}
				winnerRef = h.Ref
			})
			return errors.New("the request was cut off")
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer hooked.Close()
	loser, err := docker.New(docker.Config{Client: hooked, Scope: scope, Image: e.image, SeccompProfile: e.profile, NamePrefix: scope + "-"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loser.Provision(context.Background(), provisiontest.Spec("ws-held")); err == nil {
		t.Fatal("the cut-off Provision reported success")
	}
	st, err := winner.Status(context.Background(), winnerRef)
	if err != nil || st.State != provision.StateRunning {
		t.Fatalf("the winner's host = %+v, %v after the loser failed: the loser removed it", st, err)
	}
	if c, v := leftovers(t, e.api, scope); c != 1 || v != 2 {
		t.Fatalf("%d containers and %d volumes, want 1 and 2", c, v)
	}
}

// One of the two volumes without the other is a disk left, seen by Status and List and removed by Destroy.
func TestALoneVolumeIsADiskLeft(t *testing.T) {
	e := needDocker(t)
	p, scope := provisioner(t, e)
	ctx := context.Background()
	ref := provision.HostRef{Backend: docker.Backend, ID: scope + "-ws-lone-x"}
	_, data := docker.VolumeNames(ref)
	if _, err := e.api.VolumeCreate(ctx, client.VolumeCreateOptions{Name: data, Labels: map[string]string{
		provision.LabelManaged: "true", provision.LabelWorkspace: "ws-lone", docker.LabelScope: scope}}); err != nil {
		t.Fatal(err)
	}
	st, err := p.Status(ctx, ref)
	if err != nil || st.State != provision.StateDiskOnly {
		t.Fatalf("status = %+v, %v, want disk_only", st, err)
	}
	hosts, err := p.List(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].Ref != ref || hosts[0].State != provision.StateDiskOnly || hosts[0].WorkspaceID != "ws-lone" {
		t.Fatalf("List = %+v, %v", hosts, err)
	}
	if err := p.Destroy(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, v := leftovers(t, e.api, scope); v != 0 {
		t.Fatalf("%d volumes remain after Destroy", v)
	}
}

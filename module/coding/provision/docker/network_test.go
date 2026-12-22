package docker_test

import (
	"context"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/docker"
)

func spec(workspace string) provision.Spec {
	return provision.Spec{WorkspaceID: workspace, TokenSHA256: strings.Repeat("ab", 32)}
}

func networks(t *testing.T, e env, name string) []string {
	t.Helper()
	res, err := e.api.NetworkList(context.Background(), client.NetworkListOptions{Filters: client.Filters{}.Add("name", name)})
	require.NoError(t, err)
	var out []string
	for _, n := range res.Items {
		if n.Name == name {
			out = append(out, n.ID)
		}
	}
	return out
}

// probe runs curl in a throwaway container of the image on a network ("" the default bridge) and says
// whether it got any HTTP answer from url within a few seconds. curl always writes the status it got
// (000 when it got none), so an answer that is not a status means the probe did not run (no docker, no
// image, no curl): that is the test's failure, never "unreachable".
func probe(t *testing.T, e env, network, url string) bool {
	t.Helper()
	args := []string{"run", "--rm", "--entrypoint", "curl"}
	if network != "" {
		args = append(args, "--network", network)
	}
	args = append(args, e.image, "-s", "-m", "4", "-o", "/dev/null", "-w", "%{http_code}", url)
	out, _ := osexec.Command("docker", args...).Output()
	code := strings.TrimSpace(string(out))
	if len(code) != 3 || strings.Trim(code, "0123456789") != "" {
		t.Fatalf("the probe did not run (docker run %s answered %q): that is no evidence of anything", strings.Join(args, " "), code)
	}
	return code != "000"
}

// engineEnforcesICC asks the engine, not its name: two throwaway daemons, one on a network with
// inter-container traffic on and one on a network with it off, and a probe container on each. The
// probe must reach the first (the positive control: it can reach what it is allowed to, so a failed
// reach means something); whether it reaches the second says whether the engine enforces the option.
func engineEnforcesICC(t *testing.T, e env, scope string) bool {
	t.Helper()
	profile := filepath.Join(t.TempDir(), "seccomp.json")
	require.NoError(t, os.WriteFile(profile, e.profile, 0o600))
	hash := strings.Repeat("ab", 32)
	reach := map[string]bool{}
	for _, icc := range []string{"true", "false"} {
		net := scope + "-cap-" + icc
		run := func(args ...string) string {
			out, err := osexec.Command("docker", args...).CombinedOutput()
			require.NoError(t, err, "docker %s: %s", strings.Join(args, " "), out)
			return strings.TrimSpace(string(out))
		}
		run("network", "create", "-o", "com.docker.network.bridge.enable_icc="+icc, "--label", docker.LabelScope+"="+scope, net)
		t.Cleanup(func() { _ = osexec.Command("docker", "network", "rm", net).Run() })
		name := scope + "-cap-b-" + icc
		run("run", "-d", "--name", name, "--network", net, "--label", docker.LabelScope+"="+scope, "--user", "1000:1000",
			"--security-opt", "seccomp="+profile, "--security-opt", "systempaths=unconfined",
			"-e", "WORKSPACE_TOKEN_HASH="+hash, "-e", "WORKSPACE_SETUP=first_call", e.image)
		t.Cleanup(func() { _ = osexec.Command("docker", "rm", "-f", name).Run() })
		ip := strings.TrimSpace(run("inspect", "-f", "{{(index .NetworkSettings.Networks \""+net+"\").IPAddress}}", name))
		url := "http://" + ip + ":8000/control/status"
		// the daemon takes a moment to listen: it says so in its log, and only then is a probe evidence
		deadline := time.Now().Add(60 * time.Second)
		for {
			logs, _ := osexec.Command("docker", "logs", name).CombinedOutput()
			if strings.Contains(string(logs), "serving") {
				break
			}
			require.True(t, time.Now().Before(deadline), "the daemon of %s never said it serves", name)
		}
		reach[icc] = probe(t, e, net, url)
	}
	require.True(t, reach["true"], "the positive control failed: a probe container cannot reach a daemon on a network where traffic is on, so the probe proves nothing")
	return !reach["false"]
}

// Every host of a scope joins one network the backend makes if absent, on which containers do not reach
// one another; the daemon's port stays published to the node's loopback.
func TestHostsOfAScopeShareANetworkOnWhichTheyCannotReachEachOther(t *testing.T) {
	e := needDocker(t)
	p, scope := provisioner(t, e)
	ctx := context.Background()
	a, err := p.Provision(ctx, spec("net-a"))
	require.NoError(t, err)
	b, err := p.Provision(ctx, spec("net-b"))
	require.NoError(t, err)

	name := p.NetworkName()
	assert.Len(t, networks(t, e, name), 1, "one network of the scope, made once for two hosts")
	for _, h := range []provision.Host{a, b} {
		in, err := e.api.ContainerInspect(ctx, h.Ref.ID, client.ContainerInspectOptions{})
		require.NoError(t, err)
		assert.Contains(t, in.Container.NetworkSettings.Networks, name, "the host joined the scope's network")
		assert.NotContains(t, in.Container.NetworkSettings.Networks, "bridge", "and not the default bridge")
		assert.Equal(t, name, string(in.Container.HostConfig.NetworkMode))
	}
	net, err := e.api.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
	require.NoError(t, err)
	assert.Equal(t, "false", net.Network.Options["com.docker.network.bridge.enable_icc"])
	assert.Equal(t, scope, net.Network.Labels[docker.LabelScope])

	// the daemon is up and the node reaches it on its loopback port
	require.Eventually(t, func() bool {
		resp, err := http.Get(b.Endpoint + "/control/status")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	}, 30*time.Second, 200*time.Millisecond, "the daemon answers on the published loopback port")

	// Whether a container reaches another is the engine's to enforce (the network is made as the engine's
	// documented option for it asks). Some engines do not (OrbStack's routes every container to every other
	// whatever the option says), which a capability probe finds out by asking, not by the engine's name:
	// where it does not enforce, the configuration was asserted above and the reachability is not provable.
	if !engineEnforcesICC(t, e, scope) {
		t.Skip("this Docker engine does not enforce enable_icc=false (a probe container reached a daemon on a network with it off): the configuration was asserted above, the reachability is not provable here")
	}
	ip := ipOn(t, e, b.Ref.ID, name)
	url := "http://" + ip + ":8000/control/status"
	assert.False(t, probe(t, e, name, url), "a container on the same network cannot reach a host's daemon port")
	assert.False(t, probe(t, e, "", url), "nor one on the default bridge")
}

func ipOn(t *testing.T, e env, id, network string) string {
	t.Helper()
	in, err := e.api.ContainerInspect(context.Background(), id, client.ContainerInspectOptions{})
	require.NoError(t, err)
	ep := in.Container.NetworkSettings.Networks[network]
	require.NotNil(t, ep)
	require.True(t, ep.IPAddress.IsValid())
	return ep.IPAddress.String()
}

// Provisions that race for the network make one.
func TestProvisionsThatRaceMakeOneNetwork(t *testing.T) {
	e := needDocker(t)
	p, _ := provisioner(t, e)
	var wg sync.WaitGroup
	for _, id := range []string{"race-a", "race-b", "race-c", "race-d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Provision(context.Background(), spec(id))
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Len(t, networks(t, e, p.NetworkName()), 1)
}

// The network goes when no host of the scope is left, and not before.
func TestTheNetworkIsTidiedWhenNoHostIsLeft(t *testing.T) {
	e := needDocker(t)
	p, _ := provisioner(t, e)
	ctx := context.Background()
	h, err := p.Provision(ctx, spec("tidy"))
	require.NoError(t, err)
	require.NoError(t, p.Tidy(ctx))
	assert.Len(t, networks(t, e, p.NetworkName()), 1, "a host is on it: it stays")
	require.NoError(t, p.Destroy(ctx, h.Ref))
	assert.Len(t, networks(t, e, p.NetworkName()), 1, "a destroyed host leaves it to the sweep")
	require.NoError(t, p.Tidy(ctx))
	assert.Empty(t, networks(t, e, p.NetworkName()))
	// and a later host makes it again
	_, err = p.Provision(ctx, spec("tidy"))
	require.NoError(t, err)
	assert.Len(t, networks(t, e, p.NetworkName()), 1)
}

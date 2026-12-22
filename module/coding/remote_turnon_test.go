package coding_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
)

// The turn-on of a workspace on a host: what the environment's settings and
// the node's flags decide (the backend, the size of a host, the Workspace
// version a host may be, the environment of a command), through the module
// as the root builds it and never through the tests' own seam (OpenOn).

// nodeFrom is a node built as the root builds one: no OpenOn, so that where a
// workspace lives is the settings' to say (coding.workspace.provisioner).
func (h *hostWorld) nodeFrom(name string, edit func(*coding.Deps)) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	if edit != nil {
		edit(&d)
	}
	m, err := coding.New(d)
	require.NoError(h.t, err)
	h.nodes[name] = m
	return m
}

func (h *hostWorld) onBackend(name string) {
	h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: name}
}

// The environment's setting is the only thing that puts a workspace on a host,
// and a backend the node was not given is refused, never opened local.
func TestTheSettingChoosesWhereAWorkspaceLives(t *testing.T) {
	ctx := context.Background()
	t.Run("a backend the node has", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", nil)
		h.onBackend(provision.MemoryBackend)
		w, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.NoError(t, err)
		assert.Equal(t, provision.MemoryBackend, w.Host.Backend)
		assert.Equal(t, coding.HostProvisioning, w.Host.State)
	})
	for name, section := range map[string]*coding.WorkspaceSection{
		"unset":    nil,
		"empty":    {},
		"local":    {Provisioner: "local"},
		"a size":   {Host: &coding.HostSize{CPUs: 2}},
		"explicit": {Provisioner: coding.BackendLocal},
	} {
		t.Run("local: "+name, func(t *testing.T) {
			h := newHosts(t)
			a := h.nodeFrom("node-a", nil)
			h.set.s.Workspace = section
			_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			// the test node has no git: that is the local place's refusal, and the provisioner is never asked
			require.True(t, domain.HasCode(err, engine.CodeGitUnavailable), "%v", err)
			assert.Equal(t, 0, h.prov.Calls(provision.OpProvision))
			ws, _ := h.store.List(ctx, hostRef.ID)
			assert.Empty(t, ws)
		})
	}
	t.Run("a backend the node was not given", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", nil)
		h.onBackend("docker")
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.True(t, domain.HasCode(err, coding.CodeRemote), "%v", err)
		e := domain.As(err)
		assert.Contains(t, e.Reason, "docker")
		assert.Contains(t, e.Reason, "memory", "it says what the node has")
		assert.False(t, e.Retryable)
		ws, _ := h.store.List(ctx, hostRef.ID)
		assert.Empty(t, ws, "a refused open writes no row")
	})
	t.Run("a node with none says how to give it one", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", func(d *coding.Deps) { d.Provisioners = nil })
		h.onBackend("docker")
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.True(t, domain.HasCode(err, coding.CodeRemote), "%v", err)
		assert.Contains(t, domain.As(err).Reason, "--coding-docker-image")
	})
}

// A host is made with the size the environment's settings give, and a size
// past a ceiling of the node is refused at the open, naming the key and the flag.
func TestAHostIsMadeWithTheSizeTheSettingsGiveWithinTheNodesCeilings(t *testing.T) {
	ctx := context.Background()
	max := provision.Size{CPUs: 4, MemoryBytes: 8 << 30, PIDs: 1024}
	t.Run("within", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", func(d *coding.Deps) { d.HostMax = max })
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend, Host: &coding.HostSize{CPUs: 2.5, MemoryMiB: 4096, PIDs: 512}}
		h.begin(a, "p.w1")
		specs := h.prov.Provisioned()
		require.Len(t, specs, 1)
		assert.Equal(t, provision.Size{CPUs: 2.5, MemoryBytes: 4 << 30, PIDs: 512}, specs[0].Size)
	})
	t.Run("none given is the backend's default", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", func(d *coding.Deps) { d.HostMax = max })
		h.onBackend(provision.MemoryBackend)
		h.begin(a, "p.w1")
		assert.Equal(t, provision.Size{}, h.prov.Provisioned()[0].Size)
	})
	for name, c := range map[string]struct {
		size   coding.HostSize
		fields []string
	}{
		"cpus":   {coding.HostSize{CPUs: 4.5}, []string{"coding.workspace.host.cpus"}},
		"memory": {coding.HostSize{MemoryMiB: 8193}, []string{"coding.workspace.host.memory_mib"}},
		"pids":   {coding.HostSize{PIDs: 1025}, []string{"coding.workspace.host.pids"}},
		"all":    {coding.HostSize{CPUs: 8, MemoryMiB: 1 << 20, PIDs: 1 << 20}, []string{"coding.workspace.host.cpus", "coding.workspace.host.memory_mib", "coding.workspace.host.pids"}},
	} {
		t.Run("past a ceiling: "+name, func(t *testing.T) {
			h := newHosts(t)
			a := h.nodeFrom("node-a", func(d *coding.Deps) { d.HostMax = max })
			size := c.size
			h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend, Host: &size}
			_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			require.True(t, domain.HasCode(err, coding.CodeHostSize), "%v", err)
			var fields []string
			for _, d := range domain.As(err).Details {
				fields = append(fields, d.Field)
				assert.Contains(t, d.Message, "--coding-host-max-")
			}
			assert.ElementsMatch(t, c.fields, fields)
			assert.Equal(t, 0, h.prov.Calls(provision.OpProvision))
		})
	}
	t.Run("a ceiling below the backend's default refuses the default too", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", func(d *coding.Deps) { d.HostMax = provision.Size{PIDs: provision.MinPIDs} })
		h.onBackend(provision.MemoryBackend)
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.True(t, domain.HasCode(err, coding.CodeHostSize), "%v", err)
	})
	t.Run("the settings check refuses a size that cannot be", func(t *testing.T) {
		c := coding.Config{Workspace: &coding.WorkspaceSection{Provisioner: "Docker!", Host: &coding.HostSize{CPUs: -1, MemoryMiB: -1, PIDs: 10}}}
		var fields []string
		for _, d := range c.SettingsDetails() {
			fields = append(fields, d.Field)
		}
		assert.ElementsMatch(t, []string{"workspace.provisioner", "workspace.host.cpus", "workspace.host.memory_mib", "workspace.host.pids"}, fields)
	})
}

// A host whose daemon is another Workspace version than the node links is
// refused at ready and lost, naming both versions.
func TestAHostOfAnotherWorkspaceVersionIsLost(t *testing.T) {
	linked := daemontest.DefaultEngineVersion()
	cases := map[string]struct {
		daemon   string
		allowDev bool
		opens    bool
		says     []string
	}{
		"the same":                     {daemon: linked, opens: true},
		"the default stand-in":         {daemon: "", opens: true},
		"an older release":             {daemon: "v0.12.0", says: []string{"v0.12.0", linked}},
		"a newer release":              {daemon: "v0.99.0", says: []string{"v0.99.0", linked}},
		"a daemon with no version":     {daemon: daemontest.OlderDaemon, says: []string{"does not say", linked}},
		"a dev build":                  {daemon: "dev", says: []string{"dev", linked, "--coding-host-allow-dev-build"}},
		"a dryrun build":               {daemon: "dryrun-1a2b3c4", says: []string{"dryrun-1a2b3c4", linked}},
		"a dev build where allowed":    {daemon: "dev", allowDev: true, opens: true},
		"a dryrun build where allowed": {daemon: "dryrun-1a2b3c4", allowDev: true, opens: true},
		"another release, dev allowed": {daemon: "v0.12.0", allowDev: true, says: []string{"v0.12.0", linked}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHostsOf(t, daemontest.Config{EngineVersion: c.daemon})
			a := h.nodeFrom("node-a", func(d *coding.Deps) { d.EngineVersion, d.AllowDevBuild = linked, c.allowDev })
			h.onBackend(provision.MemoryBackend)
			h.begin(a, "p.w1")
			h.ready()
			h.sweep(a)
			w := h.row("p.w1")
			if c.opens {
				assert.Equal(t, coding.HostOpen, w.Host.State)
				return
			}
			require.Equal(t, coding.HostLost, w.Host.State)
			assert.Contains(t, w.Host.Reason, "internal.workspace_host")
			for _, s := range c.says {
				assert.Contains(t, w.Host.Reason, s)
			}
			assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy), "a host that is not opened is not kept")
			for _, q := range h.d.Requests() {
				assert.Empty(t, q.Tool, "nothing of the workspace was asked of a host of another version")
			}
		})
	}
	t.Run("a node that says no version checks none", func(t *testing.T) {
		h := newHostsOf(t, daemontest.Config{EngineVersion: "dev"})
		a := h.nodeFrom("node-a", nil)
		h.onBackend(provision.MemoryBackend)
		h.begin(a, "p.w1")
		h.ready()
		h.sweep(a)
		assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	})
}

// coding.env on a host: what the daemon would refuse at every command is
// refused at the open, naming the variable and never a value.
func TestARemoteOpenRefusesAnEnvironmentTheDaemonWouldRefuse(t *testing.T) {
	ctx := context.Background()
	refused := map[string]string{
		"PATH": "abcdefgh", "HOME": "abcdefgh", "TMPDIR": "abcdefgh", "HTTP_PROXY": "abcdefgh", "no_proxy": "abcdefgh",
		"LD_PRELOAD": "abcdefgh", "GIT_DIR": "abcdefgh", "SSH_AUTH_SOCK": "abcdefgh", "BASH_ENV": "abcdefgh", "NODE_OPTIONS": "abcdefgh",
		"PYTHONPATH": "abcdefgh", "GODEBUG": "abcdefgh", "XDG_CONFIG_HOME": "abcdefgh", "IFS": "abcdefgh",
	}
	for name, v := range refused {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			a := h.nodeFrom("node-a", nil)
			h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
			h.set.s.Env = map[string]string{name: v, "FINE_NAME": "abcdefgh"}
			_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
			// the names the engine itself sets are refused by the policy's own check, before the host's
			if engine.EnvReserved(name) {
				require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
				assert.Contains(t, err.Error(), "env."+name)
			} else {
				require.True(t, domain.HasCode(err, coding.CodeRemotePolicy), "%v", err)
				require.Len(t, domain.As(err).Details, 1)
				assert.Equal(t, "coding.env."+name, domain.As(err).Details[0].Field)
			}
			assert.NotContains(t, err.Error(), v, "no value is said")
			assert.Equal(t, 0, h.prov.Calls(provision.OpProvision))
		})
	}
	t.Run("a literal the daemon redacts nothing of", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", nil)
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.set.s.Env = map[string]string{"NODE_ENV": "dev"}
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.True(t, domain.HasCode(err, coding.CodeRemotePolicy), "%v", err)
		assert.Equal(t, "coding.env.NODE_ENV", domain.As(err).Details[0].Field)
	})
	t.Run("too many", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", nil)
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		env := map[string]string{}
		for i := 0; i <= engine.MaxCallEnvVars; i++ {
			env["VAR_"+strings.Repeat("X", i+1)] = "abcdefgh"
		}
		h.set.s.Env = env
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.True(t, domain.HasCode(err, coding.CodeRemotePolicy), "%v", err)
	})
	t.Run("names the daemon takes, literals and references", func(t *testing.T) {
		h := newHosts(t)
		a := h.nodeFrom("node-a", nil)
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.set.s.Env = map[string]string{"NODE_ENV": "development", "APP_TOKEN": "secret:app-token", "GOPROXY": "https://proxy.example.test", "CI": "true1"}
		_, err := a.Open(ctx, hostRef, "p.w1", coding.OpenInput{Repo: "app"})
		require.NoError(t, err)
	})
	t.Run("the engine's own check is what judges (a change of the Workspace version that moves it fails here)", func(t *testing.T) {
		var zero engine.Engine
		require.NoError(t, zero.CheckCallEnv(engine.CallEnv{"APP_TOKEN": "abcdefgh"}))
		require.Error(t, zero.CheckCallEnv(engine.CallEnv{"PATH": "abcdefgh"}))
		require.Error(t, zero.CheckCallEnv(engine.CallEnv{"APP_TOKEN": "abc"}))
	})
}

// The environment of a command on a host is resolved on the node at the call,
// goes with that command alone and is in nothing the node keeps.
func TestTheEnvironmentOfACommandReachesTheHostAndNothingElse(t *testing.T) {
	const secret = "s3cr3t-value-0123456789"
	h := newHostsOf(t, daemontest.Config{CallerEnv: true})
	var resolved int
	a := h.nodeFrom("node-a", func(d *coding.Deps) {
		d.Secrets = func(_ context.Context, in domain.SecretContext, ref string) (string, error) {
			assert.Equal(t, hostRef.App, in.App)
			if ref != "secret:app-token" {
				return "", domain.New("not_found.secret", "no such secret")
			}
			resolved++
			return secret, nil
		}
	})
	h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
	h.set.s.Env = map[string]string{"APP_TOKEN": "secret:app-token", "APP_MODE": "staging-mode"}
	h.up(a, "p.w1")

	r, err := h.callAs(a, "p.w1", "c1", "shell", map[string]any{"command": `printf 'token=%s mode=%s len=%s\n' "$APP_TOKEN" "$APP_MODE" "${#APP_MODE}"`})
	require.NoError(t, err)
	text := r.text(t)
	// a value sent with a command is redacted from what it prints, a literal's too (the host cannot tell them apart)
	assert.Contains(t, text, "mode=[APP_MODE]", "the host's redaction")
	assert.Contains(t, text, "len=12", "the command had the literal")
	assert.NotContains(t, text, "staging-mode")
	assert.NotContains(t, text, secret, "and printed no value of a reference")
	assert.Contains(t, text, "token=[", "the command had the reference's value: it was redacted where it was printed")
	assert.Equal(t, 1, resolved, "resolved at the call, once")
	raw, _ := json.Marshal(r)
	assert.NotContains(t, string(raw), secret)

	// a second command resolves again: nothing was kept
	_, err = h.callAs(a, "p.w1", "c2", "shell", map[string]any{"command": "true"})
	require.NoError(t, err)
	assert.Equal(t, 2, resolved)

	// the value is in no row, no log and no reply of a read the node made after
	w := h.row("p.w1")
	rowJSON, _ := json.Marshal(w)
	assert.NotContains(t, string(rowJSON), secret)
	assert.NotContains(t, h.logs.String(), secret)
	assert.NotContains(t, strings.ToLower(h.logs.String()), "run.loa.workspace/env", "no log line names the key either")
	post, _ := json.Marshal(h.poster.seen())
	assert.NotContains(t, string(post), secret)
}

// A reference that does not resolve refuses the command with the variable's
// name; a host whose daemon takes no environment says why, and nothing runs.
func TestAnEnvironmentThatCannotBeSentRefusesTheCommand(t *testing.T) {
	t.Run("a reference that does not resolve", func(t *testing.T) {
		h := newHostsOf(t, daemontest.Config{CallerEnv: true})
		a := h.nodeFrom("node-a", func(d *coding.Deps) {
			d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
				return "", domain.New("not_found.secret", "no such secret: very-private-detail")
			}
		})
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.set.s.Env = map[string]string{"APP_TOKEN": "secret:app-token"}
		h.up(a, "p.w1")
		before := len(h.d.Requests())
		r, err := h.callAs(a, "p.w1", "c1", "shell", map[string]any{"command": "true"})
		require.NoError(t, err)
		require.NotNil(t, r.Error, "the refusal is the reply the agent reads")
		assert.Equal(t, engine.CodeEnvUnresolved, r.Error.Code)
		assert.Contains(t, r.Error.Reason, "APP_TOKEN")
		assert.NotContains(t, r.Error.Reason, "very-private-detail")
		for _, q := range h.d.Requests()[before:] {
			assert.NotEqual(t, "shell", q.Tool, "the host was not asked")
		}
	})
	t.Run("a value the daemon would refuse", func(t *testing.T) {
		h := newHostsOf(t, daemontest.Config{CallerEnv: true})
		a := h.nodeFrom("node-a", func(d *coding.Deps) {
			d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) { return "ab", nil }
		})
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.set.s.Env = map[string]string{"APP_TOKEN": "secret:app-token"}
		h.up(a, "p.w1")
		r, err := h.callAs(a, "p.w1", "c1", "shell", map[string]any{"command": "true"})
		require.NoError(t, err)
		require.NotNil(t, r.Error)
		assert.Contains(t, r.Error.Reason, "APP_TOKEN")
	})
	t.Run("a host whose image takes no environment", func(t *testing.T) {
		h := newHostsOf(t, daemontest.Config{})
		a := h.nodeFrom("node-a", nil)
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.set.s.Env = map[string]string{"APP_MODE": "staging-mode"}
		h.up(a, "p.w1")
		r, err := h.callAs(a, "p.w1", "c1", "shell", map[string]any{"command": "true"})
		require.NoError(t, err)
		require.NotNil(t, r.Error)
		assert.Equal(t, "internal.workspace_host_policy", r.Error.Code)
		assert.Contains(t, r.Error.Reason, "shell.caller_env")
		assert.Contains(t, r.Error.Reason, "scripts/workspace-image.sh")
	})
	t.Run("no environment, no key on the call", func(t *testing.T) {
		h := newHostsOf(t, daemontest.Config{})
		a := h.nodeFrom("node-a", nil)
		h.set.s.Workspace = &coding.WorkspaceSection{Provisioner: provision.MemoryBackend}
		h.up(a, "p.w1")
		r, err := h.callAs(a, "p.w1", "c1", "shell", map[string]any{"command": "echo plain"})
		require.NoError(t, err)
		assert.Nil(t, r.Error)
		assert.Contains(t, r.text(t), "plain")
	})
}

// A node that may place a workspace on a host says, where the agent reads the
// tools, what a host bounds that a local engine does not; a node that cannot
// says nothing of it.
func TestTheToolsSayWhatAHostBoundsOnlyWhereAHostMayBe(t *testing.T) {
	describe := func(h *hostWorld, edit func(*coding.Deps)) map[string]string {
		m := h.nodeFrom("node-a", edit)
		out := map[string]string{}
		for _, tool := range m.For(agentScope(), nil).Tools() {
			out[tool.Name] = tool.Description
		}
		return out
	}
	with := describe(newHosts(t), nil)
	require.Contains(t, with, "ws_write")
	assert.Contains(t, with["ws_write"], "64 KiB")
	assert.Contains(t, with["ws_read"], "binary file and an image are refused")
	without := describe(newHosts(t), func(d *coding.Deps) { d.Provisioners = nil })
	require.Contains(t, without, "ws_write")
	assert.NotContains(t, without["ws_write"], "on a host")
	assert.NotContains(t, without["ws_read"], "on a host")
}

// The listing of a session's workspaces says where a workspace on a host is,
// by the backend's own handle (what a kept disk is found by), and never the
// daemon's endpoint or anything of its token.
func TestTheListingSaysWhereAWorkspaceOnAHostIs(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	w := h.up(a, "p.w1")
	j := coding.JSONOf(w)
	require.NotNil(t, j.Host)
	assert.Equal(t, provision.MemoryBackend, j.Host.Backend)
	assert.Equal(t, w.Host.ID, j.Host.ID)
	assert.NotEmpty(t, j.Host.ID)
	assert.Equal(t, "open", j.Host.State)
	assert.Equal(t, 1, j.Host.Generation)
	raw, err := json.Marshal(j)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), w.Host.Endpoint, "no endpoint")
	assert.NotContains(t, string(raw), w.Host.TokenSHA256, "no hash of a token")
	assert.NotContains(t, string(raw), hostToken)

	local := coding.JSONOf(coding.Workspace{Actor: "p.w2", Name: "w2", State: coding.StateOpen})
	assert.Nil(t, local.Host, "a local workspace has no host")
	raw, _ = json.Marshal(local)
	assert.NotContains(t, string(raw), "host")
}

// The key a host's token is made from is the environment's and can be rotated or erased: a host made
// under another key is lost with a reason that says so, never an internal error that repeats for ever.
func TestAHostWhoseTokenKeyChangedIsLostWithTheReason(t *testing.T) {
	for name, state := range map[string]string{"provisioning": "begin", "open": "up"} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			rotated := false
			a := h.nodeFrom("node-a", func(d *coding.Deps) {
				inner := d.HostToken
				d.HostToken = func(ctx context.Context, id string, gen int) (string, string, error) {
					if rotated {
						tok := hostToken + "-rotated"
						return tok, tokenHash(tok), nil
					}
					return inner(ctx, id, gen)
				}
			})
			h.onBackend(provision.MemoryBackend)
			if state == "begin" {
				h.begin(a, "p.w1")
			} else {
				h.up(a, "p.w1")
			}
			rotated = true
			require.NoError(t, a.MakeDue(context.Background(), "p.w1")) // an open host is looked at hourly: the look, now
			h.sweep(a)
			w := h.row("p.w1")
			require.Equal(t, coding.HostLost, w.Host.State)
			assert.Contains(t, w.Host.Reason, "coding-host-key")
			assert.Contains(t, w.Host.Reason, "rotated or erased")
			assert.NotContains(t, h.logs.String(), hostToken)
		})
	}
}

// A host that was never made because its backend could not be reached is lost at its deadline saying
// so, not only that it was "not ready".
func TestAHostThatCouldNotBeMadeIsLostNamingTheCause(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.nodeFrom("node-a", nil)
	h.onBackend(provision.MemoryBackend)
	h.open(a, "p.w1")
	h.prov.SetUnavailable(true)
	require.NoError(t, a.MakeDue(ctx, "p.w1"))
	_ = a.Reconcile(ctx) // the pass fails, retryably, and is backed off
	h.clock.Advance(coding.DefaultProvisionDeadline + time.Minute)
	require.NoError(t, a.MakeDue(ctx, "p.w1"))
	_ = a.Reconcile(ctx)
	w := h.row("p.w1")
	require.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "not ready by its deadline")
	assert.Contains(t, w.Host.Reason, "the last thing that went wrong was")
}

// tidying is a provisioner that counts how often the node asked it to tidy what its hosts shared.
type tidying struct {
	provision.Provisioner
	mu sync.Mutex
	n  int
}

func (t *tidying) Tidy(context.Context) error { t.mu.Lock(); defer t.mu.Unlock(); t.n++; return nil }
func (t *tidying) tidied() int                { t.mu.Lock(); defer t.mu.Unlock(); return t.n }

// What a backend's hosts share (the Docker backend's network) goes when no host of the backend is
// left, asked by the orphan sweep, and not while a host is.
func TestTheOrphanSweepTidiesWhatHostsShareOnlyWhenNoneIsLeft(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	tp := &tidying{Provisioner: h.prov}
	a := h.nodeFrom("node-a", func(d *coding.Deps) { d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: tp} })
	h.onBackend(provision.MemoryBackend)
	require.NoError(t, a.SweepOrphans(ctx))
	assert.Equal(t, 1, tp.tidied(), "no host: tidied")
	h.begin(a, "p.w1")
	require.NoError(t, a.SweepOrphans(ctx))
	assert.Equal(t, 1, tp.tidied(), "a host the workspace claims: left alone")
}

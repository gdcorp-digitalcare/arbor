package coding

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/files"
)

// Config is the module's section of an app's configuration, its coding.*
// keys (docs/2026-11-09-design-coding-tools.md §1, docs/configuration-model.md §6): the
// repositories a workspace may clone (coding.repo.<alias>), the local clone a
// dev node works beside (coding.workspace.local), what the file operations
// may not read (coding.paths.deny_read), the checks an edit must pass
// (coding.check.<language>), when a checkpoint is made, how long a closed
// workspace's clone is kept, and the shell's, the sandbox's and the browser's
// policy.
// The bundle declares uses.coding; everything a workspace may reach is here.
// The section is the environment's (scope=env) and read live: a workspace
// reads it at its open, the agent that spawned it's overrides of
// coding.check applied, and keeps it as that workspace's policy.
type Config struct {
	// Repos are the repositories by alias (coding.repo.<alias>): a
	// workspace's spawn names one.
	Repos map[string]Repo `json:"repo,omitempty" arbor:""`
	// Workspace is coding.workspace.*: local, the existing clone a spawn
	// with { local: true } works beside (the node must list it under
	// --coding-roots); provisioner, where the environment's workspaces
	// live; host, the size of a host they live on.
	Workspace *WorkspaceSection `json:"workspace,omitempty" arbor:""`
	// Sandbox is the local provider's strategy around every process
	// (the workspace module's engine/sandbox): auto (the default, the strongest the node
	// has and allows), seatbelt, bubblewrap, or none (written by a person
	// for a dev box; the node must list it in --coding-sandbox).
	Sandbox string `json:"sandbox,omitempty" arbor:""`
	// Network is coding.network.*: allow, the domains a process may reach
	// through the node's proxy.
	Network *Network `json:"network,omitempty" arbor:""`
	// Paths is coding.paths.*: deny_read, globs the file operations may
	// not read (nor write, nor create), added to the built-in list.
	Paths *Paths `json:"paths,omitempty" arbor:""`
	// Env is the child's environment, name to a literal or a secret:
	// reference (W2's shell).
	Env map[string]string `json:"env,omitempty" arbor:""`
	// Shell is coding.shell.*: a command's timeout and its ceiling,
	// the characters returned inline, what an overrun does.
	Shell *Shell `json:"shell,omitempty" arbor:""`
	// Check is coding.check.<language>: a command run on an edited file of
	// that language before the edit lands; a non-zero exit rejects it. An
	// agent may have its own (actor.<name>.coding.check.<language>, by the
	// agent's definition name), read for the workspaces it spawns.
	Check map[string]string `json:"check,omitempty" arbor:"scope=env|actor"`
	// Tool is coding.tool.*: which of the edit formats an agent's
	// workspace tools offer. tool.patch.enabled offers ws_patch (Codex's
	// grammar) in place of ws_edit and ws_write; unset, it follows the
	// agent's model family (a GPT, o-series or codex id on OpenAI's
	// responses or chat API). An agent may have its own
	// (actor.<name>.coding.tool.patch.enabled).
	Tool *Tools `json:"tool,omitempty" arbor:"scope=env|actor"`
	// Approve is the patterns that hold a command for approval beside the
	// built-in destructive set.
	Approve []string `json:"approve,omitempty" arbor:""`
	// Browser is on or off: a workspace's browser (playwright-mcp).
	Browser string `json:"browser,omitempty" arbor:""`
	// Keep is how long a closed workspace's clone is kept (default
	// DefaultKeep).
	Keep domain.Duration `json:"keep,omitempty" arbor:""`
	// Checkpoint is turn (a checkpoint at the end of any workspace turn
	// that left the tree dirty) or "" (at a checkout over a dirty tree and
	// at the end only).
	Checkpoint string `json:"checkpoint,omitempty" arbor:""`
	// Trifecta is acknowledged when a person read the warning that a
	// workspace holds all three legs.
	Trifecta string `json:"trifecta,omitempty" arbor:""`
}

// WorkspaceSection is coding.workspace.*: the local clone a dev node works
// beside, and where the environment's workspaces live. Both are the
// environment's (scope=env, as the whole section is): a session, an actor
// and the bundle cannot choose where a workspace's tree is, which is the
// environment's to decide (docs/2026-12-15-design-remote-workspaces.md §4).
type WorkspaceSection struct {
	// Local is coding.workspace.local, the dev node's existing clone.
	Local string `json:"local,omitempty" arbor:""`
	// Provisioner is coding.workspace.provisioner: "" or local, the node's
	// own engines (the default); docker, a container of the node's own Docker
	// on the machine it runs on, made from the image the node's flag names.
	// A backend the node was not given (--coding-docker-image) is refused at
	// the open, never silently local.
	Provisioner string `json:"provisioner,omitempty" arbor:""`
	// Host is coding.workspace.host: the size a workspace's host is made
	// with, within the node's ceilings.
	Host *HostSize `json:"host,omitempty" arbor:""`
}

// HostSize is coding.workspace.host.*: the resources of a host. A zero
// field is the backend's default; the node's ceilings (--coding-host-max-*)
// refuse a size past them at the open.
type HostSize struct {
	CPUs      float64 `json:"cpus,omitempty" arbor:""`
	MemoryMiB int64   `json:"memory_mib,omitempty" arbor:""`
	PIDs      int64   `json:"pids,omitempty" arbor:""`
}

// Tools is coding.tool.*.
type Tools struct {
	Patch *ToolSwitch `json:"patch,omitempty" arbor:""`
}

// ToolSwitch turns a tool on or off; Enabled nil leaves it to its default.
type ToolSwitch struct {
	Enabled *bool `json:"enabled,omitempty" arbor:""`
}

// PatchEnabled is coding.tool.patch.enabled, nil when unset.
func (c Config) PatchEnabled() *bool {
	if c.Tool == nil || c.Tool.Patch == nil {
		return nil
	}
	return c.Tool.Patch.Enabled
}

// Network is coding.network.*.
type Network struct {
	Allow []string `json:"allow,omitempty" arbor:""`
}

// Paths is coding.paths.*.
type Paths struct {
	DenyRead []string `json:"deny_read,omitempty" arbor:""`
}

// Repo is one repository alias (coding.repo.<alias>.*): the URL, the ref a
// workspace opens at (default the remote's default branch), the credential
// (a secret: reference, resolved at the git call on the node's side, never in
// the clone or a recorded call) and what a push may do.
type Repo struct {
	URL  string `json:"url,omitempty" arbor:"host"`
	Ref  string `json:"ref,omitempty" arbor:""`
	Auth string `json:"auth,omitempty" arbor:"secret"`
	// Push is branch (the session's branch only, the default) or none.
	Push string `json:"push,omitempty" arbor:""`
}

// PushOf is the alias's push rule: branch unless it says none.
func (r Repo) PushOf() string {
	if r.Push == PushNone {
		return PushNone
	}
	return PushBranch
}

// Shell is coding.shell.*.
type Shell struct {
	Timeout     domain.Duration `json:"timeout,omitempty" arbor:""`
	MaxTimeout  domain.Duration `json:"max_timeout,omitempty" arbor:""`
	OutputChars int             `json:"output_chars,omitempty" arbor:""`
	OnTimeout   string          `json:"on_timeout,omitempty" arbor:""`
}

// policy is the limits as the engine's policy holds them, nil for none.
func (s *Shell) policy() *engine.Shell {
	if s == nil {
		return nil
	}
	return &engine.Shell{Timeout: engine.Duration(s.Timeout), MaxTimeout: engine.Duration(s.MaxTimeout), OutputChars: s.OutputChars, OnTimeout: s.OnTimeout}
}

// The values of Repo.Push, Config.Sandbox and Config.Checkpoint.
const (
	PushBranch        = "branch"
	PushNone          = "none"
	CheckpointTurn    = "turn"
	SandboxAuto       = "auto"
	SandboxSeatbelt   = "seatbelt"
	SandboxBubblewrap = "bubblewrap"
	SandboxNone       = "none"
)

// BackendLocal is coding.workspace.provisioner's default and its name for
// the node's own engines.
const BackendLocal = "local"

// KeepFor is how long the configuration keeps a closed workspace's clone.
func (c Config) KeepFor() time.Duration {
	if c.Keep > 0 {
		return time.Duration(c.Keep)
	}
	return DefaultKeep()
}

// LocalPath is coding.workspace.local, "" when unset.
func (c Config) LocalPath() string {
	if c.Workspace == nil {
		return ""
	}
	return c.Workspace.Local
}

// DenyRead is coding.paths.deny_read, nil when unset.
func (c Config) DenyRead() []string {
	if c.Paths == nil {
		return nil
	}
	return c.Paths.DenyRead
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var aliasRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// SettingsDetails checks the section's values (domain.SettingsChecker):
// alias names, a URL per alias, auth a reference (never a literal: nothing
// secret is stored), the enums, the durations. Fields are below coding.
func (c *Config) SettingsDetails() []domain.Detail {
	if c == nil {
		return nil
	}
	var out []domain.Detail
	var credentialed []string // the auth keys coding.sandbox none is refused with
	for _, alias := range sortedKeys(c.Repos) {
		r, f := c.Repos[alias], "repo."+alias
		if !aliasRE.MatchString(alias) {
			out = append(out, domain.FieldDetail(f, "format.name", "an alias is a lower-case letter, then up to 31 of a-z, 0-9, _ or -"))
		}
		if strings.TrimSpace(r.URL) == "" {
			out = append(out, domain.FieldDetail(f+".url", "required", "a repository alias names its URL"))
		} else if strings.HasPrefix(r.URL, "-") || strings.ContainsAny(r.URL, "\x00\n ") {
			out = append(out, domain.FieldDetail(f+".url", "format", "not a repository URL"))
		} else if d, over := bounded(f+".url", "a repository's URL", r.URL, engine.MaxRemoteURL); over {
			out = append(out, d)
		}
		if r.Push != "" && r.Push != PushBranch && r.Push != PushNone {
			out = append(out, domain.FieldDetail(f+".push", "enum", "push is branch or none"))
		}
		if c.Sandbox == SandboxNone && strings.TrimSpace(r.Auth) != "" {
			out = append(out, domain.FieldDetail(f+".auth", "unconfined", UnconfinedReason))
			credentialed = append(credentialed, "coding.repo."+alias+".auth")
		}
	}
	if len(credentialed) > 0 {
		out = append(out, domain.FieldDetail("sandbox", "unconfined", "none, with a credential on "+strings.Join(credentialed, ", ")+": "+UnconfinedReason))
	}
	if l := c.LocalPath(); l != "" && !filepath.IsAbs(l) {
		out = append(out, domain.FieldDetail("workspace.local", "format.path", "the local clone is an absolute path on the node"))
	} else if why := files.PatternFault(c.LocalPath()); why != "" {
		// the path reaches the sandbox's profile: the engine's own check
		out = append(out, domain.FieldDetail("workspace.local", "format.path", "the local clone's path is not taken where "+why))
	} else if strings.Contains(c.LocalPath(), `\`) {
		// the engine refuses a path with a backslash at the open; refused here, at the write
		out = append(out, domain.FieldDetail("workspace.local", "format.path", "the local clone's path is not taken where it holds a backslash"))
	}
	if w := c.Workspace; w != nil {
		if w.Provisioner != "" && !aliasRE.MatchString(w.Provisioner) {
			out = append(out, domain.FieldDetail("workspace.provisioner", "enum", "provisioner is local, or the name of a backend the node was given (docker, agentcore)"))
		}
		if h := w.Host; h != nil {
			if h.CPUs < 0 {
				out = append(out, domain.FieldDetail("workspace.host.cpus", "range", "cpus is positive, or unset for the backend's default"))
			}
			if h.MemoryMiB < 0 {
				out = append(out, domain.FieldDetail("workspace.host.memory_mib", "range", "memory_mib is positive, or unset for the backend's default"))
			}
			if h.PIDs < 0 || (h.PIDs != 0 && h.PIDs < provision.MinPIDs) {
				out = append(out, domain.FieldDetail("workspace.host.pids", "range", fmt.Sprintf("pids is at least %d (each running command holds about ten for its sandbox helper), or unset for the backend's default", provision.MinPIDs)))
			}
		}
	}
	switch c.Sandbox {
	case "", SandboxAuto, SandboxSeatbelt, SandboxBubblewrap, SandboxNone:
	default:
		out = append(out, domain.FieldDetail("sandbox", "enum", "sandbox is auto, seatbelt, bubblewrap or none"))
	}
	if c.Checkpoint != "" && c.Checkpoint != CheckpointTurn {
		out = append(out, domain.FieldDetail("checkpoint", "enum", "checkpoint is turn, or unset"))
	}
	if c.Browser != "" && c.Browser != "on" && c.Browser != "off" {
		out = append(out, domain.FieldDetail("browser", "enum", "browser is on or off"))
	}
	if c.Trifecta != "" && c.Trifecta != "acknowledged" {
		out = append(out, domain.FieldDetail("trifecta", "enum", "trifecta is acknowledged, or unset"))
	}
	if c.Keep < 0 {
		out = append(out, domain.FieldDetail("keep", "range", "keep is a positive duration"))
	}
	for _, name := range sortedKeys(c.Env) {
		switch {
		case !engine.EnvNameOK(name):
			out = append(out, domain.FieldDetail("env."+name, "format.name", "a variable's name is a letter or _, then letters, digits or _"))
		case engine.EnvReserved(name):
			out = append(out, domain.FieldDetail("env."+name, "reserved", name+" is the module's: the child's PATH, HOME, TMPDIR and proxy are set by the module"))
		default:
			if d, over := bounded("env."+name, "a variable's name", name, engine.MaxEnvName); over {
				out = append(out, d)
			}
		}
	}
	// a pattern or a host is written into the sandbox's profile and the
	// proxy's rules: the engine's own check (files.PatternFault) refuses a
	// double quote or a control character, here at the write too, never
	// echoing the value
	if c.Paths != nil {
		for i, x := range c.Paths.DenyRead {
			if why := files.PatternFault(x); why != "" {
				out = append(out, domain.FieldDetail(fmt.Sprintf("paths.deny_read.%d", i), "format", "a pattern is not taken where "+why))
			}
		}
	}
	if c.Network != nil {
		for i, a := range c.Network.Allow {
			if why := files.PatternFault(a); why != "" {
				out = append(out, domain.FieldDetail(fmt.Sprintf("network.allow.%d", i), "format.host", "a host is not taken where "+why))
				continue
			}
			h := strings.TrimPrefix(strings.TrimSpace(a), "*.")
			if h == "" || strings.ContainsAny(h, "/:* ") {
				out = append(out, domain.FieldDetail(fmt.Sprintf("network.allow.%d", i), "format.host", "a host name, or *.suffix for its subdomains (no scheme, port or path)"))
			} else if d, over := bounded(fmt.Sprintf("network.allow.%d", i), "a host", strings.TrimSpace(a), engine.MaxHost); over {
				out = append(out, d)
			}
		}
	}
	for _, lang := range sortedKeys(c.Check) {
		if strings.TrimSpace(c.Check[lang]) == "" {
			out = append(out, domain.FieldDetail("check."+lang, "required", "a check is a command"))
		}
	}
	return out
}

// bounded is the detail of a string a workspace's tool descriptions print
// past the engine's bound for it (engine.MaxRemoteURL, MaxHost,
// MaxEnvName), which engine.New refuses: refused here at the settings
// write, on its field, so an operator hears it there and not at an open.
func bounded(field, what, s string, bound int) (domain.Detail, bool) {
	n := utf8.RuneCountInString(s)
	if n <= bound {
		return domain.Detail{}, false
	}
	return domain.FieldDetail(field, "too_long", fmt.Sprintf("%s is at most %d characters (this one is %d): a workspace's tool descriptions print it", what, bound, n)), true
}

// ConfigOf is the module's section of cfg for the actor named (its
// definition's name; "": none), each key resolved for it (module.SettingsOf).
func ConfigOf(cfg *domain.AppSettings, actor string) (Config, error) {
	return module.SettingsOf[Config](cfg, SettingsFace(), actor, nil)
}

// WithLocal is s with coding.workspace.local set to dir when the section
// names no local clone, what a dev node's `arbor run` gives the project's
// directory; the section as it then stands.
func WithLocal(s domain.AppSettings, dir string) (domain.AppSettings, Config, error) {
	c, err := ConfigOf(&s, "")
	if err != nil {
		return s, Config{}, err
	}
	if c.LocalPath() != "" {
		return s, c, nil
	}
	c.Workspace = &WorkspaceSection{Local: dir}
	raw, err := json.Marshal(c)
	if err != nil {
		return s, Config{}, domain.Internal("coding: encode the section", err)
	}
	return s.WithSection(Name, raw), c, nil
}

// SettingsFace is the module's section of the configuration
// (module.Module.Settings): coding.*, the environment's and read live, its
// words by path.
func SettingsFace() *module.Settings {
	return &module.Settings{Section: Name, Tag: "scope=env,live", Zero: &Config{}, Docs: configDocs()}
}

// configDocs is each coding.* key's words.
func configDocs() map[string]module.Doc {
	return map[string]module.Doc{
		"coding": {Description: "the coding policy (docs/2026-11-09-design-coding-tools.md §1): the repositories a workspace may clone, the local clone a dev node works beside, what the file operations may not read, the checks an edit must pass; read when a workspace opens, which keeps it for its life. A bundle that declares uses.coding needs a repository or a local path here"},
		"coding.repo": {Description: "the repositories by alias (coding.repo.<alias>): a workspace's spawn names one, { repo: '<alias>' }; the bundle never names a remote",
			Example: `{"app":{"url":"https://github.com/acme/app.git","auth":"secret:github-token","push":"branch"}}`},
		"coding.repo.*.url":                {Description: "the repository's URL (https://, ssh, or a path on the node), at most 512 characters", Example: "https://github.com/acme/app.git"},
		"coding.repo.*.ref":                {Description: "the ref a workspace opens at; absent: the remote's default branch", Example: "main"},
		"coding.repo.*.auth":               {Description: "the credential the node's git uses to fetch and push, always a reference (a literal is refused, so nothing secret is stored): \"secret:<ref>\" to a token (\"user:token\", or a bare token) or a deploy key; resolved at the git call, never in the clone, the sandbox or a recorded call; absent: none", Example: "secret:github-token"},
		"coding.repo.*.push":               {Enum: []string{PushBranch, PushNone}, Default: PushBranch, Description: "what ws_push may do: branch pushes the workspace's own branch (a person approves each push); none refuses every push"},
		"coding.workspace":                 {Description: "the dev node's exception"},
		"coding.workspace.provisioner":     {Enum: []string{BackendLocal, "docker", "agentcore"}, Default: BackendLocal, Description: "where this environment's workspaces live: local, the node's own engines and disk (the default); docker, a container of the Docker on the machine the node runs on, made from the Workspace image the node's --coding-docker-image names, one workspace to a container and its disk a volume kept while the workspace is kept; agentcore, a session of an Amazon Bedrock AgentCore runtime the operator made (the node's --coding-agentcore-runtime), which keeps no disk: the workspace is saved before its host ends and built again from its branch. The environment's choice alone: a session, an actor and the bundle cannot set it, and a node that was not given the backend refuses the open (unavailable.workspace_remote), never opens it local. A workspace on a host refuses a policy it cannot honour: coding.paths.deny_read, coding.check, a coding.sandbox other than auto and coding.browser on (conflict.coding_remote_policy); coding.env is carried to each shell command, and the host's image must take it (shell.caller_env). Read when a workspace opens, which keeps it for its life"},
		"coding.workspace.host":            {Description: "the size of the host a workspace lives on (docker): a zero field is the backend's default, and the node's ceilings (--coding-host-max-cpus, --coding-host-max-memory-mib, --coding-host-max-pids) refuse a size past them at the open"},
		"coding.workspace.host.cpus":       {Default: "1", Description: "the cores a host may use, fractions allowed", Example: "2"},
		"coding.workspace.host.memory_mib": {Default: "1024", Description: "the memory a host may use, in MiB, with no swap beyond it", Example: "4096"},
		"coding.workspace.host.pids":       {Default: "256", Description: "the processes a host may hold: each running command holds about ten more for its sandbox helper, so the least is 160", Example: "512"},
		"coding.workspace.local": {Description: "an existing clone on the node a spawn with { local: true } works beside, in a work tree of its own on its own branch; the node must list it under --coding-roots (arbor run sets it to the project's directory)",
			Example: "/Users/me/src/app"},
		"coding.sandbox": {Enum: []string{SandboxAuto, SandboxSeatbelt, SandboxBubblewrap, SandboxNone}, Default: SandboxAuto, Description: "the OS sandbox every command of a workspace runs under: auto, the strongest the node has and allows (Seatbelt on macOS, bubblewrap on Linux); seatbelt or bubblewrap by name; none, no isolation, written by a person for a dev box (a warning, and the node must list none in --coding-sandbox): a command there can write the repository's git configuration, so a repository's auth is refused with it (at the settings' write, at a workspace's open and at its push): it could redirect the push or the mirror's fetch and obtain the token; and a node whose --coding-sandbox allows none (or whose sandboxes are unknown) refuses a workspace that holds a credential, a repository's auth or a coding.env secret reference (a process environment is readable by the node's other processes), at its open and push, whatever the workspace's own sandbox (the settings' write cannot know each node's flag). A strategy the node lacks refuses every command (unavailable.sandbox): there is no silent fallback"},
		"coding.network": {Description: "what a workspace's processes may reach: their only route out is the node's proxy (HTTP CONNECT and SOCKS5 on loopback, outside the sandbox)"},
		"coding.network.allow": {Description: "the hosts a process may reach through the node's proxy (exact, or *.suffix for the subdomains); the proxy resolves each and refuses loopback, private, link-local and metadata addresses unless the operator's --http-allow allows them; each host at most 260 characters; the workspace's own listening ports on loopback are implied; tools that ignore HTTP_PROXY (plain ssh, most database drivers) do not connect",
			Example: `["registry.npmjs.org","*.github.com"]`},
		"coding.paths": {Description: "the file operations' paths"},
		"coding.paths.deny_read": {Description: "globs the file operations may not read, write or create, added to the built-in .env*, *.pem, *.key and id_*; a glob without / matches a name at any depth",
			Example: `["secrets/**","*.p12"]`},
		"coding.env":                {Description: "the child's environment beside the module's own (PATH, a HOME and TMPDIR of the workspace's, the proxy's variables, PAGER=cat and the non-interactive set): name to a literal or a reference (secret:<ref>, ${NAME}) resolved at each command, never stored as its value and redacted from the output; nothing of the node's environment is inherited; a name is at most 64 characters", Example: `{"NODE_ENV":"development","NPM_TOKEN":"secret:npm"}`},
		"coding.shell":              {Description: "the shell's limits: the timeout and its ceiling, the characters returned inline (head and tail; the whole output stored), what an overrun becomes"},
		"coding.shell.timeout":      {Default: "120s", Description: "a command's default timeout"},
		"coding.shell.max_timeout":  {Default: "600s", Description: "the most a command may ask for"},
		"coding.shell.output_chars": {Default: "30000", Description: "the characters of output returned inline, head and tail"},
		"coding.shell.on_timeout":   {Enum: []string{"background", "kill"}, Default: "background", Description: "what a command that outruns its timeout becomes"},
		"coding.check": {Description: "a command run on an edited file of a language before the edit lands (coding.check.<language>: go, python, typescript, ...); a non-zero exit rejects the edit; an agent may have its own (actor.<name>.coding.check.<language>), read for the workspaces it spawns. The check runs through the shell, under the workspace's sandbox, on the candidate's path",
			Example: `{"go":"gofmt -l"}`},
		"coding.tool":       {Description: "which edit format the workspace tools offer an agent (docs/2026-11-09-design-coding-tools.md §2.10); an agent may have its own, actor.<name>.coding.tool.*"},
		"coding.tool.patch": {Description: "ws_patch, Codex's apply_patch grammar (*** Begin Patch ... *** End Patch), the format GPT models are trained on"},
		"coding.tool.patch.enabled": {Description: "true offers ws_patch in place of ws_edit and ws_write, false the replace tools; unset, an agent whose model speaks OpenAI's responses or chat API with a GPT, o-series or codex model id gets ws_patch and every other agent ws_edit and ws_write (the research's per-model split)",
			Example: "true"},
		"coding.approve":    {Description: "command patterns that hold an agent's shell call for a person's approval, beside the built-in destructive set (rm -r outside the build directories, git push, git reset --hard, git clean -f, git checkout -- ., chmod -R, curl | sh, mkfs, DROP, TRUNCATE): a `*` spans anything, and every simple command of a chain, a pipe, a substitution or a loop is judged; what does not parse is held; an approval is remembered for the session by the whole invocation. Command text decides when to ask, never what is allowed: the sandbox is the boundary", Example: `["npm publish*","docker *"]`},
		"coding.browser":    {Enum: []string{"on", "off"}, Default: "off", Description: "whether a workspace may run a browser (W2)"},
		"coding.keep":       {Default: "168h", Description: "how long a closed workspace's clone is kept on the node before its work tree is pruned (the branch stays)"},
		"coding.checkpoint": {Enum: []string{CheckpointTurn}, Description: "turn commits a checkpoint at the end of any workspace turn that left the tree dirty (for environments that fork often); absent: only before a checkout over a dirty tree and when the workspace ends"},
		"coding.trifecta":   {Enum: []string{"acknowledged"}, Description: "a person read the requirements check's warning that a workspace reads untrusted content, holds credentials (a coding.env or repository auth reference) and can reach out (coding.network.allow, or a push), and clears it; a fact, not a control"},
	}
}

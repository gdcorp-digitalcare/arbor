package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The project directory (docs/2026-10-10-design-application.md §3, §6): arbor.yaml at
// its root names the app, its package scope, the environments it deploys
// to and the settings defaults every deploy carries; package.json holds the
// version; .arbor/ holds the CLI's own state for this checkout (the local
// node's port) and is never committed. A token is never in the project: it
// lives under the user's home, ~/.arbor/envs/<project>/<env>/token.

const (
	// localEnv is the project's dev node (arbor dev watch), never listed
	// in arbor.yaml: http://127.0.0.1:<port>.
	localEnv = "local"
	// defaultLocalPort is the local node's port when .arbor/port names none.
	defaultLocalPort = 8787
	// projectStateDir is the project's own state, gitignored.
	projectStateDir = ".arbor"
	// portFile is the local node's port, under projectStateDir.
	portFile = "port"
)

// project is a loaded project directory.
type project struct {
	Dir          string // absolute
	Name         string
	Scope        string
	Environments []projectEnv
	// Dev is arbor.yaml's dev block: what arbor dev watch runs the local
	// node with (devconfig.go).
	Dev devBlock
}

// projectEnv is one environment arbor.yaml names: a node the project knows
// by name.
type projectEnv struct {
	Name string `yaml:"name" json:"name"`
	Host string `yaml:"host" json:"host"`
	// DataDir is the environment's single-node data directory when it runs on
	// this machine (arbor dev clone --from reads it); empty for a node elsewhere.
	DataDir string `yaml:"data-dir,omitempty" json:"data_dir,omitempty"`
}

// projectFile is arbor.yaml as the CLI reads it (defaults and scope are
// also read by usecase.CollectBundleSources for a deploy).
type projectFile struct {
	Name         string       `yaml:"name"`
	Scope        string       `yaml:"scope"`
	Environments []projectEnv `yaml:"environments"`
	Dev          yaml.Node    `yaml:"dev"`
}

// findProject is the project the working directory is in: the nearest
// arbor.yaml upward. None is not_found.project.
func findProject() (*project, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, domain.Internal("read the working directory", err)
	}
	for dir := wd; ; {
		if _, err := os.Stat(filepath.Join(dir, usecase.ProjectFile)); err == nil {
			return loadProject(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, domain.New("not_found.project", "no "+usecase.ProjectFile+" here or in any directory above: run the command inside a project, or create one with arbor init --name <app>")
		}
		dir = parent
	}
}

// loadProject reads the project at dir.
func loadProject(dir string) (*project, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, domain.Internal("resolve the project directory", err)
	}
	raw, err := os.ReadFile(filepath.Join(abs, usecase.ProjectFile))
	if err != nil {
		return nil, domain.Invalid("cannot read "+usecase.ProjectFile, domain.FieldDetail(usecase.ProjectFile, "io", err.Error()))
	}
	var f projectFile
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, domain.Invalid(usecase.ProjectFile+" is not valid YAML", domain.FieldDetail(usecase.ProjectFile, "format.yaml", err.Error()))
	}
	// name is the app's name (bundle({ app })): the app a deploy creates
	if d := domain.AppNameDetail(f.Name); d != nil {
		d.Field = usecase.ProjectFile + ".name"
		return nil, domain.Invalid(domain.AppNameRule, *d)
	}
	if f.Scope != "" && !usecase.ValidPackageScope(f.Scope) {
		return nil, domain.Invalid(usecase.ProjectFile+"'s scope is not an npm scope", domain.FieldDetail(usecase.ProjectFile+".scope", "format.npm_scope", f.Scope))
	}
	dev, err := parseDevBlock(&f.Dev)
	if err != nil {
		return nil, err
	}
	return &project{Dir: abs, Name: f.Name, Scope: f.Scope, Environments: f.Environments, Dev: dev}, nil
}

// scope is the project's package scope, @arbor when arbor.yaml names none.
func (p *project) scope() string {
	if p == nil || p.Scope == "" {
		return usecase.DefaultPackageScope
	}
	return p.Scope
}

// envNames is local and every environment arbor.yaml lists.
func (p *project) envNames() []string {
	out := []string{localEnv}
	for _, e := range p.Environments {
		out = append(out, e.Name)
	}
	return out
}

// localPort is the port of the local node every command but dev watch
// talks to: ARBOR_DEV_PORT when it names a port (this shell's intent), else
// .arbor/port (the port dev watch last started on, or found a node on: a
// record, which can be stale), else arbor.yaml's dev.port, else 8787. It is
// dev watch's own order with the record between the variable and the
// configuration, so a dev watch --port is followed. dev watch picks its own
// port (devWatchPort) and never reads the file.
func (p *project) localPort() int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(devPortEnv))); err == nil && n > 0 && n <= 65535 {
		return n
	}
	if p == nil {
		return defaultLocalPort
	}
	if raw, err := os.ReadFile(filepath.Join(p.Dir, projectStateDir, portFile)); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	if p.Dev.Port > 0 {
		return p.Dev.Port
	}
	return defaultLocalPort
}

// clearLocalPort removes .arbor/port (arbor dev reset), so a stale port
// cannot outlive the node.
func (p *project) clearLocalPort() error {
	if err := os.Remove(filepath.Join(p.Dir, projectStateDir, portFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.Internal("remove the local port", err)
	}
	return nil
}

// recordLocalPort writes .arbor/port when it is missing or names another port.
func (p *project) recordLocalPort(port int) error {
	raw, err := os.ReadFile(filepath.Join(p.Dir, projectStateDir, portFile))
	if err == nil && strings.TrimSpace(string(raw)) == strconv.Itoa(port) {
		return nil
	}
	return p.setLocalPort(port)
}

// setLocalPort remembers the local node's port in .arbor/port.
func (p *project) setLocalPort(port int) error {
	dir := filepath.Join(p.Dir, projectStateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return domain.Internal("create "+projectStateDir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, portFile), []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil {
		return domain.Internal("write the local port", err)
	}
	return nil
}

// localHost is the local node's base URL.
func localHost(port int) string { return "http://127.0.0.1:" + strconv.Itoa(port) }

// envHost is the base URL of environment name: local's from the port, any
// other's from arbor.yaml. An environment arbor.yaml does not list is
// not_found.environment.
func (p *project) envHost(name string) (string, error) {
	if name == "" || name == localEnv {
		return localHost(p.localPort()), nil
	}
	if p != nil {
		for _, e := range p.Environments {
			if e.Name == name {
				return normalizeHost(e.Host), nil
			}
		}
	}
	err := domain.NotFound("environment", name)
	err.Reason = fmt.Sprintf("environment %q is not in %s: add it with arbor env set --name %s --host <url>", name, usecase.ProjectFile, name)
	return "", err
}

// normalizeHost is a host as a base URL: https:// when it names no scheme,
// no trailing slash.
func normalizeHost(h string) string {
	h = strings.TrimRight(strings.TrimSpace(h), "/")
	if h != "" && !strings.Contains(h, "://") {
		h = "https://" + h
	}
	return h
}

// validEnvName is an environment's name: a lowercase identifier.
func validEnvName(name string) bool {
	return domain.AudienceDetail("name", domain.Audience(name)) == nil
}

// ---- the home directory ------------------------------------------------------

// arborHome is ~/.arbor: tokens per project and environment, the local
// node's data per project. The home directory is $HOME's (tests set it).
func arborHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", domain.Internal("find the home directory", err)
	}
	return filepath.Join(home, ".arbor"), nil
}

// tokenPath is where environment env's token for project lives.
func tokenPath(projectName, env string) (string, error) {
	home, err := arborHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "envs", projectName, env, "token"), nil
}

// readToken is the stored token ("" when none).
func readToken(projectName, env string) (string, error) {
	p, err := tokenPath(projectName, env)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", domain.Internal("read the stored token", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

// writeToken stores a token, readable by the user only.
func writeToken(projectName, env, token string) (string, error) {
	p, err := tokenPath(projectName, env)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", domain.Internal("create the token directory", err)
	}
	if err := os.WriteFile(p, []byte(token+"\n"), 0o600); err != nil {
		return "", domain.Internal("store the token", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		return "", domain.Internal("store the token", err)
	}
	return p, nil
}

// localDataDir is the local node's data directory for project:
// ~/.arbor/projects/<name>/.
func localDataDir(projectName string) (string, error) {
	home, err := arborHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "projects", projectName), nil
}

// ---- resolving a node ---------------------------------------------------------

// target is the node a project command talks to.
type target struct {
	Env  string `json:"env"`
	Host string `json:"host"`
}

// flagChanged reports whether the command line set flag name (a
// persistent flag of the root included).
func flagChanged(cmd *cobra.Command, name string) bool {
	f := cmd.Flag(name)
	return f != nil && f.Changed
}

// nodeClient is a client of environment env: its host from the project
// (local: the project's port), its token from the home directory; --server
// and --token given on the command line override either. p may be nil
// outside a project: local is then port 8787, and any other environment
// needs --server.
func (cfg *cliConfig) nodeClient(cmd *cobra.Command, p *project, env string) (*client, target, error) {
	if env == "" {
		env = localEnv
	}
	t := target{Env: env}
	if flagChanged(cmd, "server") {
		t.Host = strings.TrimRight(cfg.Server, "/")
	} else {
		host, err := p.envHost(env)
		if err != nil {
			return nil, t, err
		}
		t.Host = host
	}
	token := ""
	if flagChanged(cmd, "token") {
		token = cfg.Token
	} else if p != nil {
		tok, err := readToken(p.Name, env)
		if err != nil {
			return nil, t, err
		}
		token = tok
	}
	local := t.Env == localEnv && !flagChanged(cmd, "server")
	c := &client{server: t.Host, token: token, http: httpClient(cfg.CA, cfg.DataDir), local: local}
	// --server names a node outright and is not checked: only --env local,
	// whose host is a port any project's node may hold, is.
	if local && p != nil {
		c.check = &projectCheck{project: p.Name}
	}
	return c, t, nil
}

// defaultServer is the operator's node outside a project when --server
// (ARBOR_SERVER) names none.
const defaultServer = "http://localhost:8080"

// operatorClient is the client of an operator's command (admin, trace,
// stats, soak, seed, watch, ...): --server when given (or ARBOR_SERVER, or
// the config of a command built outside the tree) with --token; else, inside
// a project, --env resolved as a project command resolves it (nodeClient);
// else defaultServer with --token. A resolution that fails is returned by
// the client's first request.
func (cfg *cliConfig) operatorClient(cmd *cobra.Command) *client {
	if cfg.Server != "" {
		return newClient(cfg)
	}
	p, err := optionalProject()
	if err != nil {
		return &client{err: err}
	}
	if p == nil {
		c := newClient(cfg)
		c.server, c.fallback = defaultServer, true
		return c
	}
	c, _, err := cfg.nodeClient(cmd, p, cfg.Env)
	if err != nil {
		return &client{err: err}
	}
	return c
}

// optionalProject is the project the working directory is in, or nil when
// there is none (a command that can work without one).
func optionalProject() (*project, error) {
	p, err := findProject()
	if domain.HasCode(err, "not_found.project") {
		return nil, nil
	}
	return p, err
}

// hostOnly is a base URL's host[:port] and path, without the scheme: what
// an .npmrc keys a registry's credentials by.
func hostOnly(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
	}
	return u.Host + strings.TrimRight(u.Path, "/")
}

// ---- editing arbor.yaml in place ---------------------------------------------

// editProjectFile rewrites arbor.yaml through its YAML tree, so the keys
// and comments edit leaves alone stay as they were. edit gets the
// document's top-level mapping.
func editProjectFile(dir string, edit func(top *yaml.Node) error) (before, after []byte, err error) {
	path := filepath.Join(dir, usecase.ProjectFile)
	before, err = os.ReadFile(path)
	if err != nil {
		return nil, nil, domain.Invalid("cannot read "+usecase.ProjectFile, domain.FieldDetail(usecase.ProjectFile, "io", err.Error()))
	}
	after, err = editYAML(before, edit)
	if err != nil {
		return nil, nil, err
	}
	return before, after, nil
}

// editYAML applies edit to the top-level mapping of a YAML document and
// renders it again (two-space indent).
func editYAML(raw []byte, edit func(top *yaml.Node) error) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, domain.Invalid(usecase.ProjectFile+" is not valid YAML", domain.FieldDetail(usecase.ProjectFile, "format.yaml", err.Error()))
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, domain.Invalid(usecase.ProjectFile+" is a mapping", domain.FieldDetail(usecase.ProjectFile, "format.yaml", "the file's top level is a mapping of keys"))
	}
	if err := edit(doc.Content[0]); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, domain.Internal("render "+usecase.ProjectFile, err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

// mapValue is the value node of key in mapping m (nil when absent).
func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setMapValue sets key in mapping m to v, in place when present, appended
// otherwise.
func setMapValue(m *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

// deleteMapKey removes key from mapping m.
func deleteMapKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// valueNode is v (plain JSON-shaped data) as a YAML node.
func valueNode(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, domain.Internal("encode YAML", err)
	}
	return &n, nil
}

// mergeYAML applies an RFC 7386 merge patch (plain JSON-shaped data) to a
// YAML mapping node in place: null removes a key, an object merges into a
// mapping key by key, anything else replaces. Keys and comments the patch
// does not touch stay as they were.
func mergeYAML(m *yaml.Node, patch map[string]any) error {
	for _, k := range sortedMapKeys(patch) {
		v := patch[k]
		if v == nil {
			deleteMapKey(m, k)
			continue
		}
		if obj, ok := v.(map[string]any); ok {
			cur := mapValue(m, k)
			if cur == nil || cur.Kind != yaml.MappingNode {
				cur = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				setMapValue(m, k, cur)
			}
			if err := mergeYAML(cur, obj); err != nil {
				return err
			}
			continue
		}
		n, err := valueNode(v)
		if err != nil {
			return err
		}
		setMapValue(m, k, n)
	}
	return nil
}

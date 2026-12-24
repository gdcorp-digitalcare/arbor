package arbor

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"os"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/agentcore"
	"github.com/loaapp/arbor/module/coding/provision/docker"
	"github.com/loaapp/arbor/secrets"
)

// Workspaces on a host (docs/2026-12-15-design-remote-workspaces.md): the
// node's part of turning them on. The environment's setting
// coding.workspace.provisioner says where its workspaces live; this file is
// what makes a backend exist on the node (the flags that name the Docker
// image), the bearer token of each host, and the Workspace version a host's
// daemon must be. With nothing configured no provisioner is built, no token
// key is made and nothing of the remote path runs: every workspace is local.

// The workspace module the node links, whose engine its translation,
// judgement and words are written against.
const workspaceModulePath = "github.com/loaapp/workspace"

// WorkspaceEngineVersion is the version of the Workspace module this
// binary links: the module's own version of its build information, the
// replacement's where go.mod replaces it. A build with no version to read
// (a replacement by directory) says "(unknown)", which no daemon reports:
// a node so built opens no host unless it was told to take a development
// build (--coding-host-allow-dev-build).
func WorkspaceEngineVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return unknownEngineVersion
	}
	for _, d := range bi.Deps {
		if d.Path != workspaceModulePath {
			continue
		}
		if d.Replace != nil {
			d = d.Replace
		}
		if d.Version != "" && d.Version != "(devel)" {
			return d.Version
		}
	}
	return unknownEngineVersion
}

const unknownEngineVersion = "(unknown)"

// The records of the node's own secrets that no workspace's environment or
// credential may name: a reference to one would hand a command the key that
// makes the fleet's tokens.
const (
	// hostKeyName is the environment-scope record of the key the hosts'
	// bearer tokens are derived from.
	hostKeyName = "coding-host-key"
	// hostKeyBy is who the plane records as its writer.
	hostKeyBy = "service:coding"
)

// hostTokens derives the bearer token of a workspace's host: an HMAC of the
// workspace's id and the host's generation under a key the node keeps in the
// secret plane at the environment scope, made if absent by one writer, so
// every node of the environment derives the same token for the same host and
// none stores one. The token is made for the call and handed back: the row
// keeps its hash, and nothing here logs, stores or returns it otherwise.
type hostTokens struct {
	plane *secrets.Plane
}

// newHostTokens is the token source of the node's hosts over its secret
// plane. It refuses a node that stores secrets in clear
// (domain.CodeTokenSource): a key in clear is a key anyone with the database
// holds, and so every host's token.
func newHostTokens(plane *secrets.Plane) *hostTokens { return &hostTokens{plane: plane} }

// check refuses a plane that keeps its records in clear.
func (h *hostTokens) check(ctx context.Context) error {
	clear, err := planeInClear(ctx, h.plane)
	if err != nil {
		return err
	}
	if clear {
		return domain.New(domain.CodeTokenSource, "the node stores secrets in clear (no --master-key-ref): the key the workspace hosts' tokens are made from is never kept in clear, so no workspace is placed on a host").
			WithDetails(domain.FieldDetail("master_key_ref", "required", "a root key, so the hosts' token key is sealed")).WithRetryable(false)
	}
	return nil
}

// keyOf is the key, read from the plane at each derivation (so that a rotation or an erase by
// an operator, or by another node's write, is seen at once and never an old key kept in a
// process), made first if the environment has none.
func (h *hostTokens) keyOf(ctx context.Context) ([]byte, error) {
	if err := h.check(ctx); err != nil {
		return nil, err
	}
	read := func() ([]byte, error) {
		v, _, err := h.plane.NodeValue(ctx, hostKeyName)
		if err != nil {
			return nil, err
		}
		raw, derr := base64.StdEncoding.DecodeString(v)
		if derr != nil || len(raw) != 32 {
			return nil, domain.Internal("the workspace hosts' token key is not 32 bytes of base64: restore the environment's node record "+hostKeyName+" from where it was kept: a key made anew makes every host of the old one lost", nil)
		}
		return raw, nil
	}
	key, err := read()
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		fresh := make([]byte, 32)
		if _, rerr := rand.Read(fresh); rerr != nil {
			return nil, domain.Internal("the workspace hosts' token key could not be made", rerr)
		}
		// one writer wins: the loser reads the winner's
		_, perr := h.plane.NodePutIf(ctx, hostKeyName, base64.StdEncoding.EncodeToString(fresh), hostKeyBy, 0)
		switch {
		case perr == nil:
			key, err = fresh, nil
		case domain.HasCode(perr, secrets.CodeVersion):
			key, err = read()
		default:
			return nil, perr
		}
	}
	return key, err
}

// Token is codingmod.Deps.HostToken: the token of the workspace's host at a
// generation and its SHA-256, in hex.
func (h *hostTokens) Token(ctx context.Context, workspaceID string, generation int) (token, tokenSHA256 string, err error) {
	key, err := h.keyOf(ctx)
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("arbor.coding.host-token/v1\x00" + workspaceID + "\x00" + strconv.Itoa(generation)))
	token = "wst_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

// Bootstrap is the bootstrap secret of a runtime at an epoch and its SHA-256, in hex: an HMAC of a fixed label, the
// runtime's ARN and the epoch under the same key the hosts' tokens come from (so it is a node record's derivative and
// is kept nowhere), in the form of a token. The runtime's environment holds the hash alone; the epoch is how it is
// rotated without rotating the host key.
func (h *hostTokens) Bootstrap(ctx context.Context, runtimeARN string, epoch int) (secret, sha string, err error) {
	key, err := h.keyOf(ctx)
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("arbor.coding.agentcore-bootstrap/v1\x00" + runtimeARN + "\x00" + strconv.Itoa(epoch)))
	secret = "wst_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	sum := sha256.Sum256([]byte(secret))
	return secret, hex.EncodeToString(sum[:]), nil
}

// CodingHostToken is the node's token source for workspace hosts over a
// secret plane, as the coding module's Deps.HostToken takes it: for the
// commands and tests that must derive the token of a host the node made.
func CodingHostToken(plane *secrets.Plane) func(ctx context.Context, workspaceID string, generation int) (token, tokenSHA256 string, err error) {
	return newHostTokens(plane).Token
}

// CodingBootstrap is the node's bootstrap secret of an AgentCore runtime, at an epoch, over a secret plane: for tests that
// must derive what a node derived.
func CodingBootstrap(plane *secrets.Plane) func(ctx context.Context, runtimeARN string, epoch int) (secret, sha string, err error) {
	return newHostTokens(plane).Bootstrap
}

// codingHostWiring is what the node gives the coding module of the remote
// path, and what it closes at its stop.
type codingHostWiring struct {
	provisioners map[string]provision.Provisioner
	// signers are the node's signers of the requests to a backend's hosts, by kind: the AgentCore
	// backend's, and a composer's (WithCodingHosts) which win by kind
	signers map[provision.SignerKind]provision.Signer
	// environment is the coding environment's id for the backends that make a host's id from it, set
	// once the coding module exists
	environment *lazyEnvironment
	// bootstrap is codingmod.Deps.Bootstrap and runtimes the AgentCore runtimes it knows, by name (nil without that backend)
	bootstrap func(ctx context.Context, ref provision.HostRef) (string, bool, error)
	tokens    *hostTokens
	runtimes  map[string]agentcore.Runtime
	token     func(ctx context.Context, workspaceID string, generation int) (string, string, error)
	deadline  time.Duration
	// after is the module's own loop waits as a composer gave them (CodingHosts.After), nil for none
	after   func(time.Duration) <-chan time.Time
	closers []func() error
}

func (w *codingHostWiring) close() error {
	var first error
	for i := len(w.closers) - 1; i >= 0; i-- {
		if err := w.closers[i](); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// newCodingHosts builds what the flags name: the Docker backend where
// --coding-docker-image is given, and the token source over the secret
// plane where there is a backend to place a host with. A composer's own
// (WithCodingHosts, a test's) are added to it and win by name. A node that
// was given nothing builds nothing, and every workspace is local.
func newCodingHosts(ctx context.Context, cfg Config, deps Deps, plane *secrets.Plane, clock domain.Clock, ids domain.IDGen, logger *slog.Logger) (*codingHostWiring, error) {
	w := &codingHostWiring{provisioners: map[string]provision.Provisioner{}, signers: map[provision.SignerKind]provision.Signer{}, environment: &lazyEnvironment{}}
	if cfg.CodingDockerSeccomp != "" && cfg.CodingDockerImage == "" {
		return nil, domain.Invalid("--coding-docker-seccomp names a profile for the Docker backend, which has no image (--coding-docker-image)",
			domain.FieldDetail("coding_docker_image", "requires", "--coding-docker-image"))
	}
	if cfg.CodingDockerImage != "" {
		if cfg.CodingDockerSeccomp == "" {
			return nil, domain.Invalid("--coding-docker-image needs the profile the image runs under: --coding-docker-seccomp names the Workspace deployment's bwrap-seccomp.json (scripts/workspace-image.sh writes it beside the image)",
				domain.FieldDetail("coding_docker_seccomp", "required", "the path of bwrap-seccomp.json"))
		}
		profile, err := os.ReadFile(cfg.CodingDockerSeccomp)
		if err != nil {
			return nil, domain.Invalid("--coding-docker-seccomp could not be read: "+err.Error(), domain.FieldDetail("coding_docker_seccomp", "unreadable", cfg.CodingDockerSeccomp))
		}
		scope := cfg.CodingDockerScope
		if scope == "" {
			scope = "arbor"
		}
		p, closeIt, err := docker.Connect(docker.Config{Scope: scope, Image: cfg.CodingDockerImage, SeccompProfile: profile})
		if err != nil {
			return nil, err
		}
		w.provisioners[docker.Backend] = p
		// a node started before Docker is no failure (no call depends on it until a workspace opens), but
		// an operator who set the backend up is told, at the boot, that nothing answers
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if err := p.Ping(pctx); err != nil {
			logger.WarnContext(ctx, "coding: the Docker backend is configured and no Docker daemon answers: workspaces on docker will not open until one does (is Docker running, and is it the one DOCKER_HOST names?)",
				slog.String("image", cfg.CodingDockerImage), slog.Any("error", err))
		}
		cancel()
		w.closers = append(w.closers, closeIt)
	}
	if agentCoreSet(cfg) {
		p, signer, err := newAgentCore(ctx, cfg, clock, ids, w.environment, logger)
		if err != nil {
			_ = w.close()
			return nil, err
		}
		w.provisioners[agentcore.Backend] = p
		w.signers[provision.SignByBackend] = signer
		ac, _ := agentCoreSettings(cfg) // judged already by newAgentCore
		w.runtimes = map[string]agentcore.Runtime{}
		for _, r := range ac.Runtimes {
			w.runtimes[r.Name] = r
		}
	}
	if h := deps.CodingHosts; h != nil {
		for name, p := range h.Provisioners {
			w.provisioners[name] = p
		}
		for kind, s := range h.Signers {
			w.signers[kind] = s
		}
		w.token, w.deadline = h.HostToken, h.ProvisionDeadline
		if h.After != nil {
			w.after = h.After
		}
	}
	if len(w.provisioners) > 0 && w.token == nil {
		tokens := newHostTokens(plane)
		// a node that stores in clear is refused at its boot, not at the first workspace
		if err := tokens.check(ctx); err != nil {
			_ = w.close()
			return nil, err
		}
		w.token = tokens.Token
		w.tokens = tokens
	}
	if w.tokens != nil {
		w.bootstrap = w.bootstrapOf
	}
	return w, nil
}

// bootstrapOf is codingmod.Deps.Bootstrap: the bootstrap secret of the runtime a host of the AgentCore backend was made in.
func (w *codingHostWiring) bootstrapOf(ctx context.Context, ref provision.HostRef) (string, bool, error) {
	p, ok := w.provisioners[ref.Backend].(*agentcore.Provisioner)
	if !ok || w.tokens == nil {
		return "", false, nil
	}
	r, mine, err := p.RuntimeOf(ctx, ref)
	if err != nil || !mine {
		return "", false, err
	}
	secret, _, err := w.tokens.Bootstrap(ctx, r.ARN, r.Epoch)
	return secret, err == nil, err
}

// HostBootstrapView is what an operator reads of a runtime's bootstrap: the hash the runtime's environment holds as
// WORKSPACE_TOKEN_HASH, and nothing that could take the place of the secret.
type HostBootstrapView struct {
	Runtime string `json:"runtime"`
	ARN     string `json:"arn"`
	Epoch   int    `json:"epoch"`
	SHA256  string `json:"sha256"`
}

// HostBootstrapHash is the operator's read of a runtime's bootstrap hash (GET /v1/admin/hosts/bootstrap), derived on the
// node from the key the node keeps, so that the key is read through the node and never from a file.
type HostBootstrapHash struct{ w *codingHostWiring }

// Hash is the bootstrap hash of the runtime named. A node with no AgentCore backend, or no such runtime, is refused
// with what is wrong.
func (h HostBootstrapHash) Hash(ctx context.Context, runtime string) (HostBootstrapView, error) {
	if h.w == nil || h.w.tokens == nil || len(h.w.runtimes) == 0 {
		return HostBootstrapView{}, domain.New("not_found.workspace_runtime", "this node has no AgentCore runtimes: --coding-agentcore-runtime names them").WithRetryable(false)
	}
	r, ok := h.w.runtimes[runtime]
	if !ok {
		names := make([]string, 0, len(h.w.runtimes))
		for n := range h.w.runtimes {
			names = append(names, n)
		}
		sort.Strings(names)
		return HostBootstrapView{}, domain.New("not_found.workspace_runtime", "this node has no AgentCore runtime named "+runtime+" (it has: "+strings.Join(names, ", ")+")").WithRetryable(false)
	}
	_, sha, err := h.w.tokens.Bootstrap(ctx, r.ARN, r.Epoch)
	if err != nil {
		return HostBootstrapView{}, err
	}
	return HostBootstrapView{Runtime: r.Name, ARN: r.ARN, Epoch: r.Epoch, SHA256: sha}, nil
}

// Package agentcore is the coding module's provisioner for Amazon Bedrock
// AgentCore Runtime (docs/2026-12-15-design-remote-workspaces.md
// §4): a host is a session of a runtime the operator made, kept by nothing but
// the service's own lifetime. It imports domain and provision, and, in sdk.go
// alone, the AWS SDK (TestAWSClientStaysApart).
//
// What the service gives and does not give, as measured (the figures are in
// the plan the backend was built from and the operator's page):
//
//   - A session has no create call: it begins at the first request that names its
//     id, and the command API's answer carries the URL of its session endpoint.
//     Provision runs a trivial command to begin it and reads that URL.
//   - A session keeps no disk. Whatever it wrote is gone when it ends (idle,
//     lifetime, a stop), so Capabilities say so and the module saves and
//     rebuilds (provision.Capabilities, remote_life.go).
//   - A request to a session that has ended makes it again, on a fresh machine,
//     at the same URL, with the daemon unplaced. The provisioner cannot tell
//     that from a live session without making one, and Status, Get and List never
//     send a request to a session: a request would renew a live session and wake
//     an ended one, which is billed. What they say is what is known: a host this
//     process made is running while it is younger than the idle time the service
//     ends a host by (it cannot have ended by idling), gone once its lifetime has
//     passed, and otherwise StateUnknown; a host this process has not seen (it was
//     restarted since) is StateUnknown. The daemon's own answer to the next
//     request settles it (an unplaced daemon is a machine made again: the module
//     builds the workspace from its branch).
//   - Sessions cannot be listed or described. The provisioner keeps what it made in
//     memory and nothing else, so List enumerates this process's hosts only. The
//     sweep for this backend therefore works from the rows alone; what no row names
//     ends by the runtime's idle timeout and lifetime.
//   - A size is a runtime's: the configuration names a runtime ARN per size, and a
//     host is made in the smallest that fits the spec.
package agentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

// Backend is the Backend of a host this package made.
const Backend = "agentcore"

// TokenHeader is the header the daemon's token rides in on AgentCore: the
// service keeps Authorization for its own signature, so the daemon takes its
// token in a header the runtime's allowlist names.
const TokenHeader = "X-Workspace-Token"

// Defaults of the figures the module's life cycle reads, from AgentCore's
// documentation (the service's own defaults; the operator's runtime may differ,
// and says so in Config).
const (
	DefaultMaxLifetime = 8 * time.Hour
	DefaultIdleEndsBy  = 15 * time.Minute
)

// maxTombstones bounds the memory of ended hosts a late Status must not wake.
const maxTombstones = 4096

// Runtime is one size class: a runtime the operator made, with the resources
// it gives a session.
type Runtime struct {
	// Name is the size's short name (lowercase letters and digits, at most 16),
	// carried in every host's id.
	Name string
	// ARN is the runtime's ARN.
	ARN string
	// CPUs and MemoryBytes are what a session of the runtime has. A spec is made
	// in the smallest runtime that has at least what it asks.
	CPUs        float64
	MemoryBytes int64
	// Epoch numbers the bootstrap secret the runtime's environment holds the hash of (at least 1). The secret is
	// derived on the node from its host key, the runtime's ARN and this number, and never stored: a new epoch is a
	// new secret, rotated by putting its hash in the runtime's environment (docs/agentcore-workspaces.md).
	Epoch int
}

// Config is what the provisioner is made from.
type Config struct {
	// Scope separates the hosts of two nodes that share an environment's runtimes: a
	// host's id carries a tag of the scope and the environment, and a provisioner of
	// another scope or environment never touches it. Default "arbor".
	Scope string
	// Runtimes are the size classes, at least one.
	Runtimes []Runtime
	// MaxLifetime and IdleEndsBy are the runtimes' configured maximum lifetime and
	// idle timeout, which the module's idle stop and recycle are arithmetic
	// over. Defaults: AgentCore's documented 8 hours and 15 minutes.
	MaxLifetime time.Duration
	IdleEndsBy  time.Duration
	// Environment is the id of the coding environment the node belongs to
	// (module/coding: Module.Environment), which every host's id is made from and
	// carries a tag of, so that two environments that use one runtime never address
	// each other's sessions. Required.
	Environment func(ctx context.Context) (string, error)
	// Client makes the calls. The AWS-backed one is Connect's.
	Client Client
	// Clock stamps hosts; IDs makes each host's nonce.
	Clock domain.Clock
	IDs   domain.IDGen
	// Logger says why an endpoint was refused; nil: nothing is logged.
	Logger *slog.Logger
}

// Provisioner is the provision.Provisioner of AgentCore sessions.
type Provisioner struct {
	cfg      Config
	runtimes []Runtime // by size, smallest first
	byName   map[string]Runtime
	region   string

	mu     sync.Mutex
	tag    string           // the tag of the scope and the environment, known after the first call that asks
	made   int              // hosts made, to find the newest
	hosts  map[string]*host // by session id
	ended  map[string]bool  // sessions this process destroyed or saw end
	endedQ []string
	locks  map[string]*sync.Mutex // per workspace, so a repeated Provision makes one session
}

type host struct {
	ref     provision.HostRef
	runtime Runtime
	spec    provision.Spec
	url     string
	created time.Time
	// touched is when this process last made the session begin: the idle time is counted from it, since the
	// provisioner is never told of a request the node makes to the daemon.
	touched time.Time
	n       int
}

// labelGeneration is the label a caller makes a host's generation known by (the coding module
// sets it on every spec): on a backend that keeps no disk a host of another generation of the same
// workspace stands beside an earlier one that could not be removed.
const labelGeneration = "generation"

// New is the provisioner for cfg, or the readable reason it cannot be made.
func New(cfg Config) (*Provisioner, error) {
	if cfg.Scope == "" {
		cfg.Scope = "arbor"
	}
	if cfg.MaxLifetime == 0 {
		cfg.MaxLifetime = DefaultMaxLifetime
	}
	if cfg.IdleEndsBy == 0 {
		cfg.IdleEndsBy = DefaultIdleEndsBy
	}
	var bad []domain.Detail
	add := func(field, msg string) { bad = append(bad, domain.FieldDetail(field, "invalid", msg)) }
	if cfg.Client == nil {
		add("client", "a client is required")
	}
	if cfg.Clock == nil || cfg.IDs == nil {
		add("clock", "a clock and ids are required")
	}
	if cfg.Environment == nil {
		add("environment", "the environment's id is required: every host's id is made from it")
	}
	if len(cfg.Runtimes) == 0 {
		add("runtimes", "at least one runtime (a size) is required")
	}
	if cfg.MaxLifetime < 0 || cfg.IdleEndsBy < 0 {
		add("lifetime", "the maximum lifetime and the idle timeout are positive")
	}
	byName := map[string]Runtime{}
	for _, r := range cfg.Runtimes {
		switch {
		case !validName(r.Name):
			add("runtimes", "a runtime's name is lowercase letters and digits, one to sixteen: "+r.Name)
		case byName[r.Name].ARN != "":
			add("runtimes", "two runtimes are named "+r.Name)
		case !validARN(r.ARN):
			add("runtimes", "runtime "+r.Name+" has no runtime ARN (arn:aws:bedrock-agentcore:<region>:<account>:runtime/<id>)")
		case r.CPUs <= 0 || r.MemoryBytes <= 0:
			add("runtimes", "runtime "+r.Name+" says what a session of it has (cpus and memory)")
		case r.Epoch < 1:
			add("runtimes", "runtime "+r.Name+" has an epoch of at least 1: the number of its bootstrap secret")
		default:
			byName[r.Name] = r
		}
	}
	region, partition := "", ""
	for _, r := range cfg.Runtimes {
		if !validARN(r.ARN) {
			continue
		}
		parts := strings.Split(r.ARN, ":")
		if region == "" {
			region, partition = parts[3], parts[1]
		} else if parts[3] != region || parts[1] != partition {
			add("runtimes", "every runtime is in one region and partition (requests are signed for one): "+region+" and "+parts[3])
			break
		}
	}
	if partition != "" && partition != sessionPartition {
		add("runtimes", "the form of a session's address in partition "+partition+" has not been observed (only the "+sessionPartition+" partition's has): the runtimes' ARNs are in "+sessionPartition)
	}
	if len(bad) > 0 {
		return nil, domain.Invalid("the AgentCore provisioner's configuration does not fit", bad...)
	}
	p := &Provisioner{cfg: cfg, byName: byName, region: region, hosts: map[string]*host{}, ended: map[string]bool{}, locks: map[string]*sync.Mutex{}}
	p.runtimes = append(p.runtimes, cfg.Runtimes...)
	sort.SliceStable(p.runtimes, func(i, j int) bool {
		a, b := p.runtimes[i], p.runtimes[j]
		if a.MemoryBytes != b.MemoryBytes {
			return a.MemoryBytes < b.MemoryBytes
		}
		return a.CPUs < b.CPUs
	})
	return p, nil
}

func validName(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func validARN(s string) bool {
	parts := strings.Split(s, ":")
	return len(parts) == 6 && parts[0] == "arn" && parts[1] != "" && parts[2] == "bedrock-agentcore" && parts[3] != "" && parts[4] != "" && strings.HasPrefix(parts[5], "runtime/") && len(parts[5]) > len("runtime/")
}

// Region is the region of the runtimes, which requests to their sessions are signed for.
func (p *Provisioner) Region() string { return p.region }

// HostRule is the rule a request's host must pass at the moment it is signed (Signer.SetHostRule): https
// to a session address of the runtimes' region, exactly what Provision judged when it kept the address.
func (p *Provisioner) HostRule() func(*url.URL) error {
	return func(u *url.URL) error {
		if u == nil || u.Host == "" {
			return fmt.Errorf("%w: the request has no host", ErrEndpointRefused)
		}
		_, err := checkEndpoint("https://"+u.Host, p.region)
		if err != nil {
			return domain.New(provision.CodeUnavailable, strings.TrimPrefix(err.Error(), ErrEndpointRefused.Error()+": ")).WithRetryable(false)
		}
		if u.Scheme != "https" {
			return domain.New(provision.CodeUnavailable, "the address is not https").WithRetryable(false)
		}
		if u.User != nil {
			return domain.New(provision.CodeUnavailable, "the address carries a user").WithRetryable(false)
		}
		return nil
	}
}

// Access is how a host of this backend is reached: the daemon's token in the
// header the runtime allows, every request signed (SigV4), over https, never
// local.
func Access() provision.Access {
	return provision.Access{TokenHeader: TokenHeader, Signer: provision.SignByBackend}
}

// Capabilities implements provision.Provisioner: no kept disk, no stop and
// start, a host the service ends at its lifetime, and by itself when idle.
func (p *Provisioner) Capabilities() provision.Capabilities {
	return provision.Capabilities{KeepsDisk: false, MaxLifetime: p.cfg.MaxLifetime, IdleEndsBy: p.cfg.IdleEndsBy, StopStart: false}
}

// pick is the smallest runtime that gives a session at least what the size asks.
func (p *Provisioner) pick(size provision.Size) (Runtime, error) {
	z := size.WithDefaults()
	for _, r := range p.runtimes {
		if r.CPUs >= z.CPUs && r.MemoryBytes >= z.MemoryBytes {
			return r, nil
		}
	}
	big := p.runtimes[len(p.runtimes)-1]
	return Runtime{}, domain.Invalid("no runtime gives a session as much as the spec asks", domain.FieldDetail("size", "too_large",
		"the largest runtime configured ("+big.Name+") has the memory and cpus it names; ask for less or configure a larger one"))
}

// environment is the environment's id, asked once and kept.
func (p *Provisioner) environment(ctx context.Context) (string, error) {
	env, err := p.cfg.Environment(ctx)
	if err != nil {
		return "", provision.Unavailable("the environment's id could not be read", err)
	}
	if env == "" {
		return "", domain.Internal("the environment's id is empty", nil)
	}
	return env, nil
}

// tagOf is the tag of the scope and the environment that every host's id carries: a ref of another
// scope or environment does not parse, so two environments that share a runtime never address each
// other's sessions, whatever they are told.
func (p *Provisioner) tagOf(ctx context.Context) (string, error) {
	p.mu.Lock()
	t := p.tag
	p.mu.Unlock()
	if t != "" {
		return t, nil
	}
	env, err := p.environment(ctx)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("arbor.agentcore.scope/v1\x00" + p.cfg.Scope + "\x00" + env))
	t = hex.EncodeToString(sum[:3])
	p.mu.Lock()
	p.tag = t
	p.mu.Unlock()
	return t, nil
}

// sessionID is a new host's id: the tag of the scope and environment, the size, and 32 hexadecimal
// characters made of the environment, the workspace, its token's hash and generation and a nonce, so
// that every host is its own, one environment's cannot be guessed from another's, and the id is at least
// the 33 characters AgentCore asks of a session id.
func (p *Provisioner) sessionID(env, tag string, r Runtime, s provision.Spec) string {
	sum := sha256.Sum256([]byte(env + "\x00" + s.WorkspaceID + "\x00" + s.TokenSHA256 + "\x00" + s.Labels[labelGeneration] + "\x00" + p.cfg.IDs.NewID()))
	return "ac-" + tag + "-" + r.Name + "-" + hex.EncodeToString(sum[:16])
}

// parse reads a ref this provisioner could have made: its backend, its scope and
// environment and a runtime it knows.
func (p *Provisioner) parse(ctx context.Context, ref provision.HostRef) (Runtime, bool, error) {
	if ref.Backend != Backend {
		return Runtime{}, false, nil
	}
	parts := strings.Split(ref.ID, "-")
	if len(parts) != 4 || parts[0] != "ac" || len(parts[3]) != 32 {
		return Runtime{}, false, nil
	}
	tag, err := p.tagOf(ctx)
	if err != nil {
		return Runtime{}, false, err
	}
	if parts[1] != tag {
		return Runtime{}, false, nil
	}
	r, ok := p.byName[parts[2]]
	return r, ok, nil
}

// RuntimeOf is the runtime a host of this provisioner was made in, for the node that has to know which bootstrap
// secret the host's fresh daemon takes. ok is false for a ref that is not this provisioner's (another backend,
// scope or environment).
func (p *Provisioner) RuntimeOf(ctx context.Context, ref provision.HostRef) (Runtime, bool, error) {
	return p.parse(ctx, ref)
}

func (p *Provisioner) lockOf(workspaceID string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.locks[workspaceID]
	if l == nil {
		l = &sync.Mutex{}
		p.locks[workspaceID] = l
	}
	return l
}

// byWorkspaceLocked is the newest host this process made for the workspace that is of the generation the
// labels name; labels nil: the newest of any generation. A host of another generation stands beside it.
func (p *Provisioner) byWorkspaceLocked(workspaceID string, labels map[string]string) *host {
	var found *host
	for _, h := range p.hosts {
		if h.spec.WorkspaceID != workspaceID || (labels != nil && h.spec.Labels[labelGeneration] != labels[labelGeneration]) {
			continue
		}
		if p.expiredLocked(h) {
			continue
		}
		if found == nil || h.n > found.n {
			found = h
		}
	}
	return found
}

// statusLocked is what the provisioner knows of a host it made: gone once the lifetime has ended the
// session (the service does that whatever the session is doing); running while it is younger than the
// idle time (it cannot have ended by idling, and the provisioner is the one that began it); and unknown
// after that, when the node's own requests to the daemon, which the provisioner is never told of, may have
// kept it or let it end.
func (p *Provisioner) statusLocked(h *host) provision.HostStatus {
	if p.expiredLocked(h) {
		return provision.HostStatus{State: provision.StateGone, Reason: "the runtime's maximum lifetime ended the session"}
	}
	if p.cfg.Clock.Now().Sub(h.touched) < p.cfg.IdleEndsBy {
		return provision.HostStatus{State: provision.StateRunning, Endpoint: h.url, Access: Access()}
	}
	return provision.HostStatus{State: provision.StateUnknown, Reason: "the service ends an idle session by itself and has no call that says whether it did"}
}

func (p *Provisioner) hostOf(h *host) provision.Host {
	st := p.statusLocked(h)
	return provision.Host{Ref: h.ref, Endpoint: st.Endpoint, Access: st.Access, State: st.State}
}

// expiredLocked drops a host the service has ended at its lifetime: it is gone, and a request to
// it would only make a new machine.
func (p *Provisioner) expiredLocked(h *host) bool {
	if p.cfg.MaxLifetime > 0 && !h.created.Add(p.cfg.MaxLifetime).After(p.cfg.Clock.Now()) {
		p.forgetLocked(h.ref.ID)
		return true
	}
	return false
}

func (p *Provisioner) forgetLocked(id string) {
	delete(p.hosts, id)
	if !p.ended[id] {
		p.ended[id] = true
		p.endedQ = append(p.endedQ, id)
		if len(p.endedQ) > maxTombstones {
			delete(p.ended, p.endedQ[0])
			p.endedQ = p.endedQ[1:]
		}
	}
}

// fail is the domain error of a failed call. Throttling, a busy session, a runtime that is not ready, a
// missing endpoint header and a call that could not be carried are retryable (the module tries again up to
// its deadline); a denial, a refused endpoint and a command that did not run are not.
func fail(what string, err error) error {
	switch {
	case errors.Is(err, ErrEndpointRefused):
		return domain.New(provision.CodeUnavailable, what+": the service gave an address the node will not send a request to ("+err.Error()+")").WithRetryable(false).WithCause(err)
	case errors.Is(err, ErrBusy):
		return provision.Unavailable(what+": another operation on the session is in progress", err)
	case errors.Is(err, ErrThrottled):
		return provision.Unavailable(what+": AgentCore asked the node to slow down", err)
	case errors.Is(err, ErrCredentials):
		return domain.New(provision.CodeUnavailable, what+": the node's AWS credentials could not be loaded, or have expired (an SSO session that ended needs aws sso login)").WithRetryable(false).WithCause(err)
	case errors.Is(err, ErrCredentialsBriefly):
		return provision.Unavailable(what+": the node's AWS credentials could not be read just now (a brief failure of the service they come from)", err)
	case errors.Is(err, ErrAccessDenied):
		return domain.New(provision.CodeUnavailable, what+": the node's AWS credentials may not make this call (the node's role needs the AgentCore actions the operator's page lists)").WithRetryable(false).WithCause(err)
	case errors.Is(err, ErrRuntimeNotReady):
		return provision.Unavailable(what+": the runtime is not READY (being created or updated, or not there)", err)
	case errors.Is(err, ErrNoEndpoint):
		return provision.Unavailable(what+": the service's answer carried no session endpoint URL; it is asked again until the host's deadline, and if it persists the runtime lacks allowedPorts for the daemon's port", err)
	case errors.Is(err, ErrCommand):
		return domain.New(provision.CodeUnavailable, what+": the command that begins a session did not run").WithRetryable(true).WithCause(err)
	}
	return provision.Unavailable(what+": the call was not carried", err)
}

// start begins a session and judges the address it answered before anything keeps or signs to it.
func (p *Provisioner) start(ctx context.Context, r Runtime, id string) (string, error) {
	raw, err := p.cfg.Client.StartSession(ctx, r.ARN, id)
	if err != nil {
		return "", fail("starting the session", err)
	}
	url, err := checkEndpoint(strings.TrimSpace(raw), p.region)
	if err != nil {
		if p.cfg.Logger != nil {
			p.cfg.Logger.WarnContext(ctx, "coding: the AgentCore service gave a session endpoint the node refuses; the host is not used",
				slog.String("runtime", r.Name), slog.String("why", err.Error()))
		}
		return "", fail("starting the session", err)
	}
	return url, nil
}

// Provision implements provision.Provisioner. It begins a session of the smallest runtime that fits and
// returns at once: the daemon on it is unplaced, and its readiness is the status the caller long-polls. A
// host of the workspace's generation that exists is returned as it is (a spec that differs in what
// identifies the daemon is a conflict); a host of another generation stands beside it.
func (p *Provisioner) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	if err := spec.Validate(); err != nil {
		return provision.Host{}, err
	}
	l := p.lockOf(spec.WorkspaceID)
	l.Lock()
	defer l.Unlock()
	if err := ctx.Err(); err != nil {
		return provision.Host{}, provision.Unavailable("the call was not carried", err)
	}
	p.mu.Lock()
	if h := p.byWorkspaceLocked(spec.WorkspaceID, spec.Labels); h != nil {
		defer p.mu.Unlock()
		if diff := provision.SpecDiffers(h.spec, spec); len(diff) > 0 {
			return provision.Host{}, provision.SpecConflict(spec.WorkspaceID, diff...)
		}
		return p.hostOf(h), nil
	}
	p.mu.Unlock()
	r, err := p.pick(spec.Size)
	if err != nil {
		return provision.Host{}, err
	}
	env, err := p.environment(ctx)
	if err != nil {
		return provision.Host{}, err
	}
	tag, err := p.tagOf(ctx)
	if err != nil {
		return provision.Host{}, err
	}
	id := p.sessionID(env, tag, r, spec)
	url, err := p.start(ctx, r, id)
	if err != nil {
		// nothing this call made is left: a session the failed call may have begun is ended, best effort
		_ = p.cfg.Client.StopSession(context.WithoutCancel(ctx), r.ARN, id)
		return provision.Host{}, err
	}
	now := p.cfg.Clock.Now()
	p.mu.Lock()
	p.made++
	h := &host{ref: provision.HostRef{Backend: Backend, ID: id}, runtime: r, spec: spec, url: url, created: now, touched: now, n: p.made}
	p.hosts[id] = h
	out := p.hostOf(h)
	p.mu.Unlock()
	return out, nil
}

// Get implements provision.Provisioner: the newest host this process made for the workspace, as it is known.
// It asks the service nothing.
func (p *Provisioner) Get(_ context.Context, workspaceID string) (provision.Host, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if h := p.byWorkspaceLocked(workspaceID, nil); h != nil {
		return p.hostOf(h), nil
	}
	return provision.Host{}, provision.NotFound(provision.HostRef{Backend: Backend, ID: workspaceID})
}

// Stop implements provision.Provisioner: with no disk kept a stop is an end,
// and a host that is not there is not found.
func (p *Provisioner) Stop(ctx context.Context, ref provision.HostRef) error {
	r, ok, err := p.parse(ctx, ref)
	if err != nil {
		return err
	}
	if !ok {
		return provision.NotFound(ref)
	}
	p.mu.Lock()
	h := p.hosts[ref.ID]
	if h == nil || p.expiredLocked(h) {
		p.mu.Unlock()
		return provision.NotFound(ref)
	}
	p.mu.Unlock()
	if err := p.cfg.Client.StopSession(ctx, r.ARN, ref.ID); err != nil {
		return fail("stopping the session", err)
	}
	p.mu.Lock()
	p.forgetLocked(ref.ID)
	p.mu.Unlock()
	return nil
}

// Start implements provision.Provisioner: no host is started again from a stop.
func (p *Provisioner) Start(_ context.Context, ref provision.HostRef) (provision.Host, error) {
	return provision.Host{}, provision.NotFound(ref)
}

// Destroy implements provision.Provisioner: the session is ended, which is
// repeatable, and a host of another scope, environment or backend is left alone.
func (p *Provisioner) Destroy(ctx context.Context, ref provision.HostRef) error {
	r, ok, err := p.parse(ctx, ref)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := p.cfg.Client.StopSession(ctx, r.ARN, ref.ID); err != nil {
		return fail("ending the session", err)
	}
	p.mu.Lock()
	p.forgetLocked(ref.ID)
	p.mu.Unlock()
	return nil
}

// Status implements provision.Provisioner and sends no request to a session: see statusLocked for what is
// known of a host this process made, and StateUnknown for a host it has not seen. A host it destroyed is gone.
func (p *Provisioner) Status(ctx context.Context, ref provision.HostRef) (provision.HostStatus, error) {
	_, ok, err := p.parse(ctx, ref)
	if err != nil {
		return provision.HostStatus{}, err
	}
	if !ok {
		return provision.HostStatus{State: provision.StateGone}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if h := p.hosts[ref.ID]; h != nil {
		return p.statusLocked(h), nil
	}
	if p.ended[ref.ID] {
		return provision.HostStatus{State: provision.StateGone}, nil
	}
	return provision.HostStatus{State: provision.StateUnknown, Reason: "this node has not seen the host since it started, and the service has no call that says whether a session exists"}, nil
}

// List implements provision.Provisioner: the hosts this process made, and no others. AgentCore has no
// call that lists or describes sessions, so a host made by an earlier process, or by a node that died
// before the row was written, is not here; the runtime's idle timeout and lifetime end it, and the sweep
// works from the rows alone. It asks the service nothing.
func (p *Provisioner) List(_ context.Context) ([]provision.HostInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []provision.HostInfo
	for _, h := range p.hosts {
		if p.expiredLocked(h) {
			continue
		}
		out = append(out, provision.HostInfo{Ref: h.ref, WorkspaceID: h.spec.WorkspaceID, State: p.hostOf(h).State, CreatedAt: h.created, Labels: h.spec.Labels})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.ID < out[j].Ref.ID })
	return out, nil
}

var _ provision.Provisioner = (*Provisioner)(nil)

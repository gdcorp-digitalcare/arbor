// Package docker is the provisioner of hosts that are Docker containers on
// one machine (docs/2026-12-15-design-remote-workspaces.md §4). It starts
// the Workspace repository's image, deploy/docker, the way that deployment
// runs: the daemon under platform container as an unprivileged user with no
// added capability, the deployment's seccomp profile (Docker's default plus
// five system calls) and systempaths=unconfined (empty masked and read-only path lists), which the daemon's start-up
// proof of its own confinement needs, its port published to the machine's
// loopback and nowhere else, and CPU, memory and process limits from the
// spec. The disk of a host is two named volumes, the tree and the daemon's
// data: Stop keeps them, so a restarted host has its build cache, and Destroy
// removes them. It uses Docker's own Go client (github.com/moby/moby/client,
// the engine's API client from Moby 29 on; github.com/docker/docker stopped
// at 28.5), never the docker executable.
//
// Everything it makes carries labels (provision.LabelManaged,
// provision.LabelWorkspace, LabelScope), so a sweep lists the hosts whose
// workspace is gone (List) without touching what another node or a person
// runs on the same Docker daemon. It does not pull an image: the image is
// the deployer's (a missing one is CodeImageNotFound). The host starts the
// daemon with WORKSPACE_SETUP=first_call, so the workspace is placed by the
// control client's setup, not by the container's start.
//
// Verified, as the Workspace repository verified the deployment, on OrbStack
// on an Apple silicon Mac; not on Docker on Linux, Docker Desktop, rootless
// Docker or Podman.
package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

// Backend is the HostRef.Backend of a host this package made.
const Backend = "docker"

// LabelScope is on everything a Provisioner made: the scope it was given
// (a node, an environment), so provisioners that share a Docker daemon never
// list or destroy each other's hosts.
const LabelScope = provision.LabelPrefix + "scope"

// labelPrefixCaller is where Spec.Labels are kept, a key each.
const labelPrefixCaller = provision.LabelPrefix + "label."

// CodeImageNotFound is an image the Docker daemon does not have. It is not
// retried: build or pull the image (the Workspace repository's
// deploy/docker) or name another.
const CodeImageNotFound = "not_found.workspace_image"

// The daemon's port inside the container and where it lives on the host's
// loopback.
const (
	daemonPort = "8000/tcp"
	loopback   = "127.0.0.1"
	treeMount  = "/srv/workspace"
	dataMount  = "/var/lib/workspace"
	runAsUser  = "1000:1000"
)

var scopePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Config is a Provisioner's configuration.
type Config struct {
	// Client is the Docker API client (client.New(client.FromEnv)). The
	// caller closes it.
	Client *client.Client
	// Scope names who owns the hosts (a node's or environment's id): a
	// label, and what List and every call is limited to.
	Scope string
	// Image is the Workspace image every host runs. It is the deployer's
	// choice alone: a Spec names none, so no caller picks what runs with the
	// loosened seccomp profile and an unmasked /proc.
	Image string
	// SeccompProfile is the content of the deployment's profile
	// (deploy/docker/bwrap-seccomp.json of the Workspace repository). The
	// engine takes the profile's JSON, not a path, so the node reads the
	// file its deployment ships with the image.
	SeccompProfile []byte
	// NamePrefix begins every container and volume name; default "arbor-ws-".
	NamePrefix string
	// StopTimeout is how long Stop lets the daemon end before it is killed;
	// default 30 seconds.
	StopTimeout time.Duration
}

// Provisioner is the Docker backend of provision.Provisioner.
type Provisioner struct {
	cfg     Config
	profile string
	locks   sync.Map // workspace id -> *sync.Mutex: one Provision of a workspace at a time in this process
}

// New is a Provisioner over cfg.
func New(cfg Config) (*Provisioner, error) {
	var d []domain.Detail
	bad := func(f, msg string) { d = append(d, domain.FieldDetail(f, "invalid", msg)) }
	if cfg.Client == nil {
		bad("client", "a Docker API client")
	}
	if !scopePattern.MatchString(cfg.Scope) {
		bad("scope", "1 to 64 letters, digits, dots, dashes and underscores, starting with a letter or a digit")
	}
	if cfg.Image == "" {
		bad("image", "the Workspace image the hosts run")
	}
	if len(cfg.SeccompProfile) == 0 || !json.Valid(cfg.SeccompProfile) {
		bad("seccomp_profile", "the content of the Workspace deployment's bwrap-seccomp.json")
	}
	if len(d) > 0 {
		return nil, domain.Invalid("the Docker provisioner's configuration does not fit", d...)
	}
	if cfg.NamePrefix == "" {
		cfg.NamePrefix = "arbor-ws-"
	}
	if cfg.StopTimeout <= 0 {
		cfg.StopTimeout = 30 * time.Second
	}
	return &Provisioner{cfg: cfg, profile: string(cfg.SeccompProfile)}, nil
}

// Connect is New over the Docker daemon of the environment the process runs
// in (the client's FromEnv: DOCKER_HOST and its siblings), the way a node
// reaches the Docker of its own machine. It never contacts the daemon: one
// that is not running makes every Provision say so, retryably, and a node
// started before Docker needs no restart. A daemon that is not this
// machine's is refused (docker.remote_daemon): the Docker backend is for
// the node's own machine, a unix socket or a named pipe, or a TCP address
// that is loopback, and Docker on another machine is no feature of it. The
// caller closes what it returns.
func Connect(cfg Config) (*Provisioner, func() error, error) {
	if cfg.Client != nil {
		return nil, nil, domain.Invalid("the Docker provisioner's configuration does not fit", domain.FieldDetail("client", "invalid", "Connect makes its own client"))
	}
	api, err := client.New(client.FromEnv)
	if err != nil {
		return nil, nil, domain.Invalid("the Docker client could not be made from the environment (DOCKER_HOST and its siblings): "+err.Error(), domain.FieldDetail("docker_host", "invalid", "a Docker host the client reads"))
	}
	if err := localDaemon(api.DaemonHost()); err != nil {
		_ = api.Close()
		return nil, nil, err
	}
	cfg.Client = api
	p, err := New(cfg)
	if err != nil {
		_ = api.Close()
		return nil, nil, err
	}
	return p, api.Close, nil
}

// CodeRemoteDaemon is a Docker daemon that is not the node's own machine's.
const CodeRemoteDaemon = "conflict.docker_remote_daemon"

// localDaemon says host (the client's address of the daemon) is this
// machine's: a unix socket, a named pipe, or TCP on a loopback address.
func localDaemon(host string) error {
	u, err := url.Parse(host)
	if err == nil {
		switch u.Scheme {
		case "unix", "npipe":
			return nil
		case "tcp", "http", "https":
			if ip, perr := netip.ParseAddr(u.Hostname()); (perr == nil && ip.IsLoopback()) || u.Hostname() == "localhost" {
				return nil
			}
		}
	}
	return domain.New(CodeRemoteDaemon, "the Docker backend reaches the Docker of the node's own machine (a unix socket, a named pipe or a loopback address), and DOCKER_HOST names another: "+
		"hosts that are on another machine are not this backend's").WithRetryable(false)
}

// Ping asks the Docker daemon whether it answers: nil when it does. A node asks once at its
// boot, to say so when it does not; no call depends on it.
func (p *Provisioner) Ping(ctx context.Context) error {
	if _, err := p.cfg.Client.Ping(ctx, client.PingOptions{}); err != nil {
		return mapErr("asking the Docker daemon", err)
	}
	return nil
}

// NetworkName is the name of the network every host of a scope joins.
func (p *Provisioner) NetworkName() string { return p.cfg.NamePrefix + "net-" + p.cfg.Scope }

// networkOptions is what makes the network a host's own: a bridge on which containers do not reach
// one another (inter-container communication is off), so a host's daemon, which listens on its
// container's interface, is reached by no other container, on this network or another's. The
// daemon's port is still published to the machine's loopback, which is how the node reaches it.
var networkOptions = map[string]string{"com.docker.network.bridge.enable_icc": "false"}

// ensureNetwork is the scope's network, made if absent. Of two Provisions that race, the network
// with the lowest id keeps the name and the other removes itself: names are not unique to Docker's
// older bridges, so the race is judged by what is listed.
func (p *Provisioner) ensureNetwork(ctx context.Context) (string, error) {
	name := p.NetworkName()
	exists := func() (ids []string, err error) {
		res, err := p.cfg.Client.NetworkList(ctx, client.NetworkListOptions{Filters: client.Filters{}.Add("name", name).Add("label", LabelScope+"="+p.cfg.Scope)})
		if err != nil {
			return nil, err
		}
		for _, n := range res.Items {
			if n.Name == name {
				ids = append(ids, n.ID)
			}
		}
		sort.Strings(ids)
		return ids, nil
	}
	ids, err := exists()
	if err != nil {
		return "", mapErr("looking for the hosts' network", err)
	}
	if len(ids) > 0 {
		return name, nil
	}
	created, err := p.cfg.Client.NetworkCreate(ctx, name, client.NetworkCreateOptions{Driver: "bridge", Options: networkOptions,
		Labels: map[string]string{provision.LabelManaged: "true", LabelScope: p.cfg.Scope}})
	if err != nil && !cerrdefs.IsConflict(err) {
		return "", mapErr("making the hosts' network", err)
	}
	if err == nil {
		if ids, err = exists(); err == nil && len(ids) > 1 && ids[0] != created.ID {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			_, _ = p.cfg.Client.NetworkRemove(cctx, created.ID, client.NetworkRemoveOptions{})
		}
	}
	return name, nil
}

// Tidy removes the scope's network when no container of the scope is left on it; one that is in use,
// or that a Provision has just made and not yet used, stays or is made again by that Provision. The
// node's orphan sweep calls it (provision.Tidier).
func (p *Provisioner) Tidy(ctx context.Context) error {
	cs, err := p.cfg.Client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: p.scopeFilter()})
	if err != nil {
		return mapErr("listing the hosts", err)
	}
	if len(cs.Items) > 0 {
		return nil
	}
	if _, err := p.cfg.Client.NetworkRemove(ctx, p.NetworkName(), client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) && !cerrdefs.IsConflict(err) {
		return mapErr("removing the hosts' network", err)
	}
	return nil
}

// VolumeNames are the names of a host's two volumes: the workspace's tree
// and the daemon's own data.
func VolumeNames(ref provision.HostRef) (tree, data string) {
	return ref.ID + "-tree", ref.ID + "-data"
}

var nameUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// nameOf is the host of a workspace: the same name every time, so a repeated
// Provision finds the host it made and Docker's own name conflict picks the one
// winner of two that race (also in two processes). The hash keeps two ids that
// differ only in characters a name cannot hold apart.
func (p *Provisioner) nameOf(workspaceID string) string {
	sum := sha256.Sum256([]byte(workspaceID))
	safe := nameUnsafe.ReplaceAllString(workspaceID, "-")
	if len(safe) > 40 {
		safe = safe[:40]
	}
	return p.cfg.NamePrefix + safe + "-" + hex.EncodeToString(sum[:4])
}

func (p *Provisioner) lock(workspaceID string) func() {
	m, _ := p.locks.LoadOrStore(workspaceID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// cleanupTimeout bounds the removal after a failure, which runs even when the caller's context is done.
const cleanupTimeout = 30 * time.Second

func (p *Provisioner) ours(ref provision.HostRef) bool { return ref.Backend == Backend && ref.ID != "" }

func (p *Provisioner) scopeFilter(extra ...string) client.Filters {
	f := client.Filters{}.Add("label", provision.LabelManaged+"=true", LabelScope+"="+p.cfg.Scope)
	for _, e := range extra {
		f.Add("label", e)
	}
	return f
}

// labels are the labels of a host's container and volumes.
func (p *Provisioner) labels(spec provision.Spec) map[string]string {
	l := map[string]string{
		provision.LabelManaged:   "true",
		provision.LabelWorkspace: spec.WorkspaceID,
		LabelScope:               p.cfg.Scope,
	}
	for k, v := range spec.Labels {
		l[labelPrefixCaller+k] = v
	}
	return l
}

// Provision implements provision.Provisioner. It is idempotent per workspace:
// a workspace that has a host gets it back, as it is. A failure removes what
// this call made.
func (p *Provisioner) Provision(ctx context.Context, spec provision.Spec) (provision.Host, error) {
	if err := ctx.Err(); err != nil {
		return provision.Host{}, doneContext(err)
	}
	if err := spec.Validate(); err != nil {
		return provision.Host{}, err
	}
	defer p.lock(spec.WorkspaceID)()

	ref := provision.HostRef{Backend: Backend, ID: p.nameOf(spec.WorkspaceID)}
	h, found, diskLeft, err := p.existing(ctx, ref, spec)
	if err != nil || found {
		return h, err
	}
	labels := p.labels(spec)
	tree, data := VolumeNames(ref)
	// What this call made is removed if it fails, by the id its own create returned and never by name: a name
	// may be held by another process's host, which a failure here must not touch. A create that returned no id
	// made nothing, and there is nothing to remove.
	var created string
	done := false
	defer func() {
		if done || created == "" {
			return
		}
		// a cancelled ctx is the commonest reason to be here: the cleanup is not cancelled with it
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, _ = p.cfg.Client.ContainerRemove(cctx, created, client.ContainerRemoveOptions{Force: true, RemoveVolumes: false})
		if !diskLeft {
			// the volumes came with this create
			for _, v := range []string{tree, data} {
				_, _ = p.cfg.Client.VolumeRemove(cctx, v, client.VolumeRemoveOptions{Force: true})
			}
		}
	}()
	// The volumes are made by the container's own create, with their labels: the container's name is then the one
	// arbiter of two Provisions that race, and a volume with no container is never one in the making, only a disk left.
	volume := func(source, target string) mount.Mount {
		return mount.Mount{Type: mount.TypeVolume, Source: source, Target: target, VolumeOptions: &mount.VolumeOptions{Labels: labels}}
	}

	port := network.MustParsePort(daemonPort)
	size := spec.Size.WithDefaults()
	pids := size.PIDs
	image := p.cfg.Image
	netName, err := p.ensureNetwork(ctx)
	if err != nil {
		return provision.Host{}, err
	}
	opts := client.ContainerCreateOptions{
		Name: ref.ID,
		Config: &container.Config{
			Image:        image,
			User:         runAsUser,
			Env:          []string{"WORKSPACE_TOKEN_HASH=" + strings.ToLower(spec.TokenSHA256), "WORKSPACE_SETUP=first_call"},
			ExposedPorts: network.PortSet{port: {}},
			Labels:       labels,
		},
		HostConfig: &container.HostConfig{
			// the deployment's flags (deploy/docker/README.md): no capability added, the profile that lets
			// bubblewrap make a user namespace, /proc unmasked for its proc mount, the port on the loopback
			SecurityOpt: []string{"seccomp=" + p.profile},
			// --security-opt systempaths=unconfined, which the CLI makes of these two empty lists (the
			// engine's API has no such option): nothing of /proc is masked or read-only
			MaskedPaths:   []string{},
			ReadonlyPaths: []string{},
			PortBindings:  network.PortMap{port: {{HostIP: netip.MustParseAddr(loopback)}}},
			Mounts:        []mount.Mount{volume(tree, treeMount), volume(data, dataMount)},
			Resources: container.Resources{
				NanoCPUs:   int64(size.CPUs * 1e9),
				Memory:     size.MemoryBytes,
				MemorySwap: size.MemoryBytes,
				PidsLimit:  &pids,
			},
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
			// the scope's own network, on which containers cannot reach one another (ensureNetwork)
			NetworkMode: container.NetworkMode(netName),
		},
	}
	res, err := p.cfg.Client.ContainerCreate(ctx, opts)
	if cerrdefs.IsNotFound(err) {
		// the network may be one the node's sweep removed between the two calls: made again, once
		if _, nerr := p.ensureNetwork(ctx); nerr == nil {
			res, err = p.cfg.Client.ContainerCreate(ctx, opts)
		}
	}
	if err != nil {
		if cerrdefs.IsConflict(err) {
			// another process holds the name, and so the workspace's host (it may not be started yet, so it has no
			// endpoint to say): what it made is not ours to remove. Docker's name is the arbiter of two that race.
			done = true
			out := provision.Host{Ref: ref, State: provision.StateStarting}
			if h, found, _, lerr := p.existing(ctx, ref, spec); lerr == nil && found {
				out = h
			} else if domain.HasCode(lerr, provision.CodeConflict) {
				return provision.Host{}, lerr
			}
			return out, nil
		}
		if cerrdefs.IsNotFound(err) {
			return provision.Host{}, domain.New(CodeImageNotFound, fmt.Sprintf("the Docker daemon has no image %q: build or pull it (the Workspace repository's deploy/docker), or name another in the provisioner's configuration", image)).WithCause(err)
		}
		return provision.Host{}, mapErr("making the host", err)
	}
	created = res.ID
	if diskLeft {
		// the name was free, so these volumes belong to no host: a disk a lost machine left, which is never
		// reattached. Take back the container just made (the volumes are the sweep's) and say so.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, _ = p.cfg.Client.ContainerRemove(cctx, created, client.ContainerRemoveOptions{Force: true})
		done = true
		return provision.Host{}, provision.Conflict(spec.WorkspaceID)
	}
	host, err := p.start(ctx, ref)
	if err != nil {
		return provision.Host{}, err
	}
	done = true
	return host, nil
}

// existing is the host the workspace has: found with its state (and its
// endpoint when it runs) when the spec is the one it was made with; a conflict
// when something else holds the name or the spec differs; diskLeft when volumes
// stand with no container (a disk a lost machine left, or a host in the making).
func (p *Provisioner) existing(ctx context.Context, ref provision.HostRef, spec provision.Spec) (host provision.Host, found, diskLeft bool, err error) {
	in, err := p.cfg.Client.ContainerInspect(ctx, ref.ID, client.ContainerInspectOptions{})
	switch {
	case err == nil:
		c := in.Container
		if !p.owns(c) || c.Config.Labels[provision.LabelWorkspace] != spec.WorkspaceID {
			return provision.Host{}, false, false, provision.Conflict(spec.WorkspaceID)
		}
		if diff := provision.SpecDiffers(specOf(c), spec); len(diff) > 0 {
			return provision.Host{}, false, false, provision.SpecConflict(spec.WorkspaceID, diff...)
		}
		return hostOf(ref, c), true, false, nil
	case !cerrdefs.IsNotFound(err):
		return provision.Host{}, false, false, mapErr("reading the host", err)
	}
	v, left, err := p.leftDisk(ctx, ref)
	if left && v.Labels[LabelScope] != p.cfg.Scope {
		return provision.Host{}, false, false, provision.Conflict(spec.WorkspaceID)
	}
	return provision.Host{}, false, left, err
}

// hostOf is a host's container as a Host: its state, and its endpoint while it runs.
func hostOf(ref provision.HostRef, c container.InspectResponse) provision.Host {
	st := statusOf(c)
	return provision.Host{Ref: ref, State: st.State, Endpoint: st.Endpoint, Access: localWhere(st.Endpoint)}
}

// specOf is what a container was made with, as far as a Spec says it.
func specOf(c container.InspectResponse) provision.Spec {
	var sp provision.Spec
	if c.Config != nil {
		for _, e := range c.Config.Env {
			if h, ok := strings.CutPrefix(e, "WORKSPACE_TOKEN_HASH="); ok {
				sp.TokenSHA256 = h
			}
		}
	}
	if hc := c.HostConfig; hc != nil {
		sp.Size = provision.Size{CPUs: float64(hc.NanoCPUs) / 1e9, MemoryBytes: hc.Memory}
		if hc.PidsLimit != nil {
			sp.Size.PIDs = *hc.PidsLimit
		}
	}
	return sp
}

// Get implements provision.Provisioner.
func (p *Provisioner) Get(ctx context.Context, workspaceID string) (provision.Host, error) {
	if err := ctx.Err(); err != nil {
		return provision.Host{}, doneContext(err)
	}
	ref := provision.HostRef{Backend: Backend, ID: p.nameOf(workspaceID)}
	c, err := p.inspect(ctx, ref)
	if err == nil {
		return hostOf(ref, c), nil
	}
	if !domain.HasCode(err, provision.CodeNotFound) {
		return provision.Host{}, err
	}
	// a machine that is gone and a disk that is left: the ref, so the caller can destroy it
	if v, left, lerr := p.leftDisk(ctx, ref); lerr != nil {
		return provision.Host{}, lerr
	} else if left && v.Labels[LabelScope] == p.cfg.Scope {
		return provision.Host{Ref: ref, State: provision.StateDiskOnly}, nil
	}
	return provision.Host{}, err
}

// start starts the container and reads where its port was published.
func (p *Provisioner) start(ctx context.Context, ref provision.HostRef) (provision.Host, error) {
	if _, err := p.cfg.Client.ContainerStart(ctx, ref.ID, client.ContainerStartOptions{}); err != nil {
		if cerrdefs.IsNotFound(err) {
			return provision.Host{}, provision.NotFound(ref)
		}
		return provision.Host{}, mapErr("starting the host", err)
	}
	in, err := p.cfg.Client.ContainerInspect(ctx, ref.ID, client.ContainerInspectOptions{})
	if err != nil {
		return provision.Host{}, mapErr("reading the host", err)
	}
	ep, ok := endpointOf(in.Container)
	if !ok {
		return provision.Host{}, provision.Unavailable("the host started and published no port for its daemon", nil)
	}
	return provision.Host{Ref: ref, Endpoint: ep, Access: provision.LocalAccess(), State: provision.StateRunning}, nil
}

func endpointOf(c container.InspectResponse) (string, bool) {
	if c.NetworkSettings == nil {
		return "", false
	}
	for port, bs := range c.NetworkSettings.Ports {
		if port.Num() != 8000 {
			continue
		}
		for _, b := range bs {
			if b.HostPort != "" {
				return "http://" + net.JoinHostPort(loopback, b.HostPort), true
			}
		}
	}
	return "", false
}

// remove takes a host's container and volumes away, whatever of them exist;
// a volume of another scope is left.
func (p *Provisioner) remove(ctx context.Context, ref provision.HostRef) error {
	var first error
	keep := func(err error) {
		if err != nil && !cerrdefs.IsNotFound(err) && first == nil {
			first = err
		}
	}
	_, err := p.cfg.Client.ContainerRemove(ctx, ref.ID, client.ContainerRemoveOptions{Force: true})
	keep(err)
	tree, data := VolumeNames(ref)
	for _, v := range []string{tree, data} {
		in, err := p.cfg.Client.VolumeInspect(ctx, v, client.VolumeInspectOptions{})
		if err != nil {
			keep(err)
			continue
		}
		if in.Volume.Labels[LabelScope] != p.cfg.Scope {
			continue
		}
		_, err = p.cfg.Client.VolumeRemove(ctx, v, client.VolumeRemoveOptions{Force: true})
		keep(err)
	}
	return first
}

// inspect reads a host this provisioner owns: not_found where it is not
// there or is another scope's.
func (p *Provisioner) inspect(ctx context.Context, ref provision.HostRef) (container.InspectResponse, error) {
	if !p.ours(ref) {
		return container.InspectResponse{}, provision.NotFound(ref)
	}
	in, err := p.cfg.Client.ContainerInspect(ctx, ref.ID, client.ContainerInspectOptions{})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return container.InspectResponse{}, provision.NotFound(ref)
		}
		return container.InspectResponse{}, mapErr("reading the host", err)
	}
	if !p.owns(in.Container) {
		return container.InspectResponse{}, provision.NotFound(ref)
	}
	return in.Container, nil
}

// Stop implements provision.Provisioner. The daemon is asked to end and is
// killed after Config.StopTimeout; both volumes stay.
func (p *Provisioner) Stop(ctx context.Context, ref provision.HostRef) error {
	if err := ctx.Err(); err != nil {
		return doneContext(err)
	}
	if _, err := p.inspect(ctx, ref); err != nil {
		return err
	}
	secs := int(p.cfg.StopTimeout / time.Second)
	if _, err := p.cfg.Client.ContainerStop(ctx, ref.ID, client.ContainerStopOptions{Timeout: &secs}); err != nil {
		if cerrdefs.IsNotModified(err) {
			return nil
		}
		if cerrdefs.IsNotFound(err) {
			return provision.NotFound(ref)
		}
		return mapErr("stopping the host", err)
	}
	return nil
}

// Start implements provision.Provisioner. The published port is chosen
// afresh at each start, so the endpoint may change.
func (p *Provisioner) Start(ctx context.Context, ref provision.HostRef) (provision.Host, error) {
	if err := ctx.Err(); err != nil {
		return provision.Host{}, doneContext(err)
	}
	if _, err := p.inspect(ctx, ref); err != nil {
		return provision.Host{}, err
	}
	return p.start(ctx, ref)
}

// Capabilities implements provision.Provisioner: a container is stopped and
// started with its volume kept, and Docker ends nothing by itself.
func (p *Provisioner) Capabilities() provision.Capabilities { return provision.DockerCapabilities() }

// Destroy implements provision.Provisioner: the container and both volumes.
// A host of another scope is not this provisioner's to remove, and is left.
func (p *Provisioner) Destroy(ctx context.Context, ref provision.HostRef) error {
	if err := ctx.Err(); err != nil {
		return doneContext(err)
	}
	if !p.ours(ref) {
		return nil
	}
	in, err := p.cfg.Client.ContainerInspect(ctx, ref.ID, client.ContainerInspectOptions{})
	switch {
	case err == nil:
		if !p.owns(in.Container) {
			return nil
		}
	case cerrdefs.IsNotFound(err):
		// a Provision that failed half way can leave volumes with no container
	default:
		return mapErr("reading the host", err)
	}
	if err := p.remove(ctx, ref); err != nil {
		return mapErr("destroying the host", err)
	}
	return nil
}

// owns says the container is a host of this provisioner's scope.
func (p *Provisioner) owns(c container.InspectResponse) bool {
	return c.Config != nil && c.Config.Labels[provision.LabelManaged] == "true" && c.Config.Labels[LabelScope] == p.cfg.Scope
}

// Status implements provision.Provisioner.
func (p *Provisioner) Status(ctx context.Context, ref provision.HostRef) (provision.HostStatus, error) {
	if err := ctx.Err(); err != nil {
		return provision.HostStatus{}, doneContext(err)
	}
	c, err := p.inspect(ctx, ref)
	if err != nil {
		if !domain.HasCode(err, provision.CodeNotFound) {
			return provision.HostStatus{}, err
		}
		if v, left, verr := p.leftDisk(ctx, ref); verr != nil {
			return provision.HostStatus{}, verr
		} else if left && v.Labels[LabelScope] == p.cfg.Scope {
			return provision.HostStatus{State: provision.StateDiskOnly, Reason: "the host's machine is gone and its disk is left"}, nil
		}
		return provision.HostStatus{State: provision.StateGone}, nil
	}
	return statusOf(c), nil
}

// leftDisk says whether the host has a volume of this scope (either of the two)
// and no container: a disk a machine left, or one being made.
func (p *Provisioner) leftDisk(ctx context.Context, ref provision.HostRef) (volume.Volume, bool, error) {
	if !p.ours(ref) {
		return volume.Volume{}, false, nil
	}
	tree, data := VolumeNames(ref)
	for _, name := range []string{tree, data} {
		in, err := p.cfg.Client.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				continue
			}
			return volume.Volume{}, false, mapErr("reading the host's disk", err)
		}
		return in.Volume, true, nil // the caller reads whose it is
	}
	return volume.Volume{}, false, nil
}

func statusOf(c container.InspectResponse) provision.HostStatus {
	s := c.State
	if s == nil {
		return provision.HostStatus{State: provision.StateStopped}
	}
	switch s.Status {
	case container.StateRunning, container.StatePaused:
		st := provision.HostStatus{State: provision.StateRunning}
		st.Endpoint, _ = endpointOf(c)
		st.Access = localWhere(st.Endpoint)
		return st
	case container.StateCreated, container.StateRestarting:
		return provision.HostStatus{State: provision.StateStarting}
	}
	reason := fmt.Sprintf("the container is %s, exit code %d", s.Status, s.ExitCode)
	if s.OOMKilled {
		reason += ", killed for want of memory"
	}
	if s.Error != "" {
		reason += ": " + s.Error
	}
	return provision.HostStatus{State: provision.StateStopped, Reason: reason}
}

// List implements provision.Provisioner: every host of this scope, with the
// caller's labels back.
func (p *Provisioner) List(ctx context.Context) ([]provision.HostInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, doneContext(err)
	}
	res, err := p.cfg.Client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: p.scopeFilter()})
	if err != nil {
		return nil, mapErr("listing hosts", err)
	}
	out := make([]provision.HostInfo, 0, len(res.Items))
	for _, c := range res.Items {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		info := provision.HostInfo{
			Ref: provision.HostRef{Backend: Backend, ID: name}, WorkspaceID: c.Labels[provision.LabelWorkspace],
			CreatedAt: time.Unix(c.Created, 0).UTC(), Labels: map[string]string{},
		}
		for k, v := range c.Labels {
			if rest, ok := strings.CutPrefix(k, labelPrefixCaller); ok {
				info.Labels[rest] = v
			}
		}
		switch c.State {
		case container.StateRunning, container.StatePaused:
			info.State = provision.StateRunning
		case container.StateCreated, container.StateRestarting:
			info.State = provision.StateStarting
		default:
			info.State = provision.StateStopped
		}
		out = append(out, info)
	}
	// disks left by machines that are gone: a volume of this scope whose host has no container
	have := map[string]bool{}
	for _, h := range out {
		have[h.Ref.ID] = true
	}
	vols, err := p.cfg.Client.VolumeList(ctx, client.VolumeListOptions{Filters: p.scopeFilter()})
	if err != nil {
		return nil, mapErr("listing hosts' disks", err)
	}
	for _, v := range vols.Items {
		name, ok := strings.CutSuffix(v.Name, "-tree")
		if !ok {
			name, ok = strings.CutSuffix(v.Name, "-data")
		}
		if !ok || have[name] {
			continue
		}
		have[name] = true
		info := provision.HostInfo{
			Ref: provision.HostRef{Backend: Backend, ID: name}, WorkspaceID: v.Labels[provision.LabelWorkspace],
			State: provision.StateDiskOnly, Labels: map[string]string{},
		}
		if t, err := time.Parse(time.RFC3339Nano, v.CreatedAt); err == nil {
			info.CreatedAt = t.UTC()
		}
		for k, val := range v.Labels {
			if rest, ok := strings.CutPrefix(k, labelPrefixCaller); ok {
				info.Labels[rest] = val
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.ID < out[j].Ref.ID })
	return out, nil
}

func doneContext(err error) error {
	return provision.Unavailable("the call was not carried: "+err.Error(), err)
}

// mapErr is a Docker client's failure as the provisioner's: a daemon that
// cannot be reached, or a call cut off, is unavailable and retryable; the
// daemon's own refusal is internal, never retried.
func mapErr(doing string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return provision.Unavailable(doing+" was cut off: "+err.Error(), err)
	case client.IsErrConnectionFailed(err), cerrdefs.IsUnavailable(err), cerrdefs.IsDeadlineExceeded(err), cerrdefs.IsAborted(err):
		return provision.Unavailable(doing+": the Docker daemon could not be reached or did not carry the call", err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return provision.Unavailable(doing+": the Docker daemon could not be reached", err)
	}
	return domain.Internal(doing+": the Docker daemon refused", err)
}

var _ provision.Provisioner = (*Provisioner)(nil)

// localWhere is the Access of a host that answers at endpoint: a container's
// published loopback port is a local host's; none says nothing.
func localWhere(endpoint string) provision.Access {
	if endpoint == "" {
		return provision.Access{}
	}
	return provision.LocalAccess()
}

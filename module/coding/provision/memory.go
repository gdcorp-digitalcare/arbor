package provision

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// MemoryBackend is the Backend of a host Memory made.
const MemoryBackend = "memory"

// Memory is the in-memory Provisioner: the contract's reference and the
// double the coding module's tests use. It models what the Docker backend does
// to a caller, not only the happy path: a host named by its workspace and a
// Provision that is idempotent, also when concurrent; scopes that share one
// machine and never touch each other's hosts; a call that fails (FailNext),
// one applied whose reply is lost (FailNextAfterApply), a backend that is
// down (SetUnavailable), a host that never gets running (HoldStarting), a host
// that dies with an exit code (Crash), a machine that is lost and leaves its
// disk (Lose), and a done context refused as unavailable. It reads the clock
// it is given and makes no id.
type Memory struct {
	scope string
	st    *memoryState
}

type memoryState struct {
	clock domain.Clock

	mu          sync.Mutex
	hosts       map[string]*memoryHost
	down        bool
	holdStart   bool
	failNext    map[string][]error
	afterApply  map[string][]error
	calls       map[string]int
	provisioned []Spec
	endpoint    func(HostRef) string
	access      Access
	caps        Capabilities
	unknown     bool
	seq         map[string]int
	made        int
}

type memoryHost struct {
	ref        HostRef
	scope      string
	spec       Spec
	state      State
	reason     string
	disk       bool
	generation int
	createdAt  time.Time
	n          int
}

// NewMemory is a Memory in the scope "memory" that stamps hosts with the clock.
func NewMemory(clock domain.Clock) *Memory {
	return &Memory{scope: "memory", st: &memoryState{
		clock: clock, hosts: map[string]*memoryHost{},
		failNext: map[string][]error{}, afterApply: map[string][]error{}, calls: map[string]int{},
		access: LocalAccess(),
		caps:   DockerCapabilities(),
		seq:    map[string]int{},
	}}
}

// WithScope is another provisioner on the same machine: it shares the hosts
// and the faults, and sees and touches only the hosts of its own scope.
func (m *Memory) WithScope(scope string) *Memory { return &Memory{scope: scope, st: m.st} }

// The operations a fault may name.
const (
	OpProvision = "Provision"
	OpGet       = "Get"
	OpStop      = "Stop"
	OpStart     = "Start"
	OpDestroy   = "Destroy"
	OpStatus    = "Status"
	OpList      = "List"
)

// FailNext makes the next call of op fail with a retryable
// unavailable.workspace_host, applying nothing.
func (m *Memory) FailNext(op string) { m.FailNextWith(op, Unavailable("injected failure of "+op, nil)) }

// FailNextWith makes the next call of op return err, applying nothing.
func (m *Memory) FailNextWith(op string, err error) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.failNext[op] = append(m.st.failNext[op], err)
}

// FailNextAfterApply makes the next call of op apply and then fail as
// unavailable: the work was done and the reply lost. A Provision that does so
// leaves a host the caller was never told of; Get and List find it.
func (m *Memory) FailNextAfterApply(op string) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.afterApply[op] = append(m.st.afterApply[op], Unavailable("the reply of "+op+" was lost", nil))
}

// SetUnavailable takes the backend down (every call refused as unavailable)
// or brings it back.
func (m *Memory) SetUnavailable(down bool) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.down = down
}

// HoldStarting makes every host made or started from now on stay
// StateStarting until Ready: a host that never becomes running.
func (m *Memory) HoldStarting(hold bool) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.holdStart = hold
}

// RouteTo makes every running host's endpoint what endpoint says of its
// handle, so a test can point a host of this provisioner at a stand-in
// daemon it serves; nil goes back to a name no network resolves. It is read
// at each answer, so a route set after a host was made applies to it.
func (m *Memory) RouteTo(endpoint func(HostRef) string) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.endpoint = endpoint
}

// SetAccess makes every running host this Memory reports reached as a does
// (a token header, a signer kind, a remote host): the double of a backend
// whose hosts are not Docker on the node's own machine. It is read at each
// answer, like RouteTo; the default is LocalAccess, a Docker host's.
func (m *Memory) SetAccess(a Access) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.access = a
}

// SetUnknown makes Status answer StateUnknown, with no endpoint, for every host that exists: the double of a
// backend that cannot describe what it made (the node just restarted, or the host was left alone longer
// than the backend lets it idle). Hosts that are not there are still gone.
func (m *Memory) SetUnknown(unknown bool) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.unknown = unknown
}

// SetCapabilities makes this Memory a backend whose hosts are what c says: no
// kept disk (Stop ends a host with nothing left, and a Start of it is not
// found), a longest life (a host older than MaxLifetime by the clock the Memory
// was given is ended, whatever it is doing, at the next call), the rest as data
// the module reads. The default is Docker's truth. It panics on capabilities
// that do not fit (a test's mistake).
func (m *Memory) SetCapabilities(c Capabilities) {
	if err := c.Validate(); err != nil {
		panic(err)
	}
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	m.st.caps = c
}

// Capabilities implements Provisioner.
func (m *Memory) Capabilities() Capabilities {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	return m.st.caps
}

// EndByBackend ends a host as a backend that ends one by itself does (its idle
// timer, its maximum lifetime, an unhealthy machine): the host is gone, with
// its disk, and nothing was told to the caller.
func (m *Memory) EndByBackend(ref HostRef) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	if h := m.st.hosts[ref.ID]; h != nil && ref.Backend == MemoryBackend {
		delete(m.st.hosts, ref.ID)
	}
}

// Ready moves a host that is held starting to running.
func (m *Memory) Ready(ref HostRef) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	if h := m.st.hosts[ref.ID]; h != nil && h.state == StateStarting {
		h.state = StateRunning
	}
}

// Crash ends a running host as the daemon dying does: it is stopped, with
// the exit code in its reason, and its disk stays.
func (m *Memory) Crash(ref HostRef, exitCode int) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	if h := m.st.hosts[ref.ID]; h != nil {
		h.state = StateStopped
		h.reason = fmt.Sprintf("the container is exited, exit code %d", exitCode)
	}
}

// Lose takes the machine away as if it had gone, as Docker does when a
// container is removed outside: the host is StateDiskOnly and its disk stays.
func (m *Memory) Lose(ref HostRef) {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	if h := m.st.hosts[ref.ID]; h != nil {
		h.state = StateDiskOnly
		h.reason = "the host was lost"
	}
}

// HasDisk says whether the host's disk exists.
func (m *Memory) HasDisk(ref HostRef) bool {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	h := m.st.hosts[ref.ID]
	return h != nil && h.disk
}

// Calls is how many times op was called, failures included.
func (m *Memory) Calls(op string) int {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	return m.st.calls[op]
}

// Provisioned is every spec a Provision call applied, in order.
func (m *Memory) Provisioned() []Spec {
	m.st.mu.Lock()
	defer m.st.mu.Unlock()
	return append([]Spec(nil), m.st.provisioned...)
}

// enter is the start of every call: the context, the count and the faults.
// It returns the after-apply fault of the call, to be returned once the call
// has applied. The state's mutex is held on return.
func (m *Memory) enter(ctx context.Context, op string) (afterApply error, err error) {
	s := m.st
	s.mu.Lock()
	s.calls[op]++
	if s.caps.MaxLifetime > 0 {
		// the backend's own end: a host past its lifetime is gone, disk and all
		now := s.clock.Now()
		for id, h := range s.hosts {
			if !h.createdAt.Add(s.caps.MaxLifetime).After(now) {
				delete(s.hosts, id)
			}
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, Unavailable("the call was not carried: "+e.Error(), e)
	}
	if s.down {
		return nil, Unavailable("the backend is down", nil)
	}
	if q := s.failNext[op]; len(q) > 0 {
		s.failNext[op] = q[1:]
		return nil, q[0]
	}
	if q := s.afterApply[op]; len(q) > 0 {
		s.afterApply[op] = q[1:]
		return q[0], nil
	}
	return nil, nil
}

var memoryNameUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

func memoryName(workspaceID string) string {
	return "host-" + memoryNameUnsafe.ReplaceAllString(workspaceID, "-")
}

// endpointOf is where the daemon of a running host answers: the address
// RouteTo gave, else a name no network resolves.
func (m *Memory) endpointOf(h *memoryHost) string {
	if m.st.endpoint != nil {
		return m.st.endpoint(h.ref)
	}
	return fmt.Sprintf("http://%s.hosts.invalid:%d", h.ref.ID, 8000+h.generation)
}

// hostOf is the Host of a workspace's host as Provision returns it.
func (m *Memory) hostOf(h *memoryHost) Host {
	out := Host{Ref: h.ref, State: h.state}
	if h.state == StateRunning {
		out.Endpoint, out.Access = m.endpointOf(h), m.st.access
	}
	return out
}

// byWorkspace is the host made for a workspace, of whatever scope: a workspace has
// at most one. On a backend that keeps no disk it is the newest host of the workspace
// that was made for the generation the labels name (generation "" is any when none is
// named), so that a host of another generation stands beside an earlier one.
func (m *Memory) byWorkspace(workspaceID string, labels map[string]string) *memoryHost {
	var found *memoryHost
	for _, h := range m.st.hosts {
		if h.spec.WorkspaceID != workspaceID {
			continue
		}
		if !m.st.caps.KeepsDisk && labels != nil && h.spec.Labels[LabelGeneration] != labels[LabelGeneration] {
			continue
		}
		if found == nil || h.n > found.n {
			found = h
		}
	}
	return found
}

func (m *Memory) nextN() int { m.st.made++; return m.st.made }

// newID is the handle of a host about to be made. A backend that keeps a disk names a host
// by its workspace, as Docker does; one that keeps none gives every host its own handle, so
// that a late Destroy of the host a workspace had never reaches the one it has now.
func (m *Memory) newID(workspaceID string) string {
	name := memoryName(workspaceID)
	if m.st.caps.KeepsDisk {
		return name
	}
	m.st.seq[name]++
	return fmt.Sprintf("%s-%d", name, m.st.seq[name])
}

// Provision implements Provisioner.
func (m *Memory) Provision(ctx context.Context, spec Spec) (Host, error) {
	after, err := m.enter(ctx, OpProvision)
	defer m.st.mu.Unlock()
	if err != nil {
		return Host{}, err
	}
	if err := spec.Validate(); err != nil {
		return Host{}, err
	}
	if h := m.byWorkspace(spec.WorkspaceID, spec.Labels); h != nil {
		if h.scope != m.scope || h.state == StateDiskOnly {
			return Host{}, Conflict(spec.WorkspaceID)
		}
		if diff := SpecDiffers(h.spec, spec); len(diff) > 0 {
			return Host{}, SpecConflict(spec.WorkspaceID, diff...)
		}
		if after != nil {
			return Host{}, after
		}
		return m.hostOf(h), nil
	}
	h := &memoryHost{
		ref: HostRef{Backend: MemoryBackend, ID: m.newID(spec.WorkspaceID)}, scope: m.scope,
		spec: spec, state: StateRunning, disk: true, createdAt: m.st.clock.Now(), n: m.nextN(),
	}
	if m.st.holdStart {
		h.state = StateStarting
	}
	m.st.hosts[h.ref.ID] = h
	m.st.provisioned = append(m.st.provisioned, spec)
	if after != nil {
		return Host{}, after
	}
	return m.hostOf(h), nil
}

// Get implements Provisioner.
func (m *Memory) Get(ctx context.Context, workspaceID string) (Host, error) {
	_, err := m.enter(ctx, OpGet)
	defer m.st.mu.Unlock()
	if err != nil {
		return Host{}, err
	}
	h := m.byWorkspace(workspaceID, nil)
	if h == nil || h.scope != m.scope {
		return Host{}, NotFound(HostRef{Backend: MemoryBackend, ID: memoryName(workspaceID)})
	}
	return m.hostOf(h), nil
}

// find is a host of this scope with a machine under it.
func (m *Memory) find(ref HostRef) (*memoryHost, error) {
	h := m.st.hosts[ref.ID]
	if ref.Backend != MemoryBackend || h == nil || h.scope != m.scope || h.state == StateDiskOnly {
		return nil, NotFound(ref)
	}
	return h, nil
}

// Stop implements Provisioner.
func (m *Memory) Stop(ctx context.Context, ref HostRef) error {
	after, err := m.enter(ctx, OpStop)
	defer m.st.mu.Unlock()
	if err != nil {
		return err
	}
	h, err := m.find(ref)
	if err != nil {
		return err
	}
	if !m.st.caps.KeepsDisk {
		// a backend that keeps no disk ends the host: nothing is left to start
		delete(m.st.hosts, h.ref.ID)
		return after
	}
	h.state = StateStopped
	return after
}

// Start implements Provisioner. A started host has another endpoint than it
// had, as a published port does.
func (m *Memory) Start(ctx context.Context, ref HostRef) (Host, error) {
	after, err := m.enter(ctx, OpStart)
	defer m.st.mu.Unlock()
	if err != nil {
		return Host{}, err
	}
	h, err := m.find(ref)
	if err != nil {
		return Host{}, err
	}
	if h.state == StateStopped {
		h.generation++
		h.reason = ""
		h.state = StateRunning
		if m.st.holdStart {
			h.state = StateStarting
		}
	}
	if after != nil {
		return Host{}, after
	}
	return m.hostOf(h), nil
}

// Destroy implements Provisioner.
func (m *Memory) Destroy(ctx context.Context, ref HostRef) error {
	after, err := m.enter(ctx, OpDestroy)
	defer m.st.mu.Unlock()
	if err != nil {
		return err
	}
	if h := m.st.hosts[ref.ID]; h != nil && h.scope == m.scope && ref.Backend == MemoryBackend {
		delete(m.st.hosts, ref.ID)
	}
	return after
}

// Status implements Provisioner.
func (m *Memory) Status(ctx context.Context, ref HostRef) (HostStatus, error) {
	_, err := m.enter(ctx, OpStatus)
	defer m.st.mu.Unlock()
	if err != nil {
		return HostStatus{}, err
	}
	h := m.st.hosts[ref.ID]
	if h == nil || ref.Backend != MemoryBackend || h.scope != m.scope {
		return HostStatus{State: StateGone}, nil
	}
	if m.st.unknown {
		return HostStatus{State: StateUnknown, Reason: "the backend cannot say"}, nil
	}
	st := HostStatus{State: h.state, Reason: h.reason}
	if h.state == StateRunning {
		st.Endpoint, st.Access = m.endpointOf(h), m.st.access
	}
	return st, nil
}

// List implements Provisioner.
func (m *Memory) List(ctx context.Context) ([]HostInfo, error) {
	_, err := m.enter(ctx, OpList)
	defer m.st.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if m.st.caps.CannotList {
		return nil, Unavailable("this backend cannot list its hosts", nil).WithRetryable(false)
	}
	out := make([]HostInfo, 0, len(m.st.hosts))
	for _, h := range m.st.hosts {
		if h.scope != m.scope {
			continue
		}
		labels := map[string]string{}
		for k, v := range h.spec.Labels {
			labels[k] = v
		}
		out = append(out, HostInfo{Ref: h.ref, WorkspaceID: h.spec.WorkspaceID, State: h.state, CreatedAt: h.createdAt, Labels: labels})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.ID < out[j].Ref.ID })
	return out, nil
}

var _ Provisioner = (*Memory)(nil)

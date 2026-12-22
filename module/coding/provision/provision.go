// Package provision is the coding module's seam to the machines a remote
// workspace runs on (docs/2026-12-15-design-remote-workspaces.md §4). A
// Provisioner makes a host for one workspace, stops it keeping its disk,
// starts it again, destroys it with its disk, and says what state it is in.
// It is consulted when a workspace opens, stops, restarts or ends, never on a
// tool call, and it does not route: the placement is the workspace actor's
// record, and the daemon on the host is reached through package control.
//
// Readiness is not a provisioner's. Provision returns when the host exists
// and is started; whether the daemon on it has placed its workspace is the
// daemon's status, which the caller long-polls (control.Client.Status).
//
// Every backend has an in-memory implementation that models its failures
// (Memory) and one contract suite (provision/provisiontest) that runs against
// both. The package imports domain alone; a backend is its own package.
package provision

import (
	"context"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Spec is what a host is made for. It names no image: which daemon runs on a
// host is the backend's configuration, never a caller's choice.
type Spec struct {
	// WorkspaceID is the workspace the host serves. One workspace has at
	// most one host: a second Provision for it is conflict.workspace_host.
	WorkspaceID string
	// Size is the resources asked for.
	Size Size
	// TokenSHA256 is the hex SHA-256 of the bearer token Arbor made for this
	// host. The host holds the hash only; a new hash sent with the setup
	// spec rotates it.
	TokenSHA256 string
	// Labels are the caller's own, kept on the host so a sweep can read them
	// back (List). A key may not start with "run.loa.arbor.", which is the
	// backend's.
	Labels map[string]string
}

// Size is the resources of a host. A zero field is the backend's default,
// except where Validate says otherwise.
type Size struct {
	// CPUs is a number of cores, fractions allowed.
	CPUs float64
	// MemoryBytes is the memory limit, with no swap beyond it.
	MemoryBytes int64
	// PIDs is the limit on processes. Each running command holds about ten
	// more for its sandbox helper (the Workspace deployment's guidance), so
	// the floor is MinPIDs.
	PIDs int64
	// DiskBytes is the disk the workspace may use. A backend whose disk
	// cannot be capped (Docker's local volumes) does not enforce it: the
	// workspace's own quota (setup's limits.quota_bytes) does.
	DiskBytes int64
}

// Defaults of a Size that names none: a host for a build, not a smoke test.
const (
	DefaultCPUs        = 1.0
	DefaultMemoryBytes = 1 << 30
)

// WithDefaults is the size with every field that names none given its default.
func (z Size) WithDefaults() Size {
	if z.CPUs == 0 {
		z.CPUs = DefaultCPUs
	}
	if z.MemoryBytes == 0 {
		z.MemoryBytes = DefaultMemoryBytes
	}
	if z.PIDs == 0 {
		z.PIDs = DefaultPIDs
	}
	return z
}

// MinPIDs is the least process limit a host takes: below it a full workspace
// cannot run its commands (docs of the Workspace deployment, deploy/docker).
const MinPIDs = 160

// DefaultPIDs is the process limit of a Size that names none.
const DefaultPIDs = 256

// Validate says whether the spec can be provisioned, as req.invalid.params
// with the field that does not fit.
func (s Spec) Validate() error {
	var details []domain.Detail
	bad := func(field, msg string) { details = append(details, domain.FieldDetail(field, "invalid", msg)) }
	if s.WorkspaceID == "" {
		bad("workspace_id", "a host is made for one workspace: name it")
	}
	if len(s.TokenSHA256) != 64 || !isHex(s.TokenSHA256) {
		bad("token_sha256", "the token's hash is 64 hexadecimal characters")
	}
	if s.Size.CPUs < 0 {
		bad("size.cpus", "cpus is zero (the default) or positive")
	}
	if s.Size.MemoryBytes < 0 {
		bad("size.memory_bytes", "memory is zero (the default) or positive")
	}
	if s.Size.DiskBytes < 0 {
		bad("size.disk_bytes", "disk is zero (the default) or positive")
	}
	if s.Size.PIDs != 0 && s.Size.PIDs < MinPIDs {
		bad("size.pids", "below the process floor a full workspace cannot run its commands")
	}
	for k := range s.Labels {
		if k == "" || len(k) > 128 || hasPrefix(k, LabelPrefix) {
			bad("labels", "a label key is not empty and does not start with "+LabelPrefix)
			break
		}
	}
	if len(details) == 0 {
		return nil
	}
	return domain.Invalid("the host's spec does not fit", details...)
}

// LabelPrefix is the namespace of the labels a backend puts on what it makes.
const LabelPrefix = "run.loa.arbor."

// The labels every backend puts on a host, so a sweep finds the hosts whose
// workspace is gone.
const (
	// LabelManaged is "true" on everything a provisioner made.
	LabelManaged = LabelPrefix + "workspace-host"
	// LabelGeneration is the label (a caller's own, so no LabelPrefix) that says which host of the
	// workspace this is: the generation counts the hosts the workspace has had. A backend that keeps
	// no disk lets a host of another generation stand beside an earlier one that could not be removed
	// (see Provisioner).
	LabelGeneration = "generation"
	// LabelWorkspace is the workspace id.
	LabelWorkspace = LabelPrefix + "workspace"
)

// HostRef is a host's handle: the backend that made it and its id there. It
// is what the workspace's row keeps.
type HostRef struct {
	Backend string `json:"backend"`
	ID      string `json:"id"`
}

// Host is a host that exists and has been started.
type Host struct {
	Ref HostRef
	// Endpoint is the base URL of the daemon's HTTP listener, with no
	// trailing slash ("http://127.0.0.1:49153"). It may differ after a
	// Start. It is empty unless State is running: a host that is starting,
	// stopped or only a disk has no endpoint to say.
	Endpoint string
	// Access is how the host is reached beyond its endpoint (its token's
	// header, whether requests are signed, whether it is on this machine). The
	// zero value is a local Docker host's.
	Access Access
	// State is where the host was when the call answered.
	State State
}

// Transport is the host's endpoint with how to reach it.
func (h Host) Transport() Transport { return NewTransport(h.Endpoint, h.Access) }

// State is where a host is.
type State string

const (
	// StateStarting: the host exists and is not yet running (a container
	// being created, or restarting).
	StateStarting State = "starting"
	// StateRunning: the host runs. The daemon on it may not be ready.
	StateRunning State = "running"
	// StateStopped: the host is not running and its disk is kept.
	StateStopped State = "stopped"
	// StateDiskOnly: the host's machine is gone and its disk is left (a
	// container removed outside, a Provision that was cut off). Nothing runs;
	// the disk is never reattached to a new host. Destroy reclaims it.
	StateDiskOnly State = "disk_only"
	// StateGone: the host does not exist (never made, destroyed, or lost).
	// Status says so and is not an error; the disk may be gone with it.
	StateGone State = "gone"
	// StateUnknown: the backend cannot say whether the host exists. A backend that
	// cannot describe what it made (AgentCore has no call that reads a session) answers
	// it for a host it has no word on: one it has not seen since it started, or one that
	// has been left alone for longer than the backend lets a host idle. It is not an
	// error and it is not gone: the caller does nothing on it, and what the host's own
	// daemon answers to the next request (a session the backend ended is made again,
	// empty) decides. Only Status answers it, with no endpoint.
	StateUnknown State = "unknown"
)

// HostStatus is what a backend says of a host.
type HostStatus struct {
	State State
	// Endpoint is the daemon's base URL while State is running.
	Endpoint string
	// Access is how the host is reached (see Host.Access), said while State
	// is running.
	Access Access
	// Reason says, in words, why a host is stopped or gone when the backend
	// knows (an exit code, an out-of-memory kill).
	Reason string
}

// Transport is the status's endpoint with how to reach it.
func (s HostStatus) Transport() Transport { return NewTransport(s.Endpoint, s.Access) }

// HostInfo is one host in a listing.
type HostInfo struct {
	Ref         HostRef
	WorkspaceID string
	State       State
	CreatedAt   time.Time
	// Labels are the caller's (Spec.Labels), without the backend's.
	Labels map[string]string
}

// Provisioner makes and keeps hosts. Every method is safe for concurrent
// use. Errors are domain errors: unavailable.workspace_host (retryable) when
// the backend cannot be reached or a call could not be carried,
// not_found.workspace_host for a host that is not there,
// conflict.workspace_host for a workspace whose last host left a disk behind,
// req.invalid.params for a spec that does not fit.
//
// What a caller may rely on, and what is not the provisioner's:
//
//   - On a backend that keeps no disk (Capabilities.KeepsDisk false) a host's
//     handle is unique to the host: a host provisioned for the workspace after
//     another was destroyed has another HostRef, so that a Destroy of the
//     earlier one, arriving late, can never take the later one. (Docker names a
//     host by its workspace, and so is not the case: it keeps its disk, and a
//     caller destroys before it provisions again.)
//   - On a backend that keeps no disk, a Provision whose Labels[LabelGeneration]
//     differs from that of the host the workspace has makes another host and leaves
//     the earlier one as it is (a caller that could not remove it goes on without it,
//     and the orphan sweep ends it by its generation label); Get answers the newest.
//     A Provision of the same generation is the idempotent one above.
//   - A host is named by its workspace: Provision is idempotent per workspace
//     id, and one made concurrently or repeated after a lost reply returns the
//     host that exists, provided the spec is the one it was made with (its token
//     hash and size; another is conflict.workspace_host naming the field).
//     Get finds a host by workspace id after a reply was lost, and answers a
//     host that is only a disk with its ref and StateDiskOnly, so it can be
//     destroyed.
//   - A host that is lost never has its disk reattached. A rebuilt host always
//     starts from the workspace's branch on the remote (design §7); the left
//     disk is listed as StateDiskOnly and reclaimed by Destroy, which the caller
//     does before it provisions the workspace again.
//   - A host's token is fixed when it is provisioned (the hash in the Spec).
//     Rotating it is the control client's Setup with a new token_sha256, after a
//     Start as after a Provision; the provisioner never learns the new hash.
//   - When a workspace was last used is the coding module's knowledge, from its
//     tool traffic: neither the provisioner nor the daemon reports it.
//   - The image is the backend's configuration; no caller chooses it.
type Provisioner interface {
	// Provision makes a host for the spec and starts it, and returns at
	// once: the daemon's readiness is polled from its status. A workspace
	// that has a host already gets that host back as it is (its Endpoint is
	// empty unless it runs): a repeated or concurrent call makes no second
	// one. A workspace whose last host left a disk behind is
	// conflict.workspace_host. A failure leaves nothing this call made.
	Provision(ctx context.Context, spec Spec) (Host, error)
	// Get is the host of a workspace, as Provision returns it, in whatever
	// state it is (StateDiskOnly included), or not_found.workspace_host.
	Get(ctx context.Context, workspaceID string) (Host, error)
	// Stop stops the host, keeping its disk. A host already stopped is
	// not an error.
	Stop(ctx context.Context, ref HostRef) error
	// Start starts a stopped host and returns it with its endpoint, which
	// may not be the one it had. A host already running is not an error.
	Start(ctx context.Context, ref HostRef) (Host, error)
	// Destroy removes the host and its disk, also a disk left by a lost
	// host. A host that is not there is not an error: a destroy repeated is
	// done. A host of another scope is left alone.
	Destroy(ctx context.Context, ref HostRef) error
	// Status says where the host is. A host that is not there is
	// StateGone, not an error.
	Status(ctx context.Context, ref HostRef) (HostStatus, error)
	// Capabilities say what this backend's hosts are like (Capabilities): data,
	// the same at every call, which the caller reads before it relies on a
	// disk that a stop keeps, a host that lives as long as it is left, or a
	// stop that can be undone.
	Capabilities() Capabilities
	// List returns every host of this backend's scope, disks left by lost
	// hosts included (the sweep that destroys hosts whose workspace no longer
	// exists reads it).
	List(ctx context.Context) ([]HostInfo, error)
}

// Error codes of this package.
const (
	CodeUnavailable = "unavailable.workspace_host"
	CodeNotFound    = "not_found.workspace_host"
	CodeConflict    = "conflict.workspace_host"
)

// Unavailable is a host or its backend that could not be reached; retryable.
func Unavailable(reason string, cause error) *domain.Error {
	return domain.New(CodeUnavailable, reason).WithRetryable(true).WithCause(cause)
}

// NotFound is a host that is not there.
func NotFound(ref HostRef) *domain.Error {
	return domain.New(CodeNotFound, "workspace host "+ref.Backend+"/"+ref.ID+" does not exist")
}

// SpecConflict is a Provision of a workspace whose host exists with another
// spec: what identifies the host's daemon (its token's hash) or its size
// differs, and the details name each field. A host's spec is fixed when it is
// provisioned; a new token is the control client's Setup.
func SpecConflict(workspaceID string, fields ...string) *domain.Error {
	e := domain.New(CodeConflict, "workspace "+workspaceID+" has a host made with another spec: a host's token and size are fixed when it is provisioned (a new token is the control client's Setup)")
	for _, f := range fields {
		e.Details = append(e.Details, domain.FieldDetail(f, "differs", "the host was made with another "+f))
	}
	return e
}

// SpecDiffers lists the fields of want that differ from what the host was made with.
func SpecDiffers(have, want Spec) []string {
	var out []string
	if !strings.EqualFold(have.TokenSHA256, want.TokenSHA256) {
		out = append(out, "token_sha256")
	}
	h, w := have.Size.WithDefaults(), want.Size.WithDefaults()
	if h.CPUs != w.CPUs {
		out = append(out, "size.cpus")
	}
	if h.MemoryBytes != w.MemoryBytes {
		out = append(out, "size.memory_bytes")
	}
	if h.PIDs != w.PIDs {
		out = append(out, "size.pids")
	}
	return out
}

// Conflict is a workspace whose last host left a disk behind.
func Conflict(workspaceID string) *domain.Error {
	return domain.New(CodeConflict, "workspace "+workspaceID+" has a disk left by a lost host: destroy it before the workspace gets a new host")
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

// Tidier is a backend that keeps something shared by its hosts that outlives the last of them (the
// Docker backend's network): the node's orphan sweep asks it to remove what no host uses.
type Tidier interface {
	Tidy(ctx context.Context) error
}

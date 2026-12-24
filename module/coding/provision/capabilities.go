package provision

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// Capabilities say what a backend's hosts are like, as data the coding
// module reads and never infers from a backend's name: how it keeps (or does
// not keep) a host's disk, whether the backend ends a host by itself and when,
// and whether a host can be stopped and started again. The module's life cycle
// follows them (remote_life.go): Docker's are today's truth, a backend that
// is a managed runtime or a plain cloud machine says its own.
type Capabilities struct {
	// KeepsDisk says a stopped host keeps its disk, so that Stop is a pause
	// and Start brings the same tree back. False: a host's disk is gone with
	// the host (a managed runtime that ends a session by itself and keeps no
	// disk), Stop ends it with nothing kept, and the only way back is a rebuild
	// from the branch the workspace's last save pushed.
	KeepsDisk bool
	// MaxLifetime is the longest a host lives before the backend ends it
	// whatever it is doing; zero for none. The node saves and recycles a host
	// before it (module/coding: recycleMargin).
	MaxLifetime time.Duration
	// IdleEndsBy is how long the backend lets a host sit idle before it ends it
	// by itself; zero for none. The node's own idle stop must fire before it.
	IdleEndsBy time.Duration
	// StopStart says Stop and Start exist and are a pause: a host stopped can be
	// started again. A backend that keeps no disk has them as one act (Stop is
	// an end), and a host that cannot be stopped cannot keep a disk.
	StopStart bool
	// CannotList says the backend has no way to list its hosts (List is unavailable): the orphan sweep
	// never asks it, and a host the node could not destroy is never forgotten: the node keeps the debt
	// itself (coding.OwedStore) and asks again until it is done or the host's end has passed. False, the zero
	// value: List works, and a host nobody claims is found and destroyed by the sweep.
	CannotList bool
}

// DockerCapabilities are the truth of a host on Docker: its disk is kept
// across a stop, it is stopped and started, and the backend ends nothing by
// itself.
func DockerCapabilities() Capabilities { return Capabilities{KeepsDisk: true, StopStart: true} }

// Validate says the capabilities are coherent: a backend that keeps a disk can
// stop and start a host (the disk is what a stop keeps), and no figure is
// negative.
func (c Capabilities) Validate() error {
	var d []domain.Detail
	if c.KeepsDisk && !c.StopStart {
		d = append(d, domain.FieldDetail("stop_start", "required", "a backend that keeps a host's disk stops and starts hosts: the disk is what a stop keeps"))
	}
	if c.MaxLifetime < 0 {
		d = append(d, domain.FieldDetail("max_lifetime", "invalid", "zero for none, or positive"))
	}
	if c.IdleEndsBy < 0 {
		d = append(d, domain.FieldDetail("idle_ends_by", "invalid", "zero for none, or positive"))
	}
	if len(d) == 0 {
		return nil
	}
	return domain.Invalid("the backend's capabilities do not fit", d...)
}

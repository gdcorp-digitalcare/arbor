package coding

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// A node owns its coding home (docs/2026-11-09-design-coding-tools.md, "A node owns its
// coding home"): at its start it takes an exclusive advisory lock on
// LockFile in the coding home and holds it for as long as it runs. The
// operating system lets go of it when the process dies, so a crashed node
// leaves nothing that says it still runs; the file holds nothing (nothing
// reads a pid from it). A second node on the same coding home is refused
// at its start (CodeHomeHeld), whether it is on another database or on the
// same one: on one machine, one coding home is one node's. With the lock
// held this node is the only one placing trees there, so its own rows are
// the whole truth about which trees are needed (sweepTrees).

// LockFile is the file in the coding home a node locks.
const LockFile = "lock"

// CodeHomeHeld refuses a node's start on a coding home another running
// node holds.
const CodeHomeHeld = "conflict.coding_home"

// homeLock is the module's hold on its coding home.
type homeLock struct {
	mu sync.Mutex
	f  *os.File
}

// Hold takes the coding home's lock, held until Release (or the process's
// end). A node with no coding home (no git, no --coding-home) has nothing
// to hold and is not refused. Another running node holding it:
// conflict.coding_home, naming the home. On a platform or a filesystem with
// no advisory locks, nothing is held: a warning says so, the start goes on,
// and the start's sweep of the trees does not run (Holds is false). A
// repeat while held changes nothing.
func (m *Module) Hold(ctx context.Context) error {
	g := m.d.Git
	if g == nil {
		return nil
	}
	m.lock.mu.Lock()
	defer m.lock.mu.Unlock()
	if m.lock.f != nil {
		return nil
	}
	home := g.Home()
	if err := os.MkdirAll(home, 0o700); err != nil {
		return domain.Unavailable("coding: the coding home "+home+" could not be made", err)
	}
	path := filepath.Join(home, LockFile)
	f, held, err := lockHome(path)
	switch {
	case held:
		return domain.Conflict(CodeHomeHeld, fmt.Sprintf(
			"the coding home %s is held by another running node: give each node a --coding-home of its own, or stop the other node first", home)).
			WithRetryable(false).WithDetails(domain.Detail{Field: "coding_home", Code: "held", Message: "another running node holds this coding home", Value: home})
	case err != nil:
		return domain.Unavailable("coding: the coding home's lock "+path, err)
	case f == nil:
		m.d.Logger.WarnContext(ctx, "coding: the coding home cannot be locked here: another node could share it, and its work trees are not swept at the start",
			slog.String("home", home))
		return nil
	}
	m.lock.f = f
	return nil
}

// Release lets go of the coding home's lock; a repeat, or one never taken,
// does nothing.
func (m *Module) Release() {
	m.lock.mu.Lock()
	defer m.lock.mu.Unlock()
	unlockHome(m.lock.f)
	m.lock.f = nil
}

// Holds says this module holds its coding home's lock.
func (m *Module) Holds() bool {
	m.lock.mu.Lock()
	defer m.lock.mu.Unlock()
	return m.lock.f != nil
}

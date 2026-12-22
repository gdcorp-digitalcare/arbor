package arbor

import (
	"fmt"

	"github.com/google/uuid"
)

// defaultNodeID is a node's id when none is configured: the host, the
// process and a random suffix. The store treats a claim by a lease's own
// holder as that node retaking it, so two live processes under one id each
// take the other's live leases at once, with no evict and renewals that keep
// succeeding (docs/bugs.md, the shared node id). Host and pid alone collide:
// two containers on the host's network share its hostname and both run as
// pid 1. The suffix is the first eight hex digits of a random UUID.
func defaultNodeID(host string, pid int) string {
	return fmt.Sprintf("%s-%d-%s", host, pid, uuid.NewString()[:8])
}

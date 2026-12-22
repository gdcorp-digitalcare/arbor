package runtime

import "context"

// Lifecycle is told of the sessions the node may have closed, so the
// resource modules their apps use hear it (docs/2026-10-04-design-resource.md §1 "To
// the kernel"): Closed after a step that closed an agent (the store closes
// the session with its last agent and owes the modules its close in the
// same write), Retry on every sweep, which makes every lifecycle call the
// store still owes. Neither ever fails the turn or the sweep that told it.
type Lifecycle interface {
	Closed(ctx context.Context, sessionID string)
	Retry(ctx context.Context)
}

// sessionMayHaveClosed tells the lifecycle a step closed an agent of the
// session.
func (n *Node) sessionMayHaveClosed(ctx context.Context, sessionID string) {
	if n.d.Lifecycle != nil {
		n.d.Lifecycle.Closed(ctx, sessionID)
	}
}

// Retention applies the apps' retention settings on every sweep: what has
// been closed longer than an app keeps it is deleted (the root's
// usecase.ApplyRetention). It never fails the sweep that told it.
type Retention interface {
	Apply(ctx context.Context)
}

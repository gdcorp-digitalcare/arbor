package domain

import "strings"

// Bounds the stores enforce (every store, the same numbers), so a runaway
// forest or a flooding client is refused at the door rather than discovered
// in a bill. Both are hard limits: the loop's spawn tool declines earlier
// and more politely, but the store is the rule.

// MaxTreeDepth is how deep a forest may grow: a root is depth 1, its child
// 2. A spawn that would exceed it is refused at the commit.
const MaxTreeDepth = 8

// MaxInbox is how many unprocessed messages one agent may hold from the
// client door (InsertMessage); the platform's own messages, committed with
// steps, are bounded by the step. An insert past it is refused, retryably:
// the inbox drains.
const MaxInbox = 1000

// CodeTreeDepth and CodeInboxFull are the refusals.
const (
	CodeTreeDepth = "conflict.tree_depth"
	CodeInboxFull = "conflict.inbox_full"
)

// DepthOf is the depth of an agent at a materialized path: "/root" is 1,
// "/root/child" is 2; "" is 0.
func DepthOf(path string) int {
	return strings.Count(strings.TrimSuffix(path, "/"), "/")
}

// ErrTreeTooDeep is the refusal for a spawn past MaxTreeDepth.
func ErrTreeTooDeep(parentPath string) error {
	return Conflict(CodeTreeDepth, "the forest is as deep as it may go: a child at depth "+itoa(DepthOf(parentPath)+1)+" exceeds "+itoa(MaxTreeDepth)).WithRetryable(false)
}

// ErrInboxFull is the refusal for an insert past MaxInbox.
func ErrInboxFull(agentID string) error {
	return Conflict(CodeInboxFull, "agent "+agentID+" holds "+itoa(MaxInbox)+" unprocessed messages; try again once it has caught up").WithRetryable(true)
}

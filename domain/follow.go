package domain

import "time"

// The kinds of follow a node serves (Follow.Kind; docs/read-write.md §4.4).
const (
	FollowOutbox = "outbox" // GET …/outbox?follow=true
	FollowLedger = "ledger" // GET …/ledger?follow=true
	FollowTail   = "tail"   // GET …/agents/{agent}/events, …/roots/{name}/events
)

// Follow is one follow open on a node now, as the node keeps it to show an
// operator (docs/read-write.md §8): its kind, its session, the actor it
// follows when it has one (a tail's actor; an outbox follow's ?agent=),
// its cursor as of the last frames it was sent (a position for an outbox
// or a ledger follow, what its next read asks after, hidden entries
// included; a stream id {pos}-0 for a tail; a ledger follow has no other
// cursor, its steps being those of the rows it reads), its poll interval
// when it polls, when it opened by the node's clock and how many reads it
// has made. Counts and cursors only: never who follows (no subject, no
// participant, no audience).
type Follow struct {
	Kind     string    `json:"kind"`
	Session  string    `json:"session_id"`
	Actor    string    `json:"actor_id,omitempty"`
	Cursor   string    `json:"cursor"`
	PollMS   float64   `json:"poll_ms,omitempty"`
	OpenedAt time.Time `json:"opened_at"`
	Reads    int64     `json:"reads"`
}

// NodeFollowers is how many follows of each kind a node has open now
// (NodeReflection.Followers).
type NodeFollowers struct {
	Outbox int `json:"outbox"`
	Ledger int `json:"ledger"`
	Tail   int `json:"tail"`
}

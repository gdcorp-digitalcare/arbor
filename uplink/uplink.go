// Package uplink is the contract of the Uplink protocol, uplink/1
// (docs/uplink-protocol.md): a reverse HTTP tunnel over a WebSocket a node
// dials. It holds what both sides agree on and nothing that does I/O: the
// ten frames and their encoding (Encode, Decode), the limits, the close
// codes, the reset codes and their retryability, the subprotocol and the
// version string, the declared-route rules and their matcher, the checks an
// edge makes of a request's path, and a stream's state machine. The node's
// client (uplink/client), the reference edge (uplink/edge) and the
// conformance suite (uplink/uplinktest) are built on it.
//
// It imports nothing of Arbor's. The clock and the timers the other
// packages need are the small interfaces below, which the root fills.
package uplink

import "time"

// Subprotocol is the WebSocket subprotocol a node offers and an edge echoes
// (§2.1): an HTTP token, which uplink/1 is not.
const Subprotocol = "uplink.1"

// Version is the protocol's version string, carried in hello and welcome as
// v (§2.2, §2.3).
const Version = "uplink/1"

// DialPath is the edge's own path at the app's public host: the dial,
// never forwarded to a node (§2.1).
const DialPath = "/.well-known/loa-uplink"

// CallbackPath is the node's route the edge forwards a tenant's OAuth
// callback to, undeclared (§10.1).
const CallbackPath = "/v1/connections/callback"

// The bounds of the frames (§2.2, §2.3, §3.1, §2.5).
const (
	// MaxRules is the most rules a hello's routes may hold.
	MaxRules = 32
	// MaxRoutesBytes is the most bytes a hello's routes may take as compact
	// JSON (RoutesSize).
	MaxRoutesBytes = 1024
	// MaxNode is the most bytes of hello's node; MaxFleet of its fleet.
	MaxNode  = 64
	MaxFleet = 64
	// MaxSocket is the most bytes of welcome's socket.
	MaxSocket = 64
	// MaxReason is the most bytes of a reset's reason.
	MaxReason = 256
	// MaxGraceMS is the longest grace a goaway may name.
	MaxGraceMS = 60000
	// MaxStreamID is the largest stream id: ids are below 2^53, so a
	// JavaScript number holds them exactly.
	MaxStreamID = 1<<53 - 1
	// MaxAttachment is the most bytes an edge keeps per socket as its
	// serialized attachment (the bound Loa's edge measured on a hibernating
	// object, §2.6, §13.1).
	MaxAttachment = 16384
	// DataHeader is the size of a data frame's header: the kind byte and
	// the stream id (§3.1).
	DataHeader = 9
	// KindData is a data frame's first byte.
	KindData byte = 0x01
)

// The fixed keepalive frames, byte for byte (§2.4).
const (
	PingText = `{"t":"ping"}`
	PongText = `{"t":"pong"}`
)

// The WebSocket close codes of the socket (§5.1).
const (
	CloseNormal    = 1000 // a goaway's grace ended, or a node stopping
	CloseGoingAway = 1001 // the edge goes away without a goaway (an edge MAY send it)
	CloseViolation = 4002 // a violation (§5.2)
	CloseHello     = 4400 // a malformed or out-of-bounds hello, or a repeated hello that changed its identity
	CloseApp       = 4403 // hello's app is not the token's or the host's
	CloseFleet     = 4409 // another fleet holds the app
	CloseTooLarge  = 4413 // a message larger than limits.frame
	CloseVersion   = 4426 // hello's v is not a version the edge speaks
)

// Permanent says the node stops dialing for the app on this close code
// until its configuration changes (§2.7, §5.1): 4400, 4403 and 4426.
func Permanent(code int) bool {
	return code == CloseHello || code == CloseApp || code == CloseVersion
}

// The reasons a goaway names (§2.5).
const (
	GoawayMaxAge   = "max_age"
	GoawayDeploy   = "deploy"
	GoawayDraining = "draining"
	GoawayVersion  = "version"
)

// GoawayReasons are the four, in the document's order.
var GoawayReasons = []string{GoawayMaxAge, GoawayDeploy, GoawayDraining, GoawayVersion}

// ResetCode is a reset's code: one of a closed list (§5.3).
type ResetCode string

// The reset codes (§5.3).
const (
	ResetCancel     ResetCode = "cancel"
	ResetRefused    ResetCode = "refused"
	ResetNotExposed ResetCode = "not_exposed"
	ResetTooLarge   ResetCode = "too_large"
	ResetOverflow   ResetCode = "overflow"
	ResetIdle       ResetCode = "idle"
	ResetGoingAway  ResetCode = "going_away"
	// ResetOverBudget is the edge's alone: a stream cut because the
	// tenant's or the app's budget at the edge ran out while it was open
	// (its caller, when nothing was sent yet, answered 402 limit.budget).
	ResetOverBudget ResetCode = "over_budget"
	ResetInternal   ResetCode = "internal"
)

// ResetCodes are the nine, in the document's order.
var ResetCodes = []ResetCode{ResetCancel, ResetRefused, ResetNotExposed, ResetTooLarge, ResetOverflow, ResetIdle, ResetGoingAway, ResetOverBudget, ResetInternal}

// Known says c is one of the list.
func (c ResetCode) Known() bool {
	for _, k := range ResetCodes {
		if c == k {
			return true
		}
	}
	return false
}

// Retryable is the code's retryability, fixed by the document and never
// chosen per reset: refused, overflow, idle and going_away are; cancel,
// not_exposed, too_large, over_budget and internal are not. Who retries is §3.3's.
func (c ResetCode) Retryable() bool {
	switch c {
	case ResetRefused, ResetOverflow, ResetIdle, ResetGoingAway:
		return true
	}
	return false
}

// Limits are the edge's bounds, every one required in welcome (§2.3).
type Limits struct {
	// Frame is the largest WebSocket message either side may send, a data
	// frame's header included.
	Frame int64 `json:"frame"`
	// RequestBody is the largest request body the edge sends down a stream.
	RequestBody int64 `json:"request_body"`
	// ResponseBody is the most response bytes the edge holds for one stream
	// received from the node and not yet written to the caller.
	ResponseBody int64 `json:"response_body"`
	// Streams is the most streams open at once on one socket.
	Streams int64 `json:"streams"`
	// PingMS is how often the node sends ping.
	PingMS int64 `json:"ping_ms"`
	// IdleMS is the longest a stream may go with no frame before the edge
	// resets it with idle.
	IdleMS int64 `json:"idle_ms"`
	// MaxAgeMS is the age at which the edge sends goaway max_age.
	MaxAgeMS int64 `json:"max_age_ms"`
}

// DefaultLimits are the numbers uplink-edge.md §4 proposes (§2.3).
func DefaultLimits() Limits {
	return Limits{Frame: 1 << 20, RequestBody: 4 << 20, ResponseBody: 4 << 20, Streams: 100, PingMS: 30000, IdleMS: 120000, MaxAgeMS: 3600000}
}

// Chunk is the most body bytes one data frame carries under l.
func (l Limits) Chunk() int { return int(l.Frame) - DataHeader }

// Clock is the time the edge and the client read and the timers they set,
// handed in (the root's is the system's; a test's is driven): neither
// reads the wall clock itself.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f in its own goroutine once d has passed.
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a pending AfterFunc.
type Timer interface {
	// Stop prevents the call if it has not happened, and says so.
	Stop() bool
}

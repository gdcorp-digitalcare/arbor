package domain

import (
	"context"
	"encoding/json"
	"time"
)

// Exchange is one model call as made: what was sent, what came back. The
// record of truth is an artifact (ArtifactStore) in the call's session, its
// ref carried on the call's cost record (CostCall.Exchange); sinks
// (a company's own trace store, …) get a copy.
type Exchange struct {
	V             int       `json:"v"`             // ExchangeVersion
	Ref           string    `json:"ref,omitempty"` // the artifact ref once stored
	At            time.Time `json:"at"`            // when the call started
	SessionID     string    `json:"session_id"`
	AgentID       string    `json:"agent_id"`
	DefinitionURN string    `json:"definition_urn"`
	Epoch         int64     `json:"epoch"`
	// Step is the journal step the call's response lands in when the
	// recorder knows it; 0 when it does not (the loop does not: the runtime
	// numbers steps at commit). The step row's cost record names the
	// exchange (CostCall.Exchange), which is the link to follow.
	Step int `json:"step"`
	Call int `json:"call"` // the model call within the activation (1-based)
	// Purpose is what the call was for: "generate" | "compaction" | … (the
	// span name's last segment, normalized).
	Purpose   string          `json:"purpose"`
	Served    *Served         `json:"served,omitempty"`   // what answered; nil on total failure
	Policy    json.RawMessage `json:"policy,omitempty"`   // the policy as pinned, credentials removed
	Request   json.RawMessage `json:"request"`            // the request as sent: instructions, items, tools, stream flag, options
	Response  json.RawMessage `json:"response,omitempty"` // the response: items, text, usage, fallbacks, retractions
	Usage     *Usage          `json:"usage,omitempty"`
	Cost      *Cost           `json:"cost,omitempty"`
	LatencyMS int64           `json:"latency_ms"`
	Streamed  bool            `json:"streamed"`
	Error     *ExchangeError  `json:"error,omitempty"` // when the call failed
	// Replayed says the call was answered from a recorded exchange (a
	// replay fork, model.md §2.12 "Intercepts" (recorded)), ReplayOf naming it: nothing
	// was sent to a provider and the call cost nothing.
	Replayed bool   `json:"replayed,omitempty"`
	ReplayOf string `json:"replay_of,omitempty"`
	// Intercepted is the intercept mode that answered the call in a
	// provider's place (model.md §2.12 "Intercepts"): recorded (with
	// Replayed), stub, or fault (the call failed with Error).
	Intercepted string `json:"intercepted,omitempty"`
}

// ExchangeError is why a call failed, in the wire envelope's terms.
type ExchangeError struct {
	Code      string `json:"code"`
	Reason    string `json:"reason"`
	Retryable bool   `json:"retryable"`
}

// ExchangeSink receives every exchange. Record takes a pointer so the sink
// that keeps the record (the artifact sink) can set x.Ref; the caller reads
// it after Record returns. Implementations must not block the turn for
// long: the artifact sink writes synchronously (it is the record), remote
// sinks buffer. An error never fails the turn; the caller logs it.
type ExchangeSink interface {
	Record(ctx context.Context, x *Exchange) error
}

// ExchangeReader reads a session's recorded exchanges back from the record
// the artifact sink keeps, oldest first (by when the call started, then
// its epoch, its call and its ref): what a replay fork answers its model
// calls from (model.md §2.12 "Intercepts" (recorded)). A session that recorded none reads
// as empty.
type ExchangeReader interface {
	SessionExchanges(ctx context.Context, sessionID string) ([]Exchange, error)
}

// ExchangeVersion is the shape's version, Exchange.V.
const ExchangeVersion = 1

// ExchangeMIME is the media type of a stored exchange artifact.
const ExchangeMIME = "application/vnd.arbor.exchange+json"

// DecodeExchange reads a stored exchange artifact back, its Ref set to the
// artifact's. An artifact of another type is not an exchange:
// not_found.exchange.
func DecodeExchange(art Artifact, data []byte) (Exchange, error) {
	if art.Mime != ExchangeMIME {
		return Exchange{}, NotFound("exchange", art.Ref)
	}
	var x Exchange
	if err := json.Unmarshal(data, &x); err != nil {
		return Exchange{}, Internal("decode exchange", err)
	}
	x.Ref = art.Ref
	return x, nil
}

package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ReadOutbound is an operator's read of a session's outbound targets
// (docs/2026-10-04-design-resource.md §5): per ingress with a target, where delivery
// stands (the position delivered through, what was delivered and
// dead-lettered, the attempts on the entry that waits and the last error)
// and the last failed attempts. The edge admits operators only
// (GET /v1/admin/sessions/{id}/outbound).
type ReadOutbound struct {
	Outbound OutboundReader // nil: the node has no outbound module (every session reads as none)
}

// OutboundReader is the outbound module's state of a session, by ingress.
type OutboundReader interface {
	Outbound(ctx context.Context, session string) ([]OutboundIngress, error)
}

// OutboundIngress is one ingress's delivery of a session's stream. URL is
// the target's as pinned (a reference stays one); the credential is never
// read.
type OutboundIngress struct {
	Ingress       string            `json:"ingress"`
	Agent         string            `json:"agent"`
	Actor         string            `json:"actor"`
	Kind          string            `json:"kind"`
	URL           string            `json:"url,omitempty"`
	Types         []string          `json:"types,omitempty"`
	Position      int64             `json:"position"`
	Delivered     int64             `json:"delivered"`
	DeadLetters   int64             `json:"dead_letters"`
	Attempts      int               `json:"attempts"`
	LastError     string            `json:"last_error,omitempty"`
	LastAttemptAt *time.Time        `json:"last_attempt_at,omitempty"`
	NextAt        *time.Time        `json:"next_at,omitempty"`
	Closing       bool              `json:"closing"`
	Done          bool              `json:"done"`
	Owner         string            `json:"owner,omitempty"`
	Failures      []OutboundFailure `json:"failures"`
}

// OutboundFailure is one failed attempt: a retry, or the dead letter that
// gave up on the entry at Pos. Status 0: no answer came.
type OutboundFailure struct {
	Pos    int64     `json:"pos"`
	At     time.Time `json:"at"`
	Status int       `json:"status,omitempty"`
	Error  string    `json:"error,omitempty"`
	Dead   bool      `json:"dead,omitempty"`
}

// ReadOutboundResult is the read: the session and the ingress it was
// opened through, when that ingress has a target (none otherwise).
type ReadOutboundResult struct {
	Session   string            `json:"session"`
	Ingresses []OutboundIngress `json:"ingresses"`
}

// Do reads the outbound delivery of the session c was resolved against.
func (u ReadOutbound) Do(ctx context.Context, c domain.Caller) (ReadOutboundResult, error) {
	s, err := callerSession(c)
	if err != nil {
		return ReadOutboundResult{}, err
	}
	id := s.ID
	out := ReadOutboundResult{Session: id, Ingresses: []OutboundIngress{}}
	if u.Outbound == nil {
		return out, nil
	}
	gs, err := u.Outbound.Outbound(ctx, id)
	if err != nil {
		return ReadOutboundResult{}, err
	}
	if gs != nil {
		out.Ingresses = gs
	}
	return out, nil
}

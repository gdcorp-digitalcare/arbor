package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// GetExchangeQuery names one recorded model call of a session: the ref a
// step's cost record carries (CostCall.Exchange).
type GetExchangeQuery struct {
	Ref string
}

// GetExchange reads one model call as made (domain.Exchange): the request
// sent and the response that came back. It is the journal: a ledger
// reader's (domain.Caller.ReadsLedger), never a participant's. A ref that names
// another kind of artifact is not_found.exchange.
type GetExchange struct {
	Artifacts domain.ArtifactStore
}

// Do runs the query for the caller, resolved against the session.
func (u GetExchange) Do(ctx context.Context, c domain.Caller, q GetExchangeQuery) (domain.Exchange, error) {
	if q.Ref == "" {
		return domain.Exchange{}, domain.Invalid("invalid exchange query", domain.FieldDetail("ref", "required", "the exchange's ref is required"))
	}
	session, err := callerSession(c)
	if err != nil {
		return domain.Exchange{}, err
	}
	// An exchange is the journal (the model's whole request and answer):
	// a ledger reader's (docs/2026-10-04-design-access.md §4 "Decided" 1).
	if !c.ReadsLedger() {
		return domain.Exchange{}, c.Refuse("a model exchange is an operator's read, or a role's granted ledger.read")
	}
	art, data, err := u.Artifacts.Get(ctx, session.ID, q.Ref)
	if err != nil {
		return domain.Exchange{}, err
	}
	return domain.DecodeExchange(art, data)
}

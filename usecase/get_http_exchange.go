package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// GetHTTPExchangeQuery names one outbound HTTP call of a session: the ref
// its record carries (a host entry's exchange, an http.exchange event's).
type GetHTTPExchangeQuery struct {
	Ref string
}

// GetHTTPExchange reads one outbound call as made (domain.HTTPExchange,
// arbor:http): the request sent and the response, redacted. It is the
// journal, as a model exchange is (GetExchange): a ledger reader's
// (domain.Caller.ReadsLedger), never a participant's. A ref that names
// another kind of artifact is not_found.http_exchange.
type GetHTTPExchange struct {
	Artifacts domain.ArtifactStore
}

// Do runs the query for the caller, resolved against the session.
func (u GetHTTPExchange) Do(ctx context.Context, c domain.Caller, q GetHTTPExchangeQuery) (domain.HTTPExchange, error) {
	if q.Ref == "" {
		return domain.HTTPExchange{}, domain.Invalid("invalid http exchange query", domain.FieldDetail("ref", "required", "the exchange's ref is required"))
	}
	session, err := callerSession(c)
	if err != nil {
		return domain.HTTPExchange{}, err
	}
	if !c.ReadsLedger() {
		return domain.HTTPExchange{}, c.Refuse("an HTTP exchange is an operator's read, or a role's granted ledger.read")
	}
	art, data, err := u.Artifacts.Get(ctx, session.ID, q.Ref)
	if err != nil {
		return domain.HTTPExchange{}, err
	}
	return domain.DecodeHTTPExchange(art, data)
}

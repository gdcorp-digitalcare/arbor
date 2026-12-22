// Package exchange keeps the record of every model call (domain.Exchange):
// the artifact sink writes it into the call's session as an artifact (the
// record of truth), and Tee fans one exchange out to further sinks
// (a company's own trace store, …) that get a copy.
package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// CreatedBy is who an exchange artifact is recorded as created by.
const CreatedBy = "arbor.llm"

// ArtifactSink stores each exchange as an artifact of its session and sets
// its Ref. It writes synchronously: it is the record.
type ArtifactSink struct {
	store domain.ArtifactStore
	clock domain.Clock
}

var _ domain.ExchangeSink = (*ArtifactSink)(nil)

// NewArtifactSink builds the sink over a store.
func NewArtifactSink(store domain.ArtifactStore, clock domain.Clock) *ArtifactSink {
	return &ArtifactSink{store: store, clock: clock}
}

// Record stores x (without a ref: the ref is the bytes' address) and sets
// x.Ref to the artifact's.
func (s *ArtifactSink) Record(ctx context.Context, x *domain.Exchange) error {
	if x == nil {
		return nil
	}
	if x.SessionID == "" {
		return domain.Invalid("exchange has no session", domain.FieldDetail("session_id", "required", "an exchange belongs to a session"))
	}
	stored := *x
	stored.Ref = ""
	if stored.V == 0 {
		stored.V = domain.ExchangeVersion
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return domain.Internal("encode exchange", err)
	}
	art, err := s.store.Put(ctx, x.SessionID, domain.ExchangeMIME, raw, CreatedBy, s.clock.Now())
	if err != nil {
		return fmt.Errorf("exchange: store: %w", err)
	}
	x.Ref = art.Ref
	return nil
}

// Tee records to every sink in order, handing each the same exchange, so a
// later sink sees the Ref the first (the artifact sink) set. Every sink is
// tried; the errors come back joined, the first sink's first, for the
// caller to log. Nil sinks are skipped; with none left it returns nil.
func Tee(sinks ...domain.ExchangeSink) domain.ExchangeSink {
	var kept []domain.ExchangeSink
	for _, s := range sinks {
		if s != nil {
			kept = append(kept, s)
		}
	}
	switch len(kept) {
	case 0:
		return nil
	case 1:
		return kept[0]
	}
	return tee(kept)
}

type tee []domain.ExchangeSink

func (t tee) Record(ctx context.Context, x *domain.Exchange) error {
	var errs []error
	for _, s := range t {
		if err := s.Record(ctx, x); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Reader reads a session's exchanges back from the store the artifact sink
// writes (domain.ExchangeReader).
type Reader struct {
	store domain.ArtifactStore
}

var _ domain.ExchangeReader = (*Reader)(nil)

// NewReader builds the reader over a store.
func NewReader(store domain.ArtifactStore) *Reader { return &Reader{store: store} }

// SessionExchanges is every exchange artifact of the session, decoded,
// oldest first (At, then Epoch, Call and Ref).
func (r *Reader) SessionExchanges(ctx context.Context, sessionID string) ([]domain.Exchange, error) {
	arts, err := r.store.List(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("exchange: list: %w", err)
	}
	var out []domain.Exchange
	for _, a := range arts {
		if a.Mime != domain.ExchangeMIME {
			continue
		}
		art, data, err := r.store.Get(ctx, sessionID, a.Ref)
		if err != nil {
			return nil, fmt.Errorf("exchange: read %s: %w", a.Ref, err)
		}
		x, err := domain.DecodeExchange(art, data)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case !a.At.Equal(b.At):
			return a.At.Before(b.At)
		case a.Epoch != b.Epoch:
			return a.Epoch < b.Epoch
		case a.Call != b.Call:
			return a.Call < b.Call
		}
		return a.Ref < b.Ref
	})
	return out, nil
}

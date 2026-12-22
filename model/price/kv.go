package price

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// StoredSource is a Source over the operator's stored sheet (the catalog's,
// docs/2026-10-04-design-catalog.md 5b: configuration, durable), as YAML or JSON:
// put by `arbor admin price set` and picked up by every node's Live pricer
// at its next refresh, no deploy. Read returns the raw sheet, found=false
// when none was put.
type StoredSource struct {
	Read func(ctx context.Context) (raw []byte, found bool, err error)
}

// Load implements Source. No sheet is not_found.price_sheet; Live keeps
// its last good sheet (or prices nothing) meanwhile.
func (s StoredSource) Load(ctx context.Context) (*Sheet, error) {
	raw, ok, err := s.Read(ctx)
	if err != nil {
		return nil, domain.Unavailable("price sheet store", err)
	}
	if !ok {
		return nil, domain.NotFound("price_sheet", "live")
	}
	return ParseSheet(raw)
}

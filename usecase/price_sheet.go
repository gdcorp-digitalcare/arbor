package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PutPriceSheet stores the fleet's live price sheet (model.md §17.2): an
// operator's put that every node's pricer picks up at its next refresh, so
// a price change is never a deploy. Validate is the sheet parser, injected
// so this package stays free of the price format; it returns the version.
type PutPriceSheet struct {
	Store    catalog.Config // the catalog: configuration, durable
	Clock    domain.Clock
	Validate func(raw []byte) (version string, err error)
	// OnPut runs after the sheet is stored: the node that took the put
	// reloads its own live pricer at once instead of at the next interval.
	OnPut func(ctx context.Context)
}

// Do runs the command.
func (u PutPriceSheet) Do(ctx context.Context, raw []byte) (PriceSheetResult, error) {
	if len(raw) == 0 {
		return PriceSheetResult{}, domain.Invalid("empty price sheet", domain.FieldDetail("sheet", "required", "a YAML or JSON sheet"))
	}
	version, err := u.Validate(raw)
	if err != nil {
		return PriceSheetResult{}, err
	}
	now := u.Clock.Now()
	if err := u.Store.PutPriceSheet(ctx, catalog.PriceSheet{Sheet: raw, UpdatedAt: now, By: domain.IdentityFrom(ctx).Subject}); err != nil {
		return PriceSheetResult{}, err
	}
	if u.OnPut != nil {
		u.OnPut(ctx)
	}
	return PriceSheetResult{Version: version, Sheet: raw, UpdatedAt: now, By: domain.IdentityFrom(ctx).Subject}, nil
}

// GetPriceSheet reads the effective price sheet: the live one as the node
// bills by it (each absent cache rate written in at the input rate,
// Effective), or, when none was put, the built-in sheet the pricer falls
// back to (BuiltIn true), so the answer is never not_found while every call
// is priced by something.
type GetPriceSheet struct {
	Store catalog.Config
	Clock domain.Clock
	// Effective is the sheet as served, and its version (price.EffectiveSheet),
	// injected so this package stays free of the price format.
	Effective func(raw []byte) (sheet []byte, version string, err error)
	// BuiltIn is the built-in sheet's source (price.BuiltInYAML).
	BuiltIn []byte
}

// Do runs the query.
func (u GetPriceSheet) Do(ctx context.Context) (PriceSheetResult, error) {
	p, err := u.Store.GetPriceSheet(ctx)
	builtin := domain.HasCode(err, "not_found")
	switch {
	case builtin:
		p.Sheet = u.BuiltIn
	case err != nil:
		return PriceSheetResult{}, err
	}
	sheet, version, err := u.Effective(p.Sheet)
	if err != nil {
		return PriceSheetResult{}, err
	}
	return PriceSheetResult{Version: version, Sheet: sheet, UpdatedAt: p.UpdatedAt, By: p.By, BuiltIn: builtin}, nil
}

// PriceSheetResult is a sheet: the stored one as put answers it, the
// effective one as get answers it.
type PriceSheetResult struct {
	Version   string
	Sheet     []byte
	UpdatedAt time.Time // zero for the built-in sheet
	// By is who put the live sheet ("" for the built-in one).
	By string
	// BuiltIn: no live sheet was put; Sheet is the built-in one.
	BuiltIn bool
}

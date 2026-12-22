// Package price turns usage into money (model.md §17.2). A Pricer is asked
// what a call cost; it answers in micro-dollars by bucket, or says it
// cannot (unpriced, which is written as null and never as zero). A cost the
// provider itself returned is used before any pricer is asked: that is the
// gateway's rule, not this package's.
//
// Pricers chain: a live source (a config system, a Redis key) in front of
// the sheet shipped in the binary, in front of nothing. No pricer here
// needs a deploy to change a price except the built-in sheet, which is the
// floor.
package price

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Request is one call to price.
type Request struct {
	Provider string       // the API that served it: chat | responses | anthropic
	Model    string       // the model that served it, as the provider names it
	Usage    domain.Usage // normalized: input excludes cached tokens, output includes reasoning
	At       time.Time    // when the call was made; zero means the latest prices
}

// Pricer prices a call. It returns domain.Unpriced() when it has no price
// for the model, and an error only when it could not find out.
type Pricer interface {
	Price(ctx context.Context, req Request) (domain.Cost, error)
}

// ToolRequest is one tool call to price, for a tool that did not report its
// own cost: by the tool's name as the loop offers it (`<source>.<tool>`).
type ToolRequest struct {
	Tool string
	At   time.Time
}

// ToolPricer prices a tool call by name: a per-call fee from a sheet.
type ToolPricer interface {
	PriceTool(ctx context.Context, req ToolRequest) (domain.Cost, error)
}

// ToolChain asks each pricer that can price tools, in order, and returns the
// first price; a pricer that only prices models, or is nil, is passed over.
func ToolChain(pricers ...any) ToolPricer {
	return toolChain(pricers)
}

type toolChain []any

func (c toolChain) PriceTool(ctx context.Context, req ToolRequest) (domain.Cost, error) {
	for _, p := range c {
		tp, ok := p.(ToolPricer)
		if !ok || p == nil {
			continue
		}
		cost, err := tp.PriceTool(ctx, req)
		if err == nil && cost.Priced {
			return cost, nil
		}
	}
	return domain.Unpriced(), nil
}

func (c chain) EffortsOf(ctx context.Context, model string) ([]string, bool) {
	for _, p := range c {
		if pf, ok := p.(Profiler); ok && p != nil {
			if efforts, ok := pf.EffortsOf(ctx, model); ok {
				return efforts, true
			}
		}
	}
	return nil, false
}

// Func is a Pricer that is a function: a model family with special logic
// (tiered context pricing, batch discounts) is one of these.
type Func func(ctx context.Context, req Request) (domain.Cost, error)

func (f Func) Price(ctx context.Context, req Request) (domain.Cost, error) { return f(ctx, req) }

// Null prices nothing. It is what stands behind every other pricer.
type Null struct{}

func (Null) Price(context.Context, Request) (domain.Cost, error) { return domain.Unpriced(), nil }

// Chain asks each pricer in order and returns the first price. A pricer
// that fails is passed over: a source being down must not stop the next
// one from pricing the call.
//
// The chain is also a Profiler: each of its pricers that is one is asked in
// order, and the first that lists efforts for the model answers, so a
// configured sheet overrides the built-in one's list as it does its price.
func Chain(pricers ...Pricer) Pricer { return chain(pricers) }

type chain []Pricer

func (c chain) Price(ctx context.Context, req Request) (domain.Cost, error) {
	for _, p := range c {
		if p == nil {
			continue
		}
		cost, err := p.Price(ctx, req)
		if err == nil && cost.Priced {
			return cost, nil
		}
	}
	return domain.Unpriced(), nil
}

func (c chain) Efforts(ctx context.Context, req Request) ([]string, bool) {
	for _, p := range c {
		if pf, ok := p.(Profiler); ok && p != nil {
			if efforts, ok := pf.Efforts(ctx, req); ok {
				return efforts, true
			}
		}
	}
	return nil, false
}

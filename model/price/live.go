package price

import (
	"context"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Source loads a sheet from wherever prices live in an environment: a
// config system, a Redis key, a file. It is the seam a deployment
// implements; nothing in it requires a deploy to change a price.
type Source interface {
	Load(ctx context.Context) (*Sheet, error)
}

// SourceFunc is a Source that is a function.
type SourceFunc func(ctx context.Context) (*Sheet, error)

// Load implements Source.
func (f SourceFunc) Load(ctx context.Context) (*Sheet, error) { return f(ctx) }

// Live is a Pricer over a Source, served from memory. Pricing never waits
// on the source: a sheet older than the refresh interval still prices the
// call while a reload runs behind it, and a reload that fails leaves the
// last good sheet in place.
type Live struct {
	src     Source
	clock   domain.Clock
	refresh time.Duration

	mu        sync.Mutex
	sheet     *Sheet
	loadedAt  time.Time
	loading   bool
	lastError error
	wg        sync.WaitGroup
}

// NewLive builds a Live pricer. Call Refresh once at startup; after that
// it keeps itself fresh.
func NewLive(src Source, clock domain.Clock, refresh time.Duration) *Live {
	return &Live{src: src, clock: clock, refresh: refresh}
}

// Refresh loads the sheet now.
func (l *Live) Refresh(ctx context.Context) error {
	sheet, err := l.src.Load(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastError = err
	l.loadedAt = l.clock.Now() // a failed load is retried after the interval, not on every call
	if err == nil {
		l.sheet = sheet
	}
	return err
}

// Price implements Pricer.
func (l *Live) Price(ctx context.Context, req Request) (domain.Cost, error) {
	sheet := l.current(ctx)
	if sheet == nil {
		return domain.Unpriced(), nil
	}
	return sheet.Price(ctx, req)
}

// current is the sheet to price with. A sheet older than the refresh
// interval is still used while a reload runs behind it; when no sheet has
// ever loaded (the store was empty at startup) and the interval has passed,
// the load runs now, since there is nothing to fall back on.
func (l *Live) current(ctx context.Context) *Sheet {
	l.mu.Lock()
	sheet := l.sheet
	stale := l.refresh > 0 && !l.loading && !l.clock.Now().Before(l.loadedAt.Add(l.refresh))
	if stale {
		l.loading = true
		l.wg.Add(1)
	}
	l.mu.Unlock()
	if !stale {
		return sheet
	}
	reload := func() {
		defer l.wg.Done()
		_ = l.Refresh(context.WithoutCancel(ctx))
		l.mu.Lock()
		l.loading = false
		l.mu.Unlock()
	}
	if sheet == nil {
		reload()
		l.mu.Lock()
		sheet = l.sheet
		l.mu.Unlock()
		return sheet
	}
	go reload()
	return sheet
}

// PriceTool implements ToolPricer over the current sheet.
func (l *Live) PriceTool(ctx context.Context, req ToolRequest) (domain.Cost, error) {
	sheet := l.current(ctx)
	if sheet == nil {
		return domain.Unpriced(), nil
	}
	return sheet.PriceTool(ctx, req)
}

// PerMillion is the current sheet's price for a model (Sheet.PerMillion).
func (l *Live) PerMillion(ctx context.Context, req Request) (domain.ModelPrice, bool) {
	sheet := l.current(ctx)
	if sheet == nil {
		return domain.ModelPrice{}, false
	}
	return sheet.PerMillion(req)
}

// Efforts implements Profiler over the current sheet.
func (l *Live) Efforts(ctx context.Context, req Request) ([]string, bool) {
	sheet := l.current(ctx)
	if sheet == nil {
		return nil, false
	}
	return sheet.Efforts(ctx, req)
}

// EffortsOf implements Profiler over the current sheet.
func (l *Live) EffortsOf(ctx context.Context, model string) ([]string, bool) {
	sheet := l.current(ctx)
	if sheet == nil {
		return nil, false
	}
	return sheet.EffortsOf(ctx, model)
}

// LastError is the failure of the most recent load, or nil.
func (l *Live) LastError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastError
}

// Wait returns when no reload is running.
func (l *Live) Wait() { l.wg.Wait() }
